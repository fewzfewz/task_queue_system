# Managed data stores with the Helm chart

The chart can connect the API, workers, and scheduler to an external Redis
endpoint or Redis Sentinel and an external PostgreSQL service. This is intended
for **new deployments**. A live installation must migrate its existing queue
and job records before switching endpoints; changing Helm values alone does not
copy data. The raw Kubernetes manifests remain the main deployment path in the
[production runbook](../README-production.md).

## Selected production profile

The production overlay is
[`deploy/helm/task-queue/values-production.example.yaml`](../deploy/helm/task-queue/values-production.example.yaml).
Copy it to a private file and replace the example endpoints, CIDRs, trusted
ingress proxy ranges, and all three image digests. It intentionally fails Helm
validation until real digests are supplied. Create the `task-queue-secrets`
Secret with `api-key`, `admin-password`, `redis-password`, and `conn-str` before
installing. The PostgreSQL connection string must verify the server certificate.
Apply migration 014 with the rest of the schema before rolling out the new
application version. Use the same overlay for every upgrade and rollback.

The production gate enforces external TLS Redis, PostgreSQL as the authoritative
store, positive archive and retention periods, trusted proxy CIDRs, and pinned
image digests. It does not provision the managed services or prove their HA,
backup, or network configuration. Validate those with the recovery and capacity
drills before accepting production traffic.

The bundled Redis StatefulSet is a single node. The chart rejects
`replicas.redis` values other than `1` because multiple independent Redis pods
behind one Service would split queue state. An external managed service is
responsible for replication, failover, persistence, and its own backup policy.

## Prepare the services

1. Provision a Redis endpoint with a stable primary address, or a tested
   Sentinel topology. Use private networking and enable TLS if the service
   supports it. The application supports a Redis password and, separately, an
   optional Sentinel password.
2. Provision PostgreSQL with HA and point-in-time recovery appropriate to the
   agreed RPO and RTO. Apply the schema before starting the workloads:

   ```bash
   API_KEY="$API_KEY" REDIS_HOST="$REDIS_HOST" \
     POSTGRES_CONN_STR="$POSTGRES_CONN_STR" STORE_BACKEND=postgres \
     go run ./cmd/cli migrate-schema --dir db/migrations
   ```

3. Create the chart's `task-queue-secrets` Kubernetes Secret through your
   secret-management process. It needs `api-key` and `admin-password`, plus
   `redis-password` when `redis.auth.enabled=true`, `conn-str` when
   `STORE_BACKEND=postgres` or `dual`, and `redis-sentinel-password` when
   `redis.sentinelAuth.enabled=true`. Put the PostgreSQL connection string in
   `conn-str` with certificate verification, for example `sslmode=verify-full`
   and the required trust configuration.
4. Determine the network ranges used by the data-store endpoints. With chart
   NetworkPolicies enabled, set the Redis and PostgreSQL CIDRs and ports in
   the values file. Check how your CNI applies `ipBlock` to the managed
   endpoint; DNS alone does not grant egress.

## External Redis endpoint and PostgreSQL

Create a private values file, for example:

```yaml
redis:
  enabled: false
  auth:
    enabled: true
  tls:
    enabled: true
env:
  REDIS_HOST: "redis.example.internal:6379"
  STORE_BACKEND: postgres
networkPolicy:
  externalRedisCIDRs: ["10.10.0.0/24"]
  externalRedisPorts: [6379]
  postgresCIDRs: ["10.20.0.0/24"]
  postgresPort: 5432
```

The TLS client uses the container's system CA trust. Set
`redis.tls.serverName` only when the endpoint's certificate requires a name
different from the dial address. Install your organization's CA into the
application image or its system trust store if the service uses a private CA.
Do not disable certificate verification.

Render and inspect the chart, then install a new release:

```bash
helm lint deploy/helm/task-queue -f managed-values.yaml
helm template task-queue deploy/helm/task-queue -f managed-values.yaml > rendered.yaml
helm upgrade --install task-queue deploy/helm/task-queue \
  --namespace task-queue --create-namespace -f managed-values.yaml
```

The chart supplies `POSTGRES_CONN_STR` from `conn-str` to the API, workers, and
scheduler whenever `env.STORE_BACKEND` is `postgres` or `dual`. The chart does
not create PostgreSQL. `dual` writes to both stores and is mainly useful for a
controlled migration; choose `postgres` for a fresh PostgreSQL deployment.

## Redis Sentinel

For Sentinel, leave `env.REDIS_HOST` empty and set the Sentinel addresses and
master name. List all reachable Sentinel endpoints, separated by commas. The
network range must allow both Sentinel and the elected Redis master addresses.

```yaml
redis:
  enabled: false
  sentinelAddrs: "sentinel-1.example.internal:26379,sentinel-2.example.internal:26379"
  sentinelMaster: mymaster
  sentinelAuth:
    enabled: true
  auth:
    enabled: true
networkPolicy:
  externalRedisCIDRs: ["10.10.0.0/24"]
  externalRedisPorts: [26379, 6379]
```

The `redis-sentinel-password` Secret key is required only when Sentinel itself
requires authentication. Set `redis.tls.enabled=true` if the Sentinel and Redis
endpoints both use TLS. Redis Cluster is not a supported chart mode: the queue
uses multi-key scripts that need a separate Cluster compatibility review.

## Verify and operate

After installation, check `/readyz` on each workload, submit and complete a
job, and run a controlled data-store failover drill. Confirm that the API,
workers, and scheduler reconnect and that the job ID appears once in the
expected store. Configure the managed services' monitoring, backups, and
retention separately. Use the [recovery runbook](RECOVERY.md) for the
application-level backup and isolated restore drill.

For operator SSO in the Helm deployment, follow the [identity-provider
setup](IDENTITY.md) and allow API egress to the provider's discovery, token,
and JWKS endpoints.
