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

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	tokensv1alpha1 "github.com/datarobot-oss/tokenpool/api/v1alpha1"
)

func TestGetEntitlementResources(t *testing.T) {
	tests := []struct {
		name                   string
		entitlement            *tokensv1alpha1.TokenEntitlement
		wantTokensPerSecond    int32
		wantKvCacheGiB         int32
		wantConcurrency        int32
	}{
		{
			name: "nil resources returns defaults",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{},
			},
			wantTokensPerSecond: 100,
			wantKvCacheGiB:      2,
			wantConcurrency:     4,
		},
		{
			name: "empty resources returns defaults",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					Resources: &tokensv1alpha1.EntitlementResources{},
				},
			},
			wantTokensPerSecond: 100,
			wantKvCacheGiB:      2,
			wantConcurrency:     4,
		},
		{
			name: "explicit values override defaults",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 500,
						KvCacheGiB:      8,
						Concurrency:     16,
					},
				},
			},
			wantTokensPerSecond: 500,
			wantKvCacheGiB:      8,
			wantConcurrency:     16,
		},
		{
			name: "partial values use defaults for missing",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 200,
						// KvCacheGiB and Concurrency left as zero
					},
				},
			},
			wantTokensPerSecond: 200,
			wantKvCacheGiB:      2,
			wantConcurrency:     4,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotTPS, gotKV, gotConc := getEntitlementResources(tt.entitlement)
			if gotTPS != tt.wantTokensPerSecond {
				t.Errorf("tokensPerSecond = %d, want %d", gotTPS, tt.wantTokensPerSecond)
			}
			if gotKV != tt.wantKvCacheGiB {
				t.Errorf("kvCacheGiB = %d, want %d", gotKV, tt.wantKvCacheGiB)
			}
			if gotConc != tt.wantConcurrency {
				t.Errorf("concurrency = %d, want %d", gotConc, tt.wantConcurrency)
			}
		})
	}
}

