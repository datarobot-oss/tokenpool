# tokenpool-auth-service (community)

Admission control for `TokenPool` traffic. Sits in front of a LiteLLM gateway
as a custom-auth hook and decides whether to admit each request against the
entitlement's per-tenant concurrency limit and the pool's measured capacity.

## Admission model

Two classes are honored:

- **Guaranteed.** Reserved capacity. Admitted up to the entitlement's
  `spec.resources.concurrency`. The pool's capacity is not re-checked on the
  hot path because the lease pod already reserved its share via the virtual
  node.
- **Spot.** Opportunistic. Admitted only while `guaranteed + spot in-flight <
  pool CurrentConcurrency`, and only up to the entitlement's per-entitlement
  limit. Throttled with HTTP 429 + `Retry-After` otherwise.

The CRD schema ships four values (`dedicated`, `guaranteed`, `elastic`,
`spot`). The community service normalizes `dedicated` and `elastic` to
`guaranteed` and `preemptible` to `spot`. This keeps manifests portable across
community and enterprise distributions at the cost of dropping enterprise
semantics (dedicated's burst-above-baseline, elastic's debt-driven shrinkage).

## HTTP surface

| Method | Path        | Purpose                                                        |
|--------|-------------|----------------------------------------------------------------|
| POST   | `/auth`     | Admission decision (LiteLLM custom-auth hook).                 |
| POST   | `/complete` | Completion callback (LiteLLM `GenericAPILogger` payload).      |
| GET    | `/health`   | Liveness.                                                      |
| GET    | `/readyz`   | Readiness.                                                     |
| GET    | `/metrics`  | Prometheus scrape target.                                      |

`/auth` returns `200` on admit, `429` on concurrency or pool saturation,
`403` for unbound entitlements, `404` for missing ones, and `503` when the
counter store is unavailable. The response body always includes a `reason`
field so clients can surface precise error messages.

## Counter store

The service ships with two stores:

- **In-memory** (default). Sufficient for single-replica deployments.
- **Redis** (`REDIS_URL` set). An atomic Lua script enforces per-entitlement
  and per-pool limits across replicas. Per-request metadata is persisted in
  Redis with a one-hour TTL so completions decrement the right counters even
  after a client reconnect.

## Configuration

| Env var                       | Default     | Notes                                                           |
|-------------------------------|-------------|-----------------------------------------------------------------|
| `LISTEN_ADDR`                 | `:8080`     |                                                                 |
| `REDIS_URL`                   | *(empty)*   | Enables the Redis store when set.                               |
| `KUBECONFIG_PATH`             | *(empty)*   | Used when in-cluster config is unavailable.                     |
| `WATCH_NAMESPACE`             | *(empty)*   | Restrict the TokenEntitlement watch. Empty = all namespaces.    |
| `DEFAULT_CONCURRENCY`         | `4`         | Applied when `spec.resources.concurrency` is omitted.           |
| `MAX_AUTH_LATENCY_MS`         | `100`       | Logs a warning when admission exceeds the budget.               |
| `SPOT_RETRY_AFTER`            | `1s`        | `Retry-After` returned with 429 responses.                      |
| `API_KEY_BINDING_TTL`         | `24h`       | TTL on the `api_key_hash → entitlement_id` fallback mapping.    |

## Build and test

```bash
make build                 # from the repo root
go test ./tokenpool-auth-service/...
```

Or directly:

```bash
cd tokenpool-auth-service
go build .
go test .
```
