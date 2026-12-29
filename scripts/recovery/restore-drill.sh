#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

if [ "$#" -ne 1 ]; then
  echo "usage: $0 BACKUP_SET_DIRECTORY" >&2
  exit 2
fi
backup_dir=$(cd "$1" && pwd)
script_dir=$(cd "$(dirname "$0")" && pwd)
"$script_dir/verify.sh" "$backup_dir" >&2
store_backend=$(awk -F= '$1 == "store_backend" {print $2}' "$backup_dir/metadata.txt")
quiesced=$(awk -F= '$1 == "quiesced" {print $2}' "$backup_dir/metadata.txt")
command -v docker >/dev/null || { echo "docker is required for an isolated restore drill" >&2; exit 1; }

work=$(mktemp -d)
redis_container="tq-recovery-$(basename "$work" | tr -cd '[:alnum:]')-redis"
pg_container="tq-recovery-$(basename "$work" | tr -cd '[:alnum:]')-pg"
cleanup() {
  docker rm -f "$redis_container" "$pg_container" >/dev/null 2>&1 || true
  rm -rf -- "$work"
}
trap cleanup EXIT
mkdir "$work/redis"
cp "$backup_dir/redis.rdb" "$work/redis/redis.rdb"

docker run -d --rm --network none --user "$(id -u):$(id -g)" \
  --name "$redis_container" -v "$work/redis:/data" \
  "${REDIS_IMAGE:-redis:7-alpine}" \
  redis-server --appendonly no --save '' --dir /data --dbfilename redis.rdb >/dev/null

ready=0
for attempt in $(seq 1 60); do
  if docker exec "$redis_container" redis-cli PING 2>/dev/null | grep -qx PONG; then ready=1; break; fi
  sleep 1
done
test "$ready" = 1 || { echo "restored Redis did not start" >&2; exit 1; }

if [ "$store_backend" != redis ]; then
  docker run -d --rm --network none --name "$pg_container" \
    -e POSTGRES_USER=tqrestore -e POSTGRES_DB=tqrestore \
    -e POSTGRES_HOST_AUTH_METHOD=trust -v "$backup_dir:/backup:ro" \
    "${POSTGRES_IMAGE:-postgres:16-alpine}" >/dev/null
  ready=0
  for attempt in $(seq 1 60); do
    # The image's temporary initialization server accepts Unix-socket requests
    # before shutting down; TCP readiness waits for the final server.
    if docker exec "$pg_container" pg_isready -h 127.0.0.1 -U tqrestore -d tqrestore >/dev/null 2>&1; then ready=1; break; fi
    sleep 1
  done
  test "$ready" = 1 || { echo "restore PostgreSQL did not start" >&2; exit 1; }
  docker exec "$pg_container" pg_restore --exit-on-error --no-owner --no-privileges \
    -U tqrestore -d tqrestore /backup/postgres.dump
fi

redis_cmd() { docker exec "$redis_container" redis-cli "$@"; }
pg_cmd() { docker exec "$pg_container" psql -X -A -t -q -v ON_ERROR_STOP=1 -U tqrestore -d tqrestore -c "$1"; }
# shellcheck source=common.sh
source "$script_dir/common.sh"

for entry in 'task_queue:store:jobs hash' 'task_queue:store:dlq hash' \
  'task_queue:delivery_outbox zset' 'delayed_jobs zset' 'task_queue:in_flight zset'; do
  key=${entry% *}
  expected=${entry#* }
  actual=$(redis_cmd TYPE "$key")
  if [ "$actual" != none ] && [ "$actual" != "$expected" ]; then
    echo "restored Redis key $key has type $actual, expected $expected" >&2
    exit 1
  fi
done
missing_outbox_jobs=$(redis_cmd EVAL 'local missing=0; for _,id in ipairs(redis.call("ZRANGE",KEYS[1],0,-1)) do if redis.call("HEXISTS",KEYS[2],id)==0 then missing=missing+1 end end; return missing' \
  2 task_queue:delivery_outbox task_queue:store:jobs)
test "$missing_outbox_jobs" = 0 || { echo "$missing_outbox_jobs Redis outbox jobs are missing records" >&2; exit 1; }

collect_counts > "$work/restored-counts.tsv"
if [ "$quiesced" = 1 ]; then
  diff -u "$backup_dir/counts.tsv" "$work/restored-counts.tsv" || {
    echo "restored counts differ from the quiesced source" >&2
    exit 1
  }
fi
if [ -n "${RESTORE_ASSERT_JOB_ID:-}" ]; then
  [[ "$RESTORE_ASSERT_JOB_ID" =~ ^[a-zA-Z0-9_-]+$ ]] || {
    echo "RESTORE_ASSERT_JOB_ID contains unsupported characters" >&2
    exit 2
  }
  test "$(redis_cmd HEXISTS task_queue:store:jobs "$RESTORE_ASSERT_JOB_ID")" = 1 || {
    echo "restored Redis canary job is missing" >&2
    exit 1
  }
  if [ "$store_backend" != redis ]; then
    test "$(pg_cmd "SELECT COUNT(*) FROM jobs WHERE id='$RESTORE_ASSERT_JOB_ID'")" = 1 || {
      echo "restored PostgreSQL canary job is missing" >&2
      exit 1
    }
    test "$(pg_cmd "SELECT COUNT(*) FROM job_delivery_outbox WHERE job_id='$RESTORE_ASSERT_JOB_ID'")" = 1 || {
      echo "restored PostgreSQL canary delivery intent is missing" >&2
      exit 1
    }
  fi
  echo "restore_canary=passed"
fi

echo "backup_set=$backup_dir"
echo "restored_at_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "restore_duration_seconds=$SECONDS"
cat "$work/restored-counts.tsv"
echo "dedup_keys=$(redis_cmd --scan --pattern 'dedup:*' | wc -l | tr -d ' ')"
echo "processed_markers=$(redis_cmd --scan --pattern 'task_queue:jobs:processed:*' | wc -l | tr -d ' ')"
echo "restore_drill=passed"
