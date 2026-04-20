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
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	tokensv1alpha1 "github.com/datarobot-oss/tokenpool/api/v1alpha1"
)

func TestBuildLeaseClique(t *testing.T) {
	r := &InferenceWorkloadReconciler{}

	tests := []struct {
		name              string
		iw                *tokensv1alpha1.InferenceWorkload
		token             tokensv1alpha1.InferenceTokenSpec
		wantCliqueName    string
		wantTenantID      string
		wantPool          string
		wantEntName       string
		wantServiceClass  string
		wantTPS           string
		wantKV            string
		wantConcurrency   string
	}{
		{
			name: "basic token with minimal config",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("test-workload", "default"),
			},
			token: tokensv1alpha1.InferenceTokenSpec{
				Name:         "main",
				Pool:         "pool-1",
				APIKeyEnvVar: "API_KEY",
			},
			wantCliqueName:   "main-lease",
			wantTenantID:     "default", // defaults to namespace
			wantPool:         "pool-1",
			wantEntName:      "test-workload-main-entitlement",
			wantServiceClass: "",
		},
		{
			name: "token with explicit tenant ID",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("test-workload", "default"),
			},
			token: tokensv1alpha1.InferenceTokenSpec{
				Name:         "main",
				Pool:         "pool-1",
				TenantId:     "custom-tenant",
				APIKeyEnvVar: "API_KEY",
			},
			wantCliqueName: "main-lease",
			wantTenantID:   "custom-tenant",
			wantPool:       "pool-1",
			wantEntName:    "test-workload-main-entitlement",
		},
		{
			name: "token with service class",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("test-workload", "default"),
			},
			token: tokensv1alpha1.InferenceTokenSpec{
				Name:         "main",
				Pool:         "pool-1",
				ServiceClass: tokensv1alpha1.ServiceClassSpot,
				APIKeyEnvVar: "API_KEY",
			},
			wantCliqueName:   "main-lease",
			wantTenantID:     "default",
			wantPool:         "pool-1",
			wantEntName:      "test-workload-main-entitlement",
			wantServiceClass: "spot",
		},
		{
			name: "token with resource limits",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("test-workload", "default"),
			},
			token: tokensv1alpha1.InferenceTokenSpec{
				Name:            "main",
				Pool:            "pool-1",
				TokensPerSecond: 500,
				KvCacheGiB:      8,
				Concurrency:     16,
				APIKeyEnvVar:    "API_KEY",
			},
			wantCliqueName:  "main-lease",
			wantTenantID:    "default",
			wantPool:        "pool-1",
			wantEntName:     "test-workload-main-entitlement",
			wantTPS:         "500",
			wantKV:          "8",
			wantConcurrency: "16",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clique := r.buildLeaseClique(tt.iw, tt.token)

			// Check clique name
			if name, _ := clique["name"].(string); name != tt.wantCliqueName {
				t.Errorf("clique name = %q, want %q", name, tt.wantCliqueName)
			}

			// Check annotations
			annotations, _ := clique["annotations"].(map[string]interface{})
			if annotations == nil {
				t.Fatal("annotations is nil")
			}

			if tenantID, _ := annotations[TenantIDAnnotation].(string); tenantID != tt.wantTenantID {
				t.Errorf("tenant ID = %q, want %q", tenantID, tt.wantTenantID)
			}
			if pool, _ := annotations[PoolAnnotation].(string); pool != tt.wantPool {
				t.Errorf("pool = %q, want %q", pool, tt.wantPool)
			}
			if entName, _ := annotations[EntitlementNameAnnotation].(string); entName != tt.wantEntName {
				t.Errorf("entitlement name = %q, want %q", entName, tt.wantEntName)
			}
			if createEnt, _ := annotations[CreateEntitlementAnnotation].(string); createEnt != "true" {
				t.Errorf("create entitlement annotation = %q, want \"true\"", createEnt)
			}

			// Check optional annotations
			if tt.wantServiceClass != "" {
				if sc, _ := annotations[ServiceClassAnnotation].(string); sc != tt.wantServiceClass {
					t.Errorf("service class = %q, want %q", sc, tt.wantServiceClass)
				}
			}
			if tt.wantTPS != "" {
				if tps, _ := annotations[TokensPerSecondAnnotation].(string); tps != tt.wantTPS {
					t.Errorf("tokens per second = %q, want %q", tps, tt.wantTPS)
				}
			}
			if tt.wantKV != "" {
				if kv, _ := annotations[KvCacheGiBAnnotation].(string); kv != tt.wantKV {
					t.Errorf("kv cache = %q, want %q", kv, tt.wantKV)
				}
			}
			if tt.wantConcurrency != "" {
				if conc, _ := annotations[ConcurrencyAnnotation].(string); conc != tt.wantConcurrency {
					t.Errorf("concurrency = %q, want %q", conc, tt.wantConcurrency)
				}
			}

			// Check labels
			labels, _ := clique["labels"].(map[string]interface{})
			if labels == nil {
				t.Fatal("labels is nil")
			}
			if workload, _ := labels["tokens.datarobot.com/workload"].(string); workload != tt.iw.Name {
				t.Errorf("workload label = %q, want %q", workload, tt.iw.Name)
			}
			if tokenLabel, _ := labels["tokens.datarobot.com/token"].(string); tokenLabel != tt.token.Name {
				t.Errorf("token label = %q, want %q", tokenLabel, tt.token.Name)
			}
			if component, _ := labels["tokens.datarobot.com/component"].(string); component != "lease" {
				t.Errorf("component label = %q, want \"lease\"", component)
			}

			// Check spec
			spec, _ := clique["spec"].(map[string]interface{})
			if spec == nil {
				t.Fatal("spec is nil")
			}
			if replicas, _ := spec["replicas"].(int64); replicas != 1 {
				t.Errorf("replicas = %d, want 1", replicas)
			}

			// Check podSpec
			podSpec, _ := spec["podSpec"].(map[string]interface{})
			if podSpec == nil {
				t.Fatal("podSpec is nil")
			}

			// Check nodeSelector
			nodeSelector, _ := podSpec["nodeSelector"].(map[string]interface{})
			if nodeSelector == nil {
				t.Fatal("nodeSelector is nil")
			}
			wantPoolNodeValue := fmt.Sprintf("%s--%s", tt.iw.Namespace, tt.wantPool)
			if pool, _ := nodeSelector["tokens.datarobot.com/pool-node"].(string); pool != wantPoolNodeValue {
				t.Errorf("nodeSelector pool = %q, want %q", pool, wantPoolNodeValue)
			}

			// Check tolerations
			tolerations, _ := podSpec["tolerations"].([]interface{})
			if len(tolerations) == 0 {
				t.Error("tolerations is empty")
			}
		})
	}
}

