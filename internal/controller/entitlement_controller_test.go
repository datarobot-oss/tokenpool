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
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	tokensv1alpha1 "github.com/datarobot-oss/tokenpool/api/v1alpha1"
)

func TestIsInTimeRange(t *testing.T) {
	r := &EntitlementReconciler{}
	now := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		entitlement *tokensv1alpha1.TokenEntitlement
		want        bool
	}{
		{
			name: "no lease interval is always in range",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{},
			},
			want: true,
		},
		{
			name: "empty lease interval is always in range",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{},
				},
			},
			want: true,
		},
		{
			name: "before start time is not in range",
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
			name: "after end time is not in range",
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
			name: "within time range",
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
			name: "exactly at start time is in range",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						StartTime: &metav1.Time{Time: now},
						EndTime:   &metav1.Time{Time: now.Add(time.Hour)},
					},
				},
			},
			want: true,
		},
		{
			name: "exactly at end time is in range",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					LeaseInterval: &tokensv1alpha1.LeaseInterval{
						StartTime: &metav1.Time{Time: now.Add(-time.Hour)},
						EndTime:   &metav1.Time{Time: now},
					},
				},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.isInTimeRange(tt.entitlement, now)
			if got != tt.want {
				t.Errorf("isInTimeRange() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBuildEntitlementFromPod(t *testing.T) {
	r := &EntitlementReconciler{}

	tests := []struct {
		name            string
		pod             *corev1.Pod
		entitlementName string
		tenantID        string
		poolName        string
		wantServiceClass tokensv1alpha1.ServiceClass
		wantTPS         int32
		wantKV          int32
		wantConc        int32
	}{
		{
			name: "basic pod with no annotations or resources",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
			wantTPS:          0,
			wantKV:           0,
			wantConc:         0,
		},
		{
			name: "pod with spot service class annotation",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						ServiceClassAnnotation: "spot",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassSpot,
		},
		{
			name: "pod with dedicated service class annotation",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						ServiceClassAnnotation: "dedicated",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassDedicated,
		},
		{
			name: "pod with elastic service class annotation",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						ServiceClassAnnotation: "elastic",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassElastic,
		},
		{
			name: "pod with guaranteed service class annotation",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						ServiceClassAnnotation: "guaranteed",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
		},
		{
			name: "pod with unknown service class defaults to guaranteed",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						ServiceClassAnnotation: "unknown-class",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
		},
		{
			name: "pod with resource annotations",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						TokensPerSecondAnnotation: "500",
						KvCacheGiBAnnotation:      "8",
						ConcurrencyAnnotation:     "16",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "main"},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
			wantTPS:          500,
			wantKV:           8,
			wantConc:         16,
		},
		{
			name: "pod with container resource requests",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: "main",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									TokensPerSecondResource:  resource.MustParse("200"),
									KvCacheGiBResource:       resource.MustParse("4"),
									ConcurrencySlotsResource: resource.MustParse("8"),
								},
							},
						},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
			wantTPS:          200,
			wantKV:           4,
			wantConc:         8,
		},
		{
			name: "annotations override container resources",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pod",
					Namespace: "default",
					Annotations: map[string]string{
						TokensPerSecondAnnotation: "500",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: "main",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									TokensPerSecondResource: resource.MustParse("200"),
									KvCacheGiBResource:      resource.MustParse("4"),
								},
							},
						},
					},
				},
			},
			entitlementName:  "test-entitlement",
			tenantID:         "tenant-1",
			poolName:         "pool-1",
			wantServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
			wantTPS:          500, // annotation wins
			wantKV:           4,   // from container resources
			wantConc:         0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.buildEntitlementFromPod(tt.pod, tt.entitlementName, tt.tenantID, tt.poolName)

			if got.Name != tt.entitlementName {
				t.Errorf("Name = %q, want %q", got.Name, tt.entitlementName)
			}
			if got.Namespace != tt.pod.Namespace {
				t.Errorf("Namespace = %q, want %q", got.Namespace, tt.pod.Namespace)
			}
			if got.Spec.TenantId != tt.tenantID {
				t.Errorf("TenantId = %q, want %q", got.Spec.TenantId, tt.tenantID)
			}
			if got.Spec.PoolRef.Name != tt.poolName {
				t.Errorf("PoolRef.Name = %q, want %q", got.Spec.PoolRef.Name, tt.poolName)
			}
			if got.Spec.LeasePodRef == nil || got.Spec.LeasePodRef.Name != tt.pod.Name {
				t.Errorf("LeasePodRef.Name = %v, want %q", got.Spec.LeasePodRef, tt.pod.Name)
			}
			if got.Spec.QoS == nil || got.Spec.QoS.ServiceClass != tt.wantServiceClass {
				gotClass := tokensv1alpha1.ServiceClass("")
				if got.Spec.QoS != nil {
					gotClass = got.Spec.QoS.ServiceClass
				}
				t.Errorf("ServiceClass = %q, want %q", gotClass, tt.wantServiceClass)
			}

			// Check resources if any were expected
			if tt.wantTPS > 0 || tt.wantKV > 0 || tt.wantConc > 0 {
				if got.Spec.Resources == nil {
					t.Errorf("Resources = nil, want non-nil with values")
					return
				}
				if tt.wantTPS > 0 && got.Spec.Resources.TokensPerSecond != tt.wantTPS {
					t.Errorf("TokensPerSecond = %d, want %d", got.Spec.Resources.TokensPerSecond, tt.wantTPS)
				}
				if tt.wantKV > 0 && got.Spec.Resources.KvCacheGiB != tt.wantKV {
					t.Errorf("KvCacheGiB = %d, want %d", got.Spec.Resources.KvCacheGiB, tt.wantKV)
				}
				if tt.wantConc > 0 && got.Spec.Resources.Concurrency != tt.wantConc {
					t.Errorf("Concurrency = %d, want %d", got.Spec.Resources.Concurrency, tt.wantConc)
				}
			}
		})
	}
}

