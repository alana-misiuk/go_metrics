package handler

import (
	"encoding/json"
	models "go_metrics/internal/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// postJSON отправляет body через настоящий роутер, как это делает агент.
func postJSON(t *testing.T, r http.Handler, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// decodeMetric проверяет, что ответ успешный и в формате JSON, и разбирает его.
func decodeMetric(t *testing.T, w *httptest.ResponseRecorder) models.Metrics {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var m models.Metrics
	if err := json.NewDecoder(w.Body).Decode(&m); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return m
}

func TestUpdateMetricJSON_Gauge(t *testing.T) {
	r := NewRouter(newTestHandler(), zap.NewNop())

	m := decodeMetric(t, postJSON(t, r, "/update", `{"id":"LastGC","type":"gauge","value":1744184459}`))

	if m.ID != "LastGC" || m.MType != models.Gauge || m.Value == nil || *m.Value != 1744184459 || m.Delta != nil {
		t.Errorf("response = %+v, want gauge LastGC = 1744184459", m)
	}
}

func TestUpdateMetricJSON_CounterReturnsTotal(t *testing.T) {
	r := NewRouter(newTestHandler(), zap.NewNop())

	decodeMetric(t, postJSON(t, r, "/update", `{"id":"hits","type":"counter","delta":3}`))
	m := decodeMetric(t, postJSON(t, r, "/update", `{"id":"hits","type":"counter","delta":4}`))

	if m.Delta == nil || *m.Delta != 7 || m.Value != nil {
		t.Errorf("response = %+v, want counter hits = 7", m)
	}
}

func TestGetMetricJSON(t *testing.T) {
	r := NewRouter(newTestHandler(), zap.NewNop())
	decodeMetric(t, postJSON(t, r, "/update", `{"id":"Alloc","type":"gauge","value":1.5}`))
	decodeMetric(t, postJSON(t, r, "/update", `{"id":"hits","type":"counter","delta":5}`))

	gauge := decodeMetric(t, postJSON(t, r, "/value", `{"id":"Alloc","type":"gauge"}`))
	if gauge.ID != "Alloc" || gauge.MType != models.Gauge || gauge.Value == nil || *gauge.Value != 1.5 {
		t.Errorf("gauge response = %+v, want Alloc = 1.5", gauge)
	}

	counter := decodeMetric(t, postJSON(t, r, "/value", `{"id":"hits","type":"counter"}`))
	if counter.ID != "hits" || counter.MType != models.Counter || counter.Delta == nil || *counter.Delta != 5 {
		t.Errorf("counter response = %+v, want hits = 5", counter)
	}
}

func TestJSONEndpoints_TrailingSlash(t *testing.T) {
	r := NewRouter(newTestHandler(), zap.NewNop())

	decodeMetric(t, postJSON(t, r, "/update/", `{"id":"Alloc","type":"gauge","value":2}`))
	m := decodeMetric(t, postJSON(t, r, "/value/", `{"id":"Alloc","type":"gauge"}`))

	if m.Value == nil || *m.Value != 2 {
		t.Errorf("response = %+v, want Alloc = 2", m)
	}
}

func TestJSONEndpoints_Errors(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		body       string
		wantStatus int
	}{
		{"update invalid JSON", "/update", `{"id":`, http.StatusBadRequest},
		{"update unknown type", "/update", `{"id":"x","type":"histogram","value":1}`, http.StatusBadRequest},
		{"update gauge without value", "/update", `{"id":"x","type":"gauge"}`, http.StatusBadRequest},
		{"update counter without delta", "/update", `{"id":"x","type":"counter","value":1}`, http.StatusBadRequest},
		{"update counter with float delta", "/update", `{"id":"x","type":"counter","delta":1.5}`, http.StatusBadRequest},
		{"update without id", "/update", `{"type":"gauge","value":1}`, http.StatusNotFound},
		{"value invalid JSON", "/value", `not json`, http.StatusBadRequest},
		{"value unknown type", "/value", `{"id":"x","type":"histogram"}`, http.StatusBadRequest},
		{"value missing metric", "/value", `{"id":"Nope","type":"gauge"}`, http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := postJSON(t, NewRouter(newTestHandler(), zap.NewNop()), tt.target, tt.body)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}
