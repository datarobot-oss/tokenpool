package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"gopkg.in/yaml.v2"
)

type ConfigManager struct {
	k8sClient        kubernetes.Interface
	dynamicClient    dynamic.Interface
	configMapName    string
	namespace        string
	watchNamespace   string // Namespace to watch for TokenPools (empty = all namespaces)
	litellmURL       string
	litellmMasterKey string
	registeredModels map[string]RegisteredModel // Track models registered with LiteLLM
	modelsMutex      sync.RWMutex
}

type RegisteredModel struct {
	Config    ModelConfig
	DBModelID string // The database ID returned by LiteLLM
	Namespace string // Source TokenPool namespace
	PoolName  string // Source TokenPool name
}

type LiteLLMConfig struct {
	ModelList        []ModelConfig                     `yaml:"model_list"`
	GeneralSettings  map[string]interface{}            `yaml:"general_settings"`
	LiteLLMSettings  map[string]interface{}            `yaml:"litellm_settings"`
	RouterSettings   map[string]interface{}            `yaml:"router_settings,omitempty"`
	CallbackSettings map[string]map[string]interface{} `yaml:"callback_settings,omitempty"`
}

// providerRoute represents an upstream provider for a gateway-backed model.
type providerRoute struct {
	Model             string
	TokensPerMinute   int32
	RequestsPerMinute int32
}

type ModelConfig struct {
	ModelName      string                 `yaml:"model_name"`
	LiteLLMParams  map[string]interface{} `yaml:"litellm_params"`
	ModelInfo      map[string]interface{} `yaml:"model_info"`
}

func main() {
	config, err := getKubeConfig()
	if err != nil {
		log.Fatalf("Failed to get Kubernetes config: %v", err)
	}

	k8sClient, err := kubernetes.NewForConfig(config)
	if err != nil {
		log.Fatalf("Failed to create Kubernetes client: %v", err)
	}

	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		log.Fatalf("Failed to create dynamic client: %v", err)
	}

	configMapName := getEnv("LITELLM_CONFIG_MAP", "litellm-config")
	namespace := getEnv("LITELLM_NAMESPACE", "default")
	watchNamespace := getEnv("WATCH_NAMESPACE", namespace) // Default to same namespace as LiteLLM
	litellmURL := getEnv("LITELLM_URL", "http://litellm-proxy:4000")
	litellmMasterKey := getEnv("LITELLM_MASTER_KEY", "sk-test-master-key")

	log.Printf("Starting litellm-config-manager: namespace=%s, watchNamespace=%s", namespace, watchNamespace)

	cm := &ConfigManager{
		k8sClient:        k8sClient,
		dynamicClient:    dynamicClient,
		configMapName:    configMapName,
		namespace:        namespace,
		watchNamespace:   watchNamespace,
		litellmURL:       litellmURL,
		litellmMasterKey: litellmMasterKey,
		registeredModels: make(map[string]RegisteredModel),
	}

	// Setup HTTP server for health checks
	go func() {
		http.HandleFunc("/health", healthHandler)
		http.HandleFunc("/ready", readyHandler)
		http.HandleFunc("/config", cm.configHandler)
		log.Println("Starting HTTP server on :8081")
		log.Fatal(http.ListenAndServe(":8081", nil))
	}()

	// Sync existing models from LiteLLM on startup
	log.Println("Syncing existing models from LiteLLM...")
	if err := cm.syncExistingModels(); err != nil {
		log.Printf("Failed to sync existing models: %v", err)
	}

	// Initial configuration update
	log.Println("Performing initial configuration update...")
	if err := cm.updateConfiguration(context.Background()); err != nil {
		log.Printf("Initial configuration update failed: %v", err)
	}

	// Watch for changes
	log.Println("Starting watchers...")
	go cm.watchTokenPools()
	go cm.watchVirtualNodes()

	// Keep the main process running
	select {}
}

