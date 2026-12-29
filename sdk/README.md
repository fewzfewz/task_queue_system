# Task Queue Polyglot SDKs

The Task Queue System provides native client and worker SDKs in **Go**, **Python**, and **TypeScript**.
Each SDK is distributed under the MIT license. To build the three release
artifacts locally, run `bash scripts/release/check-sdks.sh` from the repository
root. It runs SDK tests, builds the Python wheel and source archive, packs the
TypeScript package, verifies that each archive contains its license, and writes
SHA-256 checksums to `/tmp/task-queue-sdk-release/SHA256SUMS` (or `RELEASE_OUT`).
Review the artifacts and registry ownership before publishing. The Go SDK is
a nested module; its release tag must have the form `pkg/tq/v0.1.0`.

---

## 1. Client SDKs (Submitting & Managing Jobs)

Submit and track jobs with just 3 lines of code in your preferred language.

### Python Client

```python
import taskqueue

client = taskqueue.Client(base_url="http://localhost:8080", api_key="your-api-key")
job = client.submit("email", payload={"to": "user@example.com"}, priority="high")
print(f"Submitted job: {job['id']}, Status: {job['status']}")
```

Methods available on `taskqueue.Client`:
- `submit(job_type, payload, priority, max_retries, timeout_seconds, correlation_id, dedup_key, run_at, labels)`
- `submit_batch(jobs)`
- `get_status(job_id)`
- `list_jobs(status, job_type, limit, page, label_key, label_value)`
- `pause(job_id)` / `resume(job_id)` / `cancel(job_id)`
- `update_schedule(job_id, cron_expr)` for a recurring template

### TypeScript Client

```typescript
import { TaskQueueClient } from './TaskQueueClient';

const client = new TaskQueueClient({ baseURL: 'http://localhost:8080', apiKey: 'your-api-key' });
const job = await client.submit({ type: 'email', payload: { to: 'user@example.com' }, priority: 'high' });
console.log(`Submitted job: ${job.id}, Status: ${job.status}`);
```

Methods available on `TaskQueueClient`:
- `submit(options)`
- `submitBatch(jobs)`
- `getStatus(jobId)`
- `listJobs(filter)`
- `pause(jobId)` / `resume(jobId)` / `cancel(jobId)`
- `updateSchedule(jobId, cronExpr)` for a recurring template

Batch responses contain `total`, `processed`, `successful` (`index`, `job`),
and optional `failed` (`index`, `job_id`, `error`). Check both arrays; HTTP
207 means some saved jobs were not confirmed in the queue. A batch accepts up
to 100 jobs.
Single submissions can set `dedup_mode` to `return_existing` along with a
`dedup_key`; a repeated key returns the original job with HTTP 200. The default
mode returns HTTP 409. For a batch dependency graph, use `client_ref` and
`depends_on_refs` on batch members.

### Go Client

See the [Go Client SDK Documentation](../pkg/tq/README.md). The Go SDK is a
separate module at `github.com/fewzfewz/task_queue_system/pkg/tq`.

---

## 2. Worker SDKs (Polyglot External Workers)

Execute heavy compute tasks in environments suited for them (such as running PyTorch models in Python or generating React PDFs in Node.js). The Go engine orchestrates queue pulling, retries, rate limits, and pushes payloads via HTTP.

Register each external handler once with an **operator** API key. Set a strong
`TASK_QUEUE_DISPATCH_TOKEN` on the external worker and give its reachable URL
to `register_with_server` (Python) or `registerWithServer` (TypeScript). The
registration stores the URL and token in the job type registry. A tenant client
can then submit `{"type":"ml_inference","payload":{"text":"hello"}}`
through `POST /jobs`; the Go worker POSTs the payload to the registered URL.
The external worker verifies the dispatch token before running the handler.
The Go worker also sends an authenticated `GET` to the registered path every
30 seconds. The Python and TypeScript worker SDKs answer `200` for a registered
handler without executing it. Custom external services should do the same.
Operators can inspect reachability and the last 50 real dispatch results in
the Job Types page or at `GET /api/v1/operator/external-workers/health`.
Repeating registration with the same URL and token is safe. Changing either
requires an operator to delete the old type before registering the replacement.

For the Python example, set `TASK_QUEUE_URL`, `TASK_QUEUE_WORKER_URL` (for
example `http://python-worker:5050/ml_inference`),
`TASK_QUEUE_ADMIN_API_KEY`, and `TASK_QUEUE_DISPATCH_TOKEN` before starting it.
The URL must be reachable from the Go worker container, not just from your
browser. Keep the operator key in the worker deployment's secret store.

- [Python Worker SDK](./python/taskqueue.py) (`TaskQueueWorker`) - See `example_worker.py`
- [TypeScript Worker SDK](./typescript/TaskQueueWorker.ts) (`TaskQueueWorker`) - See `example.ts`
