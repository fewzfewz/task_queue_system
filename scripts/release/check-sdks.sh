#!/usr/bin/env bash
set -Eeuo pipefail

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo_root"
output=${RELEASE_OUT:-/tmp/task-queue-sdk-release}

if [ ! -f LICENSE ]; then
  echo "Choose and add a distribution LICENSE before packaging public SDKs" >&2
  exit 1
fi
for tool in go python3 npm sha256sum; do
  command -v "$tool" >/dev/null || { echo "missing $tool" >&2; exit 1; }
done
mkdir -p "$output/python" "$output/node"

(cd pkg/tq && go test ./...)
python3 -m unittest discover -s sdk/python -p 'test_*.py'
python3 -m build sdk/python --outdir "$output/python"
(cd sdk/typescript && npm ci && npm run build && npm test && npm pack --pack-destination "$output/node")

(
  cd "$output"
  sha256sum python/* node/* > SHA256SUMS
)
echo "SDK artifacts and checksums: $output"
echo "Inspect wheel, sdist, npm tarball, registry ownership, and release tags before publishing."
