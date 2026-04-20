/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ServiceClass defines the service tier for an entitlement
// +kubebuilder:validation:Enum=dedicated;guaranteed;elastic;spot
type ServiceClass string

const (
	// ServiceClassDedicated provides reserved baseline capacity that is never reclaimed.
	// Can burst into idle capacity. Never throttled or shrunk.
	// Use for mission-critical, latency-sensitive production workloads.
	ServiceClassDedicated ServiceClass = "dedicated"

	// ServiceClassGuaranteed provides reserved baseline capacity that is never throttled.
	// Cannot burst above baseline (hard cap). Never shrunk or preempted.
	// Use for predictable costs and simplified scheduling.
	ServiceClassGuaranteed ServiceClass = "guaranteed"

	// ServiceClassElastic provides baseline guarantees over time via debt mechanism.
	// Can burst into idle capacity. May be shrunk below baseline during contention.
	// Accumulates debt when shrunk, which increases priority for fair-share recovery.
	ServiceClassElastic ServiceClass = "elastic"

	// ServiceClassSpot provides opportunistic capacity with no baseline guarantee.
	// Throttled first when protected classes need capacity.
	// In-flight requests complete, but new requests rejected during contention.
	ServiceClassSpot ServiceClass = "spot"
)

// QoSSpec defines quality of service parameters for an entitlement.
// These determine how the entitlement is prioritized and what guarantees it receives.
type QoSSpec struct {
	// ServiceClass specifies the service tier for this entitlement.
	// Determines priority, throttling behavior, and preemption rules.
	// +kubebuilder:default=guaranteed
	// +optional
	ServiceClass ServiceClass `json:"serviceClass,omitempty"`

	// SLOTargetMs specifies the P99 latency target in milliseconds.
	// Only tracked for guaranteed service class.
	// Used by the priority formula: tighter SLO = higher priority.
	// Default is 500ms for guaranteed class, not applied for spot.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=60000
	// +optional
	SLOTargetMs int32 `json:"sloTargetMs,omitempty"`
}

// EntitlementResources defines the resource allocation for an entitlement.
// All fields have defaults suitable for single-user testing with small models.
type EntitlementResources struct {
	// TokensPerSecond specifies the token processing rate baseline.
	// Default (100) supports 1-2 concurrent generations at ~50 tokens/sec each.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100000
	// +kubebuilder:default=100
	// +optional
	TokensPerSecond int32 `json:"tokensPerSecond,omitempty"`

	// KvCacheGiB specifies the KV cache allocation in GiB.
	// Default (2) supports 2-4 concurrent requests with 4K context on 8B model.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	// +kubebuilder:default=2
	// +optional
	KvCacheGiB int32 `json:"kvCacheGiB,omitempty"`

	// Concurrency specifies the maximum number of concurrent requests
	// allowed for this entitlement. Enforced by the auth service.
	// Default (4) is reasonable for interactive testing.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	// +kubebuilder:default=4
	// +optional
	Concurrency int32 `json:"concurrency,omitempty"`
}

// LeaseInterval defines the time window for an entitlement.
type LeaseInterval struct {
	// StartTime specifies when this entitlement becomes active.
	// If omitted, the entitlement is active immediately.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// EndTime specifies when this entitlement expires.
	// If omitted, the entitlement does not expire.
	// +optional
	EndTime *metav1.Time `json:"endTime,omitempty"`
}

// LeasePodReference defines a reference to an existing pod that serves as the lease.
// Used for the implicit entitlement pattern where the pod is created first.
type LeasePodReference struct {
	// Name of the pod that serves as the lease
	Name string `json:"name"`
}

// TokenEntitlementSpec defines the desired state of TokenEntitlement
type TokenEntitlementSpec struct {
	// TenantId identifies the tenant this entitlement belongs to
	TenantId string `json:"tenantId"`

	// PoolRef references the TokenPool to allocate capacity from
	PoolRef PoolReference `json:"poolRef"`

	// QoS specifies quality of service parameters: service class and SLO target.
	// These determine priority, throttling behavior, and performance expectations.
	// +optional
	QoS *QoSSpec `json:"qos,omitempty"`

	// Resources specifies the baseline resource allocation for this entitlement.
	// All fields have sensible defaults for single-user test scenarios.
	// +optional
	Resources *EntitlementResources `json:"resources,omitempty"`

	// LeaseInterval specifies the time window during which this entitlement is active.
	// If omitted, the entitlement is active immediately and does not expire.
	// +optional
	LeaseInterval *LeaseInterval `json:"leaseInterval,omitempty"`

	// LeasePodRef references an existing pod that serves as the lease.
	// If set, the controller will not create a new lease pod but will bind to
	// this existing pod. Used for the implicit entitlement pattern where
	// a lease pod with annotations triggers entitlement creation.
	// +optional
	LeasePodRef *LeasePodReference `json:"leasePodRef,omitempty"`
}

// PoolReference defines a reference to a TokenPool resource
type PoolReference struct {
	// Name of the TokenPool resource
	Name string `json:"name,omitempty"`
}

// RuntimeState contains runtime metrics synced from the auth service
type RuntimeState struct {
	// InFlight is the current number of in-flight requests for this entitlement
	// +optional
	InFlight int32 `json:"inFlight,omitempty"`

	// LastSyncTime is the last time runtime state was synced from Redis
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`
}

// TokenEntitlementStatus defines the observed state of TokenEntitlement
type TokenEntitlementStatus struct {
	// Phase indicates the current lifecycle phase of the entitlement
	Phase string `json:"phase,omitempty"`

	// LeasePod contains information about the pod serving this entitlement
	LeasePod *LeasePod `json:"leasePod,omitempty"`

	// APIKeySecretRef references the Secret containing the LiteLLM API key
	APIKeySecretRef *SecretReference `json:"apiKeySecretRef,omitempty"`

	// RuntimeState contains runtime metrics from the auth service
	// Synced periodically from Redis state
	// +optional
	RuntimeState *RuntimeState `json:"runtimeState,omitempty"`
}

// SecretReference defines a reference to a Secret
type SecretReference struct {
	// Name of the Secret
	Name string `json:"name,omitempty"`
	// Key in the Secret data
	Key string `json:"key,omitempty"`
}

// LeasePod defines information about a leased pod
type LeasePod struct {
	// Name of the leased pod
	Name string `json:"name,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:printcolumn:name="Tenant",type="string",JSONPath=".spec.tenantId",description="Tenant ID"
//+kubebuilder:printcolumn:name="Pool",type="string",JSONPath=".spec.poolRef.name",description="Referenced TokenPool"
//+kubebuilder:printcolumn:name="Class",type="string",JSONPath=".spec.qos.serviceClass",description="Service class"
//+kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase",description="Current entitlement phase"
//+kubebuilder:printcolumn:name="Tokens/Sec",type="integer",JSONPath=".spec.resources.tokensPerSecond",description="Allocated tokens per second"
//+kubebuilder:printcolumn:name="Concurrency",type="integer",JSONPath=".spec.resources.concurrency",description="Max concurrent requests"
//+kubebuilder:printcolumn:name="InFlight",type="integer",JSONPath=".status.runtimeState.inFlight",description="Current in-flight requests"
//+kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// TokenEntitlement is the Schema for the tokenentitlements API
type TokenEntitlement struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TokenEntitlementSpec   `json:"spec,omitempty"`
	Status TokenEntitlementStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// TokenEntitlementList contains a list of TokenEntitlement
type TokenEntitlementList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TokenEntitlement `json:"items"`
}

func init() {
	SchemeBuilder.Register(&TokenEntitlement{}, &TokenEntitlementList{})
}