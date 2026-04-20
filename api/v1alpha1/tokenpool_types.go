package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TokenPoolSpec defines the desired state of TokenPool
type TokenPoolSpec struct {
	// Model specifies the AI model to be served
	Model string `json:"model,omitempty"`

	// BackendRef references a Kubernetes backend resource (Deployment or DynamoGraphDeployment).
	// Mutually exclusive with Gateway.
	BackendRef BackendReference `json:"backendRef,omitempty"`

	// Gateway references an external model provider accessed via the DataRobot LLM Gateway.
	// When set, the pool routes requests to the gateway endpoint instead of a local backend.
	// Mutually exclusive with BackendRef.
	// +optional
	Gateway *GatewayRef `json:"gateway,omitempty"`

	// Capacity declares static capacity for pools without a scalable backend.
	// Required when Gateway is set. Represents provider rate limits, not measured hardware throughput.
	// +optional
	Capacity *StaticCapacity `json:"capacity,omitempty"`

	// Autoscale enables automatic scaling of the backend resource to match desired capacity
	// Only applies when BackendRef.Kind is "Deployment"
	// +kubebuilder:default=false
	Autoscale bool `json:"autoscale"`

	// MinReplicas specifies the minimum number of backend replicas.
	// When set to 0, enables scale-to-zero when there is no active demand.
	// When unset (nil), defaults to 1 for backward compatibility.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MinReplicas *int32 `json:"minReplicas,omitempty"`
}

// GatewayRef defines routing to an external model provider via the DataRobot LLM Gateway.
type GatewayRef struct {
	// Endpoint is the base URL of the DataRobot LLM Gateway.
	// Example: "https://app.datarobot.com/api/v2/genai/llmGateway"
	Endpoint string `json:"endpoint"`

	// SecretRef references the Kubernetes Secret containing the DataRobot API token.
	SecretRef SecretKeyRef `json:"secretRef"`

	// Providers lists the upstream provider routes for this model.
	// Each entry registers a separate LiteLLM deployment under the same model group,
	// enabling load-balanced routing across providers with heterogeneous rate limits.
	// When empty, a single deployment is registered using spec.model as the upstream model ID.
	// +optional
	Providers []ProviderRoute `json:"providers,omitempty"`
}

// ProviderRoute defines one upstream provider for a gateway-backed model.
type ProviderRoute struct {
	// Model is the provider-specific model ID as listed in the DR LLM Gateway catalog.
	// Example: "anthropic/claude-sonnet-4-6", "bedrock/anthropic.claude-sonnet-4-6"
	Model string `json:"model"`

	// TokensPerMinute is this provider's org-level token throughput limit.
	// Used by LiteLLM's usage-based router to distribute traffic proportionally.
	// +optional
	TokensPerMinute int32 `json:"tokensPerMinute,omitempty"`

	// RequestsPerMinute is this provider's org-level request rate limit.
	// +optional
	RequestsPerMinute int32 `json:"requestsPerMinute,omitempty"`
}

// SecretKeyRef references a key within a Kubernetes Secret.
type SecretKeyRef struct {
	// Name of the Secret
	Name string `json:"name"`
	// Key within the Secret
	Key string `json:"key"`
}

// StaticCapacity declares fixed capacity for a gateway-backed pool.
// KvCacheGiB is intentionally absent — it is not meaningful for third-party models.
type StaticCapacity struct {
	// TokensPerSecond is the aggregate token throughput available from the provider.
	// Represents the org-level rate limit, not per-request throughput.
	TokensPerSecond int32 `json:"tokensPerSecond"`

	// ConcurrencySlots is the maximum number of concurrent requests to the provider.
	ConcurrencySlots int32 `json:"concurrencySlots"`

	// DefaultSLOTargetMs is the expected P99 latency in milliseconds.
	// For third-party models this is a contractual/observed estimate, not a measured value.
	// +optional
	DefaultSLOTargetMs int32 `json:"defaultSLOTargetMs,omitempty"`
}

