CREATE TABLE IF NOT EXISTS processed_batches (
    key        TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
