# Client integration guide

TaskQueue accepts jobs over HTTP and runs them asynchronously. Each client uses a tenant API key in the `X-API-Key` header. Keep that key on the server side; the operator provisions it through the account or admin interface.

The production Helm profile disables public `POST /api/v1/register`. An
operator creates a tenant through authenticated `POST /api/v1/clients` with
`{"tenant_id":"tenant-a"}`, then issues scoped service keys below. Public
registration can be enabled explicitly for deployments with a separate
onboarding and abuse-control process.

## Scoped service keys

For PostgreSQL and dual-store deployments, an admin can issue multiple expiring
service keys for an existing tenant. Use the operator API key or an admin session:

```bash
curl -X POST http://localhost:8080/api/v1/clients/tenant-a/keys \
  -H 'X-API-Key: YOUR_OPERATOR_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{"name":"order-producer","scopes":["jobs:write","jobs:read"],"expires_at":"2027-06-01T00:00:00Z"}'
```

The response contains `credential` metadata and `api_key` once. Store the key
in a secret manager and send it only in `X-API-Key`. `GET
/api/v1/clients/{tenant_id}/keys` lists metadata; `DELETE
/api/v1/clients/{tenant_id}/keys/{id}` revokes a key. Revocation and expiration
take effect on the next request. Deleting the tenant revokes all its scoped
keys. These endpoints require an admin principal. Rotate by issuing a new key,
switching clients, then revoking the old key.

| Scope | Routes |
|---|---|
| `jobs:read` | Job list/detail/dependencies, stats, and tenant DLQ reads |
| `jobs:write` | Single and batch submission |
| `jobs:control` | Progress, cancel, pause, resume, DLQ replay and delete |
| `events:read` | SSE event stream (use a client that sends headers) |
| `webhooks:manage` | Webhook list/detail/deliveries/create/update/delete |

Operator administration routes cannot be accessed with scoped tenant keys.
Existing `tq_live_` tenant keys continue to work during migration and have
their existing broad permissions; replace them with scoped keys per client.
Rotating the legacy tenant key also revokes all scoped keys for that tenant.

## Submit a job

Use a registered job type. Built-in types include `email`, `image`, and `http`; an operator can register a custom type for an external worker. The following example uses `email` and requires an email handler to be configured on the worker.

```bash
curl -X POST http://localhost:8080/jobs \
  -H 'X-API-Key: YOUR_TENANT_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{
    "type": "email",
    "payload": {"to": "user@example.com", "subject": "Welcome"},
    "priority": "high",
    "max_retries": 3,
    "timeout": 30,
    "dedup_key": "welcome-email-user-123"
  }'
```

The response is a job object with an `id` and `status`. `priority` accepts `high`, `medium` (the default), or `low`. `timeout` is in seconds. If you submit a duplicate `dedup_key` for the same tenant, the API returns HTTP 409. This prevents duplicate submissions; workers may still retry or reclaim jobs, so handlers that cause side effects should also be idempotent.

For an idempotent create response, set `"dedup_mode":"return_existing"` with
`dedup_key` on a single job request. A new job returns HTTP 201; a repeated
key returns HTTP 200 with the original job and ID. The default mode is
`reject`, which returns HTTP 409 for a repeated key. `return_existing` is not
accepted in batch requests so one batch never mixes old and new jobs.

If a job record is saved but delivery to the queue cannot be confirmed, a single submission returns HTTP 503 with a `job_id` in the error body. Check that ID before retrying with a new dedup key. The scheduler reconciles pending records.

## Read status and cancel

```bash
curl http://localhost:8080/jobs/JOB_ID -H 'X-API-Key: YOUR_TENANT_API_KEY'
curl -X POST http://localhost:8080/jobs/JOB_ID/cancel -H 'X-API-Key: YOUR_TENANT_API_KEY'
```

The job response includes `status`, `progress`, and, when available, `result`, `processed_by`, and `error_history`. A completed job can be queried for its result. Cancellation signals a running worker; an external handler must handle cancellation of its own side effects as appropriate.

For a recurring job template, use `POST /jobs/{id}/pause` and
`POST /jobs/{id}/resume` to control future instances. To change its schedule,
send `PATCH /jobs/{id}/schedule` with a body such as
`{"cron_expr":"*/5 * * * *"}`. The response includes the updated next `run_at`.
The API requires the `jobs:control` scope and rejects updates to ordinary jobs.

## Submit a batch

