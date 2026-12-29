#!/usr/bin/env bash
set -Eeuo pipefail

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo_root"
for tool in docker go curl; do
  command -v "$tool" >/dev/null || { echo "missing $tool" >&2; exit 1; }
done

run_dir=$(mktemp -d /tmp/taskqueue-capacity-smoke.XXXXXX)
prefix="tq-capacity-$$"
pg_name="$prefix-pg"
redis_name="$prefix-redis"
api_pid= worker_pid= scheduler_pid=
cleanup() {
  for pid in "$api_pid" "$worker_pid" "$scheduler_pid"; do
    if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
  done
  docker stop "$pg_name" "$redis_name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

api_port=${SMOKE_API_PORT:-18080}
api_metrics_port=${SMOKE_API_METRICS_PORT:-19091}
worker_port=${SMOKE_WORKER_PORT:-18081}
scheduler_port=${SMOKE_SCHEDULER_PORT:-18082}

GOCACHE=${GOCACHE:-/tmp/tq-go-build} go build -o "$run_dir/api" ./cmd/api
GOCACHE=${GOCACHE:-/tmp/tq-go-build} go build -o "$run_dir/worker" ./cmd/worker
GOCACHE=${GOCACHE:-/tmp/tq-go-build} go build -o "$run_dir/scheduler" ./cmd/scheduler
GOCACHE=${GOCACHE:-/tmp/tq-go-build} go build -o "$run_dir/capacity" ./cmd/capacity

docker run -d --rm --name "$pg_name" \
  -e POSTGRES_PASSWORD=tq_smoke_password -e POSTGRES_DB=taskqueue \
  -p 127.0.0.1::5432 postgres:18-alpine > "$run_dir/postgres-container-id"
docker run -d --rm --name "$redis_name" \
  -p 127.0.0.1::6379 redis:7-alpine > "$run_dir/redis-container-id"
pg_port=$(docker port "$pg_name" 5432 | awk -F: '{print $NF}')
redis_port=$(docker port "$redis_name" 6379 | awk -F: '{print $NF}')
for attempt in $(seq 1 40); do
  if docker exec "$pg_name" pg_isready -U postgres -d taskqueue >/dev/null 2>&1 &&
     docker exec "$redis_name" redis-cli ping >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

export REDIS_HOST="127.0.0.1:$redis_port"
export POSTGRES_CONN_STR="postgres://postgres:tq_smoke_password@127.0.0.1:$pg_port/taskqueue?sslmode=disable"
export POSTGRES_MIGRATIONS_DIR="$repo_root/db/migrations"
export STORE_BACKEND=postgres
export API_KEY=tq-local-smoke-key
export ADMIN_PASSWORD=tq-local-smoke-admin
export PUBLIC_REGISTRATION_ENABLED=false
export TENANT_RATE_LIMIT=1000
export MAX_QUEUE_SIZE=10000
export WORKER_POOL_SIZE=8
export PORT="$api_port"
export METRICS_PORT="$api_metrics_port"
export WORKER_PORT="$worker_port"
export SCHEDULER_PORT="$scheduler_port"
export WORKER_ADDR="127.0.0.1:$worker_port"

"$run_dir/api" > "$run_dir/api.log" 2>&1 & api_pid=$!
api_ready=false
for attempt in $(seq 1 120); do
  if curl -fsS "http://127.0.0.1:$api_port/health" >/dev/null 2>&1; then
    api_ready=true
    break
  fi
  sleep 1
done
if [ "$api_ready" != true ]; then
  echo "local API did not become healthy; logs: $run_dir" >&2
  exit 1
fi
"$run_dir/worker" > "$run_dir/worker.log" 2>&1 & worker_pid=$!
"$run_dir/scheduler" > "$run_dir/scheduler.log" 2>&1 & scheduler_pid=$!
ready=false
for attempt in $(seq 1 40); do
  if curl -fsS "http://127.0.0.1:$api_port/health" >/dev/null 2>&1 &&
     curl -fsS "http://127.0.0.1:$worker_port/healthz" >/dev/null 2>&1 &&
     curl -fsS "http://127.0.0.1:$scheduler_port/healthz" >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 1
done
if [ "$ready" != true ]; then
  echo "local services did not become healthy; logs: $run_dir" >&2
  exit 1
fi

printf '%s\n' '{"type":"email","payload":{"to":"smoke@example.invalid","subject":"capacity smoke"}}' > "$run_dir/payload.json"
output=${SMOKE_REPORT_OUT:-$run_dir/report.json}
set +e
TASK_QUEUE_API_KEY="$API_KEY" "$run_dir/capacity" \
  -base-url "http://127.0.0.1:$api_port" \
  -payload-file "$run_dir/payload.json" \
  -scheduler-metrics-url "http://127.0.0.1:$scheduler_port/metrics" \
  -worker-metrics-urls "http://127.0.0.1:$worker_port/metrics" \
  -sustained-rate "${SMOKE_SUSTAINED_RATE:-50}" \
  -sustained-duration "${SMOKE_SUSTAINED_DURATION:-30s}" \
  -burst-rate "${SMOKE_BURST_RATE:-80}" \
  -burst-duration "${SMOKE_BURST_DURATION:-20s}" \
  -settle "${SMOKE_SETTLE:-60s}" \
  -concurrency "${SMOKE_CONCURRENCY:-32}" \
  -output "$output" > "$run_dir/capacity.log" 2>&1
status=$?
set -e
echo "Local capacity smoke report: $output"
echo "Service logs: $run_dir"
cat "$run_dir/capacity.log"
exit "$status"
