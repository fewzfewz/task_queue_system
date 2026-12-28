DROP TRIGGER IF EXISTS trg_record_kafka_job_event ON jobs;
DROP FUNCTION IF EXISTS record_kafka_job_event();
DROP TABLE IF EXISTS kafka_job_event_outbox;
DROP TABLE IF EXISTS kafka_event_outbox_settings;