func TestGetEntitlementServiceClass(t *testing.T) {
	tests := []struct {
		name        string
		entitlement *tokensv1alpha1.TokenEntitlement
		want        tokensv1alpha1.ServiceClass
	}{
		{
			name: "nil QoS returns guaranteed",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{},
			},
			want: tokensv1alpha1.ServiceClassGuaranteed,
		},
		{
			name: "empty service class returns guaranteed",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					QoS: &tokensv1alpha1.QoSSpec{},
				},
			},
			want: tokensv1alpha1.ServiceClassGuaranteed,
		},
		{
			name: "explicit guaranteed",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
					},
				},
			},
			want: tokensv1alpha1.ServiceClassGuaranteed,
		},
		{
			name: "spot service class",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassSpot,
					},
				},
			},
			want: tokensv1alpha1.ServiceClassSpot,
		},
		{
			name: "dedicated service class",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassDedicated,
					},
				},
			},
			want: tokensv1alpha1.ServiceClassDedicated,
		},
		{
			name: "elastic service class",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassElastic,
					},
				},
			},
			want: tokensv1alpha1.ServiceClassElastic,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getEntitlementServiceClass(tt.entitlement)
			if got != tt.want {
				t.Errorf("getEntitlementServiceClass() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsTokenEntitlementActive(t *testing.T) {
	r := &TokenPoolReconciler{}
	now := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		entitlement *tokensv1alpha1.TokenEntitlement
		want        bool
	}{
		{
			name: "no lease interval is always active",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{},
			},
			want: true,
		},
		{
			name: "empty lease interval is always active",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{},
				},
			},
			want: true,
		},
		{
			name: "before start time is not active",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						StartTime: &metav1.Time{Time: now.Add(time.Hour)},
					},
				},
			},
			want: false,
		},
		{
			name: "after end time is not active",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						EndTime: &metav1.Time{Time: now.Add(-time.Hour)},
					},
				},
			},
			want: false,
		},
		{
			name: "within time range is active",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						StartTime: &metav1.Time{Time: now.Add(-time.Hour)},
						EndTime:   &metav1.Time{Time: now.Add(time.Hour)},
					},
				},
			},
			want: true,
		},
		{
			name: "only start time specified and past",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						StartTime: &metav1.Time{Time: now.Add(-time.Hour)},
					},
				},
			},
			want: true,
		},
		{
			name: "only end time specified and future",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						EndTime: &metav1.Time{Time: now.Add(time.Hour)},
					},
				},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.isTokenEntitlementActive(tt.entitlement, now)
			if got != tt.want {
				t.Errorf("isTokenEntitlementActive() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCapacityEquals(t *testing.T) {
	tests := []struct {
		name string
		a    *tokensv1alpha1.Capacity
		b    *tokensv1alpha1.Capacity
		want bool
	}{
		{
			name: "both nil",
			a:    nil,
			b:    nil,
			want: true,
		},
		{
			name: "a nil b not nil",
			a:    nil,
			b:    &tokensv1alpha1.Capacity{},
			want: false,
		},
		{
			name: "a not nil b nil",
			a:    &tokensv1alpha1.Capacity{},
			b:    nil,
			want: false,
		},
		{
			name: "equal capacities",
			a:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 8, ConcurrencySlots: 4},
			b:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 8, ConcurrencySlots: 4},
			want: true,
		},
		{
			name: "different tokens per second",
			a:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 8, ConcurrencySlots: 4},
			b:    &tokensv1alpha1.Capacity{TokensPerSecond: 200, KvCacheGiB: 8, ConcurrencySlots: 4},
			want: false,
		},
		{
			name: "different kv cache",
			a:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 8, ConcurrencySlots: 4},
			b:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 16, ConcurrencySlots: 4},
			want: false,
		},
		{
			name: "different concurrency slots",
			a:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 8, ConcurrencySlots: 4},
			b:    &tokensv1alpha1.Capacity{TokensPerSecond: 100, KvCacheGiB: 8, ConcurrencySlots: 8},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := capacityEquals(tt.a, tt.b)
			if got != tt.want {
				t.Errorf("capacityEquals() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetPerReplicaCapacityFromAnnotations(t *testing.T) {
	tests := []struct {
		name        string
		deployment  *appsv1.Deployment
		want        *PerReplicaCapacity
		wantErr     bool
		errContains string
	}{
		{
			name: "all annotations present and valid",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "1000",
						AnnotationKvCacheGiB:         "16",
						AnnotationMaxConcurrency:     "32",
						AnnotationDefaultSLOTargetMs: "500",
					},
				},
			},
			want: &PerReplicaCapacity{
				TokensPerSecond:    1000,
				KvCacheGiB:         16,
				MaxConcurrency:     32,
				DefaultSLOTargetMs: 500,
			},
			wantErr: false,
		},
		{
			name: "missing all annotations",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
				},
			},
			wantErr:     true,
			errContains: "missing required annotations",
		},
		{
			name: "missing some annotations",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond: "1000",
						AnnotationKvCacheGiB:      "16",
					},
				},
			},
			wantErr:     true,
			errContains: "missing required annotations",
		},
		{
			name: "float annotation values are accepted and truncated",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "320",
						AnnotationKvCacheGiB:         "7.000000000000002",
						AnnotationMaxConcurrency:     "16",
						AnnotationDefaultSLOTargetMs: "1066",
					},
				},
			},
			want: &PerReplicaCapacity{
				TokensPerSecond:    320,
				KvCacheGiB:         7,
				MaxConcurrency:     16,
				DefaultSLOTargetMs: 1066,
			},
			wantErr: false,
		},
		{
			name: "float annotation with fractional part truncates toward zero",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "216.9",
						AnnotationKvCacheGiB:         "8.5",
						AnnotationMaxConcurrency:     "58.1",
						AnnotationDefaultSLOTargetMs: "500.7",
					},
				},
			},
			want: &PerReplicaCapacity{
				TokensPerSecond:    216,
				KvCacheGiB:         8,
				MaxConcurrency:     58,
				DefaultSLOTargetMs: 500,
			},
			wantErr: false,
		},
		{
			name: "invalid non-numeric value",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "not-a-number",
						AnnotationKvCacheGiB:         "16",
						AnnotationMaxConcurrency:     "32",
						AnnotationDefaultSLOTargetMs: "500",
					},
				},
			},
			wantErr:     true,
			errContains: "must be a valid number",
		},
		{
			name: "zero value not allowed",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "0",
						AnnotationKvCacheGiB:         "16",
						AnnotationMaxConcurrency:     "32",
						AnnotationDefaultSLOTargetMs: "500",
					},
				},
			},
			wantErr:     true,
			errContains: "must be a positive number",
		},
		{
			name: "negative value not allowed",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "-100",
						AnnotationKvCacheGiB:         "16",
						AnnotationMaxConcurrency:     "32",
						AnnotationDefaultSLOTargetMs: "500",
					},
				},
			},
			wantErr:     true,
			errContains: "must be a positive number",
		},
		{
			name: "float zero value not allowed",
			deployment: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: "default",
					Annotations: map[string]string{
						AnnotationTokensPerSecond:    "0.5",
						AnnotationKvCacheGiB:         "16",
						AnnotationMaxConcurrency:     "32",
						AnnotationDefaultSLOTargetMs: "500",
					},
				},
			},
			wantErr:     true,
			errContains: "must be a positive number",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getPerReplicaCapacityFromAnnotations(tt.deployment.Name, tt.deployment.Namespace, tt.deployment.GetAnnotations())
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.errContains)
					return
				}
				if tt.errContains != "" && !containsString(err.Error(), tt.errContains) {
					t.Errorf("error = %q, want containing %q", err.Error(), tt.errContains)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if got.TokensPerSecond != tt.want.TokensPerSecond {
				t.Errorf("TokensPerSecond = %d, want %d", got.TokensPerSecond, tt.want.TokensPerSecond)
			}
			if got.KvCacheGiB != tt.want.KvCacheGiB {
				t.Errorf("KvCacheGiB = %d, want %d", got.KvCacheGiB, tt.want.KvCacheGiB)
			}
			if got.MaxConcurrency != tt.want.MaxConcurrency {
				t.Errorf("MaxConcurrency = %d, want %d", got.MaxConcurrency, tt.want.MaxConcurrency)
			}
			if got.DefaultSLOTargetMs != tt.want.DefaultSLOTargetMs {
				t.Errorf("DefaultSLOTargetMs = %d, want %d", got.DefaultSLOTargetMs, tt.want.DefaultSLOTargetMs)
			}
		})
	}
}

