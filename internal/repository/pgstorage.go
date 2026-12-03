package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	models "go_metrics/internal/model"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var pgRetryIntervals = []time.Duration{1 * time.Second, 3 * time.Second, 5 * time.Second}

func isConnectionException(err error) bool {
	if err == nil {
		return false
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(pgErr.Code, "08")
	}

	var parseErr *pgconn.ParseConfigError
	if errors.As(err, &parseErr) {
		return false
	}

	var connErr *pgconn.ConnectError
	if errors.As(err, &connErr) {
		return true
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH) {
		return true
	}

	var netErr net.Error
	return errors.As(err, &netErr)
}

func retryOnConnErr(ctx context.Context, fn func() error) error {
	err := fn()
	if err == nil {
		return nil
	}
	for _, interval := range pgRetryIntervals {
		if !isConnectionException(err) {
			return err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		err = fn()
		if err == nil {
			return nil
		}
	}
	return err
}

type PgStorage struct {
	db *sql.DB
}

func NewPgStorage(db *sql.DB) (*PgStorage, error) {
	s := &PgStorage{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *PgStorage) migrate() error {
	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("migration source: %w", err)
	}

	driver, err := postgres.WithInstance(s.db, &postgres.Config{})
	if err != nil {
		return fmt.Errorf("migration driver: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		return fmt.Errorf("migrate init: %w", err)
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}

	return nil
}

func (s *PgStorage) UpdateGauge(ctx context.Context, name string, value float64) error {
	return retryOnConnErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO gauges (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value`,
			name, value)
		return err
	})
}

func (s *PgStorage) GetGauge(ctx context.Context, name string) (float64, error) {
	var value float64
	err := retryOnConnErr(ctx, func() error {
		e := s.db.QueryRowContext(ctx,
			`SELECT value FROM gauges WHERE name = $1`, name).Scan(&value)
		if errors.Is(e, sql.ErrNoRows) {
			return ErrNotFound
		}
		return e
	})
	return value, err
}

func (s *PgStorage) GetAllGauges(ctx context.Context) (map[string]float64, error) {
	var result map[string]float64
	err := retryOnConnErr(ctx, func() error {
		result = make(map[string]float64)
		rows, err := s.db.QueryContext(ctx, `SELECT name, value FROM gauges`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var v float64
			if err := rows.Scan(&name, &v); err != nil {
				return err
			}
			result[name] = v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *PgStorage) UpdateCounter(ctx context.Context, name string, value int64) error {
	return retryOnConnErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO counters (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = counters.value + EXCLUDED.value`,
			name, value)
		return err
	})
}

func (s *PgStorage) GetCounter(ctx context.Context, name string) (int64, error) {
	var value int64
	err := retryOnConnErr(ctx, func() error {
		e := s.db.QueryRowContext(ctx,
			`SELECT value FROM counters WHERE name = $1`, name).Scan(&value)
		if errors.Is(e, sql.ErrNoRows) {
			return ErrNotFound
		}
		return e
	})
	return value, err
}

func (s *PgStorage) GetAllCounters(ctx context.Context) (map[string]int64, error) {
	var result map[string]int64
	err := retryOnConnErr(ctx, func() error {
		result = make(map[string]int64)
		rows, err := s.db.QueryContext(ctx, `SELECT name, value FROM counters`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var v int64
			if err := rows.Scan(&name, &v); err != nil {
				return err
			}
			result[name] = v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// claimBatch регистрирует ключ отправки в той же транзакции, что и сами
// метрики. Возвращает false, если батч с этим ключом уже применён.
func claimBatch(ctx context.Context, tx *sql.Tx, key string) (bool, error) {
	if key == "" {
		return true, nil
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO processed_batches (key) VALUES ($1) ON CONFLICT (key) DO NOTHING`, key)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (s *PgStorage) UpdateBatch(ctx context.Context, key string, metrics []models.Metrics) error {
	return retryOnConnErr(ctx, func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin tx: %w", err)
		}
		defer tx.Rollback()

		fresh, err := claimBatch(ctx, tx, key)
		if err != nil {
			return fmt.Errorf("claim batch: %w", err)
		}
		if !fresh {
			return nil
		}

		gaugeStmt, err := tx.PrepareContext(ctx,
			`INSERT INTO gauges (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value`)
		if err != nil {
			return err
		}
		defer gaugeStmt.Close()

		counterStmt, err := tx.PrepareContext(ctx,
			`INSERT INTO counters (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = counters.value + EXCLUDED.value`)
		if err != nil {
			return err
		}
		defer counterStmt.Close()

		for _, m := range metrics {
			switch m.MType {
			case models.Gauge:
				if m.Value != nil {
					if _, err := gaugeStmt.ExecContext(ctx, m.ID, *m.Value); err != nil {
						return err
					}
				}
			case models.Counter:
				if m.Delta != nil {
					if _, err := counterStmt.ExecContext(ctx, m.ID, *m.Delta); err != nil {
						return err
					}
				}
			}
		}

		return tx.Commit()
	})
}