func TestBuildLeasePod(t *testing.T) {
	r := &EntitlementReconciler{}

	tests := []struct {
		name            string
		entitlement     *tokensv1alpha1.TokenEntitlement
		podName         string
		wantNodeSelector string
		wantResources   bool // true if resources should be set (guaranteed), false for spot
	}{
		{
			name: "guaranteed entitlement creates pod with resources",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					TenantId: "tenant-1",
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
					},
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 500,
						KvCacheGiB:      8,
						Concurrency:     16,
					},
				},
			},
			podName:          "test-entitlement-lease",
			wantNodeSelector: "default--pool-1", // namespace-scoped
			wantResources:    true,
		},
		{
			name: "spot entitlement creates pod without resources",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "spot-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					TenantId: "tenant-1",
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassSpot,
					},
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 500,
						KvCacheGiB:      8,
						Concurrency:     16,
					},
				},
			},
			podName:          "spot-entitlement-lease",
			wantNodeSelector: "default--pool-1", // namespace-scoped
			wantResources:    false,
		},
		{
			name: "nil QoS defaults to guaranteed with resources",
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "default-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					TenantId: "tenant-1",
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-2",
					},
					// QoS is nil - should default to guaranteed
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 100,
					},
				},
			},
			podName:          "default-entitlement-lease",
			wantNodeSelector: "default--pool-2", // namespace-scoped
			wantResources:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := r.buildLeasePod(tt.entitlement, tt.podName, false)

			if pod.Name != tt.podName {
				t.Errorf("Pod.Name = %q, want %q", pod.Name, tt.podName)
			}
			if pod.Namespace != tt.entitlement.Namespace {
				t.Errorf("Pod.Namespace = %q, want %q", pod.Namespace, tt.entitlement.Namespace)
			}
			if pod.Labels[EntitlementLabel] != tt.entitlement.Name {
				t.Errorf("Pod label %q = %q, want %q", EntitlementLabel, pod.Labels[EntitlementLabel], tt.entitlement.Name)
			}
			if pod.Spec.NodeSelector[PoolNodeLabel] != tt.wantNodeSelector {
				t.Errorf("NodeSelector[%q] = %q, want %q", PoolNodeLabel, pod.Spec.NodeSelector[PoolNodeLabel], tt.wantNodeSelector)
			}

			// Check tolerations
			foundToleration := false
			for _, tol := range pod.Spec.Tolerations {
				if tol.Key == "tokens.datarobot.com/tokenpool" && tol.Value == tt.wantNodeSelector {
					foundToleration = true
					break
				}
			}
			if !foundToleration {
				t.Errorf("Expected toleration for pool %q not found", tt.wantNodeSelector)
			}

			// Check resources
			if len(pod.Spec.Containers) == 0 {
				t.Errorf("Pod has no containers")
				return
			}
			container := pod.Spec.Containers[0]
			hasResources := len(container.Resources.Requests) > 0

			if tt.wantResources && !hasResources {
				t.Errorf("Expected resources to be set for guaranteed entitlement")
			}
			if !tt.wantResources && hasResources {
				t.Errorf("Expected no resources for spot entitlement, got %v", container.Resources.Requests)
			}
		})
	}
}