func TestStatusEquals(t *testing.T) {
	tests := []struct {
		name string
		a    *tokensv1alpha1.TokenPoolStatus
		b    *tokensv1alpha1.TokenPoolStatus
		want bool
	}{
		{
			name: "both nil",
			a:    nil,
			b:    nil,
			want: true,
		},
		{
			name: "a nil b not nil",
			a:    nil,
			b:    &tokensv1alpha1.TokenPoolStatus{},
			want: false,
		},
		{
			name: "equal statuses",
			a: &tokensv1alpha1.TokenPoolStatus{
				CurrentCapacity:    tokensv1alpha1.Capacity{TokensPerSecond: 100},
				DesiredCapacity:    tokensv1alpha1.Capacity{TokensPerSecond: 200},
				GuaranteedCapacity: tokensv1alpha1.Capacity{TokensPerSecond: 80},
				SpotCapacity:       tokensv1alpha1.Capacity{TokensPerSecond: 20},
				AvailableForSpot:   tokensv1alpha1.Capacity{TokensPerSecond: 20},
				DefaultSLOTargetMs: 500,
				Shape:              tokensv1alpha1.Shape{ComputedBy: "test", NumWorkers: 2},
			},
			b: &tokensv1alpha1.TokenPoolStatus{
				CurrentCapacity:    tokensv1alpha1.Capacity{TokensPerSecond: 100},
				DesiredCapacity:    tokensv1alpha1.Capacity{TokensPerSecond: 200},
				GuaranteedCapacity: tokensv1alpha1.Capacity{TokensPerSecond: 80},
				SpotCapacity:       tokensv1alpha1.Capacity{TokensPerSecond: 20},
				AvailableForSpot:   tokensv1alpha1.Capacity{TokensPerSecond: 20},
				DefaultSLOTargetMs: 500,
				Shape:              tokensv1alpha1.Shape{ComputedBy: "test", NumWorkers: 2},
			},
			want: true,
		},
		{
			name: "different SLO target",
			a: &tokensv1alpha1.TokenPoolStatus{
				DefaultSLOTargetMs: 500,
			},
			b: &tokensv1alpha1.TokenPoolStatus{
				DefaultSLOTargetMs: 1000,
			},
			want: false,
		},
		{
			name: "different shape workers",
			a: &tokensv1alpha1.TokenPoolStatus{
				Shape: tokensv1alpha1.Shape{NumWorkers: 2},
			},
			b: &tokensv1alpha1.TokenPoolStatus{
				Shape: tokensv1alpha1.Shape{NumWorkers: 4},
			},
			want: false,
		},
		{
			name: "different shape computed by",
			a: &tokensv1alpha1.TokenPoolStatus{
				Shape: tokensv1alpha1.Shape{ComputedBy: "controller-a"},
			},
			b: &tokensv1alpha1.TokenPoolStatus{
				Shape: tokensv1alpha1.Shape{ComputedBy: "controller-b"},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := statusEquals(tt.a, tt.b)
			if got != tt.want {
				t.Errorf("statusEquals() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShouldAutoscale(t *testing.T) {
	r := &TokenPoolReconciler{}

	tests := []struct {
		name      string
		tokenPool *tokensv1alpha1.TokenPool
		want      bool
	}{
		{
			name: "autoscale disabled",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: false,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "Deployment",
						Name: "test",
					},
				},
			},
			want: false,
		},
		{
			name: "autoscale enabled with Deployment",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: true,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "Deployment",
						Name: "test",
					},
				},
			},
			want: true,
		},
		{
			name: "autoscale enabled but unsupported kind",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: true,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "StatefulSet",
						Name: "test",
					},
				},
			},
			want: false,
		},
		{
			name: "autoscale enabled but no backend name",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: true,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "Deployment",
						Name: "",
					},
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.shouldAutoscale(tt.tokenPool)
			if got != tt.want {
				t.Errorf("shouldAutoscale() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMissingAnnotationError(t *testing.T) {
	err := &MissingAnnotationError{
		ResourceName: "my-deployment",
		Namespace:    "my-namespace",
		MissingKeys:  []string{"key1", "key2"},
	}

	errStr := err.Error()
	if !containsString(errStr, "my-deployment") {
		t.Errorf("error should contain resource name")
	}
	if !containsString(errStr, "my-namespace") {
		t.Errorf("error should contain namespace")
	}
	if !containsString(errStr, "key1") {
		t.Errorf("error should contain missing key")
	}
}

func TestInvalidAnnotationError(t *testing.T) {
	err := &InvalidAnnotationError{
		ResourceName:  "my-deployment",
		Namespace:     "my-namespace",
		AnnotationKey: "my-key",
		Value:         "bad-value",
		Reason:        "must be positive",
	}

	errStr := err.Error()
	if !containsString(errStr, "my-deployment") {
		t.Errorf("error should contain deployment name")
	}
	if !containsString(errStr, "my-key") {
		t.Errorf("error should contain annotation key")
	}
	if !containsString(errStr, "bad-value") {
		t.Errorf("error should contain value")
	}
	if !containsString(errStr, "must be positive") {
		t.Errorf("error should contain reason")
	}
}

func int32Ptr(i int32) *int32 { return &i }

func TestGetEffectiveMinReplicas(t *testing.T) {
	tests := []struct {
		name      string
		tokenPool *tokensv1alpha1.TokenPool
		want      int32
	}{
		{
			name: "nil defaults to 1",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{},
			},
			want: 1,
		},
		{
			name: "explicit 0 for scale-to-zero",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					MinReplicas: int32Ptr(0),
				},
			},
			want: 0,
		},
		{
			name: "explicit 3",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					MinReplicas: int32Ptr(3),
				},
			},
			want: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getEffectiveMinReplicas(tt.tokenPool)
			if got != tt.want {
				t.Errorf("getEffectiveMinReplicas() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestComputeRequiredReplicas(t *testing.T) {
	// Backend capacity: 216 t/s, 8 GiB KV, 58 max concurrency
	perReplica := PerReplicaCapacity{
		TokensPerSecond: 216,
		KvCacheGiB:      8,
		MaxConcurrency:  58,
	}

	tests := []struct {
		name        string
		desired     tokensv1alpha1.Capacity
		perReplica  PerReplicaCapacity
		minReplicas int32
		want        int32
	}{
		{
			name:        "zero demand + minReplicas=0 → scale-to-zero",
			desired:     tokensv1alpha1.Capacity{},
			perReplica:  perReplica,
			minReplicas: 0,
			want:        0,
		},
		{
			name:        "zero demand + minReplicas=1 → backward compat",
			desired:     tokensv1alpha1.Capacity{},
			perReplica:  perReplica,
			minReplicas: 1,
			want:        1,
		},
		{
			name:        "500 t/s demand → 3 (ceil(500/216))",
			desired:     tokensv1alpha1.Capacity{TokensPerSecond: 500},
			perReplica:  perReplica,
			minReplicas: 1,
			want:        3,
		},
		{
			name:        "20 GiB KV demand → 3 (ceil(20/8))",
			desired:     tokensv1alpha1.Capacity{KvCacheGiB: 20},
			perReplica:  perReplica,
			minReplicas: 1,
			want:        3,
		},
		{
			name:        "120 concurrency demand → 3 (ceil(120/58))",
			desired:     tokensv1alpha1.Capacity{ConcurrencySlots: 120},
			perReplica:  perReplica,
			minReplicas: 1,
			want:        3,
		},
		{
			name: "80 t/s + 2 GiB + 120 concurrency → 3 (concurrency is binding)",
			desired: tokensv1alpha1.Capacity{
				TokensPerSecond:  80,
				KvCacheGiB:       2,
				ConcurrencySlots: 120,
			},
			perReplica:  perReplica,
			minReplicas: 1,
			want:        3,
		},
		{
			name: "80 t/s + 2 GiB + 4 concurrency + minReplicas=0 → 1",
			desired: tokensv1alpha1.Capacity{
				TokensPerSecond:  80,
				KvCacheGiB:       2,
				ConcurrencySlots: 4,
			},
			perReplica:  perReplica,
			minReplicas: 0,
			want:        1,
		},
		{
			name:        "30000 t/s → 100 (safety cap)",
			desired:     tokensv1alpha1.Capacity{TokensPerSecond: 30000},
			perReplica:  perReplica,
			minReplicas: 1,
			want:        100,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computeRequiredReplicas(tt.desired, tt.perReplica, tt.minReplicas)
			if got != tt.want {
				t.Errorf("computeRequiredReplicas() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestFindWorkerServiceName(t *testing.T) {
	tests := []struct {
		name       string
		dgd        *unstructured.Unstructured
		wantName   string
		wantErr    bool
		errContain string
	}{
		{
			name: "finds worker service",
			dgd: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"spec": map[string]interface{}{
						"services": map[string]interface{}{
							"Frontend": map[string]interface{}{
								"componentType": "frontend",
							},
							"VllmWorker": map[string]interface{}{
								"componentType": "worker",
							},
						},
					},
				},
			},
			wantName: "VllmWorker",
		},
		{
			name: "no worker service",
			dgd: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"spec": map[string]interface{}{
						"services": map[string]interface{}{
							"Frontend": map[string]interface{}{
								"componentType": "frontend",
							},
						},
					},
				},
			},
			wantErr:    true,
			errContain: "no service with componentType",
		},
		{
			name: "no services field",
			dgd: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"spec": map[string]interface{}{},
				},
			},
			wantErr:    true,
			errContain: "no spec.services",
		},
		{
			name: "empty services",
			dgd: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"spec": map[string]interface{}{
						"services": map[string]interface{}{},
					},
				},
			},
			wantErr:    true,
			errContain: "no service with componentType",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := findWorkerServiceName(tt.dgd)
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.errContain)
				} else if !containsString(err.Error(), tt.errContain) {
					t.Errorf("error = %q, want containing %q", err.Error(), tt.errContain)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if got != tt.wantName {
				t.Errorf("findWorkerServiceName() = %q, want %q", got, tt.wantName)
			}
		})
	}
}

