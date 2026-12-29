ALTER TABLE jobs DROP COLUMN IF EXISTS paused;
ALTER TABLE jobs DROP COLUMN IF EXISTS backoff_algorithm;
ALTER TABLE jobs DROP COLUMN IF EXISTS backoff_jitter;

-- Keep runtime options on archived rows so rollback does not discard retained history.