func TestBuildAppClique(t *testing.T) {
	r := &InferenceWorkloadReconciler{}

	tests := []struct {
		name             string
		iw               *tokensv1alpha1.InferenceWorkload
		wantGatewayURL   string
		wantEnvVars      []string // expected env var names
		wantSecretRefs   []string // expected secret names
	}{
		{
			name: "basic workload with one token",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("test-workload", "default"),
				Spec: tokensv1alpha1.InferenceWorkloadSpec{
					Tokens: []tokensv1alpha1.InferenceTokenSpec{
						{
							Name:         "main",
							Pool:         "pool-1",
							APIKeyEnvVar: "MAIN_API_KEY",
						},
					},
					Workload: tokensv1alpha1.WorkloadSpec{
						Replicas: 1,
						Containers: []corev1.Container{
							{Name: "app", Image: "myapp:latest"},
						},
					},
				},
			},
			wantGatewayURL: defaultGatewayURL,
			wantEnvVars:    []string{"MAIN_API_KEY", "TOKEN_FACTORY_GATEWAY_URL"},
			wantSecretRefs: []string{"test-workload-main-entitlement-api-key"},
		},
		{
			name: "workload with custom gateway URL",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("test-workload", "default"),
				Spec: tokensv1alpha1.InferenceWorkloadSpec{
					GatewayURL: "http://custom-gateway:8080/v1",
					Tokens: []tokensv1alpha1.InferenceTokenSpec{
						{
							Name:         "main",
							Pool:         "pool-1",
							APIKeyEnvVar: "API_KEY",
						},
					},
					Workload: tokensv1alpha1.WorkloadSpec{
						Replicas: 1,
						Containers: []corev1.Container{
							{Name: "app", Image: "myapp:latest"},
						},
					},
				},
			},
			wantGatewayURL: "http://custom-gateway:8080/v1",
			wantEnvVars:    []string{"API_KEY", "TOKEN_FACTORY_GATEWAY_URL"},
			wantSecretRefs: []string{"test-workload-main-entitlement-api-key"},
		},
		{
			name: "workload with multiple tokens",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("multi-token", "default"),
				Spec: tokensv1alpha1.InferenceWorkloadSpec{
					Tokens: []tokensv1alpha1.InferenceTokenSpec{
						{
							Name:         "primary",
							Pool:         "pool-1",
							APIKeyEnvVar: "PRIMARY_KEY",
						},
						{
							Name:         "secondary",
							Pool:         "pool-2",
							APIKeyEnvVar: "SECONDARY_KEY",
						},
					},
					Workload: tokensv1alpha1.WorkloadSpec{
						Replicas: 1,
						Containers: []corev1.Container{
							{Name: "app", Image: "myapp:latest"},
						},
					},
				},
			},
			wantGatewayURL: defaultGatewayURL,
			wantEnvVars:    []string{"PRIMARY_KEY", "SECONDARY_KEY", "TOKEN_FACTORY_GATEWAY_URL"},
			wantSecretRefs: []string{"multi-token-primary-entitlement-api-key", "multi-token-secondary-entitlement-api-key"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clique, err := r.buildAppClique(tt.iw)
			if err != nil {
				t.Fatalf("buildAppClique() error = %v", err)
			}

			// Check clique name
			if name, _ := clique["name"].(string); name != "app" {
				t.Errorf("clique name = %q, want \"app\"", name)
			}

			// Check labels
			labels, _ := clique["labels"].(map[string]interface{})
			if labels == nil {
				t.Fatal("labels is nil")
			}
			if workload, _ := labels["tokens.datarobot.com/workload"].(string); workload != tt.iw.Name {
				t.Errorf("workload label = %q, want %q", workload, tt.iw.Name)
			}
			if component, _ := labels["tokens.datarobot.com/component"].(string); component != "app" {
				t.Errorf("component label = %q, want \"app\"", component)
			}

			// Check spec
			spec, _ := clique["spec"].(map[string]interface{})
			if spec == nil {
				t.Fatal("spec is nil")
			}
			if roleName, _ := spec["roleName"].(string); roleName != "app" {
				t.Errorf("roleName = %q, want \"app\"", roleName)
			}

			// Check podSpec
			podSpec, _ := spec["podSpec"].(map[string]interface{})
			if podSpec == nil {
				t.Fatal("podSpec is nil")
			}

			// Check containers and env vars
			containers, _ := podSpec["containers"].([]interface{})
			if len(containers) == 0 {
				t.Fatal("containers is empty")
			}

			container, _ := containers[0].(map[string]interface{})
			env, _ := container["env"].([]interface{})

			// Check expected env vars
			envNames := make(map[string]bool)
			secretRefs := make(map[string]bool)
			for _, e := range env {
				envMap, _ := e.(map[string]interface{})
				name, _ := envMap["name"].(string)
				envNames[name] = true

				// Check for secret refs
				if valueFrom, ok := envMap["valueFrom"].(map[string]interface{}); ok {
					if secretKeyRef, ok := valueFrom["secretKeyRef"].(map[string]interface{}); ok {
						secretName, _ := secretKeyRef["name"].(string)
						secretRefs[secretName] = true
					}
				}

				// Check gateway URL value
				if name == "TOKEN_FACTORY_GATEWAY_URL" {
					if value, _ := envMap["value"].(string); value != tt.wantGatewayURL {
						t.Errorf("gateway URL = %q, want %q", value, tt.wantGatewayURL)
					}
				}
			}

			for _, wantEnv := range tt.wantEnvVars {
				if !envNames[wantEnv] {
					t.Errorf("missing expected env var %q", wantEnv)
				}
			}
			for _, wantSecret := range tt.wantSecretRefs {
				if !secretRefs[wantSecret] {
					t.Errorf("missing expected secret ref %q", wantSecret)
				}
			}
		})
	}
}