func TestShouldAutoscaleDGD(t *testing.T) {
	r := &TokenPoolReconciler{}

	tests := []struct {
		name      string
		tokenPool *tokensv1alpha1.TokenPool
		want      bool
	}{
		{
			name: "DynamoGraphDeployment with autoscale enabled",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: true,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "DynamoGraphDeployment",
						Name: "my-dgd",
					},
				},
			},
			want: true,
		},
		{
			name: "DynamoGraphDeployment with autoscale disabled",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: false,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "DynamoGraphDeployment",
						Name: "my-dgd",
					},
				},
			},
			want: false,
		},
		{
			name: "unsupported kind",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: true,
					BackendRef: tokensv1alpha1.BackendReference{
						Kind: "StatefulSet",
						Name: "my-sts",
					},
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.shouldAutoscale(tt.tokenPool)
			if got != tt.want {
				t.Errorf("shouldAutoscale() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetPerReplicaCapacityFromAnnotationsGeneric(t *testing.T) {
	tests := []struct {
		name        string
		resName     string
		namespace   string
		annotations map[string]string
		want        *PerReplicaCapacity
		wantErr     bool
		errContains string
	}{
		{
			name:      "valid annotations",
			resName:   "my-dgd",
			namespace: "default",
			annotations: map[string]string{
				AnnotationTokensPerSecond:    "216",
				AnnotationKvCacheGiB:         "78",
				AnnotationMaxConcurrency:     "39",
				AnnotationDefaultSLOTargetMs: "500",
			},
			want: &PerReplicaCapacity{
				TokensPerSecond:    216,
				KvCacheGiB:         78,
				MaxConcurrency:     39,
				DefaultSLOTargetMs: 500,
			},
		},
		{
			name:        "nil annotations",
			resName:     "my-dgd",
			namespace:   "default",
			annotations: nil,
			wantErr:     true,
			errContains: "missing required annotations",
		},
		{
			name:      "partial annotations",
			resName:   "my-dgd",
			namespace: "default",
			annotations: map[string]string{
				AnnotationTokensPerSecond: "216",
			},
			wantErr:     true,
			errContains: "missing required annotations",
		},
		{
			name:      "error message contains resource name",
			resName:   "qwen3-8b-backend",
			namespace: "token-factory",
			annotations: map[string]string{
				AnnotationTokensPerSecond: "216",
			},
			wantErr:     true,
			errContains: "qwen3-8b-backend",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getPerReplicaCapacityFromAnnotations(tt.resName, tt.namespace, tt.annotations)
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.errContains)
					return
				}
				if tt.errContains != "" && !containsString(err.Error(), tt.errContains) {
					t.Errorf("error = %q, want containing %q", err.Error(), tt.errContains)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if *got != *tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func testContext() context.Context {
	return logr.NewContext(context.Background(), logr.Discard())
}

func TestDetermineAggregatedCapacityGatewayPool(t *testing.T) {
	r := &TokenPoolReconciler{}
	ctx := testContext()

	tests := []struct {
		name               string
		tokenPool          *tokensv1alpha1.TokenPool
		wantTPS            int32
		wantKV             int32
		wantConc           int32
		wantSLO            int32
		wantErr            bool
		wantErrContains    string
	}{
		{
			name: "external pool with capacity returns static values",
			tokenPool: &tokensv1alpha1.TokenPool{
				ObjectMeta: metav1.ObjectMeta{Name: "gpt-4o"},
				Spec: tokensv1alpha1.TokenPoolSpec{
					Gateway: &tokensv1alpha1.GatewayRef{
						Endpoint: "https://app.datarobot.com/api/v2/genai/llmGateway",
						SecretRef: tokensv1alpha1.SecretKeyRef{Name: "dr-api-token", Key: "token"},
					},
					Capacity: &tokensv1alpha1.StaticCapacity{
						TokensPerSecond:  10000,
						ConcurrencySlots: 500,
						DefaultSLOTargetMs: 3000,
					},
				},
			},
			wantTPS:  10000,
			wantKV:   0,
			wantConc: 500,
			wantSLO:  3000,
		},
		{
			name: "external pool with capacity has kvCacheGiB=0",
			tokenPool: &tokensv1alpha1.TokenPool{
				ObjectMeta: metav1.ObjectMeta{Name: "claude-sonnet"},
				Spec: tokensv1alpha1.TokenPoolSpec{
					Gateway: &tokensv1alpha1.GatewayRef{
						Endpoint: "https://app.datarobot.com/api/v2/genai/llmGateway",
						SecretRef: tokensv1alpha1.SecretKeyRef{Name: "dr-api-token", Key: "token"},
					},
					Capacity: &tokensv1alpha1.StaticCapacity{
						TokensPerSecond:  4000,
						ConcurrencySlots: 200,
					},
				},
			},
			wantTPS:  4000,
			wantKV:   0,
			wantConc: 200,
			wantSLO:  0,
		},
		{
			name: "external pool without capacity returns error",
			tokenPool: &tokensv1alpha1.TokenPool{
				ObjectMeta: metav1.ObjectMeta{Name: "broken-pool"},
				Spec: tokensv1alpha1.TokenPoolSpec{
					Gateway: &tokensv1alpha1.GatewayRef{
						Endpoint: "https://app.datarobot.com/api/v2/genai/llmGateway",
						SecretRef: tokensv1alpha1.SecretKeyRef{Name: "dr-api-token", Key: "token"},
					},
				},
			},
			wantErr:         true,
			wantErrContains: "missing required spec.capacity",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.determineAggregatedCapacity(ctx, tt.tokenPool)
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.wantErrContains)
				} else if !containsString(err.Error(), tt.wantErrContains) {
					t.Errorf("error = %q, want containing %q", err.Error(), tt.wantErrContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Capacity.TokensPerSecond != tt.wantTPS {
				t.Errorf("TokensPerSecond = %d, want %d", got.Capacity.TokensPerSecond, tt.wantTPS)
			}
			if got.Capacity.KvCacheGiB != tt.wantKV {
				t.Errorf("KvCacheGiB = %d, want %d", got.Capacity.KvCacheGiB, tt.wantKV)
			}
			if got.Capacity.ConcurrencySlots != tt.wantConc {
				t.Errorf("ConcurrencySlots = %d, want %d", got.Capacity.ConcurrencySlots, tt.wantConc)
			}
			if got.DefaultSLOTargetMs != tt.wantSLO {
				t.Errorf("DefaultSLOTargetMs = %d, want %d", got.DefaultSLOTargetMs, tt.wantSLO)
			}
		})
	}
}

func TestCalculateShapeGatewayPool(t *testing.T) {
	r := &TokenPoolReconciler{}
	ctx := testContext()

	tokenPool := &tokensv1alpha1.TokenPool{
		ObjectMeta: metav1.ObjectMeta{Name: "gpt-4o"},
		Spec: tokensv1alpha1.TokenPoolSpec{
			Gateway: &tokensv1alpha1.GatewayRef{
				Endpoint: "https://app.datarobot.com/api/v2/genai/llmGateway",
				SecretRef: tokensv1alpha1.SecretKeyRef{Name: "dr-api-token", Key: "token"},
			},
			Capacity: &tokensv1alpha1.StaticCapacity{
				TokensPerSecond:  10000,
				ConcurrencySlots: 500,
			},
		},
	}

	shape, err := r.calculateShape(ctx, tokenPool)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if shape.ComputedBy != "static" {
		t.Errorf("ComputedBy = %q, want %q", shape.ComputedBy, "static")
	}
	if shape.NumWorkers != 0 {
		t.Errorf("NumWorkers = %d, want 0", shape.NumWorkers)
	}
}

func TestShouldAutoscaleGatewayPool(t *testing.T) {
	r := &TokenPoolReconciler{}

	tests := []struct {
		name      string
		tokenPool *tokensv1alpha1.TokenPool
		want      bool
	}{
		{
			name: "external pool with autoscale true returns false",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: true,
					Gateway: &tokensv1alpha1.GatewayRef{
						Endpoint: "https://app.datarobot.com/api/v2/genai/llmGateway",
						SecretRef: tokensv1alpha1.SecretKeyRef{
							Name: "dr-api-token",
							Key:  "token",
						},
					},
				},
			},
			want: false,
		},
		{
			name: "external pool with autoscale false returns false",
			tokenPool: &tokensv1alpha1.TokenPool{
				Spec: tokensv1alpha1.TokenPoolSpec{
					Autoscale: false,
					Gateway: &tokensv1alpha1.GatewayRef{
						Endpoint: "https://app.datarobot.com/api/v2/genai/llmGateway",
						SecretRef: tokensv1alpha1.SecretKeyRef{
							Name: "dr-api-token",
							Key:  "token",
						},
					},
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.shouldAutoscale(tt.tokenPool)
			if got != tt.want {
				t.Errorf("shouldAutoscale() = %v, want %v", got, tt.want)
			}
		})
	}
}

// containsString is a helper to check if a string contains a substring
func containsString(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsStringHelper(s, substr))
}

func containsStringHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
