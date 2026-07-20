CREATE TABLE IF NOT EXISTS nodes (
    ip_address      TEXT PRIMARY KEY,
    customer_id     TEXT NOT NULL,
    region_id       TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'healthy' CHECK (status IN ('healthy', 'unhealthy')),
    last_check_time TIMESTAMPTZ,
    last_success_time TIMESTAMPTZ,
    consecutive_failure_count INT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_nodes_region_id ON nodes (region_id);

-- Region-level alert state, shaped like the node state machine: the threshold must
-- be exceeded for N consecutive rounds before alerting, which filters out flapping.
-- Row exists = the condition is currently holding; alerted = an alert was already
-- sent. When the condition lifts the whole row is deleted (resetting the counter),
-- and a recovery event fires only if alerted was true. Persisting this state means
-- it survives a process restart.
CREATE TABLE IF NOT EXISTS region_alerts (
    region_id                 TEXT PRIMARY KEY,
    consecutive_failure_count INT NOT NULL DEFAULT 1,
    alerted                   BOOLEAN NOT NULL DEFAULT false
);
