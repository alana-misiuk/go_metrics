package repository

import "context"

import "testing"

func TestUpdateCounter_Accumulates(t *testing.T) {
	s := NewMemStorage()

	s.UpdateCounter(context.Background(), "hits", 5)
	s.UpdateCounter(context.Background(), "hits", 3)

	value, err := s.GetCounter(context.Background(), "hits")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if value != 8 {
		t.Errorf("expected 8, got %d", value)
	}
}

func TestUpdateGauge_Replaces(t *testing.T) {
	s := NewMemStorage()

	s.UpdateGauge(context.Background(), "cpu", 1.0)
	s.UpdateGauge(context.Background(), "cpu", 2.0)

	value, err := s.GetGauge(context.Background(), "cpu")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if value != 2.0 {
		t.Errorf("expected 2.0, got %v", value)
	}
}

func TestGetGauge_NotFound(t *testing.T) {
	s := NewMemStorage()

	_, err := s.GetGauge(context.Background(), "nonexistent")
	if err == nil {
		t.Error("expected error for missing metric, got nil")
	}
}
