#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo_root"
for tool in docker redis-cli psql pg_dump pg_restore pg_isready go; do
  command -v "$tool" >/dev/null || { echo "missing command: $tool" >&2; exit 1; }
done

# Use the host pg_dump major for the source and disposable restore image.
pg_major=$(pg_dump --version | awk '{split($3, parts, "."); print parts[1]}')
pg_image=${POSTGRES_IMAGE:-postgres:${pg_major}-alpine}
redis_image=${REDIS_IMAGE:-redis:7-alpine}
report_dir=${1:-$(mktemp -d /tmp/taskqueue-recovery-local.XXXXXX)}
mkdir -p "$report_dir"
report_dir=$(cd "$report_dir" && pwd)
id_dir=$(mktemp -d /tmp/tq-recovery-id.XXXXXX)
suffix=$(basename "$id_dir" | tr -cd '[:alnum:]')
rmdir "$id_dir"
redis_container="tq-local-drill-${suffix}-redis"
pg_container="tq-local-drill-${suffix}-pg"
cleanup() {
  docker stop "$redis_container" "$pg_container" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker run -d --rm --name "$redis_container" -p 127.0.0.1::6379 "$redis_image" >/dev/null
docker run -d --rm --name "$pg_container" -p 127.0.0.1::5432 \
  -e POSTGRES_USER=tqdrill -e POSTGRES_PASSWORD=tqdrill -e POSTGRES_DB=tqdrill \
  "$pg_image" >/dev/null
redis_port=$(docker port "$redis_container" 6379/tcp | awk -F: '{print $NF}')
pg_port=$(docker port "$pg_container" 5432/tcp | awk -F: '{print $NF}')
export REDIS_HOST=127.0.0.1 REDIS_PORT="$redis_port" STORE_BACKEND=postgres BACKUP_QUIESCED=1
export PGHOST=127.0.0.1 PGPORT="$pg_port" PGUSER=tqdrill PGPASSWORD=tqdrill PGDATABASE=tqdrill
export POSTGRES_CONN_STR="postgres://tqdrill:tqdrill@127.0.0.1:${pg_port}/tqdrill?sslmode=disable"
export API_KEY=local-drill-only POSTGRES_IMAGE="$pg_image" REDIS_IMAGE="$redis_image"

ready=0
for _ in $(seq 1 90); do
  if redis-cli -h "$REDIS_HOST" -p "$REDIS_PORT" PING 2>/dev/null | grep -qx PONG && \
     pg_isready -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d "$PGDATABASE" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
test "$ready" = 1 || { echo "isolated datastores did not start" >&2; exit 1; }

go run ./cmd/cli migrate-schema > "$report_dir/migrations.log" 2>&1
psql -X -v ON_ERROR_STOP=1 -c "INSERT INTO jobs (id, tenant_id, type, payload, status, priority)
  VALUES ('local-recovery-canary', 'drill', 'email', '{}', 'pending', 'medium')" >/dev/null
psql -X -v ON_ERROR_STOP=1 -c "INSERT INTO job_delivery_outbox (job_id) VALUES ('local-recovery-canary')" >/dev/null
redis-cli -h "$REDIS_HOST" -p "$REDIS_PORT" HSET task_queue:store:jobs local-recovery-canary \
  '{"id":"local-recovery-canary","tenant_id":"drill","type":"email","status":"pending"}' >/dev/null

backup_set=$(scripts/recovery/backup.sh "$report_dir")
scripts/recovery/verify.sh "$backup_set" > "$report_dir/verify.log"
# The source databases are gone before restoration, so the check cannot read them.
docker stop "$redis_container" "$pg_container" >/dev/null
RESTORE_ASSERT_JOB_ID=local-recovery-canary scripts/recovery/restore-drill.sh "$backup_set" > "$report_dir/restore-report.txt"
grep -qx 'restore_drill=passed' "$report_dir/restore-report.txt"
echo "local_recovery_drill=passed"
echo "evidence_directory=$report_dir"
