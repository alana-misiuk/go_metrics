package service

import (
	"context"
	"errors"
	"fmt"
	models "go_metrics/internal/model"
	"go_metrics/internal/repository"
	"strconv"
)

var (
	ErrNameRequired = errors.New("metric name is required")
	ErrUnknownType  = errors.New("unknown metric type")
	ErrInvalidValue = errors.New("invalid metric value")
	ErrNotFound     = errors.New("metric not found")
)

type Storage interface {
	UpdateGauge(ctx context.Context, name string, value float64) error
	GetGauge(ctx context.Context, name string) (float64, error)
	GetAllGauges(ctx context.Context) (map[string]float64, error)

	UpdateCounter(ctx context.Context, name string, value int64) error
	GetCounter(ctx context.Context, name string) (int64, error)
	GetAllCounters(ctx context.Context) (map[string]int64, error)

	UpdateBatch(ctx context.Context, key string, metrics []models.Metrics) error
}

type MetricsService struct {
	storage Storage
}

func NewMetricsService(storage Storage) *MetricsService {
	return &MetricsService{storage: storage}
}

func (s *MetricsService) Update(ctx context.Context, metricType, name, rawValue string) error {
	if name == "" {
		return ErrNameRequired
	}

	m := models.Metrics{ID: name, MType: metricType}
	switch metricType {
	case models.Gauge:
		value, err := strconv.ParseFloat(rawValue, 64)
		if err != nil {
			return fmt.Errorf("%w: %q is not a float", ErrInvalidValue, rawValue)
		}
		m.Value = &value
	case models.Counter:
		value, err := strconv.ParseInt(rawValue, 10, 64)
		if err != nil {
			return fmt.Errorf("%w: %q is not an integer", ErrInvalidValue, rawValue)
		}
		m.Delta = &value
	}

	_, err := s.UpdateMetric(ctx, m)
	return err
}

func (s *MetricsService) UpdateMetric(ctx context.Context, m models.Metrics) (models.Metrics, error) {
	if m.ID == "" {
		return models.Metrics{}, ErrNameRequired
	}

	switch m.MType {
	case models.Gauge:
		if m.Value == nil {
			return models.Metrics{}, fmt.Errorf("%w: gauge %q has no value", ErrInvalidValue, m.ID)
		}
		if err := s.storage.UpdateGauge(ctx, m.ID, *m.Value); err != nil {
			return models.Metrics{}, fmt.Errorf("update gauge %q: %w", m.ID, err)
		}
	case models.Counter:
		if m.Delta == nil {
			return models.Metrics{}, fmt.Errorf("%w: counter %q has no delta", ErrInvalidValue, m.ID)
		}
		if err := s.storage.UpdateCounter(ctx, m.ID, *m.Delta); err != nil {
			return models.Metrics{}, fmt.Errorf("update counter %q: %w", m.ID, err)
		}
	default:
		return models.Metrics{}, fmt.Errorf("%w: %q", ErrUnknownType, m.MType)
	}

	return s.Get(ctx, m.MType, m.ID)
}

func (s *MetricsService) Get(ctx context.Context, metricType, name string) (models.Metrics, error) {
	m := models.Metrics{ID: name, MType: metricType}

	switch metricType {
	case models.Gauge:
		value, err := s.storage.GetGauge(ctx, name)
		if err != nil {
			return models.Metrics{}, notFound(err)
		}
		m.Value = &value
	case models.Counter:
		value, err := s.storage.GetCounter(ctx, name)
		if err != nil {
			return models.Metrics{}, notFound(err)
		}
		m.Delta = &value
	default:
		return models.Metrics{}, fmt.Errorf("%w: %q", ErrUnknownType, metricType)
	}
	return m, nil
}

func (s *MetricsService) GetAll(ctx context.Context) (map[string]float64, map[string]int64, error) {
	gauges, err := s.storage.GetAllGauges(ctx)
	if err != nil {
		return nil, nil, err
	}
	counters, err := s.storage.GetAllCounters(ctx)
	if err != nil {
		return nil, nil, err
	}
	return gauges, counters, nil
}

func (s *MetricsService) UpdateBatch(ctx context.Context, key string, metrics []models.Metrics) error {
	for _, m := range metrics {
		if m.ID == "" {
			return ErrNameRequired
		}
		switch m.MType {
		case models.Gauge:
			if m.Value == nil {
				return fmt.Errorf("%w: gauge %q has no value", ErrInvalidValue, m.ID)
			}
		case models.Counter:
			if m.Delta == nil {
				return fmt.Errorf("%w: counter %q has no delta", ErrInvalidValue, m.ID)
			}
		default:
			return fmt.Errorf("%w: %q", ErrUnknownType, m.MType)
		}
	}
	return s.storage.UpdateBatch(ctx, key, metrics)
}

func notFound(err error) error {
	if errors.Is(err, repository.ErrNotFound) {
		return ErrNotFound
	}
	return err
}
