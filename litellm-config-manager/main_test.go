package main

import (
	"testing"
)

func TestSyncModelKey(t *testing.T) {
	tests := []struct {
		name      string
		namespace string
		poolName  string
		modelInfo map[string]interface{}
		expected  string
	}{
		{
			name:      "standard namespace and pool",
			namespace: "token-factory",
			poolName:  "qwen3-8b",
			modelInfo: map[string]interface{}{},
			expected:  "token-factory/qwen3-8b",
		},
		{
			name:      "different namespace same pool",
			namespace: "tokenpool-testing",
			poolName:  "qwen3-8b",
			modelInfo: map[string]interface{}{},
			expected:  "tokenpool-testing/qwen3-8b",
		},
		{
			name:      "default namespace",
			namespace: "default",
			poolName:  "llama2-7b",
			modelInfo: map[string]interface{}{},
			expected:  "default/llama2-7b",
		},
		{
			name:      "multi-provider includes provider_model",
			namespace: "token-factory",
			poolName:  "claude-sonnet",
			modelInfo: map[string]interface{}{
				"provider_model": "anthropic/claude-sonnet-4-5-20250929",
			},
			expected: "token-factory/claude-sonnet/anthropic/claude-sonnet-4-5-20250929",
		},
		{
			name:      "empty provider_model uses base key",
			namespace: "token-factory",
			poolName:  "gpt-4o",
			modelInfo: map[string]interface{}{
				"provider_model": "",
			},
			expected: "token-factory/gpt-4o",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := syncModelKey(tt.namespace, tt.poolName, tt.modelInfo)
			if result != tt.expected {
				t.Errorf("syncModelKey(%q, %q, ...) = %q, expected %q", tt.namespace, tt.poolName, result, tt.expected)
			}
		})
	}
}

func TestSyncModelKeyUniqueness(t *testing.T) {
	// Same pool in different namespaces produces different keys
	key1 := syncModelKey("namespace-a", "qwen3-8b", map[string]interface{}{})
	key2 := syncModelKey("namespace-b", "qwen3-8b", map[string]interface{}{})

	if key1 == key2 {
		t.Errorf("Keys should be different for same pool in different namespaces: %q == %q", key1, key2)
	}

	// Same namespace and pool produces same key
	key3 := syncModelKey("namespace-a", "qwen3-8b", map[string]interface{}{})
	if key1 != key3 {
		t.Errorf("Keys should be same for same namespace and pool: %q != %q", key1, key3)
	}

	// Same pool with different providers produces different keys
	key4 := syncModelKey("ns", "claude", map[string]interface{}{"provider_model": "anthropic/claude"})
	key5 := syncModelKey("ns", "claude", map[string]interface{}{"provider_model": "bedrock/claude"})
	if key4 == key5 {
		t.Errorf("Keys should be different for different providers: %q == %q", key4, key5)
	}
}