func TestBuildPodCliqueSet(t *testing.T) {
	r := &InferenceWorkloadReconciler{}

	tests := []struct {
		name         string
		iw           *tokensv1alpha1.InferenceWorkload
		wantReplicas int64
		wantCliques  int // number of cliques (lease cliques + 1 app clique)
	}{
		{
			name: "single token workload",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("single-token", "default"),
				Spec: tokensv1alpha1.InferenceWorkloadSpec{
					Tokens: []tokensv1alpha1.InferenceTokenSpec{
						{Name: "main", Pool: "pool-1", APIKeyEnvVar: "API_KEY"},
					},
					Workload: tokensv1alpha1.WorkloadSpec{
						Replicas: 3,
						Containers: []corev1.Container{
							{Name: "app", Image: "myapp:latest"},
						},
					},
				},
			},
			wantReplicas: 3,
			wantCliques:  2, // 1 lease + 1 app
		},
		{
			name: "multi token workload",
			iw: &tokensv1alpha1.InferenceWorkload{
				ObjectMeta: objectMeta("multi-token", "default"),
				Spec: tokensv1alpha1.InferenceWorkloadSpec{
					Tokens: []tokensv1alpha1.InferenceTokenSpec{
						{Name: "primary", Pool: "pool-1", APIKeyEnvVar: "PRIMARY_KEY"},
						{Name: "secondary", Pool: "pool-2", APIKeyEnvVar: "SECONDARY_KEY"},
						{Name: "tertiary", Pool: "pool-3", APIKeyEnvVar: "TERTIARY_KEY"},
					},
					Workload: tokensv1alpha1.WorkloadSpec{
						Replicas: 5,
						Containers: []corev1.Container{
							{Name: "app", Image: "myapp:latest"},
						},
					},
				},
			},
			wantReplicas: 5,
			wantCliques:  4, // 3 lease + 1 app
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pcsNameStr := r.computePCSName(tt.iw)
			pcs, err := r.buildPodCliqueSet(tt.iw, pcsNameStr)
			if err != nil {
				t.Fatalf("buildPodCliqueSet() error = %v", err)
			}

			// Check metadata
			if name, _, _ := getNestedString(pcs.Object, "metadata", "name"); name != pcsNameStr {
				t.Errorf("name = %q, want %q", name, pcsNameStr)
			}
			if ns, _, _ := getNestedString(pcs.Object, "metadata", "namespace"); ns != tt.iw.Namespace {
				t.Errorf("namespace = %q, want %q", ns, tt.iw.Namespace)
			}

			// Check apiVersion and kind
			if apiVersion, _, _ := getNestedString(pcs.Object, "apiVersion"); apiVersion != "grove.io/v1alpha1" {
				t.Errorf("apiVersion = %q, want \"grove.io/v1alpha1\"", apiVersion)
			}
			if kind, _, _ := getNestedString(pcs.Object, "kind"); kind != "PodCliqueSet" {
				t.Errorf("kind = %q, want \"PodCliqueSet\"", kind)
			}

			// Check replicas
			replicas, _, _ := getNestedInt64(pcs.Object, "spec", "replicas")
			if replicas != tt.wantReplicas {
				t.Errorf("replicas = %d, want %d", replicas, tt.wantReplicas)
			}

			// Check cliques count
			cliques, _, _ := getNestedSlice(pcs.Object, "spec", "template", "cliques")
			if len(cliques) != tt.wantCliques {
				t.Errorf("cliques count = %d, want %d", len(cliques), tt.wantCliques)
			}

			// Check startup type
			startupType, _, _ := getNestedString(pcs.Object, "spec", "template", "cliqueStartupType")
			if startupType != "CliqueStartupTypeInOrder" {
				t.Errorf("cliqueStartupType = %q, want \"CliqueStartupTypeInOrder\"", startupType)
			}
		})
	}
}

