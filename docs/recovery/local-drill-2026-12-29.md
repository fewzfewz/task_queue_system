# Local restore drill, 2026-12-29

Ran the isolated recovery script with PostgreSQL 18 and Redis 7 after migration
015. The script stopped the source stores, restored the verified backup into
disposable containers, and checked the canary job and durable delivery intent.

| Check | Restored result |
|---|---:|
| Canary job in PostgreSQL and Redis | Passed |
| PostgreSQL schema migrations | 15 |
| PostgreSQL jobs | 1 |
| PostgreSQL delivery intents | 1 |
| Redis jobs | 1 |
| Redis DLQ entries | 0 |
| Backup verification and restore | Passed |

The isolated restore took 25 seconds. This local measurement excludes managed
primary failover, off-cluster backup retrieval, DNS changes, and production
scale. Managed recovery objectives remain a staging acceptance gate.