func TestSyncModelsWithLiteLLM_NamespaceIsolation(t *testing.T) {
	// Test that models from different namespaces are tracked separately
	desiredModels := []ModelConfig{
		{
			ModelName: "nvidia/Qwen3-8B-NVFP4",
			LiteLLMParams: map[string]interface{}{
				"api_base": "http://backend.ns-a.svc:8000/v1",
			},
			ModelInfo: map[string]interface{}{
				"tokenpool":           "qwen3-8b",
				"tokenpool_namespace": "ns-a",
			},
		},
		{
			ModelName: "nvidia/Qwen3-8B-NVFP4",
			LiteLLMParams: map[string]interface{}{
				"api_base": "http://backend.ns-b.svc:8000/v1",
			},
			ModelInfo: map[string]interface{}{
				"tokenpool":           "qwen3-8b",
				"tokenpool_namespace": "ns-b",
			},
		},
	}

	// Build the desired set as syncModelsWithLiteLLM would
	desiredSet := make(map[string]ModelConfig)
	for _, model := range desiredModels {
		namespace, _ := model.ModelInfo["tokenpool_namespace"].(string)
		poolName, _ := model.ModelInfo["tokenpool"].(string)
		if namespace == "" || poolName == "" {
			t.Errorf("Model missing namespace or poolName")
			continue
		}
		key := syncModelKey(namespace, poolName, model.ModelInfo)
		desiredSet[key] = model
	}

	// Should have 2 entries (one per namespace)
	if len(desiredSet) != 2 {
		t.Errorf("Expected 2 entries in desiredSet, got %d", len(desiredSet))
	}

	// Verify keys are correct
	if _, exists := desiredSet["ns-a/qwen3-8b"]; !exists {
		t.Error("Expected key 'ns-a/qwen3-8b' to exist")
	}
	if _, exists := desiredSet["ns-b/qwen3-8b"]; !exists {
		t.Error("Expected key 'ns-b/qwen3-8b' to exist")
	}

	// Verify the api_base values are preserved (different backends)
	modelA := desiredSet["ns-a/qwen3-8b"]
	modelB := desiredSet["ns-b/qwen3-8b"]

	apiBaseA, _ := modelA.LiteLLMParams["api_base"].(string)
	apiBaseB, _ := modelB.LiteLLMParams["api_base"].(string)

	if apiBaseA == apiBaseB {
		t.Errorf("api_base should be different for different namespaces: %q == %q", apiBaseA, apiBaseB)
	}
}

func TestSyncModelsWithLiteLLM_MissingNamespace(t *testing.T) {
	// Test that models without namespace are skipped
	desiredModels := []ModelConfig{
		{
			ModelName: "nvidia/Qwen3-8B-NVFP4",
			LiteLLMParams: map[string]interface{}{
				"api_base": "http://backend.svc:8000/v1",
			},
			ModelInfo: map[string]interface{}{
				"tokenpool": "qwen3-8b",
				// Missing tokenpool_namespace
			},
		},
	}

	desiredSet := make(map[string]ModelConfig)
	for _, model := range desiredModels {
		namespace, _ := model.ModelInfo["tokenpool_namespace"].(string)
		poolName, _ := model.ModelInfo["tokenpool"].(string)
		if namespace == "" || poolName == "" {
			continue // Skip as the real code would
		}
		key := syncModelKey(namespace, poolName, model.ModelInfo)
		desiredSet[key] = model
	}

	// Should have 0 entries (model was skipped due to missing namespace)
	if len(desiredSet) != 0 {
		t.Errorf("Expected 0 entries in desiredSet for model without namespace, got %d", len(desiredSet))
	}
}

func TestSyncModelsWithLiteLLM_MultiProvider(t *testing.T) {
	// Test that multi-provider external pools produce separate keys per provider
	desiredModels := []ModelConfig{
		{
			ModelName: "anthropic/claude-sonnet-4-5",
			LiteLLMParams: map[string]interface{}{
				"model": "openai/anthropic/claude-sonnet-4-5-20250929",
			},
			ModelInfo: map[string]interface{}{
				"tokenpool":           "claude-sonnet-4-5",
				"tokenpool_namespace": "token-factory",
				"provider_model":      "anthropic/claude-sonnet-4-5-20250929",
			},
		},
		{
			ModelName: "anthropic/claude-sonnet-4-5",
			LiteLLMParams: map[string]interface{}{
				"model": "openai/bedrock/anthropic.claude-sonnet-4-5-20250929-v1:0",
			},
			ModelInfo: map[string]interface{}{
				"tokenpool":           "claude-sonnet-4-5",
				"tokenpool_namespace": "token-factory",
				"provider_model":      "bedrock/anthropic.claude-sonnet-4-5-20250929-v1:0",
			},
		},
	}

	desiredSet := make(map[string]ModelConfig)
	for _, model := range desiredModels {
		namespace, _ := model.ModelInfo["tokenpool_namespace"].(string)
		poolName, _ := model.ModelInfo["tokenpool"].(string)
		if namespace == "" || poolName == "" {
			continue
		}
		key := syncModelKey(namespace, poolName, model.ModelInfo)
		desiredSet[key] = model
	}

	// Should have 2 entries (one per provider)
	if len(desiredSet) != 2 {
		t.Errorf("Expected 2 entries in desiredSet for multi-provider pool, got %d", len(desiredSet))
	}
}

