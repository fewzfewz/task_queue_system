# Local capacity smoke, 2026-12-29

Run `bash scripts/bench/local-capacity-smoke.sh` to repeat this isolated test.
It starts temporary PostgreSQL 18 and Redis 7 containers, builds the API,
worker, scheduler, and load tool, then stops the containers and services.
The job handler is the built-in email plugin in simulation mode; no SMTP host
is configured. The authoritative store is PostgreSQL, with eight local workers.

The run used a laptop with an Intel Core i5-8350U (8 logical CPUs), 7.6 GiB
RAM, and Go 1.26.7. It is a smoke test of the load tool and local drain path,
not a production capacity qualification. See the [JSON report](local-smoke-2026-12-29.json).

| Phase | Target | Accepted | Errors | Actual rate | Enqueue p95 / p99 |
|---|---:|---:|---:|---:|---:|
| Sustained | 50/s for 30s | 1,500 | 0 | 49.98/s | 166 / 229 ms |
| Burst | 80/s for 20s | 1,600 | 0 | 79.91/s | 76 / 153 ms |

The final pending queue, DLQ, and delivery outbox depths were all zero. Worker
busy ratio samples stayed between 0 and 1. The peak sampled pending depth was
150 jobs, and the backlog drained by the final sample. The managed PostgreSQL
and Redis topology, 1,000/s sustained target, 2,000/s burst target, duplicate
execution count, and primary failover behavior remain unmeasured.
