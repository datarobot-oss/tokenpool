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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// InferenceTokenSpec defines a token entitlement for an InferenceWorkload.
// Each entry creates a lease clique that reserves capacity on the specified pool.
type InferenceTokenSpec struct {
	// Name is the identifier for this token entitlement.
	// Used to name the lease clique and reference the secret.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Pool is the name of the TokenPool to consume from.
	// +kubebuilder:validation:Required
	Pool string `json:"pool"`

	// APIKeyEnvVar is the environment variable name for the API key.
	// The API key secret will be injected as this env var in all app containers.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	APIKeyEnvVar string `json:"apiKeyEnvVar"`

	// TokensPerSecond specifies the token processing rate baseline.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100000
	// +kubebuilder:default=100
	// +optional
	TokensPerSecond int32 `json:"tokensPerSecond,omitempty"`

	// KvCacheGiB specifies the KV cache allocation in GiB.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	// +kubebuilder:default=2
	// +optional
	KvCacheGiB int32 `json:"kvCacheGiB,omitempty"`

	// Concurrency specifies the maximum concurrent requests.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	// +kubebuilder:default=4
	// +optional
	Concurrency int32 `json:"concurrency,omitempty"`

	// ServiceClass specifies the service tier (guaranteed or spot).
	// +kubebuilder:default=guaranteed
	// +optional
	ServiceClass ServiceClass `json:"serviceClass,omitempty"`

	// SLOTargetMs specifies the P99 latency target in milliseconds.
	// Only applies to guaranteed service class.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=60000
	// +optional
	SLOTargetMs int32 `json:"sloTargetMs,omitempty"`

	// TenantId overrides the default tenant ID (namespace name).
	// +optional
	TenantId string `json:"tenantId,omitempty"`
}

// WorkloadSpec defines the application workload configuration.
type WorkloadSpec struct {
	// Replicas is the number of app pod replicas.
	// Each replica gets its own token entitlements (one lease pod per token per replica).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=1
	// +optional
	Replicas int32 `json:"replicas,omitempty"`

	// Containers defines the app containers.
	// API key env vars from tokens are automatically injected.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Containers []corev1.Container `json:"containers"`

	// Volumes defines volumes to mount in the app pods.
	// +optional
	Volumes []corev1.Volume `json:"volumes,omitempty"`

	// ServiceAccountName for the app pods.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`

	// NodeSelector for the app pods (not lease pods).
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// Tolerations for the app pods (not lease pods).
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// ImagePullSecrets for the app pods.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
}

// InferenceWorkloadSpec defines the desired state of InferenceWorkload.
type InferenceWorkloadSpec struct {
	// Tokens defines the token entitlements for this workload.
	// Each entry creates a lease clique that reserves capacity.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Tokens []InferenceTokenSpec `json:"tokens"`

	// Workload defines the application workload configuration.
	// +kubebuilder:validation:Required
	Workload WorkloadSpec `json:"workload"`

	// GatewayURL is the URL of the LiteLLM gateway.
	// Injected as TOKEN_FACTORY_GATEWAY_URL env var.
	// +kubebuilder:default="http://litellm-proxy:4000/v1"
	// +optional
	GatewayURL string `json:"gatewayURL,omitempty"`
}

// InferenceTokenStatus represents the status of a single token entitlement.
type InferenceTokenStatus struct {
	// Name matches the token name from spec.
	Name string `json:"name"`

	// Phase is the current phase of the entitlement.
	// +kubebuilder:validation:Enum=Pending;Bound;Failed
	Phase string `json:"phase"`

	// SecretName is the name of the secret containing the API key.
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// Message provides additional information about the current phase.
	// +optional
	Message string `json:"message,omitempty"`
}

// InferenceWorkloadStatus defines the observed state of InferenceWorkload.
type InferenceWorkloadStatus struct {
	// Phase is the overall phase of the InferenceWorkload.
	// +kubebuilder:validation:Enum=Pending;Running;Failed
	// +optional
	Phase string `json:"phase,omitempty"`

	// Replicas is the total number of replicas.
	// +optional
	Replicas int32 `json:"replicas,omitempty"`

	// ReadyReplicas is the number of ready replicas.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Entitlements shows the status of each token entitlement.
	// +optional
	Entitlements []InferenceTokenStatus `json:"entitlements,omitempty"`

	// PodCliqueSetName is the name of the generated PodCliqueSet.
	// +optional
	PodCliqueSetName string `json:"podCliqueSetName,omitempty"`

	// Conditions represent the latest available observations.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:resource:shortName=iw
//+kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase"
//+kubebuilder:printcolumn:name="Replicas",type="integer",JSONPath=".status.replicas"
//+kubebuilder:printcolumn:name="Ready",type="integer",JSONPath=".status.readyReplicas"
//+kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// InferenceWorkload is the Schema for the inferenceworkloads API.
// It provides a simplified way to deploy token-consuming applications,
// automatically generating PodCliqueSets with lease cliques for token entitlements.
type InferenceWorkload struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InferenceWorkloadSpec   `json:"spec,omitempty"`
	Status InferenceWorkloadStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// InferenceWorkloadList contains a list of InferenceWorkload.
type InferenceWorkloadList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []InferenceWorkload `json:"items"`
}

func init() {
	SchemeBuilder.Register(&InferenceWorkload{}, &InferenceWorkloadList{})
}