func TestIsPodSpecOutdated(t *testing.T) {
	r := &EntitlementReconciler{}

	tests := []struct {
		name          string
		pod           *corev1.Pod
		entitlement   *tokensv1alpha1.TokenEntitlement
		isGatewayPool bool
		want          bool
	}{
		{
			name: "matching pod is not outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "test-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--pool-1", // namespace-scoped
					},
					Containers: []corev1.Container{
						{
							Name: "lease",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									TokensPerSecondResource:  resource.MustParse("100"),
									KvCacheGiBResource:       resource.MustParse("2"),
									ConcurrencySlotsResource: resource.MustParse("4"),
								},
							},
						},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
					},
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 100,
						KvCacheGiB:      2,
						Concurrency:     4,
					},
				},
			},
			want: false,
		},
		{
			name: "different pool is outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "test-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--pool-1", // namespace-scoped
					},
					Containers: []corev1.Container{
						{Name: "lease"},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-2", // different pool
					},
				},
			},
			want: true,
		},
		{
			name: "different entitlement label is outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "old-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--pool-1", // namespace-scoped
					},
					Containers: []corev1.Container{
						{Name: "lease"},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "new-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
				},
			},
			want: true,
		},
		{
			name: "spot entitlement with resources is outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "spot-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--pool-1", // namespace-scoped
					},
					Containers: []corev1.Container{
						{
							Name: "lease",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									TokensPerSecondResource: resource.MustParse("100"),
								},
							},
						},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "spot-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassSpot,
					},
				},
			},
			want: true, // spot should have no resources
		},
		{
			name: "spot entitlement without resources is not outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "spot-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--pool-1", // namespace-scoped
					},
					Containers: []corev1.Container{
						{
							Name:      "lease",
							Resources: corev1.ResourceRequirements{},
						},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "spot-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassSpot,
					},
				},
			},
			want: false,
		},
		{
			name: "gateway pool pod with kv cache resources is outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "gw-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--gw-pool",
					},
					Containers: []corev1.Container{
						{
							Name: "lease",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									TokensPerSecondResource:  resource.MustParse("100"),
									KvCacheGiBResource:       resource.MustParse("2"),
									ConcurrencySlotsResource: resource.MustParse("4"),
								},
							},
						},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "gw-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "gw-pool",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
					},
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 100,
						KvCacheGiB:      2,
						Concurrency:     4,
					},
				},
			},
			isGatewayPool: true,
			want:          true, // gateway pod should NOT have kv cache resources
		},
		{
			name: "gateway pool pod without kv cache resources is not outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "gw-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--gw-pool",
					},
					Containers: []corev1.Container{
						{
							Name: "lease",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									TokensPerSecondResource:  resource.MustParse("100"),
									ConcurrencySlotsResource: resource.MustParse("4"),
								},
							},
						},
					},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "gw-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "gw-pool",
					},
					QoS: &tokensv1alpha1.QoSSpec{
						ServiceClass: tokensv1alpha1.ServiceClassGuaranteed,
					},
					Resources: &tokensv1alpha1.EntitlementResources{
						TokensPerSecond: 100,
						KvCacheGiB:      2,
						Concurrency:     4,
					},
				},
			},
			isGatewayPool: true,
			want:          false, // correctly built gateway pod
		},
		{
			name: "no containers is outdated",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						EntitlementLabel: "test-entitlement",
					},
				},
				Spec: corev1.PodSpec{
					NodeSelector: map[string]string{
						PoolNodeLabel: "default--pool-1", // namespace-scoped
					},
					Containers: []corev1.Container{},
				},
			},
			entitlement: &tokensv1alpha1.TokenEntitlement{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-entitlement",
					Namespace: "default",
				},
				Spec: tokensv1alpha1.TokenEntitlementSpec{
					PoolRef: tokensv1alpha1.PoolReference{
						Name: "pool-1",
					},
				},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.isPodSpecOutdated(tt.pod, tt.entitlement, tt.isGatewayPool)
			if got != tt.want {
				t.Errorf("isPodSpecOutdated() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEntitlementPhaseConstants(t *testing.T) {
	// Verify phase constants have expected values
	phases := map[string]string{
		"Pending":              EntitlementPhasePending,
		"Active":               EntitlementPhaseActive,
		"Expired":              EntitlementPhaseExpired,
		"Scheduled":            EntitlementPhaseScheduled,
		"Bound":                EntitlementPhaseBound,
		"InsufficientCapacity": EntitlementPhaseInsufficientCapacity,
	}

	for expected, actual := range phases {
		if actual != expected {
			t.Errorf("Phase constant %q = %q, want %q", expected, actual, expected)
		}
	}
}

func TestAnnotationConstants(t *testing.T) {
	// Verify annotation constants are properly defined
	annotations := map[string]string{
		CreateEntitlementAnnotation: "tokens.datarobot.com/create-entitlement",
		TenantIDAnnotation:          "tokens.datarobot.com/tenant-id",
		PoolAnnotation:              "tokens.datarobot.com/pool",
		ServiceClassAnnotation:      "tokens.datarobot.com/service-class",
		TokensPerSecondAnnotation:   "tokens.datarobot.com/tokens-per-second",
		KvCacheGiBAnnotation:        "tokens.datarobot.com/kv-cache-gib",
		ConcurrencyAnnotation:       "tokens.datarobot.com/concurrency",
		EntitlementNameAnnotation:   "tokens.datarobot.com/entitlement-name",
		APIKeySecretAnnotation:      "tokens.datarobot.com/api-key-secret",
	}

	for actual, expected := range annotations {
		if actual != expected {
			t.Errorf("Annotation constant = %q, want %q", actual, expected)
		}
	}
}

func TestResourceConstants(t *testing.T) {
	// Verify resource constants are properly defined
	resources := map[string]string{
		TokensPerSecondResource:  "ai.datarobot.com/tokens-per-second",
		KvCacheGiBResource:       "ai.datarobot.com/kv-cache-gib",
		ConcurrencySlotsResource: "ai.datarobot.com/concurrency-slots",
	}

	for actual, expected := range resources {
		if actual != expected {
			t.Errorf("Resource constant = %q, want %q", actual, expected)
		}
	}
}
