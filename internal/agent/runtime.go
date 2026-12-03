package agent

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"go_metrics/internal/config"
	models "go_metrics/internal/model"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"
)

type statusError struct {
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("unexpected status %d", e.code)
}

func isRetriable(err error) bool {
	var se *statusError
	if errors.As(err, &se) {
		switch se.code {
		case http.StatusTooManyRequests,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}

	var netErr net.Error
	return errors.As(err, &netErr)
}

type Batch struct {
	ID        string
	Metrics   []models.Metrics
	PollCount int64
}

type AgentStats struct {
	mu            sync.Mutex
	pendingBatch  *Batch
	Alloc         float64
	BuckHashSys   float64
	Frees         float64
	GCCPUFraction float64
	GCSys         float64
	HeapAlloc     float64
	HeapIdle      float64
	HeapInuse     float64
	HeapObjects   float64
	HeapReleased  float64
	HeapSys       float64
	LastGC        float64
	Lookups       float64
	MCacheInuse   float64
	MCacheSys     float64
	MSpanInuse    float64
	MSpanSys      float64
	Mallocs       float64
	NextGC        float64
	NumForcedGC   float64
	NumGC         float64
	OtherSys      float64
	PauseTotalNs  float64
	StackInuse    float64
	StackSys      float64
	Sys           float64
	TotalAlloc    float64
	PollCount     int64
	RandomValue   float64
}

func CollectMetrics(stats *AgentStats) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	stats.mu.Lock()
	defer stats.mu.Unlock()

	stats.Alloc = float64(mem.Alloc)
	stats.BuckHashSys = float64(mem.BuckHashSys)
	stats.Frees = float64(mem.Frees)
	stats.GCCPUFraction = mem.GCCPUFraction
	stats.GCSys = float64(mem.GCSys)
	stats.HeapAlloc = float64(mem.HeapAlloc)
	stats.HeapIdle = float64(mem.HeapIdle)
	stats.HeapInuse = float64(mem.HeapInuse)
	stats.HeapObjects = float64(mem.HeapObjects)
	stats.HeapReleased = float64(mem.HeapReleased)
	stats.HeapSys = float64(mem.HeapSys)
	stats.LastGC = float64(mem.LastGC)
	stats.Lookups = float64(mem.Lookups)
	stats.MCacheInuse = float64(mem.MCacheInuse)
	stats.MCacheSys = float64(mem.MCacheSys)
	stats.MSpanInuse = float64(mem.MSpanInuse)
	stats.MSpanSys = float64(mem.MSpanSys)
	stats.Mallocs = float64(mem.Mallocs)
	stats.NextGC = float64(mem.NextGC)
	stats.NumForcedGC = float64(mem.NumForcedGC)
	stats.NumGC = float64(mem.NumGC)
	stats.OtherSys = float64(mem.OtherSys)
	stats.PauseTotalNs = float64(mem.PauseTotalNs)
	stats.StackInuse = float64(mem.StackInuse)
	stats.StackSys = float64(mem.StackSys)
	stats.Sys = float64(mem.Sys)
	stats.TotalAlloc = float64(mem.TotalAlloc)
	stats.PollCount++
	stats.RandomValue = rand.Float64()
}

func createBatch(stats *AgentStats) *Batch {
	gauges := map[string]float64{
		"Alloc":         stats.Alloc,
		"BuckHashSys":   stats.BuckHashSys,
		"Frees":         stats.Frees,
		"GCCPUFraction": stats.GCCPUFraction,
		"GCSys":         stats.GCSys,
		"HeapAlloc":     stats.HeapAlloc,
		"HeapIdle":      stats.HeapIdle,
		"HeapInuse":     stats.HeapInuse,
		"HeapObjects":   stats.HeapObjects,
		"HeapReleased":  stats.HeapReleased,
		"HeapSys":       stats.HeapSys,
		"LastGC":        stats.LastGC,
		"Lookups":       stats.Lookups,
		"MCacheInuse":   stats.MCacheInuse,
		"MCacheSys":     stats.MCacheSys,
		"MSpanInuse":    stats.MSpanInuse,
		"MSpanSys":      stats.MSpanSys,
		"Mallocs":       stats.Mallocs,
		"NextGC":        stats.NextGC,
		"NumForcedGC":   stats.NumForcedGC,
		"NumGC":         stats.NumGC,
		"OtherSys":      stats.OtherSys,
		"PauseTotalNs":  stats.PauseTotalNs,
		"StackInuse":    stats.StackInuse,
		"StackSys":      stats.StackSys,
		"Sys":           stats.Sys,
		"TotalAlloc":    stats.TotalAlloc,
		"RandomValue":   stats.RandomValue,
	}
	pollCount := stats.PollCount

	metrics := make([]models.Metrics, 0, len(gauges)+1)
	for name, value := range gauges {
		v := value
		metrics = append(metrics, models.Metrics{ID: name, MType: models.Gauge, Value: &v})
	}
	delta := pollCount
	metrics = append(metrics, models.Metrics{ID: "PollCount", MType: models.Counter, Delta: &delta})

	return &Batch{
		ID:        uuid.NewString(),
		Metrics:   metrics,
		PollCount: pollCount,
	}
}

func SendMetrics(stats *AgentStats, cfg config.SenderConfig) error {
	stats.mu.Lock()
	if stats.pendingBatch == nil {
		stats.pendingBatch = createBatch(stats)
	}
	batch := stats.pendingBatch
	stats.mu.Unlock()

	url := fmt.Sprintf("http://%s/updates/", cfg.Addr)
	if err := postBatch(url, batch); err != nil {
		return fmt.Errorf("send batch to %s: %w", url, err)
	}

	stats.mu.Lock()
	stats.PollCount -= batch.PollCount
	stats.pendingBatch = nil
	stats.mu.Unlock()
	return nil
}

var retryIntervals = []time.Duration{1 * time.Second, 3 * time.Second, 5 * time.Second}
var httpClient = &http.Client{Timeout: 5 * time.Second}

func postBatch(url string, batch *Batch) error {
	if len(batch.Metrics) == 0 {
		return nil
	}

	var lastErr error
	for attempt := 0; attempt <= len(retryIntervals); attempt++ {
		if attempt > 0 {
			if !isRetriable(lastErr) {
				return lastErr
			}
			time.Sleep(retryIntervals[attempt-1])
		}
		lastErr = doPostBatch(url, batch.ID, batch.Metrics)
		if lastErr == nil {
			return nil
		}
	}
	return lastErr
}

func doPostBatch(url, key string, metrics []models.Metrics) error {
	data, err := json.Marshal(metrics)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, url, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(models.IdempotencyKeyHeader, key)
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return &statusError{code: resp.StatusCode}
	}
	return nil
}
