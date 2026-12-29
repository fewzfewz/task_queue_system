# Backup and recovery runbook

This runbook covers the Redis queue and the optional PostgreSQL job store. Redis
is required in every backend mode. The scripts create an RDB snapshot and, for
`postgres` or `dual`, a PostgreSQL custom-format dump. They never restore into
the source services. `restore-drill.sh` uses disposable containers with no host
ports and removes them when the check finishes.

## Decide the recovery contract

The repository's [reference production contract](PRODUCTION_CONTRACT.md)
sets 5-minute RPO and 60-minute RTO qualification targets. Record the
deployment-specific implementation and owners here before production use.

Record these values with the owning team before production use:

| Decision | Value to set |
|---|---|
| Maximum acceptable lost work (RPO) | Organization-specific |
| Maximum time to resume service (RTO) | Organization-specific |
| Backup frequency and retention | Derived from the RPO and legal requirements |
| Off-cluster, encrypted, immutable destination | Organization-specific |
| Redis failover service | Managed primary/replica or tested Sentinel topology |
| PostgreSQL failover and point-in-time recovery | Managed HA service or an operated equivalent |
| Restore owner and escalation path | Organization-specific |

The bundled Kubernetes Redis and PostgreSQL StatefulSets each have one replica.
An RDB snapshot or `pg_dump` is a point-in-time copy, not automatic failover.
PostgreSQL logical dumps do not replace continuous WAL archiving and point-in-time
recovery when the required RPO is shorter than the backup interval. Redis RDB
snapshots can lose writes made after the snapshot; keep the operational AOF or
managed persistence settings appropriate to the agreed RPO. The Redis Cluster
client setting does not establish queue-script compatibility; validate that
separately before selecting Cluster as the recovery topology.

## Create a backup set

Run the tools on a trusted backup host with `redis-cli`, `pg_dump`, `psql`, and
`sha256sum`. For PostgreSQL use a client version compatible with the server.
Provide credentials through the normal environment or a secret manager; do not
put passwords in command-line arguments or the backup directory name.

```bash
export STORE_BACKEND=postgres          # redis, postgres, or dual
export REDIS_HOST=127.0.0.1
export REDIS_PORT=6379
export REDIS_PASSWORD='from-secret-manager'
export PGHOST=127.0.0.1
export PGPORT=5432
export PGUSER=taskqueue_backup
export PGPASSWORD='from-secret-manager'
export PGDATABASE=taskqueue
backup_set=$(scripts/recovery/backup.sh /secure/off-cluster/taskqueue)
scripts/recovery/verify.sh "$backup_set"
```

Set `REDIS_TLS=1` and `REDIS_CACERT=/path/to/ca.pem` when connecting to a Redis
TLS endpoint. Standard libpq TLS settings such as `PGSSLMODE=verify-full` and
`PGSSLROOTCERT` apply to PostgreSQL. The backup script creates a private,
timestamped directory containing `redis.rdb`, optional `postgres.dump`,
`metadata.txt`, and `SHA256SUMS`. A failed backup stays incomplete and is
removed. Upload the complete directory to the approved off-cluster destination
and alert if creation, verification, or upload fails. Checksums detect accidental
damage; encryption and immutable storage must be provided by that destination.

### Consistent paired snapshot

Redis and PostgreSQL cannot be snapshotted in one cross-store transaction. For
an exact paired snapshot, first stop new submissions, drain workers until
`task_queue:in_flight` is empty, and stop the scheduler and other writers. Then
run the backup with `BACKUP_QUIESCED=1`. This flag asserts that the operator has
stopped writes; the script checks that no jobs are in flight and that selected
source counts stay unchanged during the backup. It does not stop services itself
or prove that no same-count data changes occurred.

```bash
BACKUP_QUIESCED=1 scripts/recovery/backup.sh /secure/off-cluster/taskqueue
```

A quiesced set also contains `counts.tsv`. It records the Redis job hash, DLQ,
outbox, pending queue entries, delayed and in-flight counts, plus PostgreSQL
job, DLQ, outbox, client, and migration counts. The restore drill requires exact
count equality for these fields. Expiring deduplication and processed markers
are reported separately; they are not suitable for exact comparison because
their TTLs continue to elapse.

