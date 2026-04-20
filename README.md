# tokenpool

Inference capacity, scheduled like pods.

`tokenpool` introduces `TokenPool` and `TokenEntitlement` as Kubernetes-native abstractions for
managing LLM inference capacity. A pool represents a backend's measured serving capacity — tokens
per second, KV cache, concurrency slots — exposed through the scheduler as extended resources on a
virtual node. Entitlements reserve a slice of that capacity for a tenant and are enforced inline at
an auth gateway so that noisy neighbors cannot starve guaranteed workloads.

This repository is the open-source distribution. It ships the core abstractions, controllers,
virtual-node provider, LiteLLM gateway integration, a community auth service (guaranteed / spot
admission with concurrency limits), the `InferenceWorkload` CRD, Helm charts, a Kind-based local
development setup, and `kv-atlas` for GPU memory planning and benchmark-driven capacity annotation.

The advanced priority, debt-based fair-share, multi-model sleep/wake, SLO-aware autoscaling, and
billing capabilities described in the companion paper are delivered as a separate enterprise
distribution.

## Status

This repository is the **minimal working example** accompanying the paper
[_Efficient Resource Management in Multi-Tenant AI Inference Platforms_](https://arxiv.org/abs/2603.00356).
It exists to make the abstractions reproducible and the experimental results
re-runnable; it is **not intended to be production-ready**. APIs are
`v1alpha1`, operational concerns (upgrades, HA, observability, hardening) are
deliberately out of scope, and the advanced priority / debt / fair-share /
billing mechanisms from the paper live in a separate enterprise distribution.

## Quickstart (Kind)

```bash
make kind-up
make kind-tilt
kubectl apply -f examples/sample-tokenpool.yaml
kubectl apply -f examples/sample-entitlement.yaml
```

See [`docs/quickstart.md`](docs/quickstart.md) for a walk-through and
[`docs/concepts.md`](docs/concepts.md) for the mental model.

## Components

| Component                    | Path                        | Purpose                                                              |
|------------------------------|-----------------------------|----------------------------------------------------------------------|
| Controller manager           | `cmd/manager`, `internal/controller` | TokenPool, TokenEntitlement, InferenceWorkload reconciliation |
| Virtual node provider        | `virtual-node-provider`     | Exposes pool capacity as extended resources on a virtual node        |
| LiteLLM config manager       | `litellm-config-manager`    | Watches pools and registers models with LiteLLM                      |
| Auth service (community)     | `tokenpool-auth-service`    | Guaranteed / spot admission control; concurrency enforcement         |
| kv-atlas                     | `kv-atlas`                  | GPU memory planner and benchmark harness for generating annotations  |
| Helm charts                  | `charts`                    | Umbrella + subcharts for all components                              |

## Resources

- **TokenPool** — declares a backend's capacity and autoscale policy.
- **TokenEntitlement** — reserves capacity from a pool for a tenant, under a service class.
- **InferenceWorkload** — high-level abstraction that provisions a workload plus its entitlements
  in one resource (~15 lines of YAML vs. ~130 hand-rolled).

Full field reference: [`docs/crd-reference.md`](docs/crd-reference.md).

## License

Apache License 2.0. See [`LICENSE`](LICENSE).