func (cm *ConfigManager) updateConfiguration(ctx context.Context) error {
	log.Println("Updating LiteLLM configuration...")

	// Get all TokenPools
	tokenPools, err := cm.getTokenPools(ctx)
	if err != nil {
		return fmt.Errorf("failed to get TokenPools: %w", err)
	}

	// Get all virtual nodes
	virtualNodes, err := cm.getVirtualNodes(ctx)
	if err != nil {
		return fmt.Errorf("failed to get virtual nodes: %w", err)
	}

	// Build configuration
	config := cm.buildLiteLLMConfig(tokenPools, virtualNodes)

	// Update ConfigMap with redacted config (no real credentials in ConfigMaps)
	if err := cm.updateConfigMap(ctx, redactConfig(config)); err != nil {
		log.Printf("Failed to update ConfigMap: %v", err)
	}

	// Sync models with LiteLLM API
	return cm.syncModelsWithLiteLLM(config.ModelList)
}

// syncModelKey returns a unique key for a model config.
// For multi-provider external pools, includes the provider model to distinguish entries.
func syncModelKey(namespace, poolName string, modelInfo map[string]interface{}) string {
	key := fmt.Sprintf("%s/%s", namespace, poolName)
	if providerModel, ok := modelInfo["provider_model"].(string); ok && providerModel != "" {
		key = fmt.Sprintf("%s/%s/%s", namespace, poolName, providerModel)
	}
	return key
}

// modelConfigChanged reports whether a model's registration-relevant fields have
// changed, indicating the LiteLLM entry needs to be replaced.
func modelConfigChanged(old, new ModelConfig) bool {
	if old.ModelName != new.ModelName {
		return true
	}
	if !reflect.DeepEqual(old.LiteLLMParams, new.LiteLLMParams) {
		return true
	}
	return !reflect.DeepEqual(old.ModelInfo, new.ModelInfo)
}

// syncModelsWithLiteLLM adds, updates, or removes models via the LiteLLM API.
// Models are keyed by namespace/poolName (or namespace/poolName/providerModel for multi-provider pools)
func (cm *ConfigManager) syncModelsWithLiteLLM(desiredModels []ModelConfig) error {
	cm.modelsMutex.Lock()
	defer cm.modelsMutex.Unlock()

	// Build set of desired models
	desiredSet := make(map[string]ModelConfig)
	for _, model := range desiredModels {
		// Extract namespace and poolName from ModelInfo
		namespace, _ := model.ModelInfo["tokenpool_namespace"].(string)
		poolName, _ := model.ModelInfo["tokenpool"].(string)
		if namespace == "" || poolName == "" {
			log.Printf("Skipping model %s - missing namespace or poolName in ModelInfo", model.ModelName)
			continue
		}
		key := syncModelKey(namespace, poolName, model.ModelInfo)
		desiredSet[key] = model
	}

	// Remove models that are no longer desired
	for key, registered := range cm.registeredModels {
		if _, exists := desiredSet[key]; !exists {
			if registered.DBModelID != "" {
				if err := cm.removeModelFromLiteLLM(registered.DBModelID); err != nil {
					log.Printf("Failed to remove model %s (ID: %s) from LiteLLM: %v", key, registered.DBModelID, err)
				} else {
					delete(cm.registeredModels, key)
					log.Printf("Removed model %s (ID: %s) from LiteLLM", key, registered.DBModelID)
				}
			} else {
				// No DB ID, just remove from tracking
				delete(cm.registeredModels, key)
				log.Printf("Removed model %s from tracking (no DB ID)", key)
			}
		}
	}

	// Add new models or update existing ones whose config has changed
	for key, model := range desiredSet {
		registered, exists := cm.registeredModels[key]
		if !exists {
			// New model — register it
			namespace, _ := model.ModelInfo["tokenpool_namespace"].(string)
			poolName, _ := model.ModelInfo["tokenpool"].(string)

			modelID, err := cm.addModelToLiteLLM(model)
			if err != nil {
				log.Printf("Failed to add model %s to LiteLLM: %v", key, err)
			} else {
				cm.registeredModels[key] = RegisteredModel{
					Config:    model,
					DBModelID: modelID,
					Namespace: namespace,
					PoolName:  poolName,
				}
				log.Printf("Added model %s to LiteLLM (ID: %s)", key, modelID)
			}
		} else if len(registered.Config.LiteLLMParams) == 0 {
			// Synced from LiteLLM API on startup (no local params stored) —
			// update our tracking to include the current desired config so
			// subsequent reconciliations can detect real changes.
			registered.Config = model
			cm.registeredModels[key] = registered
		} else if modelConfigChanged(registered.Config, model) {
			// Config has changed (e.g. rotated API key) — remove and re-add
			if registered.DBModelID != "" {
				if err := cm.removeModelFromLiteLLM(registered.DBModelID); err != nil {
					log.Printf("Failed to remove stale model %s for update: %v", key, err)
					continue
				}
			}
			namespace, _ := model.ModelInfo["tokenpool_namespace"].(string)
			poolName, _ := model.ModelInfo["tokenpool"].(string)

			modelID, err := cm.addModelToLiteLLM(model)
			if err != nil {
				log.Printf("Failed to re-add model %s after update: %v", key, err)
				// Remove from tracking so next reconciliation retries
				delete(cm.registeredModels, key)
			} else {
				cm.registeredModels[key] = RegisteredModel{
					Config:    model,
					DBModelID: modelID,
					Namespace: namespace,
					PoolName:  poolName,
				}
				log.Printf("Updated model %s in LiteLLM (new ID: %s)", key, modelID)
			}
		}
	}

	return nil
}