Unquiesced backups remain useful for disaster recovery, but Redis and
PostgreSQL may represent different instants. After restoring one, inspect job
states and let the scheduler reconcile pending delivery intents before sending
new traffic. Require idempotent job handlers because retries can run a job more
than once.

## Verify and rehearse a restore

For a repeatable local PostgreSQL plus Redis restore exercise, run
`scripts/recovery/local-drill.sh`. It starts isolated source containers on
random loopback ports, applies migrations, writes a canary job and delivery
intent, takes a quiesced backup, stops the source containers, and restores
into new isolated containers. It prints an evidence directory containing the
backup and restore report. This checks the local backup/restore path; it does
not measure managed-service failover, production RPO, or production RTO.

Run verification after every backup and a restore drill on a schedule. The
drill needs Docker access and the `redis:7-alpine` image; PostgreSQL sets also
need `postgres:16-alpine`. It never publishes a port or contacts the source
services. You may set `REDIS_IMAGE` and `POSTGRES_IMAGE` to approved compatible
images, preferably pinned to immutable digests. Match the PostgreSQL restore
image's major version to the dump source and use a `pg_restore` version that
can read the archive; for example, set `POSTGRES_IMAGE=postgres:18-alpine` for
a dump from PostgreSQL 18.

```bash
scripts/recovery/verify.sh "$backup_set"
scripts/recovery/restore-drill.sh "$backup_set" > recovery-report.txt
```

`verify.sh` checks every file checksum, loads the RDB through `redis-check-rdb`
when available, and inspects the PostgreSQL archive with `pg_restore --list`.
The drill then starts fresh isolated databases, restores the data, checks Redis
key types and outbox references, and reports record counts and elapsed time.
For a quiesced backup it fails if restored counts differ from the captured
source counts. Keep the report with the backup record; the CI workflow uses a
small fixture to exercise this path every week and on code changes.

The elapsed time includes image download if images are not already present.
Measure the full operational RTO separately, including incident detection,
provisioning, data transfer, validation, and application restart.

### Production qualification record

After a controlled managed Redis and PostgreSQL failover and a full restore,
copy `scripts/recovery/qualification.example.json` to a private evidence file.
Record the incident time, last accepted job time, recovered data point, and
time a sample job completed after service resumed. Include observed duplicate
and lost job counts and the immutable deployment version. Then run:

```bash
scripts/recovery/restore-drill.sh "$backup_set" > restore-report.txt
python3 scripts/recovery/qualify.py recovery-evidence.json restore-report.txt \
  --output recovery-qualification.json
```

The checker requires the restore report, failover and sample-job confirmations,
RPO at most five minutes, RTO at most one hour, and zero observed lost jobs.
Duplicate executions are recorded because delivery is at least once. Keep the source evidence,
restore log, qualification JSON, backup verification, WAL restore record, and
managed-service failover events together. The checker validates recorded
evidence; it cannot perform provider-specific failover or prove the timestamps
are genuine.

## Production recovery procedure

1. Declare the recovery point and preserve the damaged environment for
   investigation. Stop API ingress, workers, and scheduler to prevent writes.
2. Provision **empty, isolated** Redis and PostgreSQL services. Confirm the
   selected backup set with `verify.sh` and run `restore-drill.sh` first.
3. Restore `postgres.dump` with `pg_restore --exit-on-error --no-owner
   --no-privileges` into the empty database. Restore `redis.rdb` as the RDB
   loaded when an empty Redis instance starts. Do not leave an old AOF in its
   data directory: Redis may load that instead of the RDB.
4. Compare job, DLQ, outbox, delayed, and queue counts to `counts.tsv` when
   available. Check a sample of job IDs and tenant credentials. Resolve any
   orphaned or duplicate state before opening ingress.
5. Start the scheduler, then workers, then the API. Watch outbox depth, queue
   depth, errors, DLQ growth, and completed-job counts. Resume submissions
   after a test job completes and the recovery owner signs off.
6. Record the actual recovery point, elapsed time, duplicate or lost jobs, and
   corrective actions. Update the drill and the RPO/RTO targets if needed.

The scripts intentionally do not perform an in-place production restore. That
step depends on the organization's data-store service, credentials, storage,
and change-control procedure. For Redis-only mode, no PostgreSQL dump is
created; all job records and queue state are in the RDB.