func TestBuildAppCliqueWithOptionalFields(t *testing.T) {
	r := &InferenceWorkloadReconciler{}

	iw := &tokensv1alpha1.InferenceWorkload{
		ObjectMeta: objectMeta("test-workload", "default"),
		Spec: tokensv1alpha1.InferenceWorkloadSpec{
			Tokens: []tokensv1alpha1.InferenceTokenSpec{
				{Name: "main", Pool: "pool-1", APIKeyEnvVar: "API_KEY"},
			},
			Workload: tokensv1alpha1.WorkloadSpec{
				Replicas:           1,
				ServiceAccountName: "my-service-account",
				NodeSelector: map[string]string{
					"gpu": "true",
				},
				Tolerations: []corev1.Toleration{
					{
						Key:      "gpu",
						Operator: corev1.TolerationOpEqual,
						Value:    "true",
						Effect:   corev1.TaintEffectNoSchedule,
					},
				},
				ImagePullSecrets: []corev1.LocalObjectReference{
					{Name: "registry-secret"},
				},
				Containers: []corev1.Container{
					{Name: "app", Image: "myapp:latest"},
				},
			},
		},
	}

	clique, err := r.buildAppClique(iw)
	if err != nil {
		t.Fatalf("buildAppClique() error = %v", err)
	}

	spec, _ := clique["spec"].(map[string]interface{})
	podSpec, _ := spec["podSpec"].(map[string]interface{})

	// Check service account
	if sa, _ := podSpec["serviceAccountName"].(string); sa != "my-service-account" {
		t.Errorf("serviceAccountName = %q, want \"my-service-account\"", sa)
	}

	// Check node selector
	nodeSelector, _ := podSpec["nodeSelector"].(map[string]interface{})
	if gpu, _ := nodeSelector["gpu"].(string); gpu != "true" {
		t.Errorf("nodeSelector[gpu] = %q, want \"true\"", gpu)
	}

	// Check tolerations
	tolerations, _ := podSpec["tolerations"].([]interface{})
	if len(tolerations) != 1 {
		t.Errorf("tolerations count = %d, want 1", len(tolerations))
	}

	// Check image pull secrets
	secrets, _ := podSpec["imagePullSecrets"].([]interface{})
	if len(secrets) != 1 {
		t.Errorf("imagePullSecrets count = %d, want 1", len(secrets))
	}
	if len(secrets) > 0 {
		secret, _ := secrets[0].(map[string]interface{})
		if name, _ := secret["name"].(string); name != "registry-secret" {
			t.Errorf("imagePullSecrets[0].name = %q, want \"registry-secret\"", name)
		}
	}
}