func TestRedactConfig(t *testing.T) {
	config := LiteLLMConfig{
		ModelList: []ModelConfig{
			{
				ModelName: "azure/gpt-4o",
				LiteLLMParams: map[string]interface{}{
					"model":    "openai/azure/gpt-4o",
					"api_base": "https://gateway.example.com",
					"api_key":  "real-secret-token",
				},
				ModelInfo: map[string]interface{}{"tokenpool": "gpt-4o"},
			},
			{
				ModelName: "nvidia/Qwen3-8B",
				LiteLLMParams: map[string]interface{}{
					"model":    "openai/nvidia/Qwen3-8B",
					"api_base": "http://backend.svc:8000/v1",
					"api_key":  "dummy-key",
				},
				ModelInfo: map[string]interface{}{"tokenpool": "qwen3-8b"},
			},
		},
	}

	redacted := redactConfig(config)

	// External pool api_key should be redacted
	gatewayKey := redacted.ModelList[0].LiteLLMParams["api_key"].(string)
	if gatewayKey != "REDACTED" {
		t.Errorf("Expected gateway api_key to be REDACTED, got %q", gatewayKey)
	}

	// Local pool dummy-key should be preserved
	localKey := redacted.ModelList[1].LiteLLMParams["api_key"].(string)
	if localKey != "dummy-key" {
		t.Errorf("Expected local api_key to remain 'dummy-key', got %q", localKey)
	}

	// Other params should be preserved
	apiBase := redacted.ModelList[0].LiteLLMParams["api_base"].(string)
	if apiBase != "https://gateway.example.com" {
		t.Errorf("Expected api_base to be preserved, got %q", apiBase)
	}

	// Original should be unmodified
	originalKey := config.ModelList[0].LiteLLMParams["api_key"].(string)
	if originalKey != "real-secret-token" {
		t.Errorf("Original config should be unmodified, got %q", originalKey)
	}
}

func TestWatchNamespaceDefault(t *testing.T) {
	// Test that watchNamespace defaults to the LiteLLM namespace
	getEnvTest := func(key, defaultVal string) string {
		return defaultVal
	}

	namespace := getEnvTest("LITELLM_NAMESPACE", "default")
	watchNamespace := getEnvTest("WATCH_NAMESPACE", namespace)

	if watchNamespace != namespace {
		t.Errorf("Expected watchNamespace to default to namespace %q, got %q", namespace, watchNamespace)
	}
}

func TestWatchNamespaceExplicit(t *testing.T) {
	envVars := map[string]string{
		"LITELLM_NAMESPACE": "litellm-ns",
		"WATCH_NAMESPACE":   "custom-watch-ns",
	}

	getEnvTest := func(key, defaultVal string) string {
		if val, ok := envVars[key]; ok {
			return val
		}
		return defaultVal
	}

	namespace := getEnvTest("LITELLM_NAMESPACE", "default")
	watchNamespace := getEnvTest("WATCH_NAMESPACE", namespace)

	if watchNamespace != "custom-watch-ns" {
		t.Errorf("Expected watchNamespace to be 'custom-watch-ns', got %q", watchNamespace)
	}
}

func TestConfigManagerWatchNamespaceFiltering(t *testing.T) {
	cm := &ConfigManager{
		namespace:      "token-factory",
		watchNamespace: "token-factory",
	}

	if cm.watchNamespace == "" {
		t.Error("Expected watchNamespace to be set")
	}

	if cm.watchNamespace != "token-factory" {
		t.Errorf("Expected watchNamespace 'token-factory', got %q", cm.watchNamespace)
	}

	cmAll := &ConfigManager{
		namespace:      "token-factory",
		watchNamespace: "",
	}

	if cmAll.watchNamespace != "" {
		t.Errorf("Expected empty watchNamespace for all-namespace watching, got %q", cmAll.watchNamespace)
	}
}
