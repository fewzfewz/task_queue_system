DROP INDEX IF EXISTS idx_dead_letter_jobs_updated_at;
DROP INDEX IF EXISTS idx_jobs_archive_updated_at;
DROP INDEX IF EXISTS idx_jobs_archive_candidates;
-- Archive columns remain to avoid destroying retained job data on rollback.
