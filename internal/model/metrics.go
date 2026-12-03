package models

const (
	Counter = "counter"
	Gauge   = "gauge"
)

// IdempotencyKeyHeader несёт стабильный идентификатор отправки батча: повтор
// после потерянного ответа приходит с тем же ключом и не применяется дважды.
const IdempotencyKeyHeader = "Idempotency-Key"

type Metrics struct {
	ID    string   `json:"id"`
	MType string   `json:"type"`
	Delta *int64   `json:"delta,omitempty"`
	Value *float64 `json:"value,omitempty"`
}
