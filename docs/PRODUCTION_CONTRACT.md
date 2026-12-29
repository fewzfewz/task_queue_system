# Production service contract

This is the repository's reference production profile. Deployment owners must
record their chosen provider, endpoint, backup destination, and responsible
on-call team before putting a tenant on the service. The targets below are
acceptance criteria; the local benchmark and recovery drill do not prove that a
production cluster meets them.

| Decision | Reference contract |
|---|---|
| Redis topology | A managed primary with replica failover behind a stable endpoint, or a tested Redis Sentinel topology. Redis Cluster is outside the supported production profile because the queue's multi-key scripts have not been qualified for Cluster slots. The bundled single-node Redis is for development and evaluation. |
| Authoritative job store | PostgreSQL with `STORE_BACKEND=postgres`, managed HA, and point-in-time recovery. Redis holds scheduling and queue state. `dual` is a migration mode, not the steady-state profile. |
| Delivery guarantee | At-least-once execution for accepted, persisted jobs while the authoritative store and its recovery point remain available. An `ENQUEUE_UNCONFIRMED` response includes a saved job ID; the caller checks that ID instead of blindly resubmitting. No exactly-once execution or side-effect guarantee is offered. |
| Duplicate behavior | A job may execute again after worker loss, timeout, retry, or recovery. Consumers must make side effects idempotent using the job ID or an application idempotency key. In the production PostgreSQL store, a tenant deduplication key remains reserved while its job is in the active table (normally until archive after seven days). The Redis store reserves it for 24 hours. Neither prevents repeated execution. |
| Retention | Finalized jobs remain in the active store for 7 days (`ARCHIVE_AGE_DAYS=7`), then PostgreSQL archives them. The scheduler deletes archived and DLQ rows older than 30 days (`RETENTION_DAYS=30`) in bounded batches. Qualify the deletion rate and confirm the chosen period meets legal requirements before live use. |
| Capacity qualification | Demonstrate 1,000 accepted jobs/second sustained for 30 minutes, with a 2,000 jobs/second burst for 5 minutes and no unbounded outbox, queue, or DLQ growth. These are targets, not measured current capacity. |
| Recovery objectives | Target RPO ≤ 5 minutes and RTO ≤ 60 minutes for loss of a data-store primary or a cluster. Backups, WAL/persistence settings, replication, and the full restore drill must demonstrate the targets. |

## Acceptance and operating rules

The Helm production profile disables public tenant registration and sets a
positive per-tenant submission rate limit. Adjust the example 2,000 requests
per second limit for each tenant after capacity qualification. Prometheus
metrics aggregate across tenants to keep label cardinality bounded; use the
authenticated tenant API for tenant-specific status and counts.

1. Return success only after the authoritative job record and delivery intent
   are committed. A queue enqueue that cannot be confirmed must retain the
   delivery intent and return the saved ID with `ENQUEUE_UNCONFIRMED`.
2. A worker may execute a job more than once. Consumers acknowledge only after
   their side effect is durably committed, and they use the job ID as an
   idempotency key where possible. A retryable failure must not silently drop
   the job.
3. Keep PostgreSQL migrations and application versions compatible during an
   upgrade. Restore rehearsal must use the same Redis and PostgreSQL major
   versions and the same deployment topology as production.
4. Alert when delivery intents remain pending, backups are stale, the DLQ
   grows, or the recovery objectives are exceeded. Record measured throughput,
   duplicate executions, RPO, and RTO in each qualification report.

## Release gates still open

- Prove the capacity target on the selected production topology and capture
  latency, queue depth, outbox depth, worker utilization, and error rates.
  Use [production capacity qualification](benchmarks/PRODUCTION_QUALIFICATION.md)
  to capture the client load profile.
- Configure off-cluster immutable backups and PostgreSQL WAL archiving, then
  demonstrate the RPO and RTO with a full restore and failover drill.
- Demonstrate that archive and DLQ deletion keeps pace with production traffic
  and verify the 30-day retention period against legal requirements.

See [managed data stores](MANAGED_DATASTORES.md) for wiring and
[backup and recovery](RECOVERY.md) for the isolated restore drill.
