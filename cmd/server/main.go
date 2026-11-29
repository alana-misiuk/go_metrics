package main

import (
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

	var db *sql.DB
	if cfg.DatabaseDSN != "" {
		db, err = sql.Open("pgx", cfg.DatabaseDSN)
		if err != nil {
			log.Fatal("open database", zap.Error(err))
		}
		defer db.Close()
		if err = db.Ping(); err != nil {
			log.Fatal("ping database", zap.Error(err))
		}
		log.Info("connected to database")
	}

	var storage service.Storage
	var fs *repository.FileStorage
	var syncSave func() error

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
			fs, err = repository.NewFileStorage(cfg.FileStoragePath, mem, cfg.Restore)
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
			for range ticker.C {
				if err := fs.Save(); err != nil {
					log.Error("periodic save", zap.Error(err))
				}
			}
		}()
	}

	if fs != nil {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			if err := fs.Save(); err != nil {
				log.Error("save on shutdown", zap.Error(err))
			}
			os.Exit(0)
		}()
	}

	log.Fatal("server stopped", zap.Error(http.ListenAndServe(cfg.Addr, r)))
}
