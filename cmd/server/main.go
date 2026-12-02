package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"go_metrics/internal/config"
	"go_metrics/internal/handler"
	"go_metrics/internal/logger"
	"go_metrics/internal/repository"
	"go_metrics/internal/service"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.uber.org/zap"
)

const (
	shutdownTimeout = 10 * time.Second

	dbPingTimeout  = 5 * time.Second
	dbMaxOpenConns = 10
	dbMaxIdleConns = 5
	dbConnLifetime = 30 * time.Minute
	dbConnIdleTime = 5 * time.Minute
)

func openDB(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	db.SetMaxOpenConns(dbMaxOpenConns)
	db.SetMaxIdleConns(dbMaxIdleConns)
	db.SetConnMaxLifetime(dbConnLifetime)
	db.SetConnMaxIdleTime(dbConnIdleTime)

	pingCtx, cancel := context.WithTimeout(ctx, dbPingTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return db, nil
}

func main() {
	cfg, err := config.ParseServer(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	log, err := logger.Initialize(cfg.FlagLogLevel)
	if err != nil {
		fmt.Fprintln(os.Stderr, "log level:", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var db *sql.DB
	if cfg.DatabaseDSN != "" {
		db, err = openDB(ctx, cfg.DatabaseDSN)
		if err != nil {
			log.Fatal("database", zap.Error(err))
		}
		defer db.Close()
		log.Info("connected to database")
	}

	var storage service.Storage
	var fs *repository.FileStorage
	var syncSave func(context.Context) error

	if db != nil {
		pgStore, err := repository.NewPgStorage(db)
		if err != nil {
			log.Fatal("init pg storage", zap.Error(err))
		}
		storage = pgStore
		log.Info("using database storage")
	} else {
		mem := repository.NewMemStorage()
		storage = mem

		if cfg.FileStoragePath != "" {
			fs, err = repository.NewFileStorage(ctx, cfg.FileStoragePath, mem, cfg.Restore)
			if err != nil {
				log.Error("restore metrics", zap.Error(err))
			}
			log.Info("using file storage", zap.String("path", cfg.FileStoragePath))
		} else {
			log.Info("using in-memory storage")
		}

		if fs != nil && cfg.StoreInterval == 0 {
			syncSave = fs.Save
		}
	}

	svc := service.NewMetricsService(storage)

	h := handler.NewHandler(svc, log, syncSave, db)
	r := handler.NewRouter(h, log)

	if fs != nil && cfg.StoreInterval > 0 {
		go func() {
			ticker := time.NewTicker(time.Duration(cfg.StoreInterval) * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := fs.Save(ctx); err != nil {
						log.Error("periodic save", zap.Error(err))
					}
				}
			}
		}()
	}

	srv := &http.Server{Addr: cfg.Addr, Handler: r}

	shutdownErr := make(chan error, 1)
	go func() {
		<-ctx.Done()
		log.Info("shutdown started")
		stop()

		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		err := srv.Shutdown(shutdownCtx)
		if err != nil {
			_ = srv.Close()
		}
		shutdownErr <- err
	}()

	exitCode := 0

	log.Info("server started", zap.String("addr", cfg.Addr))
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Error("listen and serve", zap.Error(err))
		exitCode = 1
	} else if err := <-shutdownErr; err != nil {
		log.Error("graceful shutdown", zap.Error(err))
		exitCode = 1
	}

	if fs != nil {
		if err := fs.Save(context.Background()); err != nil {
			log.Error("save on shutdown", zap.Error(err))
			exitCode = 1
		}
	}

	log.Info("server stopped")
	if db != nil {
		_ = db.Close()
	}
	_ = log.Sync()
	os.Exit(exitCode)
}