func TestContainerToMap(t *testing.T) {
	r := &InferenceWorkloadReconciler{}

	container := corev1.Container{
		Name:  "test-container",
		Image: "test-image:latest",
		Env: []corev1.EnvVar{
			{Name: "KEY", Value: "value"},
		},
		Command: []string{"/bin/sh", "-c"},
		Args:    []string{"echo hello"},
	}

	result, err := r.containerToMap(container)
	if err != nil {
		t.Fatalf("containerToMap() error = %v", err)
	}

	if name, _ := result["name"].(string); name != "test-container" {
		t.Errorf("name = %q, want \"test-container\"", name)
	}
	if image, _ := result["image"].(string); image != "test-image:latest" {
		t.Errorf("image = %q, want \"test-image:latest\"", image)
	}
}

func TestInferenceWorkloadConstants(t *testing.T) {
	if inferenceWorkloadFinalizer != "tokens.datarobot.com/inferenceworkload-finalizer" {
		t.Errorf("finalizer = %q, want \"tokens.datarobot.com/inferenceworkload-finalizer\"", inferenceWorkloadFinalizer)
	}
	if defaultGatewayURL != "http://litellm-proxy:4000/v1" {
		t.Errorf("defaultGatewayURL = %q, want \"http://litellm-proxy:4000/v1\"", defaultGatewayURL)
	}
	if leaseImage != "registry.k8s.io/pause:3.9" {
		t.Errorf("leaseImage = %q, want \"registry.k8s.io/pause:3.9\"", leaseImage)
	}
}

func TestPodCliqueSetGVK(t *testing.T) {
	if podCliqueSetGVK.Group != "grove.io" {
		t.Errorf("GVK Group = %q, want \"grove.io\"", podCliqueSetGVK.Group)
	}
	if podCliqueSetGVK.Version != "v1alpha1" {
		t.Errorf("GVK Version = %q, want \"v1alpha1\"", podCliqueSetGVK.Version)
	}
	if podCliqueSetGVK.Kind != "PodCliqueSet" {
		t.Errorf("GVK Kind = %q, want \"PodCliqueSet\"", podCliqueSetGVK.Kind)
	}
}