```bash
curl -X POST http://localhost:8080/jobs/batch \
  -H 'X-API-Key: YOUR_TENANT_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{"jobs":[
    {"type":"email","payload":{"to":"one@example.com"}},
    {"type":"email","payload":{"to":"two@example.com"}}
  ]}'
```

The response contains `total`, `processed`, `successful` entries (`index` and `job`), and optional `failed` entries (`index`, `job_id` when saved, and `error`). HTTP 207 means queue delivery failed for some saved jobs. Inspect every entry; `processed` is the number of input jobs handled, not the number confirmed in the queue. Batches accept up to 100 jobs.

To submit a dependency graph in one request, give each referenced member a unique
`client_ref` and list its predecessors in `depends_on_refs`. For example, the
second job waits for the first:

```json
{"jobs":[
  {"type":"email","payload":{"to":"one@example.com"},"client_ref":"first"},
  {"type":"email","payload":{"to":"two@example.com"},"depends_on_refs":["first"]}
]}
```

The API resolves these references to job IDs, rejects missing references,
cycles, and cross-tenant edges, and saves the graph as one batch. Existing job
IDs may still be supplied in `dependencies`. Only root jobs enter the active
queue immediately; dependent jobs become eligible after predecessors complete.
Batch members also honor `run_at`, `cron_expr`, retry backoff settings, and
`ttl_seconds`. A recurring template cannot be a graph predecessor or have
dependencies. `ttl_seconds` is available for one-shot jobs; it cannot be set
on a recurring template.

## Connect an external worker

An operator registers the job type once with a worker URL reachable from the Go worker containers and a shared dispatch token:

```bash
curl -X POST http://localhost:8080/api/v1/job-types \
  -H 'X-API-Key: YOUR_OPERATOR_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "ml_inference",
    "handler": "http",
    "endpoint_url": "http://python-worker:5050/ml_inference",
    "dispatch_token": "YOUR_PRIVATE_DISPATCH_TOKEN"
  }'
```

Then tenant clients submit `{"type":"ml_inference","payload":{"text":"hello"}}` to `POST /jobs`. The Go worker calls the registered URL with the dispatch token in `X-Task-Queue-Dispatch-Token`. The external worker must verify it. Configure the worker's `HTTP_ALLOWED_HOSTS` to include the exact endpoint hostname when outbound HTTP allowlisting is enabled. See [worker SDK examples](../sdk/README.md) for Python and TypeScript handlers.

## Go, Python, and TypeScript clients

The SDKs use the same API and response shapes:

```go
client := tq.NewClient("http://localhost:8080", "YOUR_TENANT_API_KEY")
job, err := client.Submit(context.Background(), tq.SubmitJobRequest{
    Type: "email", Payload: map[string]interface{}{"to": "user@example.com"},
    Priority: "high", Timeout: 30,
})
if err != nil { log.Fatal(err) }
status, err := client.GetJob(context.Background(), job.ID)
if err != nil { log.Fatal(err) }
fmt.Println(status.Status, status.Result)
```

```python
client = taskqueue.Client("http://localhost:8080", api_key="YOUR_TENANT_API_KEY")
job = client.submit("email", {"to": "user@example.com"}, priority="high")
status = client.get_status(job["id"])
```

```typescript
const client = new TaskQueueClient({ baseURL: 'http://localhost:8080', apiKey: 'YOUR_TENANT_API_KEY' });
const job = await client.submit({ type: 'email', payload: { to: 'user@example.com' }, priority: 'high' });
const status = await client.getStatus(job.id);
```

For `SubmitBatch`, `submit_batch`, or `submitBatch`, read `successful` and `failed` separately. See the [Go SDK](../pkg/tq/README.md) and [Python and TypeScript SDKs](../sdk/README.md).

## Receive completion events

Register a tenant webhook to receive `completed` and `failed` events:

```bash
curl -X POST http://localhost:8080/api/v1/webhooks \
  -H 'X-API-Key: YOUR_TENANT_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://api.example.com/task-queue-events","secret":"YOUR_WEBHOOK_SECRET","events":["completed","failed"]}'
```

TaskQueue POSTs a JSON body with `job_id`, `tenant_id`, `status`, `timestamp`, and an optional `result` or `error`. When you set a secret, verify `X-Webhook-Signature` as `sha256=` followed by the hex HMAC-SHA256 of the **raw request body** using that secret. The dispatcher retries failed deliveries, so process callbacks idempotently.
