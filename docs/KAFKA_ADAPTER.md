# Kafka integration

The `kafka-adapter` binary supports two independently deployed modes. Build it
with `go build -o kafka-adapter ./cmd/kafka-adapter`; the standard Docker image
also contains `/app/kafka-adapter`. Apply PostgreSQL migrations 012 and 013
before starting it. The reference production topology uses PostgreSQL as the
authoritative job store and managed Redis for queue delivery.

## Inbound job submissions

Run an inbound adapter per tenant and input topic with a tenant service key
scoped to `jobs:write`. Each Kafka value is a JSON object using the same fields
as `POST /jobs`. The adapter replaces any supplied `dedup_key` with
`kafka:<topic>:<partition>:<offset>`, sends it to the API, and commits the Kafka
offset only after HTTP 201 or a matching deduplication conflict. HTTP 503,
authentication failures, network errors, and broker failures keep the offset
uncommitted and are retried. Invalid JSON and API HTTP 400/413/422 are published to
the configured Kafka dead letter topic before the source offset is committed.
Dead letter values include the source coordinates, original value as base64,
and rejection reason. Protect that topic as it can contain sensitive payloads.

```bash
KAFKA_ADAPTER_MODE=inbound \
KAFKA_BROKERS=broker1:9093,broker2:9093 \
KAFKA_TOPIC=orders.jobs \
KAFKA_DLQ_TOPIC=orders.jobs.invalid \
KAFKA_GROUP_ID=taskqueue-orders-v1 \
KAFKA_TLS_ENABLED=true \
TASK_QUEUE_URL=https://queue.example.com \
TASK_QUEUE_API_KEY=YOUR_JOBS_WRITE_SCOPED_KEY \
./kafka-adapter
```

The source topic and group must be owned by one tenant. A message cannot select
its own tenant. Kafka and TaskQueue do not share a transaction, so delivery is
at least once. The deterministic key suppresses retries while the associated
job remains in the authoritative store. Replaying an old Kafka offset after job
retention can submit the job again. Consumers and job handlers must tolerate
duplicates. A poison message blocks its partition until the dead letter write
is acknowledged. Monitor input lag and the dead letter topic.

## Outbound job state events

The PostgreSQL migration adds a transactional event outbox for job creation and
status changes. Capture is disabled by default. Starting the outbound adapter
enables it persistently; that startup is the capture boundary. Thereafter,
events accumulate in PostgreSQL during Kafka outages or adapter restarts.
One publisher batch is selected under a PostgreSQL advisory lock, sent with
all replica acknowledgements, then deleted from the outbox. Restart after a
broker acknowledgement and before the database commit can publish an event twice.
Consumers should deduplicate by `event_id`. Event ordering across separate
database transactions is not guaranteed. Pending rows remain until delivery;
published rows are removed after acknowledgement.

```bash
KAFKA_ADAPTER_MODE=outbound \
KAFKA_BROKERS=broker1:9093,broker2:9093 \
KAFKA_TOPIC=taskqueue.job-events \
KAFKA_TLS_ENABLED=true \
POSTGRES_CONN_STR='postgres://user:password@postgres:5432/taskqueue?sslmode=require' \
./kafka-adapter
```

The event JSON has `event_id`, `job_id`, `tenant_id`, `job_type`, `status`, and
`occurred_at`. Kafka records use `tenant_id:job_id` as the partition key. The
adapter does not publish job payload, result, or webhook secrets. Grant its
PostgreSQL role rights to read/update/delete the outbox and update the enable
setting. The same binary image can be run in separate inbound and outbound
containers. Scale inbound by topic partitions. Multiple outbound replicas are
safe, although the database lock permits one batch publisher at a time.

For managed brokers, set `KAFKA_TLS_ENABLED=true`. `KAFKA_TLS_CA_FILE` supplies
a custom CA; otherwise the system trust store is used. Optional
`KAFKA_SASL_USERNAME`, `KAFKA_SASL_PASSWORD`, and `KAFKA_SASL_MECHANISM`
(`scram-sha-512`, `scram-sha-256`, or `plain`) configure broker authentication.
SASL requires TLS. Store these credentials in a secret manager. Size the broker
message limit above 2 MiB plus dead letter envelope overhead. Monitor
`kafka_job_event_outbox` pending count and oldest age, Kafka producer
errors, input consumer lag, and dead letter volume. Provision topic ACLs for
the exact input, output, and dead letter topics.
