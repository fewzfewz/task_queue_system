# SDK release preparation

The SDK packages are built and checked in CI. No package is published by this
repository's workflows. Package names and versions are provisional until the
maintainer verifies registry ownership and chooses a distribution license.

| Language | Package name | Local check | Release tag |
|---|---|---|---|
| Go | `github.com/fewzfewz/task_queue_system/pkg/tq` | `cd pkg/tq && go test ./...` | `pkg/tq/v0.1.0` |
| Python | `taskqueue-system-client` | `python -m build sdk/python` | `python-sdk/v0.1.0` |
| Node.js | `@fewzfewz/taskqueue-client` | `cd sdk/typescript && npm ci && npm run pack:check` | `node-sdk/v0.1.0` |

Before publishing, confirm access to the npm scope and PyPI project name,
choose and add a license, check that the release versions match the intended
tags, and review built wheel, sdist, and npm tarball contents. Publish from a
tagged, tested commit using registry credentials held by the release operator.
After choosing the license, run `scripts/release/check-sdks.sh` to build the
three SDKs and collect checksummed Python and Node.js release artifacts under
`RELEASE_OUT` (default `/tmp/task-queue-sdk-release`). This script does not
publish or create tags. Registry ownership and the license are still maintainer
decisions.
The Go module is released by pushing its module tag; no separate Go registry
upload is needed. The root server module retains its existing local module
path, while the standalone Go SDK has its own public module path.
