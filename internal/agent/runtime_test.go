package agent

import (
	"compress/gzip"
	"encoding/json"
	"go_metrics/internal/config"
	models "go_metrics/internal/model"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCollectMetrics_PollCountIncrements(t *testing.T) {
	stats := &AgentStats{}
	CollectMetrics(stats)
	CollectMetrics(stats)

	if stats.PollCount != 2 {
		t.Errorf("expected PollCount=2, got %d", stats.PollCount)
	}
}

func TestCollectMetrics_AllocNonZero(t *testing.T) {
	stats := &AgentStats{}
	CollectMetrics(stats)

	if stats.Alloc == 0 {
		t.Error("expected Alloc > 0")
	}
}

type fakeServer struct {
	mu        sync.Mutex
	status    int
	metrics   []models.Metrics
	received  []int64
	badReqs   []string
	onCounter func()
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			f.mu.Lock()
			f.badReqs = append(f.badReqs, "bad gzip")
			f.mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gz.Close()
		body = io.NopCloser(gz)
	}

	if r.Method != http.MethodPost ||
		r.URL.Path != "/updates/" ||
		r.Header.Get("Content-Type") != "application/json" {
		f.mu.Lock()
		f.badReqs = append(f.badReqs, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	var batch []models.Metrics
	if err := json.NewDecoder(body).Decode(&batch); err != nil {
		f.mu.Lock()
		f.badReqs = append(f.badReqs, "bad json: "+err.Error())
		f.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	f.mu.Lock()
	f.metrics = append(f.metrics, batch...)
	for _, m := range batch {
		if m.ID == "PollCount" && m.MType == models.Counter && m.Delta != nil {
			f.received = append(f.received, *m.Delta)
		}
	}
	f.mu.Unlock()

	for _, m := range batch {
		if m.ID == "PollCount" && m.MType == models.Counter && m.Delta != nil && f.onCounter != nil {
			f.onCounter()
		}
	}

	w.WriteHeader(f.status)
}

func startFakeServer(t *testing.T, f *fakeServer) config.SenderConfig {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return config.SenderConfig{Addr: strings.TrimPrefix(srv.URL, "http://")}
}

func TestSendMetrics_SendsJSON(t *testing.T) {
	f := &fakeServer{status: http.StatusOK}
	cfg := startFakeServer(t, f)
	stats := &AgentStats{}

	CollectMetrics(stats)
	SendMetrics(stats, cfg)

	if len(f.badReqs) > 0 {
		t.Fatalf("requests do not follow the JSON protocol: %v", f.badReqs)
	}

	const wantCount = 29
	if len(f.metrics) != wantCount {
		t.Errorf("sent %d metrics, want %d", len(f.metrics), wantCount)
	}

	sent := make(map[string]models.Metrics, len(f.metrics))
	for _, m := range f.metrics {
		sent[m.ID] = m
	}

	for _, name := range []string{"Alloc", "GCCPUFraction", "LastGC", "RandomValue", "TotalAlloc"} {
		m, ok := sent[name]
		if !ok {
			t.Errorf("gauge %s was not sent", name)
			continue
		}
		if m.MType != models.Gauge || m.Value == nil || m.Delta != nil {
			t.Errorf("gauge %s sent as %+v, want type gauge with value only", name, m)
		}
	}

	pc, ok := sent["PollCount"]
	if !ok {
		t.Fatal("PollCount was not sent")
	}
	if pc.MType != models.Counter || pc.Delta == nil || *pc.Delta != 1 || pc.Value != nil {
		t.Errorf("PollCount sent as %+v, want type counter with delta 1", pc)
	}
}

func TestSendMetrics_SendsDeltaAndResets(t *testing.T) {
	f := &fakeServer{status: http.StatusOK}
	cfg := startFakeServer(t, f)
	stats := &AgentStats{}

	CollectMetrics(stats)
	CollectMetrics(stats)
	SendMetrics(stats, cfg)

	CollectMetrics(stats)
	SendMetrics(stats, cfg)

	want := []int64{2, 1}
	if len(f.received) != len(want) || f.received[0] != want[0] || f.received[1] != want[1] {
		t.Errorf("server received %v, want %v", f.received, want)
	}
	if stats.PollCount != 0 {
		t.Errorf("PollCount after successful send = %d, want 0", stats.PollCount)
	}
}

func TestSendMetrics_KeepsCountOnServerError(t *testing.T) {
	f := &fakeServer{status: http.StatusInternalServerError}
	cfg := startFakeServer(t, f)
	stats := &AgentStats{}

	CollectMetrics(stats)
	CollectMetrics(stats)
	SendMetrics(stats, cfg)

	if stats.PollCount != 2 {
		t.Errorf("PollCount after failed send = %d, want 2", stats.PollCount)
	}
}

func TestSendMetrics_KeepsCountWhenServerDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	cfg := config.SenderConfig{Addr: strings.TrimPrefix(srv.URL, "http://")}
	srv.Close()
	stats := &AgentStats{}

	CollectMetrics(stats)
	SendMetrics(stats, cfg)

	if stats.PollCount != 1 {
		t.Errorf("PollCount when server is down = %d, want 1", stats.PollCount)
	}
}

func TestSendMetrics_KeepsPollsCollectedDuringSend(t *testing.T) {
	stats := &AgentStats{}
	f := &fakeServer{status: http.StatusOK}
	f.onCounter = func() { CollectMetrics(stats) }
	cfg := startFakeServer(t, f)

	CollectMetrics(stats)
	CollectMetrics(stats)
	SendMetrics(stats, cfg)

	if stats.PollCount != 1 {
		t.Errorf("PollCount = %d, want 1: poll made during send was lost", stats.PollCount)
	}
}

// Сценарий: сервер применил батч, но ответ потерялся. Агент обязан повторить
// отправку с тем же ключом, иначе сервер не распознает повтор.
func TestPostBatch_RepeatCarriesSameKey(t *testing.T) {
	restore := retryIntervals
	retryIntervals = []time.Duration{10 * time.Millisecond}
	t.Cleanup(func() { retryIntervals = restore })

	var mu sync.Mutex
	var keys []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get(models.IdempotencyKeyHeader))
		first := len(keys) == 1
		mu.Unlock()

		if first {
			// Запись прошла, но ответ до агента не доходит.
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	delta := int64(7)
	batch := &Batch{
		ID:        uuid.NewString(),
		Metrics:   []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}},
		PollCount: delta,
	}
	if err := postBatch(srv.URL+"/updates/", batch); err != nil {
		t.Fatalf("postBatch() err = %v, want success on retry", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("got %d requests, want 2 (lost response must be retried)", len(keys))
	}
	if keys[0] == "" {
		t.Fatal("batch sent without an idempotency key")
	}
	if keys[0] != keys[1] {
		t.Errorf("retry key = %q, want same as first send %q", keys[1], keys[0])
	}
}

// Разные отправки должны получать разные ключи, иначе сервер отбросит
// легитимный следующий прирост как повтор.
func TestSendMetrics_DistinctSendsGetDistinctKeys(t *testing.T) {
	var mu sync.Mutex
	var keys []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get(models.IdempotencyKeyHeader))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	cfg := config.SenderConfig{Addr: strings.TrimPrefix(srv.URL, "http://")}
	stats := &AgentStats{}

	for range 2 {
		CollectMetrics(stats)
		if err := SendMetrics(stats, cfg); err != nil {
			t.Fatalf("SendMetrics() err = %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("got %d requests, want 2", len(keys))
	}
	if keys[0] == keys[1] {
		t.Errorf("both sends used key %q, want distinct keys", keys[0])
	}
	for _, k := range keys {
		if _, err := uuid.Parse(k); err != nil {
			t.Errorf("key %q is not a valid UUID: %v", k, err)
		}
	}
}

// Неудачная отправка оставляет пакет неподтверждённым: следующий цикл
// обязан отправить тот же пакет с тем же ключом, иначе сервер не распознает
// повтор и дельта удвоится.
func TestSendMetrics_UnconfirmedBatchKeepsKeyAcrossCycles(t *testing.T) {
	restore := retryIntervals
	retryIntervals = nil
	t.Cleanup(func() { retryIntervals = restore })

	var mu sync.Mutex
	var keys []string
	var deltas []int64
	fail := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Errorf("gzip: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gz.Close()

		var batch []models.Metrics
		if err := json.NewDecoder(gz).Decode(&batch); err != nil {
			t.Errorf("decode: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		mu.Lock()
		keys = append(keys, r.Header.Get(models.IdempotencyKeyHeader))
		for _, m := range batch {
			if m.ID == "PollCount" && m.Delta != nil {
				deltas = append(deltas, *m.Delta)
			}
		}
		failNow := fail
		fail = false
		mu.Unlock()

		if failNow {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	cfg := config.SenderConfig{Addr: strings.TrimPrefix(srv.URL, "http://")}
	stats := &AgentStats{}

	CollectMetrics(stats)
	CollectMetrics(stats)
	if err := SendMetrics(stats, cfg); err == nil {
		t.Fatal("SendMetrics() err = nil, want error on first send")
	}
	if stats.PollCount != 2 {
		t.Fatalf("PollCount after failed send = %d, want 2", stats.PollCount)
	}

	CollectMetrics(stats)
	if err := SendMetrics(stats, cfg); err != nil {
		t.Fatalf("SendMetrics() err = %v, want success on second send", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("got %d requests, want 2", len(keys))
	}
	if keys[0] != keys[1] {
		t.Errorf("second send used key %q, want the unconfirmed batch key %q", keys[1], keys[0])
	}
	if len(deltas) != 2 || deltas[0] != 2 || deltas[1] != 2 {
		t.Errorf("deltas sent = %v, want [2 2]: the unconfirmed batch must be resent as is", deltas)
	}
	// Опрос, сделанный между циклами, остаётся в счётчике и уйдёт следующим пакетом.
	if stats.PollCount != 1 {
		t.Errorf("PollCount after confirmed send = %d, want 1", stats.PollCount)
	}
}
