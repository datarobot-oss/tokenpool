# tokenpool Helm chart

Umbrella chart for the community distribution. Installs the CRDs, controller
manager, community auth service, virtual-node provider, and LiteLLM config
manager.

## Requirements

- Kubernetes 1.28+
- Helm 3.14+
- (optional) A Redis instance if you run more than one replica of the auth
  service or controller

## Install

```bash
helm install tokenpool \
  oci://ghcr.io/datarobot-oss/charts/tokenpool \
  --version 0.1.0 \
  --namespace tokenpool-system \
  --create-namespace
```

Or from a local checkout:

```bash
helm install tokenpool ./charts/tokenpool \
  --namespace tokenpool-system \
  --create-namespace
```

## Subcharts

All subcharts are enabled by default. Disable any you don't need by setting
`<subchart>.enabled: false` (or `tokenpool-crds.install: false` for CRDs).

| Subchart                            | Purpose                                                                  |
|-------------------------------------|--------------------------------------------------------------------------|
| `tokenpool-crds`                    | `TokenPool`, `TokenEntitlement`, `InferenceWorkload` CRDs.               |
| `tokenpool-controller`              | Reconciles all three CRDs; drives backend autoscaling.                   |
| `tokenpool-auth-service`            | LiteLLM custom-auth gateway; enforces admission.                         |
| `tokenpool-virtual-node-provider`   | Publishes pool capacity as extended resources on a virtual node.         |
| `tokenpool-litellm-config-manager`  | Reconciles TokenPools into a LiteLLM `config.yaml` ConfigMap.            |

## Common overrides

```yaml
# values.yaml
global:
  imageRegistry: ghcr.io/datarobot-oss    # pull images from your registry

tokenpool-auth-service:
  replicaCount: 2
  redisURL: redis://redis.default.svc.cluster.local:6379/0

tokenpool-controller:
  replicaCount: 2
  redisURL: redis://redis.default.svc.cluster.local:6379/0
  leaderElect: true
```

```bash
helm install tokenpool ./charts/tokenpool -n tokenpool-system -f values.yaml
```

## CRD lifecycle

By default CRDs are installed via `templates/` (not the `crds/` directory) so
`helm upgrade` can evolve them. They are annotated with
`helm.sh/resource-policy: keep`, which prevents `helm uninstall` from
cascade-deleting existing custom resources. Disable retention with
`tokenpool-crds.keep: false`.

If you manage CRDs out-of-band (GitOps, platform team, etc.), disable chart
installation with:

```yaml
tokenpool-crds:
  install: false
```

## Upgrading to the enterprise distribution

The enterprise distribution swaps the community auth service binary for one
that enables the full priority formula, debt-based fair-share convergence,
entitlement groups, multi-model pools, and billing. The CRD schema is the same,
so manifests are portable. To migrate:

1. Point the auth service's `image.repository` at the enterprise image.
2. Overlay additional values under `tokenpool-auth-service` (priority
   sensitivities, service-class weights, billing config). The enterprise
   distribution ships its own `values.enterprise.yaml` to apply on top.

## What this chart does not include

- **Gateway** — the LiteLLM proxy is not templated here. See
  `examples/litellm-deployment.yaml` in the source repository.
- **PostgreSQL / Redis** — bring your own. A Kind-friendly Redis can be
  installed via Bitnami's chart: `helm install redis bitnami/redis`.
- **External Secrets / Secret Store CSI** — layer in via your preferred
  operator; values keys for `existingSecret` / annotations are provided on the
  relevant subcharts.
- **ServiceMonitor / PrometheusRule** — no assumption about which observability
  stack you run. `/metrics` is exposed on every component; wire it up yourself.
