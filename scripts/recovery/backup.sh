#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

if [ "$#" -ne 1 ]; then
  echo "usage: $0 BACKUP_DIRECTORY" >&2
  exit 2
fi

store_backend=${STORE_BACKEND:-redis}
case "$store_backend" in redis|postgres|dual) ;; *) echo "invalid STORE_BACKEND: $store_backend" >&2; exit 2 ;; esac
redis_host=${REDIS_HOST:-127.0.0.1}
redis_port=${REDIS_PORT:-6379}
redis_tls=${REDIS_TLS:-0}
quiesced=${BACKUP_QUIESCED:-0}
case "$quiesced" in 0|1) ;; *) echo "BACKUP_QUIESCED must be 0 or 1" >&2; exit 2 ;; esac

for tool in redis-cli sha256sum mktemp date; do
  command -v "$tool" >/dev/null || { echo "missing command: $tool" >&2; exit 1; }
done
if [ "$store_backend" != redis ]; then
  : "${PGDATABASE:?PGDATABASE is required for PostgreSQL backups}"
  for tool in pg_dump psql; do
    command -v "$tool" >/dev/null || { echo "missing command: $tool" >&2; exit 1; }
  done
fi
if [ -n "${REDIS_PASSWORD:-}" ]; then
  export REDISCLI_AUTH="$REDIS_PASSWORD"
fi

redis_cmd() {
  if [ "$redis_tls" = 1 ]; then
    : "${REDIS_CACERT:?REDIS_CACERT is required when REDIS_TLS=1}"
    redis-cli --tls --cacert "$REDIS_CACERT" -h "$redis_host" -p "$redis_port" "$@"
  else
    redis-cli -h "$redis_host" -p "$redis_port" "$@"
  fi
}
pg_cmd() { psql -X -A -t -q -v ON_ERROR_STOP=1 -c "$1"; }

script_dir=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=common.sh
source "$script_dir/common.sh"

mkdir -p "$1"
backup_root=$(cd "$1" && pwd)
work=$(mktemp -d "$backup_root/.taskqueue-incomplete.XXXXXX")
cleanup() { if [ -n "$work" ]; then rm -rf -- "$work"; fi; }
trap cleanup EXIT

if [ "$(redis_cmd PING)" != PONG ]; then
  echo "Redis is not ready" >&2
  exit 1
fi

if [ "$quiesced" = 1 ]; then
  collect_counts > "$work/counts-before.tsv"
  if [ "$(redis_cmd ZCARD task_queue:in_flight)" != 0 ]; then
    echo "workers still have in-flight jobs; backup is not quiesced" >&2
    exit 1
  fi
fi

redis_cmd --rdb "$work/redis.rdb" >/dev/null
test -s "$work/redis.rdb" || { echo "Redis RDB is empty" >&2; exit 1; }

if [ "$store_backend" != redis ]; then
  pg_dump --format=custom --file="$work/postgres.dump"
  test -s "$work/postgres.dump" || { echo "PostgreSQL dump is empty" >&2; exit 1; }
fi

if [ "$quiesced" = 1 ]; then
  collect_counts > "$work/counts.tsv"
  if ! cmp -s "$work/counts-before.tsv" "$work/counts.tsv"; then
    echo "source counts changed during backup; retry after all writers have stopped" >&2
    exit 1
  fi
  rm -- "$work/counts-before.tsv"
fi

printf 'format=1\ncreated_at_utc=%s\nstore_backend=%s\nquiesced=%s\n' \
  "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$store_backend" "$quiesced" > "$work/metadata.txt"

(
  cd "$work"
  files=(redis.rdb metadata.txt)
  if [ "$store_backend" != redis ]; then files+=(postgres.dump); fi
  if [ "$quiesced" = 1 ]; then files+=(counts.tsv); fi
  sha256sum "${files[@]}" > SHA256SUMS
)

backup_name="taskqueue-$(date -u +%Y%m%dT%H%M%SZ)-$(basename "$work" | cut -d. -f3)"
destination="$backup_root/$backup_name"
test ! -e "$destination" || { echo "backup destination already exists" >&2; exit 1; }
mv -- "$work" "$destination"
work=
echo "$destination"
