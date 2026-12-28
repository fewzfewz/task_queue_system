#!/usr/bin/env bash
set -Eeuo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: $0 BACKUP_SET_DIRECTORY" >&2
  exit 2
fi
backup_dir=$(cd "$1" && pwd)

for file in metadata.txt SHA256SUMS redis.rdb; do
  test -f "$backup_dir/$file" || { echo "missing backup file: $file" >&2; exit 1; }
done
format=$(awk -F= '$1 == "format" {print $2}' "$backup_dir/metadata.txt")
store_backend=$(awk -F= '$1 == "store_backend" {print $2}' "$backup_dir/metadata.txt")
quiesced=$(awk -F= '$1 == "quiesced" {print $2}' "$backup_dir/metadata.txt")
test "$format" = 1 || { echo "unsupported backup format: $format" >&2; exit 1; }
case "$store_backend" in redis|postgres|dual) ;; *) echo "invalid store backend in backup" >&2; exit 1 ;; esac
case "$quiesced" in 0|1) ;; *) echo "invalid quiesced marker in backup" >&2; exit 1 ;; esac
if [ "$store_backend" != redis ]; then
  test -s "$backup_dir/postgres.dump" || { echo "missing PostgreSQL dump" >&2; exit 1; }
  command -v pg_restore >/dev/null || { echo "pg_restore is required" >&2; exit 1; }
fi
if [ "$quiesced" = 1 ]; then
  test -s "$backup_dir/counts.tsv" || { echo "missing quiesced counts" >&2; exit 1; }
fi

expected_files=(metadata.txt redis.rdb)
if [ "$store_backend" != redis ]; then expected_files+=(postgres.dump); fi
if [ "$quiesced" = 1 ]; then expected_files+=(counts.tsv); fi
if ! diff -u <(printf '%s\n' "${expected_files[@]}" | sort) \
  <(awk '{print $2}' "$backup_dir/SHA256SUMS" | sort) >/dev/null; then
  echo "backup checksum manifest does not match required files" >&2
  exit 1
fi

(
  cd "$backup_dir"
  sha256sum --check --status SHA256SUMS || { echo "backup checksum failed" >&2; exit 1; }
)
if command -v redis-check-rdb >/dev/null; then
  redis-check-rdb "$backup_dir/redis.rdb" >/dev/null
fi
if [ "$store_backend" != redis ]; then
  pg_restore --list "$backup_dir/postgres.dump" >/dev/null
fi
echo "backup verified: $backup_dir"