// BackendReference defines a reference to a backend resource
type BackendReference struct {
	// APIVersion of the referenced resource
	APIVersion string `json:"apiVersion,omitempty"`
	// Kind of the referenced resource
	Kind string `json:"kind,omitempty"`
	// Name of the referenced resource
	Name string `json:"name,omitempty"`
}

// Capacity defines capacity metrics for token processing
type Capacity struct {
	// TokensPerSecond defines the token processing rate
	TokensPerSecond int32 `json:"tokensPerSecond"`
	// KvCacheGiB defines the KV cache size in GiB
	KvCacheGiB int32 `json:"kvCacheGiB"`
	// ConcurrencySlots defines the number of concurrent request slots
	ConcurrencySlots int32 `json:"concurrencySlots"`
}

// TokenPoolStatus defines the observed state of TokenPool
type TokenPoolStatus struct {
	// DesiredCapacity reflects the capacity calculated from entitlement demand
	DesiredCapacity Capacity `json:"desiredCapacity"`

	// CurrentCapacity reflects the actual current capacity from the backend
	CurrentCapacity Capacity `json:"currentCapacity"`

	// GuaranteedCapacity is the sum of all bound guaranteed entitlement baselines.
	// This capacity is reserved and will not be throttled.
	GuaranteedCapacity Capacity `json:"guaranteedCapacity"`

	// SpotCapacity is the sum of all bound spot entitlement baselines.
	// This capacity is opportunistic and may be throttled under contention.
	SpotCapacity Capacity `json:"spotCapacity"`

	// AvailableForSpot is CurrentCapacity minus GuaranteedCapacity.
	// Represents headroom available for spot workloads.
	AvailableForSpot Capacity `json:"availableForSpot"`

	// DefaultSLOTargetMs is the default P99 latency target in milliseconds
	// for the pool, taken as the maximum across all ready backend replicas.
	// Individual entitlements may specify tighter SLO targets.
	DefaultSLOTargetMs int32 `json:"defaultSLOTargetMs"`

	// Shape describes the current deployment shape
	Shape Shape `json:"shape,omitempty"`
}

// Shape defines the deployment shape of the token pool
type Shape struct {
	// ComputedBy indicates what computed this shape
	ComputedBy string `json:"computedBy,omitempty"`
	// NumWorkers indicates the number of worker instances
	NumWorkers int32 `json:"numWorkers,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:resource:scope=Namespaced
//+kubebuilder:printcolumn:name="Type",type="string",JSONPath=".metadata.annotations.tokens\\.datarobot\\.com/pool-type",description="Pool type (local or external)"
//+kubebuilder:printcolumn:name="Model",type="string",JSONPath=".spec.model",description="The AI model served by this TokenPool"
//+kubebuilder:printcolumn:name="Tokens/Sec",type="integer",JSONPath=".status.currentCapacity.tokensPerSecond",description="Current tokens per second capacity"
//+kubebuilder:printcolumn:name="KV Cache",type="integer",JSONPath=".status.currentCapacity.kvCacheGiB",description="Current KV cache capacity in GiB"
//+kubebuilder:printcolumn:name="Concurrency",type="integer",JSONPath=".status.currentCapacity.concurrencySlots",description="Current concurrency slots"
//+kubebuilder:printcolumn:name="SLO (ms)",type="integer",JSONPath=".status.defaultSLOTargetMs",description="Default P99 latency target in ms"
//+kubebuilder:printcolumn:name="Autoscale",type="string",JSONPath=".spec.autoscale",description="Whether autoscaling is enabled",priority=1
//+kubebuilder:printcolumn:name="Backend",type="string",JSONPath=".spec.backendRef.name",description="Backend deployment reference"
//+kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// TokenPool is the Schema for the tokenpools API
type TokenPool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TokenPoolSpec   `json:"spec,omitempty"`
	Status TokenPoolStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// TokenPoolList contains a list of TokenPool
type TokenPoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TokenPool `json:"items"`
}

func init() {
	SchemeBuilder.Register(&TokenPool{}, &TokenPoolList{})
}