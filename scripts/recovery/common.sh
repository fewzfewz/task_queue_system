#!/usr/bin/env bash

# The caller supplies redis_cmd and, for postgres/dual, pg_cmd.
collect_redis_counts() {
  local pending=0 priority partition value
  for priority in high medium low; do
    for partition in 1 2 3; do
      value=$(redis_cmd LLEN "task_queue:jobs:$priority:$partition")
      pending=$((pending + value))
    done
  done
  printf 'redis_jobs\t%s\n' "$(redis_cmd HLEN task_queue:store:jobs)"
  printf 'redis_dlq\t%s\n' "$(redis_cmd HLEN task_queue:store:dlq)"
  printf 'redis_outbox\t%s\n' "$(redis_cmd ZCARD task_queue:delivery_outbox)"
  printf 'redis_queue_entries\t%s\n' "$pending"
  printf 'redis_delayed\t%s\n' "$(redis_cmd ZCARD delayed_jobs)"
  printf 'redis_in_flight\t%s\n' "$(redis_cmd ZCARD task_queue:in_flight)"
}

collect_postgres_counts() {
  local table count
  for table in jobs dead_letter_jobs job_delivery_outbox kafka_job_event_outbox clients client_api_credentials schema_migrations; do
    count=$(pg_cmd "SELECT COUNT(*) FROM $table")
    printf 'postgres_%s\t%s\n' "$table" "$count"
  done
}

collect_counts() {
  collect_redis_counts
  if [ "$store_backend" != redis ]; then
    collect_postgres_counts
  fi
}
