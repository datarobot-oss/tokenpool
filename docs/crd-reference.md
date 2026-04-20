# CRD reference

All CRDs live in API group `tokens.datarobot.com`, version `v1alpha1`.

## TokenPool

| Field                         | Type              | Description                                                                 |
|-------------------------------|-------------------|-----------------------------------------------------------------------------|
| `spec.model`                  | string            | Model identifier exposed to clients via the gateway.                        |
| `spec.backendRef`             | BackendReference  | Reference to a local backend (`Deployment` or `DynamoGraphDeployment`).     |
| `spec.gateway`                | GatewayRef        | Route to an external provider via a hosted LLM gateway (mutually exclusive with `backendRef`). |
| `spec.capacity`               | StaticCapacity    | Required with `gateway`; declares provider rate limits as static capacity.  |
| `spec.autoscale`              | bool              | When true, the controller scales `backendRef` to match demand.              |
| `spec.minReplicas`            | int32             | Minimum backend replicas. `0` enables scale-to-zero.                        |
| `status.currentCapacity`      | Capacity          | Measured capacity published by the backend.                                 |
| `status.desiredCapacity`      | Capacity          | Capacity required to satisfy current entitlements.                          |
| `status.guaranteedCapacity`   | Capacity          | Sum of bound guaranteed baselines.                                          |
| `status.spotCapacity`         | Capacity          | Sum of bound spot baselines.                                                |
| `status.availableForSpot`     | Capacity          | `currentCapacity − guaranteedCapacity`.                                     |

## TokenEntitlement

| Field                         | Type                | Description                                                      |
|-------------------------------|---------------------|------------------------------------------------------------------|
| `spec.tenantId`               | string              | Logical tenant (used for billing and labeling).                  |
| `spec.poolRef.name`           | string              | The `TokenPool` to consume from.                                 |
| `spec.qos.serviceClass`       | enum                | `dedicated` / `guaranteed` / `elastic` / `spot`. Default `guaranteed`. |
| `spec.qos.sloTargetMs`        | int32               | P99 latency target in ms. Applied to `guaranteed` admission.     |
| `spec.resources.tokensPerSecond` | int32            | Baseline token throughput reservation.                           |
| `spec.resources.kvCacheGiB`   | int32               | Baseline KV cache reservation.                                   |
| `spec.resources.concurrency`  | int32               | Maximum concurrent requests enforced at the gateway.             |
| `spec.leaseInterval`          | LeaseInterval       | Time window for activation/expiration (both optional).           |
| `spec.leasePodRef`            | LeasePodReference   | Bind to an existing lease pod (implicit-entitlement pattern).    |

## InferenceWorkload

| Field                          | Type                  | Description                                                        |
|--------------------------------|-----------------------|--------------------------------------------------------------------|
| `spec.tokens[].name`           | string                | Logical name of the entitlement (used for lease clique + secret).  |
| `spec.tokens[].pool`           | string                | `TokenPool` to consume from.                                       |
| `spec.tokens[].apiKeyEnvVar`   | string                | Env var in which the API key is injected into every app container.|
| `spec.tokens[].tokensPerSecond`/`kvCacheGiB`/`concurrency` | int32 | Baseline; same semantics as on `TokenEntitlement`. |
| `spec.tokens[].serviceClass`   | enum                  | Defaults to `guaranteed`.                                          |
| `spec.tokens[].sloTargetMs`    | int32                 | Optional P99 latency target.                                       |
| `spec.workload.replicas`       | int32                 | Number of application pod replicas.                                |
| `spec.workload.containers`     | []corev1.Container    | Application containers.                                            |
| `spec.gatewayURL`              | string                | LiteLLM gateway URL. Defaults to `http://litellm-proxy:4000/v1`.  |

### Notes on enterprise fields

`serviceClass: elastic` and `serviceClass: dedicated` are accepted by the CRD schema so that
manifests written for the enterprise distribution remain valid on the community build. At
runtime, the community auth service treats `dedicated` and `elastic` as `guaranteed`, and rejects
any additional classes introduced by the enterprise distribution. This preserves manifest
portability without shipping enterprise behavior.
