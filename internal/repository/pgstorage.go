package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	models "go_metrics/internal/model"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

var pgRetryIntervals = []time.Duration{1 * time.Second, 3 * time.Second, 5 * time.Second}

func isConnectionException(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "08") {
		return true
	}
	return false
}

func retryOnConnErr(fn func() error) error {
	err := fn()
	if err == nil {
		return nil
	}
	for _, interval := range pgRetryIntervals {
		if !isConnectionException(err) {
			return err
		}
		time.Sleep(interval)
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
	if err := s.migrate(context.Background()); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *PgStorage) migrate(ctx context.Context) error {
	query := `
		CREATE TABLE IF NOT EXISTS gauges (
			name  TEXT PRIMARY KEY,
			value DOUBLE PRECISION NOT NULL
		);
		CREATE TABLE IF NOT EXISTS counters (
			name  TEXT PRIMARY KEY,
			value BIGINT NOT NULL
		);
	`
	_, err := s.db.ExecContext(ctx, query)
	return err
}

func (s *PgStorage) UpdateGauge(name string, value float64) error {
	return retryOnConnErr(func() error {
		_, err := s.db.ExecContext(context.Background(),
			`INSERT INTO gauges (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value`,
			name, value)
		return err
	})
}

func (s *PgStorage) GetGauge(name string) (float64, error) {
	var value float64
	err := retryOnConnErr(func() error {
		e := s.db.QueryRowContext(context.Background(),
			`SELECT value FROM gauges WHERE name = $1`, name).Scan(&value)
		if e == sql.ErrNoRows {
			return ErrNotFound
		}
		return e
	})
	return value, err
}

func (s *PgStorage) GetAllGauges() (map[string]float64, error) {
	var result map[string]float64
	err := retryOnConnErr(func() error {
		result = make(map[string]float64)
		rows, err := s.db.QueryContext(context.Background(), `SELECT name, value FROM gauges`)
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

func (s *PgStorage) UpdateCounter(name string, value int64) error {
	return retryOnConnErr(func() error {
		_, err := s.db.ExecContext(context.Background(),
			`INSERT INTO counters (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = counters.value + EXCLUDED.value`,
			name, value)
		return err
	})
}

func (s *PgStorage) GetCounter(name string) (int64, error) {
	var value int64
	err := retryOnConnErr(func() error {
		e := s.db.QueryRowContext(context.Background(),
			`SELECT value FROM counters WHERE name = $1`, name).Scan(&value)
		if e == sql.ErrNoRows {
			return ErrNotFound
		}
		return e
	})
	return value, err
}

func (s *PgStorage) GetAllCounters() (map[string]int64, error) {
	var result map[string]int64
	err := retryOnConnErr(func() error {
		result = make(map[string]int64)
		rows, err := s.db.QueryContext(context.Background(), `SELECT name, value FROM counters`)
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

func (s *PgStorage) UpdateBatch(metrics []models.Metrics) error {
	return retryOnConnErr(func() error {
		tx, err := s.db.BeginTx(context.Background(), nil)
		if err != nil {
			return fmt.Errorf("begin tx: %w", err)
		}
		defer tx.Rollback()

		gaugeStmt, err := tx.Prepare(
			`INSERT INTO gauges (name, value) VALUES ($1, $2)
			 ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value`)
		if err != nil {
			return err
		}
		defer gaugeStmt.Close()

		counterStmt, err := tx.Prepare(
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
					if _, err := gaugeStmt.Exec(m.ID, *m.Value); err != nil {
						return err
					}
				}
			case models.Counter:
				if m.Delta != nil {
					if _, err := counterStmt.Exec(m.ID, *m.Delta); err != nil {
						return err
					}
				}
			}
		}

		return tx.Commit()
	})
}