// addModelToLiteLLM adds a model via the /model/new API and returns the model ID
func (cm *ConfigManager) addModelToLiteLLM(model ModelConfig) (string, error) {
	payload := map[string]interface{}{
		"model_name":     model.ModelName,
		"litellm_params": model.LiteLLMParams,
		"model_info":     model.ModelInfo,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal model payload: %w", err)
	}

	req, err := http.NewRequest("POST", cm.litellmURL+"/model/new", bytes.NewBuffer(body))
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cm.litellmMasterKey)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("LiteLLM API returned status %d: %s", resp.StatusCode, string(respBody))
	}

	// Parse response to get model ID
	var result map[string]interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("failed to parse response: %w", err)
	}

	// LiteLLM returns the model ID in the response
	modelID := ""
	if id, ok := result["model_id"].(string); ok {
		modelID = id
	} else if info, ok := result["model_info"].(map[string]interface{}); ok {
		if id, ok := info["id"].(string); ok {
			modelID = id
		}
	}

	return modelID, nil
}

// removeModelFromLiteLLM removes a model via the /model/delete API using the database ID
func (cm *ConfigManager) removeModelFromLiteLLM(modelID string) error {
	payload := map[string]interface{}{
		"id": modelID,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal delete payload: %w", err)
	}

	req, err := http.NewRequest("POST", cm.litellmURL+"/model/delete", bytes.NewBuffer(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cm.litellmMasterKey)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	// Accept 200, 404 (already deleted), etc.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("LiteLLM API returned status %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// syncExistingModels queries LiteLLM for existing models and populates registeredModels
func (cm *ConfigManager) syncExistingModels() error {
	req, err := http.NewRequest("GET", cm.litellmURL+"/model/info", nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+cm.litellmMasterKey)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("LiteLLM API returned status %d", resp.StatusCode)
	}

	var result struct {
		Data []struct {
			ModelName string `json:"model_name"`
			ModelInfo struct {
				ID                 string `json:"id"`
				TokenPool          string `json:"tokenpool"`
				TokenPoolNamespace string `json:"tokenpool_namespace"`
				ProviderModel      string `json:"provider_model"`
			} `json:"model_info"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("failed to decode response: %w", err)
	}

	cm.modelsMutex.Lock()
	defer cm.modelsMutex.Unlock()

	for _, model := range result.Data {
		// Only track models that were created by us (have tokenpool metadata)
		if model.ModelInfo.TokenPool != "" && model.ModelInfo.TokenPoolNamespace != "" {
			info := map[string]interface{}{
				"tokenpool_namespace": model.ModelInfo.TokenPoolNamespace,
				"tokenpool":           model.ModelInfo.TokenPool,
			}
			if model.ModelInfo.ProviderModel != "" {
				info["provider_model"] = model.ModelInfo.ProviderModel
			}
			key := syncModelKey(model.ModelInfo.TokenPoolNamespace, model.ModelInfo.TokenPool, info)
			cm.registeredModels[key] = RegisteredModel{
				Config: ModelConfig{
					ModelName: model.ModelName,
				},
				DBModelID: model.ModelInfo.ID,
				Namespace: model.ModelInfo.TokenPoolNamespace,
				PoolName:  model.ModelInfo.TokenPool,
			}
			log.Printf("Synced existing model %s (ID: %s, pool: %s/%s)", model.ModelName, model.ModelInfo.ID, model.ModelInfo.TokenPoolNamespace, model.ModelInfo.TokenPool)
		} else if model.ModelInfo.TokenPool != "" {
			// Legacy model without namespace - will be cleaned up on next sync
			log.Printf("Found legacy model %s (ID: %s, pool: %s) without namespace - will be re-registered", model.ModelName, model.ModelInfo.ID, model.ModelInfo.TokenPool)
		}
	}

	return nil
}

func (cm *ConfigManager) getTokenPools(ctx context.Context) ([]unstructured.Unstructured, error) {
	gvr := schema.GroupVersionResource{
		Group:    "tokens.datarobot.com",
		Version:  "v1alpha1",
		Resource: "tokenpools",
	}

	// If watchNamespace is set, only list TokenPools from that namespace
	var list *unstructured.UnstructuredList
	var err error
	if cm.watchNamespace != "" {
		list, err = cm.dynamicClient.Resource(gvr).Namespace(cm.watchNamespace).List(ctx, metav1.ListOptions{})
	} else {
		list, err = cm.dynamicClient.Resource(gvr).List(ctx, metav1.ListOptions{})
	}
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}

func (cm *ConfigManager) getVirtualNodes(ctx context.Context) ([]corev1.Node, error) {
	nodes, err := cm.k8sClient.CoreV1().Nodes().List(ctx, metav1.ListOptions{
		LabelSelector: "tokens.datarobot.com/virtual-node=true",
	})
	if err != nil {
		return nil, err
	}

	return nodes.Items, nil
}

func (cm *ConfigManager) buildLiteLLMConfig(tokenPools []unstructured.Unstructured, virtualNodes []corev1.Node) LiteLLMConfig {
	// Path to custom auth Python module (mounted via ConfigMap)
	customAuthPath := getEnv("CUSTOM_AUTH_PATH", "tokenpool_auth.user_api_key_auth")

	config := LiteLLMConfig{
		ModelList: []ModelConfig{},
		GeneralSettings: map[string]interface{}{
			"master_key":  "sk-test-master-key",
			"custom_auth": customAuthPath,
		},
		LiteLLMSettings: map[string]interface{}{
			"drop_params": true,
			"set_verbose": true,
			// Custom callback using proxy-only hooks (async_post_call_success_hook)
			// These fire immediately, not batched like GenericAPILogger
			// The module is loaded from /config/tokenpool_auth.py via projected volume
			"callbacks": "tokenpool_auth.tokenpool_callback",
		},
	}

	// Create a map of TokenPool name to virtual node (only Ready nodes)
	nodeMap := make(map[string]corev1.Node)
	notReadyCount := 0
	for _, node := range virtualNodes {
		if poolName, ok := node.Labels["tokens.datarobot.com/pool-name"]; ok {
			if isNodeReady(node) {
				nodeMap[poolName] = node
			} else {
				notReadyCount++
			}
		}
	}
	if notReadyCount > 0 {
		log.Printf("Skipping %d virtual nodes (not Ready)", notReadyCount)
	}

	// Build model configurations for each TokenPool
	hasMultiProviderPools := false
	skippedPools := 0

	for _, tokenPool := range tokenPools {
		poolName := tokenPool.GetName()
		model := cm.getNestedString(tokenPool.Object, "spec", "model")
		tokenPoolNamespace := tokenPool.GetNamespace()

		// Check for external-type TokenPool
		gatewayEndpoint := cm.getNestedString(tokenPool.Object, "spec", "gateway", "endpoint")
		if gatewayEndpoint != "" {
			// External pool: register with external endpoint + DR API token
			secretName := cm.getNestedString(tokenPool.Object, "spec", "gateway", "secretRef", "name")
			secretKey := cm.getNestedString(tokenPool.Object, "spec", "gateway", "secretRef", "key")

			apiToken, err := cm.getSecretValue(tokenPoolNamespace, secretName, secretKey)
			if err != nil {
				log.Printf("Skipping external pool %s - cannot read DR API token: %v", poolName, err)
				continue
			}

			// Build provider list: explicit providers or single-provider fallback
			providers := cm.getProviders(tokenPool.Object)
			if len(providers) == 0 {
				// No providers declared: single deployment using spec.model as upstream ID
				providers = []providerRoute{{Model: model}}
			}
			if len(providers) > 1 {
				hasMultiProviderPools = true
			}

			for _, provider := range providers {
				modelConfig := ModelConfig{
					ModelName: model, // Logical name — same for all providers in the group
					LiteLLMParams: map[string]interface{}{
						"model":    fmt.Sprintf("openai/%s", provider.Model),
						"api_base": gatewayEndpoint,
						"api_key":  apiToken,
					},
					ModelInfo: map[string]interface{}{
						"mode":                "chat",
						"tokenpool":           poolName,
						"tokenpool_namespace": tokenPoolNamespace,
					},
				}
				if provider.TokensPerMinute > 0 {
					modelConfig.ModelInfo["tpm"] = provider.TokensPerMinute
				}
				if provider.RequestsPerMinute > 0 {
					modelConfig.ModelInfo["rpm"] = provider.RequestsPerMinute
				}
				// Include provider model in info for multi-provider tracking
				if len(providers) > 1 {
					modelConfig.ModelInfo["provider_model"] = provider.Model
				}
				config.ModelList = append(config.ModelList, modelConfig)
				log.Printf("Added gateway model: %s/%s (%s) -> %s via %s",
					tokenPoolNamespace, poolName, model, gatewayEndpoint, provider.Model)
			}
			continue
		}

		// Backend-ref path: require Ready virtual node
		if _, hasNode := nodeMap[poolName]; !hasNode {
			skippedPools++
			continue
		}

		// Find backend service name: prefer annotation override, fall back to backendRef.name.
		// This allows backends like DynamoGraphDeployment (where the serving service
		// has a different name than the CR) to specify the correct service.
		backendServiceName := tokenPool.GetAnnotations()["tokens.datarobot.com/backend-service"]
		if backendServiceName == "" {
			backendServiceName = cm.getNestedString(tokenPool.Object, "spec", "backendRef", "name")
		}
		if backendServiceName == "" {
			log.Printf("Skipping TokenPool %s - no backend reference", poolName)
			continue
		}

		// Build service URL (use TokenPool's namespace for service lookup)
		serviceURL, err := cm.buildServiceURL(backendServiceName, tokenPoolNamespace)
		if err != nil {
			log.Printf("Skipping TokenPool %s - %v", poolName, err)
			continue
		}

		modelConfig := ModelConfig{
			ModelName: model,
			LiteLLMParams: map[string]interface{}{
				"model":    fmt.Sprintf("openai/%s", model),
				"api_base": serviceURL,
				"api_key":  "dummy-key", // Backend doesn't require auth
			},
			ModelInfo: map[string]interface{}{
				"mode":               "chat",
				"tokenpool":          poolName,
				"tokenpool_namespace": tokenPoolNamespace,
			},
		}

		config.ModelList = append(config.ModelList, modelConfig)
		log.Printf("Added model configuration: %s/%s (%s) -> %s", tokenPoolNamespace, poolName, model, serviceURL)
	}

	if skippedPools > 0 {
		log.Printf("Skipping %d backend TokenPools (no Ready virtual node)", skippedPools)
	}

	// Enable usage-based routing when any pool has multiple providers
	if hasMultiProviderPools {
		config.RouterSettings = map[string]interface{}{
			"routing_strategy":       "usage-based-routing",
			"enable_pre_call_checks": true,
		}
	}

	return config
}

func (cm *ConfigManager) buildServiceURL(backendName, namespace string) (string, error) {
	ctx := context.Background()
	service, err := cm.k8sClient.CoreV1().Services(namespace).Get(ctx, backendName, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("service %s not found in namespace %s: %w", backendName, namespace, err)
	}

	port := 8000
	if len(service.Spec.Ports) > 0 {
		port = int(service.Spec.Ports[0].Port)
	}

	return fmt.Sprintf("http://%s.%s.svc:%d/v1", service.Name, namespace, port), nil
}

func (cm *ConfigManager) updateConfigMap(ctx context.Context, config LiteLLMConfig) error {
	configYAML, err := yaml.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      cm.configMapName,
			Namespace: cm.namespace,
		},
		Data: map[string]string{
			"config.yaml": string(configYAML),
		},
	}

	// Try to update existing ConfigMap first
	existing, err := cm.k8sClient.CoreV1().ConfigMaps(cm.namespace).Get(ctx, cm.configMapName, metav1.GetOptions{})
	if err == nil {
		// Update existing
		existing.Data = configMap.Data
		_, err = cm.k8sClient.CoreV1().ConfigMaps(cm.namespace).Update(ctx, existing, metav1.UpdateOptions{})
		if err != nil {
			return fmt.Errorf("failed to update ConfigMap: %w", err)
		}
		log.Printf("Updated ConfigMap %s with %d models", cm.configMapName, len(config.ModelList))
	} else {
		// Create new
		_, err = cm.k8sClient.CoreV1().ConfigMaps(cm.namespace).Create(ctx, configMap, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("failed to create ConfigMap: %w", err)
		}
		log.Printf("Created ConfigMap %s with %d models", cm.configMapName, len(config.ModelList))
	}

	return nil
}

func (cm *ConfigManager) watchTokenPools() {
	for {
		log.Println("Starting TokenPool watcher...")

		gvr := schema.GroupVersionResource{
			Group:    "tokens.datarobot.com",
			Version:  "v1alpha1",
			Resource: "tokenpools",
		}

		watcher, err := cm.dynamicClient.Resource(gvr).Watch(context.Background(), metav1.ListOptions{})
		if err != nil {
			log.Printf("Failed to start TokenPool watcher: %v", err)
			time.Sleep(10 * time.Second)
			continue
		}

		for event := range watcher.ResultChan() {
			if event.Type == watch.Error {
				log.Printf("TokenPool watch error: %v", event.Object)
				break
			}

			tokenPool, ok := event.Object.(*unstructured.Unstructured)
			if !ok {
				continue
			}

			log.Printf("TokenPool %s event: %s", tokenPool.GetName(), event.Type)

			// Update configuration on any TokenPool change
			if err := cm.updateConfiguration(context.Background()); err != nil {
				log.Printf("Failed to update configuration: %v", err)
			}
		}

		watcher.Stop()
		log.Println("TokenPool watcher stopped, restarting...")
		time.Sleep(5 * time.Second)
	}
}

func (cm *ConfigManager) watchVirtualNodes() {
	for {
		log.Println("Starting virtual node watcher...")

		watcher, err := cm.k8sClient.CoreV1().Nodes().Watch(context.Background(), metav1.ListOptions{
			LabelSelector: "tokens.datarobot.com/virtual-node=true",
		})
		if err != nil {
			log.Printf("Failed to start virtual node watcher: %v", err)
			time.Sleep(10 * time.Second)
			continue
		}

		for event := range watcher.ResultChan() {
			if event.Type == watch.Error {
				log.Printf("Virtual node watch error: %v", event.Object)
				break
			}

			node, ok := event.Object.(*corev1.Node)
			if !ok {
				continue
			}

			log.Printf("Virtual node %s event: %s", node.Name, event.Type)

			// Update configuration on any virtual node change
			if err := cm.updateConfiguration(context.Background()); err != nil {
				log.Printf("Failed to update configuration: %v", err)
			}
		}

		watcher.Stop()
		log.Println("Virtual node watcher stopped, restarting...")
		time.Sleep(5 * time.Second)
	}
}

func (cm *ConfigManager) configHandler(w http.ResponseWriter, r *http.Request) {
	ctx := context.Background()

	// Get current configuration
	configMap, err := cm.k8sClient.CoreV1().ConfigMaps(cm.namespace).Get(ctx, cm.configMapName, metav1.GetOptions{})
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to get ConfigMap: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/yaml")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(configMap.Data["config.yaml"]))
}

// Helper functions

// redactConfig returns a deep copy of the config with api_key values replaced
// by a placeholder. This prevents real credentials from being written to
// ConfigMaps or served via the /config endpoint.
func redactConfig(config LiteLLMConfig) LiteLLMConfig {
	redacted := LiteLLMConfig{
		GeneralSettings:  config.GeneralSettings,
		LiteLLMSettings:  config.LiteLLMSettings,
		RouterSettings:   config.RouterSettings,
		CallbackSettings: config.CallbackSettings,
	}
	for _, m := range config.ModelList {
		mc := ModelConfig{
			ModelName: m.ModelName,
			ModelInfo: m.ModelInfo,
			LiteLLMParams: make(map[string]interface{}, len(m.LiteLLMParams)),
		}
		for k, v := range m.LiteLLMParams {
			if k == "api_key" {
				if s, ok := v.(string); ok && s != "dummy-key" {
					mc.LiteLLMParams[k] = "REDACTED"
					continue
				}
			}
			mc.LiteLLMParams[k] = v
		}
		redacted.ModelList = append(redacted.ModelList, mc)
	}
	return redacted
}

// getSecretValue reads a key from a Kubernetes Secret.
func (cm *ConfigManager) getSecretValue(namespace, secretName, key string) (string, error) {
	secret, err := cm.k8sClient.CoreV1().Secrets(namespace).Get(
		context.Background(), secretName, metav1.GetOptions{},
	)
	if err != nil {
		return "", fmt.Errorf("secret %s/%s not found: %w", namespace, secretName, err)
	}

	value, ok := secret.Data[key]
	if !ok {
		return "", fmt.Errorf("key %q not found in secret %s/%s", key, namespace, secretName)
	}

	return string(value), nil
}

// getProviders extracts the providers list from a gateway TokenPool's unstructured object.
func (cm *ConfigManager) getProviders(obj map[string]interface{}) []providerRoute {
	spec, ok := obj["spec"].(map[string]interface{})
	if !ok {
		return nil
	}
	gw, ok := spec["gateway"].(map[string]interface{})
	if !ok {
		return nil
	}
	providersList, ok := gw["providers"].([]interface{})
	if !ok {
		return nil
	}

	var routes []providerRoute
	for _, p := range providersList {
		pm, ok := p.(map[string]interface{})
		if !ok {
			continue
		}
		route := providerRoute{}
		if m, ok := pm["model"].(string); ok {
			route.Model = m
		}
		if tpm, ok := pm["tokensPerMinute"].(float64); ok {
			route.TokensPerMinute = int32(tpm)
		}
		if rpm, ok := pm["requestsPerMinute"].(float64); ok {
			route.RequestsPerMinute = int32(rpm)
		}
		if route.Model != "" {
			routes = append(routes, route)
		}
	}
	return routes
}

func (cm *ConfigManager) getNestedString(obj map[string]interface{}, keys ...string) string {
	current := obj
	for _, key := range keys[:len(keys)-1] {
		if val, ok := current[key]; ok {
			if m, ok := val.(map[string]interface{}); ok {
				current = m
			} else {
				return ""
			}
		} else {
			return ""
		}
	}

	if val, ok := current[keys[len(keys)-1]]; ok {
		if str, ok := val.(string); ok {
			return str
		}
	}
	return ""
}

func isNodeReady(node corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

func readyHandler(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Ready"))
}

func getKubeConfig() (*rest.Config, error) {
	// Try in-cluster config first
	if config, err := rest.InClusterConfig(); err == nil {
		return config, nil
	}

	// Fall back to kubeconfig file
	kubeconfigPath := os.Getenv("KUBECONFIG_PATH")
	if kubeconfigPath == "" {
		kubeconfigPath = clientcmd.RecommendedHomeFile
	}

	return clientcmd.BuildConfigFromFlags("", kubeconfigPath)
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}