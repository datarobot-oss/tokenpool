# Quickstart

This walks through bringing up `tokenpool` against a local Kind cluster and deploying a sample
pool backed by a mock vLLM server. No GPU is required.

## Prerequisites

- Docker
- [`kind`](https://kind.sigs.k8s.io/) v0.23+
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/)
- [`helm`](https://helm.sh/) v3.14+
- [`tilt`](https://tilt.dev/) v0.33+
- Go 1.24+ (only if you plan to rebuild binaries locally)

## 1. Cluster

```bash
make kind-up
```

This provisions a single-node Kind cluster named `tokenpool` with the port mappings required by
the LiteLLM proxy and auth service.

## 2. Install the operator and supporting components

```bash
make kind-tilt
```

Tilt builds the controller, virtual-node-provider, LiteLLM config manager, and auth service
images against your local code, installs the Helm charts, and port-forwards the gateway to
`localhost:4000`. Wait for all resources to be green in the Tilt UI.

## 3. Create a pool and an entitlement

```bash
kubectl apply -f examples/sample-tokenpool.yaml
kubectl apply -f examples/sample-entitlement.yaml
```

Check status:

```bash
kubectl get tokenpools
kubectl get tokenentitlements
```

The entitlement should transition to `Bound` once the lease pod schedules on the virtual node.

## 4. Send a request

Retrieve the generated API key:

```bash
API_KEY=$(kubectl get secret sample-entitlement-api-key -o jsonpath='{.data.key}' | base64 -d)
curl http://localhost:4000/v1/chat/completions \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3-8b","messages":[{"role":"user","content":"hello"}]}'
```

## Cleaning up

```bash
make kind-down
```
