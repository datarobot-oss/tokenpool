# Concepts

## Why token pools

Inference capacity does not fit the request/limit model. A GPU can serve a short prompt at high
throughput and stall for seconds on a long one, and the "resource" that gates admission is not
CPU or memory but tokens-per-second, KV cache bytes, and concurrent request slots. `tokenpool`
models those directly and makes them schedulable.

## TokenPool

A `TokenPool` declares the capacity provided by a backend (a `Deployment`, a
`DynamoGraphDeployment`, or an external gateway). The pool's status reports:

- **`currentCapacity`** — measured capacity published by the backend via annotations.
- **`desiredCapacity`** — the sum of baseline entitlements plus autoscaling headroom.
- **`guaranteedCapacity` / `spotCapacity`** — capacity claimed by each service class.

The controller scales the backing `Deployment` up or down to converge `currentCapacity` on
`desiredCapacity`. Scale-to-zero is supported when no entitlements are active.

## Virtual node

For each `TokenPool`, the virtual-node-provider publishes a virtual Kubernetes node that exposes
the pool's capacity as extended resources: `tokens-per-second`, `kv-cache-gib`,
`concurrency-slots`. Lease pods request these resources and schedule onto the virtual node, which
is how admission control reuses the standard scheduler instead of introducing a bespoke one.

## TokenEntitlement

A `TokenEntitlement` reserves a slice of a pool's capacity for a tenant:

```yaml
apiVersion: tokens.datarobot.com/v1alpha1
kind: TokenEntitlement
metadata:
  name: team-a
spec:
  tenantId: team-a
  poolRef: { name: qwen3-8b }
  qos:        { serviceClass: guaranteed, sloTargetMs: 500 }
  resources:  { tokensPerSecond: 200, kvCacheGiB: 4, concurrency: 4 }
```

On admission, the controller creates a lease pod whose resource requests match the declared
baseline and binds it to the virtual node. The scheduler refuses the lease if the pool cannot
satisfy the request, which is how over-subscription is prevented.

The community auth service then enforces the per-entitlement concurrency limit on the gateway
hot path.

## Service classes

The CRDs define four classes (`dedicated`, `guaranteed`, `elastic`, `spot`). The community auth
service implements two admission behaviors:

- **Reserved** (`dedicated`, `guaranteed`) — lease pod holds capacity; requests never throttled
  while under the configured concurrency limit.
- **Best-effort** (`spot`, and `elastic` in the community build) — no reservation; requests are
  throttled with `HTTP 429` when reserved workloads saturate the pool.

Full priority-weighted fairness, SLO-aware admission, and debt-based fair-share convergence are
enterprise features.

## InferenceWorkload

`InferenceWorkload` is a convenience CRD that provisions an application deployment together with
its entitlements. It expands to a `PodCliqueSet` under the hood. Use it when you want a single
~15-line manifest instead of hand-assembling lease cliques.
