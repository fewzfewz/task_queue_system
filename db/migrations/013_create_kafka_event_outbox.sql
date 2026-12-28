CREATE TABLE IF NOT EXISTS kafka_job_event_outbox (
    id BIGSERIAL PRIMARY KEY,
    job_id TEXT NOT NULL,
    tenant_id TEXT NOT NULL,
    job_type TEXT NOT NULL,
    status TEXT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS kafka_event_outbox_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    enabled BOOLEAN NOT NULL DEFAULT FALSE
);
INSERT INTO kafka_event_outbox_settings (singleton, enabled)
VALUES (TRUE, FALSE) ON CONFLICT (singleton) DO NOTHING;

CREATE OR REPLACE FUNCTION record_kafka_job_event() RETURNS trigger AS $$
BEGIN
    IF NOT (SELECT enabled FROM kafka_event_outbox_settings WHERE singleton = TRUE) THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'INSERT' OR NEW.status IS DISTINCT FROM OLD.status THEN
        INSERT INTO kafka_job_event_outbox (job_id, tenant_id, job_type, status, occurred_at)
        VALUES (NEW.id, NEW.tenant_id, NEW.type, NEW.status, COALESCE(NEW.updated_at, NOW()));
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_record_kafka_job_event
    AFTER INSERT OR UPDATE OF status ON jobs
    FOR EACH ROW EXECUTE FUNCTION record_kafka_job_event();
