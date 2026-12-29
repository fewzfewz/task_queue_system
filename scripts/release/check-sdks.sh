#!/usr/bin/env bash
set -Eeuo pipefail

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo_root"
output=${RELEASE_OUT:-/tmp/task-queue-sdk-release}

for license in LICENSE pkg/tq/LICENSE sdk/python/LICENSE sdk/typescript/LICENSE; do
  if [ ! -f "$license" ]; then
    echo "missing SDK distribution license: $license" >&2
    exit 1
  fi
done
for tool in go python3 npm sha256sum; do
  command -v "$tool" >/dev/null || { echo "missing $tool" >&2; exit 1; }
done
mkdir -p "$output/python" "$output/node"

(cd pkg/tq && go test ./...)
python3 -m unittest discover -s sdk/python -p 'test_*.py'
python3 -m build sdk/python --outdir "$output/python"
(cd sdk/typescript && npm ci && npm run build && npm test && npm pack --pack-destination "$output/node")

python3 - "$output" <<'PY'
import pathlib
import sys
import tarfile
import zipfile

root = pathlib.Path(sys.argv[1])
wheel, = root.joinpath("python").glob("*.whl")
sdist, = root.joinpath("python").glob("*.tar.gz")
npm, = root.joinpath("node").glob("*.tgz")
with zipfile.ZipFile(wheel) as archive:
    names = archive.namelist()
    assert "taskqueue.py" in names
    assert any(name.endswith("/licenses/LICENSE") for name in names)
with tarfile.open(sdist) as archive:
    names = archive.getnames()
    assert any(name.endswith("/taskqueue.py") for name in names)
    assert any(name.endswith("/LICENSE") for name in names)
with tarfile.open(npm) as archive:
    names = archive.getnames()
    assert "package/LICENSE" in names
    assert "package/dist/index.js" in names
    assert "package/dist/index.d.ts" in names
print("SDK archive content checks passed")
PY

(
  cd "$output"
  sha256sum python/* node/* > SHA256SUMS
)
echo "SDK artifacts and checksums: $output"
echo "Inspect wheel, sdist, npm tarball, registry ownership, and release tags before publishing."
