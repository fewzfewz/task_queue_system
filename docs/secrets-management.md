# Secrets Management

The task queue system reads secrets from environment variables. This is the only supported method.

## Environment Variables

All secrets are configured via environment variables:

```bash
export API_KEY=my-secret-key
export ADMIN_PASSWORD=my-admin-password
export REDIS_PASSWORD=my-redis-password
export POSTGRES_CONN_STR="postgres://user:pass@host:5432/db"
```

**When to use:** local development, CI, Docker, Kubernetes.

## Kubernetes

In Kubernetes, inject secrets via `valueFrom.secretKeyRef`:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: task-queue-secrets
type: Opaque
stringData:
  api-key: "my-secret-key"
  admin-password: "my-admin-password"
  redis-password: "my-redis-password"
```

Then reference in the deployment:

```yaml
env:
  - name: API_KEY
    valueFrom:
      secretKeyRef:
        name: task-queue-secrets
        key: api-key
```

The production manifests and Helm chart use an existing Secret named
`task-queue-secrets`. Create it with all three keys before deployment. Empty
`API_KEY` or `ADMIN_PASSWORD` values stop API startup; an empty Redis password
stops the bundled authenticated Redis container. Local Compose credentials are
examples for development only.

For outbound HTTP jobs, set `HTTP_REQUIRE_ALLOWLIST=true` and list the exact
destination hostnames in `HTTP_ALLOWED_HOSTS`. Add matching NetworkPolicy
egress rules for the worker. Redirects are checked against the same allowlist.