// Helper functions

func objectMeta(name, namespace string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: namespace,
	}
}

func getNestedString(obj map[string]interface{}, fields ...string) (string, bool, error) {
	val, found, err := getNestedField(obj, fields...)
	if !found || err != nil {
		return "", found, err
	}
	s, ok := val.(string)
	return s, ok, nil
}

func getNestedInt64(obj map[string]interface{}, fields ...string) (int64, bool, error) {
	val, found, err := getNestedField(obj, fields...)
	if !found || err != nil {
		return 0, found, err
	}
	i, ok := val.(int64)
	return i, ok, nil
}

func getNestedSlice(obj map[string]interface{}, fields ...string) ([]interface{}, bool, error) {
	val, found, err := getNestedField(obj, fields...)
	if !found || err != nil {
		return nil, found, err
	}
	s, ok := val.([]interface{})
	return s, ok, nil
}

func getNestedField(obj map[string]interface{}, fields ...string) (interface{}, bool, error) {
	var val interface{} = obj
	for _, field := range fields {
		m, ok := val.(map[string]interface{})
		if !ok {
			return nil, false, nil
		}
		val, ok = m[field]
		if !ok {
			return nil, false, nil
		}
	}
	return val, true, nil
}

func TestPcsName(t *testing.T) {
	tests := []struct {
		name              string
		iwName            string
		longestCliqueName int
		wantExact         string // if set, check exact match
		wantMaxLen        int    // combined len must be <= 45
	}{
		{
			name:              "short name no truncation",
			iwName:            "iw-6b3d9f1a4c2e",
			longestCliqueName: 29, // "qwen3-8b-nvfp4-jbymqf1e-lease"
			wantExact:         "iw-6b3d9f1a4c2e",
			wantMaxLen:        45,
		},
		{
			name:              "long name gets truncated",
			iwName:            "iw-6b3d9f1a4c2e7d8b0a5f3e9c",
			longestCliqueName: 29,
			wantMaxLen:        45,
		},
		{
			name:              "boundary exactly 45",
			iwName:            "iw-6b3d9f1a4c2e78", // 18 chars + 27 = 45
			longestCliqueName: 27,
			wantExact:         "iw-6b3d9f1a4c2e78",
			wantMaxLen:        45,
		},
		{
			name:              "deterministic - same input same output",
			iwName:            "iw-6b3d9f1a4c2e7d8b0a5f3e9c",
			longestCliqueName: 29,
			wantMaxLen:        45,
		},
		{
			name:              "very long clique name - budget smaller than hash suffix",
			iwName:            "iw-6b3d9f1a4c2e7d8b0a5f3e9c",
			longestCliqueName: 38, // maxPCSLen = 7, less than hashSuffixLength+1 = 8
			wantMaxLen:        45,
		},
		{
			name:              "extreme clique name - budget is 1",
			iwName:            "iw-6b3d9f1a4c2e7d8b0a5f3e9c",
			longestCliqueName: 44, // maxPCSLen = 1
			wantMaxLen:        45,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pcsName(tt.iwName, tt.longestCliqueName)
			combined := len(got) + tt.longestCliqueName
			if combined > tt.wantMaxLen {
				t.Errorf("pcsName(%q, %d) = %q (len %d), combined %d exceeds %d",
					tt.iwName, tt.longestCliqueName, got, len(got), combined, tt.wantMaxLen)
			}
			if tt.wantExact != "" && got != tt.wantExact {
				t.Errorf("pcsName(%q, %d) = %q, want %q",
					tt.iwName, tt.longestCliqueName, got, tt.wantExact)
			}
		})
	}

	// Verify determinism
	a := pcsName("iw-6b3d9f1a4c2e7d8b0a5f3e9c", 29)
	b := pcsName("iw-6b3d9f1a4c2e7d8b0a5f3e9c", 29)
	if a != b {
		t.Errorf("pcsName is not deterministic: %q != %q", a, b)
	}

	// Verify different inputs produce different outputs
	c := pcsName("iw-aaaaaaaaaaaaaaaaaaaaaa", 29)
	d := pcsName("iw-bbbbbbbbbbbbbbbbbbbbbb", 29)
	if c == d {
		t.Errorf("pcsName collision: %q == %q for different inputs", c, d)
	}
}
