package repository

import (
	"context"
	"errors"
	models "go_metrics/internal/model"
	"maps"
	"sync"
)

var ErrNotFound = errors.New("metric not found")

// seenBatchLimit ограничивает память, которую занимают ключи отправок:
// повтор приходит сразу за потерянным ответом, поэтому хранить всю историю не нужно.
const seenBatchLimit = 1024

type MemStorage struct {
	mu        sync.RWMutex
	gauges    map[string]float64
	counters  map[string]int64
	seen      map[string]struct{}
	seenOrder []string
}

func NewMemStorage() *MemStorage {
	return &MemStorage{
		gauges:   make(map[string]float64),
		counters: make(map[string]int64),
		seen:     make(map[string]struct{}),
	}
}

// claimBatch возвращает false, если батч с этим ключом уже применён.
// Вызывается под удерживаемым s.mu.
func (s *MemStorage) claimBatch(key string) bool {
	if key == "" {
		return true
	}
	if _, ok := s.seen[key]; ok {
		return false
	}
	if len(s.seenOrder) >= seenBatchLimit {
		delete(s.seen, s.seenOrder[0])
		s.seenOrder = append(s.seenOrder[:0], s.seenOrder[1:]...)
	}
	s.seen[key] = struct{}{}
	s.seenOrder = append(s.seenOrder, key)
	return true
}

func (s *MemStorage) UpdateGauge(_ context.Context, name string, value float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gauges[name] = value
	return nil
}

func (s *MemStorage) GetGauge(_ context.Context, name string) (float64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.gauges[name]
	if !ok {
		return 0, ErrNotFound
	}
	return value, nil
}

func (s *MemStorage) UpdateCounter(_ context.Context, name string, value int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counters[name] = s.counters[name] + value
	return nil
}

func (s *MemStorage) GetCounter(_ context.Context, name string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.counters[name]
	if !ok {
		return 0, ErrNotFound
	}
	return value, nil
}

func (s *MemStorage) Snapshot() (map[string]float64, map[string]int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.gauges), maps.Clone(s.counters)
}

func (s *MemStorage) GetAllGauges(_ context.Context) (map[string]float64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.gauges), nil
}

func (s *MemStorage) GetAllCounters(_ context.Context) (map[string]int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.counters), nil
}

func (s *MemStorage) UpdateBatch(_ context.Context, key string, metrics []models.Metrics) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.claimBatch(key) {
		return nil
	}
	for _, m := range metrics {
		switch m.MType {
		case models.Gauge:
			if m.Value != nil {
				s.gauges[m.ID] = *m.Value
			}
		case models.Counter:
			if m.Delta != nil {
				s.counters[m.ID] += *m.Delta
			}
		}
	}
	return nil
}
