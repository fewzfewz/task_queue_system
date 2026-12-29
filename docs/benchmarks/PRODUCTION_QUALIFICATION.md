# Production capacity qualification

Run against an isolated staging cluster with the same managed PostgreSQL,
managed Redis, worker count, resource limits, and network topology planned for
production. Use a representative idempotent job handler with harmless side
effects. The JSON payload file is a single `POST /jobs` request body; do not
include a fixed `dedup_key`.

The `cmd/capacity` tool submits at 1,000 jobs/second for 30 minutes and then
2,000 jobs/second for 5 minutes. It records accepted requests, enqueue p95 and
p99 latency, HTTP errors, worker busy ratio, queue depth, DLQ depth, and pending
delivery outbox depth. It waits up to five minutes for the backlog to drain.
Every phase must meet at least 99% of its target average rate with zero rejected
requests, and the final queue, DLQ, and outbox depth must return to or below the
initial values. Record database and broker CPU, memory, connection use, and
duplicate executions separately with the report.

Use an API key scoped to `jobs:write` and `jobs:read`. Expose the API port and internal metrics ports through access-controlled port
forwards or an equivalent private monitoring connection. Supply a metrics URL
for each worker replica so utilization covers the whole pool. Then run:

```bash
export TASK_QUEUE_API_KEY='from-secret-manager'
go run ./cmd/capacity \
  -base-url https://staging-queue.example.com \
  -payload-file /secure/representative-job.json \
  -scheduler-metrics-url http://127.0.0.1:18082/metrics \
  -worker-metrics-urls http://127.0.0.1:18081/metrics,http://127.0.0.1:18083/metrics \
  -output capacity-qualification.json
```

The short committed local benchmark in this directory is a regression
reference, not proof of this profile. Keep the generated JSON, deployment
digests and values, Prometheus snapshots, and the duplicate execution count
with the release record. A passing client load profile cannot by itself prove
data-store failover or handler side-effect safety.

The [local PostgreSQL and Redis capacity smoke](local-smoke-2026-12-29.md)
verifies the load tool and backlog drain at 50/s sustained and 80/s burst on a
single laptop. Use `bash scripts/bench/local-capacity-smoke.sh` to repeat it.
It does not close this staging qualification gate.

The queue admission check reads nine partition lengths in a single Redis
pipeline. Idle workers back off to a 250 ms poll interval, which lowers idle
Redis traffic but can add up to roughly 250 ms before a newly submitted job is
noticed when all workers are idle. Measure both idle Redis command rate and
enqueue-to-start latency under this profile. The scheduler checks pending
PostgreSQL delivery intents every 1.5 seconds, with a bounded batch per pass;
measure recovery of a large backlog after an injected queue outage.
