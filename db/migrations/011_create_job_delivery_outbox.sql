CREATE TABLE IF NOT EXISTS job_delivery_outbox (
    job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_job_delivery_outbox_created_at
    ON job_delivery_outbox (created_at, job_id);

-- Carry forward undelivered jobs from deployments that predate the outbox.
-- Active queue markers make a repeated enqueue safe for jobs still waiting.
INSERT INTO job_delivery_outbox (job_id)
SELECT id FROM jobs
WHERE status = 'pending'
  AND (cron_expr IS NULL OR cron_expr = '')
  AND (dependencies IS NULL OR dependencies = '[]'::jsonb)
ON CONFLICT (job_id) DO NOTHING;
