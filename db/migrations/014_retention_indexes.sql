-- Preserve every current job field when moving a finalized row to the archive.
ALTER TABLE jobs_archive ADD COLUMN IF NOT EXISTS dedup_key TEXT;
ALTER TABLE jobs_archive ADD COLUMN IF NOT EXISTS dependencies JSONB DEFAULT '[]'::jsonb;
ALTER TABLE jobs_archive ADD COLUMN IF NOT EXISTS shard_key TEXT;
ALTER TABLE jobs_archive ADD COLUMN IF NOT EXISTS progress DOUBLE PRECISION DEFAULT 0;
ALTER TABLE jobs_archive ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_jobs_archive_candidates
    ON jobs (updated_at, id) WHERE status IN ('completed', 'failed', 'cancelled');
CREATE INDEX IF NOT EXISTS idx_jobs_archive_updated_at
    ON jobs_archive (updated_at, id);
CREATE INDEX IF NOT EXISTS idx_dead_letter_jobs_updated_at
    ON dead_letter_jobs (updated_at, id);
