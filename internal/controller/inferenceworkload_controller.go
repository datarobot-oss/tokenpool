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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	tokensv1alpha1 "github.com/datarobot-oss/tokenpool/api/v1alpha1"
)

// InferenceWorkloadReconciler reconciles an InferenceWorkload object
type InferenceWorkloadReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// PodCliqueSet GVK for Grove
var podCliqueSetGVK = schema.GroupVersionKind{
	Group:   "grove.io",
	Version: "v1alpha1",
	Kind:    "PodCliqueSet",
}

const (
	inferenceWorkloadFinalizer = "tokens.datarobot.com/inferenceworkload-finalizer"
	defaultGatewayURL          = "http://litellm-proxy:4000/v1"
	leaseImage                 = "registry.k8s.io/pause:3.9"
	// Grove requires PCS name + longest clique name <= 45 characters for pod naming.
	groveMaxCombinedNameLength = 45
	// Length of the hash suffix used when truncating PCS names (e.g., "-a1b2c3").
	hashSuffixLength = 7
)

// pcsName returns a PCS name that, combined with the longest clique name,
// stays within Grove's 45-character limit. If the IW name is short enough
// it is used as-is; otherwise it is truncated and a hash suffix is appended
// for uniqueness.
func pcsName(iwName string, longestCliqueName int) string {
	maxPCSLen := groveMaxCombinedNameLength - longestCliqueName
	if maxPCSLen < 1 {
		maxPCSLen = 1
	}
	if len(iwName) <= maxPCSLen {
		return iwName
	}
	// Truncate and append a short hash of the full name for uniqueness.
	hash := sha256.Sum256([]byte(iwName))
	suffix := hex.EncodeToString(hash[:3]) // 6 hex chars
	if maxPCSLen < hashSuffixLength+1 {
		// Budget too small for prefix + separator + hash; use hash alone, truncated to fit.
		if maxPCSLen > len(suffix) {
			return suffix
		}
		return suffix[:maxPCSLen]
	}
	truncLen := maxPCSLen - hashSuffixLength
	return iwName[:truncLen] + "-" + suffix
}

//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=inferenceworkloads,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=inferenceworkloads/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=inferenceworkloads/finalizers,verbs=update
//+kubebuilder:rbac:groups=grove.io,resources=podcliquesets,verbs=get;list;watch;create;update;patch;delete

func (r *InferenceWorkloadReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Fetch the InferenceWorkload instance
	iw := &tokensv1alpha1.InferenceWorkload{}
	if err := r.Get(ctx, req.NamespacedName, iw); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Handle deletion
	if !iw.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(iw, inferenceWorkloadFinalizer) {
			// Cleanup: PodCliqueSet will be garbage collected via ownerReference
			controllerutil.RemoveFinalizer(iw, inferenceWorkloadFinalizer)
			if err := r.Update(ctx, iw); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if not present
	if !controllerutil.ContainsFinalizer(iw, inferenceWorkloadFinalizer) {
		controllerutil.AddFinalizer(iw, inferenceWorkloadFinalizer)
		if err := r.Update(ctx, iw); err != nil {
			return ctrl.Result{}, err
		}
	}

	logger.Info("Reconciling InferenceWorkload", "name", iw.Name)

	// Compute PCS name (may be truncated for Grove's 45-char limit)
	pcsNameStr := r.computePCSName(iw)

	// Build the PodCliqueSet
	pcs, err := r.buildPodCliqueSet(iw, pcsNameStr)
	if err != nil {
		logger.Error(err, "Failed to build PodCliqueSet")
		return ctrl.Result{}, r.updateStatus(ctx, iw, "Failed", err.Error())
	}

	// Set owner reference
	if err := controllerutil.SetControllerReference(iw, pcs, r.Scheme); err != nil {
		return ctrl.Result{}, err
	}

	// Create or update PodCliqueSet
	existingPCS := &unstructured.Unstructured{}
	existingPCS.SetGroupVersionKind(podCliqueSetGVK)
	err = r.Get(ctx, client.ObjectKey{Namespace: iw.Namespace, Name: pcsNameStr}, existingPCS)
	if err != nil {
		if errors.IsNotFound(err) {
			logger.Info("Creating PodCliqueSet", "name", pcsNameStr)
			if err := r.Create(ctx, pcs); err != nil {
				logger.Error(err, "Failed to create PodCliqueSet")
				return ctrl.Result{}, r.updateStatus(ctx, iw, "Failed", err.Error())
			}
		} else {
			return ctrl.Result{}, err
		}
	} else {
		// Update existing PodCliqueSet
		pcs.SetResourceVersion(existingPCS.GetResourceVersion())
		if err := r.Update(ctx, pcs); err != nil {
			if errors.IsConflict(err) {
				// Transient conflict — requeue without marking Failed
				logger.Info("PodCliqueSet conflict, requeueing", "error", err)
				return ctrl.Result{Requeue: true}, nil
			}
			logger.Error(err, "Failed to update PodCliqueSet")
			return ctrl.Result{}, r.updateStatus(ctx, iw, "Failed", err.Error())
		}
	}

	// Update status
	if err := r.updateStatusFromPCS(ctx, iw, pcsNameStr); err != nil {
		logger.Error(err, "Failed to update status")
	}

	// Requeue while not yet Running so we don't miss PCS status updates
	if iw.Status.Phase != "Running" {
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	return ctrl.Result{}, nil
}

func (r *InferenceWorkloadReconciler) computePCSName(iw *tokensv1alpha1.InferenceWorkload) string {
	longestClique := len("app")
	for _, token := range iw.Spec.Tokens {
		cliqueName := fmt.Sprintf("%s-lease", token.Name)
		if len(cliqueName) > longestClique {
			longestClique = len(cliqueName)
		}
	}
	return pcsName(iw.Name, longestClique)
}

func (r *InferenceWorkloadReconciler) buildPodCliqueSet(iw *tokensv1alpha1.InferenceWorkload, pcsNameStr string) (*unstructured.Unstructured, error) {
	cliques := []interface{}{}

	// Build lease cliques for each token
	for _, token := range iw.Spec.Tokens {
		leaseClique := r.buildLeaseClique(iw, token)
		cliques = append(cliques, leaseClique)
	}

	// Build app clique
	appClique, err := r.buildAppClique(iw)
	if err != nil {
		return nil, err
	}
	cliques = append(cliques, appClique)

	// Build PodCliqueSet
	pcs := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "grove.io/v1alpha1",
			"kind":       "PodCliqueSet",
			"metadata": map[string]interface{}{
				"name":      pcsNameStr,
				"namespace": iw.Namespace,
			},
			"spec": map[string]interface{}{
				"replicas": int64(iw.Spec.Workload.Replicas),
				"template": map[string]interface{}{
					"cliqueStartupType": "CliqueStartupTypeInOrder",
					"cliques":           cliques,
				},
			},
		},
	}

	return pcs, nil
}

func (r *InferenceWorkloadReconciler) buildLeaseClique(iw *tokensv1alpha1.InferenceWorkload, token tokensv1alpha1.InferenceTokenSpec) map[string]interface{} {
	// Determine tenant ID
	tenantId := token.TenantId
	if tenantId == "" {
		tenantId = iw.Namespace
	}

	// Build annotations for implicit entitlement
	// Use entitlement-name annotation for predictable secret naming
	entitlementName := fmt.Sprintf("%s-%s-entitlement", iw.Name, token.Name)
	annotations := map[string]interface{}{
		CreateEntitlementAnnotation: "true",
		TenantIDAnnotation:          tenantId,
		PoolAnnotation:              token.Pool,
		EntitlementNameAnnotation:   entitlementName,
	}

	// Add optional annotations
	if token.ServiceClass != "" {
		annotations[ServiceClassAnnotation] = string(token.ServiceClass)
	}
	if token.TokensPerSecond > 0 {
		annotations[TokensPerSecondAnnotation] = strconv.Itoa(int(token.TokensPerSecond))
	}
	if token.KvCacheGiB > 0 {
		annotations[KvCacheGiBAnnotation] = strconv.Itoa(int(token.KvCacheGiB))
	}
	if token.Concurrency > 0 {
		annotations[ConcurrencyAnnotation] = strconv.Itoa(int(token.Concurrency))
	}

	// Build resource requests for virtual node scheduling
	resources := map[string]interface{}{}
	if token.TokensPerSecond > 0 {
		resources["ai.datarobot.com/tokens-per-second"] = strconv.Itoa(int(token.TokensPerSecond))
	}
	if token.KvCacheGiB > 0 {
		resources["ai.datarobot.com/kv-cache-gib"] = strconv.Itoa(int(token.KvCacheGiB))
	}

	// Use unique roleName for each token's lease clique
	roleName := fmt.Sprintf("%s-lease", token.Name)

	// Pool node value includes namespace for namespace-scoped virtual nodes.
	// Must match the format used by the virtual node provider and entitlement controller.
	poolNodeValue := fmt.Sprintf("%s--%s", iw.Namespace, token.Pool)

	clique := map[string]interface{}{
		"name": fmt.Sprintf("%s-lease", token.Name),
		"labels": map[string]interface{}{
			"app":                            fmt.Sprintf("%s-%s-lease", iw.Name, token.Name),
			"tokens.datarobot.com/workload":  iw.Name,
			"tokens.datarobot.com/token":     token.Name,
			"tokens.datarobot.com/component": "lease",
		},
		"annotations": annotations,
		"spec": map[string]interface{}{
			"roleName": roleName,
			"replicas": int64(1),
			"podSpec": map[string]interface{}{
				"containers": []interface{}{
					map[string]interface{}{
						"name":  "lease",
						"image": leaseImage,
						"resources": map[string]interface{}{
							"requests": resources,
							"limits":   resources,
						},
					},
				},
				"nodeSelector": map[string]interface{}{
					"tokens.datarobot.com/pool-node": poolNodeValue,
				},
				"tolerations": []interface{}{
					map[string]interface{}{
						"key":      "tokens.datarobot.com/tokenpool",
						"operator": "Equal",
						"value":    poolNodeValue,
						"effect":   "NoSchedule",
					},
				},
			},
		},
	}

	return clique
}

func (r *InferenceWorkloadReconciler) buildAppClique(iw *tokensv1alpha1.InferenceWorkload) (map[string]interface{}, error) {
	// Convert containers to unstructured, adding env vars for API keys
	containers := []interface{}{}
	for _, c := range iw.Spec.Workload.Containers {
		containerMap, err := r.containerToMap(c)
		if err != nil {
			return nil, err
		}

		// Add token API key env vars
		env, _ := containerMap["env"].([]interface{})
		if env == nil {
			env = []interface{}{}
		}

		for _, token := range iw.Spec.Tokens {
			// Add API key env var from secret
			// Secret name pattern: {workload}-{token}-lease-{replicaIdx}-entitlement-api-key
			// Since we can't know the exact secret name (random suffix), we use an init container
			// But for InferenceWorkload, we use a different approach: predictable secret names
			// by using entitlement-name annotation
			env = append(env, map[string]interface{}{
				"name": token.APIKeyEnvVar,
				"valueFrom": map[string]interface{}{
					"secretKeyRef": map[string]interface{}{
						"name": fmt.Sprintf("%s-%s-entitlement-api-key", iw.Name, token.Name),
						"key":  "api-key",
					},
				},
			})
		}

		// Add gateway URL env var
		gatewayURL := iw.Spec.GatewayURL
		if gatewayURL == "" {
			gatewayURL = defaultGatewayURL
		}
		env = append(env, map[string]interface{}{
			"name":  "TOKEN_FACTORY_GATEWAY_URL",
			"value": gatewayURL,
		})

		containerMap["env"] = env
		containers = append(containers, containerMap)
	}

	// Build podSpec
	podSpec := map[string]interface{}{
		"containers": containers,
	}

	// Add optional fields
	if iw.Spec.Workload.ServiceAccountName != "" {
		podSpec["serviceAccountName"] = iw.Spec.Workload.ServiceAccountName
	}
	if len(iw.Spec.Workload.NodeSelector) > 0 {
		nodeSelector := map[string]interface{}{}
		for k, v := range iw.Spec.Workload.NodeSelector {
			nodeSelector[k] = v
		}
		podSpec["nodeSelector"] = nodeSelector
	}
	if len(iw.Spec.Workload.Tolerations) > 0 {
		tolerations := []interface{}{}
		for _, t := range iw.Spec.Workload.Tolerations {
			tolMap := map[string]interface{}{}
			if t.Key != "" {
				tolMap["key"] = t.Key
			}
			if t.Operator != "" {
				tolMap["operator"] = string(t.Operator)
			}
			if t.Value != "" {
				tolMap["value"] = t.Value
			}
			if t.Effect != "" {
				tolMap["effect"] = string(t.Effect)
			}
			tolerations = append(tolerations, tolMap)
		}
		podSpec["tolerations"] = tolerations
	}
	if len(iw.Spec.Workload.Volumes) > 0 {
		volumes := []interface{}{}
		for _, v := range iw.Spec.Workload.Volumes {
			volMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&v)
			if err != nil {
				return nil, err
			}
			volumes = append(volumes, volMap)
		}
		podSpec["volumes"] = volumes
	}
	if len(iw.Spec.Workload.ImagePullSecrets) > 0 {
		secrets := []interface{}{}
		for _, s := range iw.Spec.Workload.ImagePullSecrets {
			secrets = append(secrets, map[string]interface{}{"name": s.Name})
		}
		podSpec["imagePullSecrets"] = secrets
	}

	clique := map[string]interface{}{
		"name": "app",
		"labels": map[string]interface{}{
			"app":                            fmt.Sprintf("%s-app", iw.Name),
			"tokens.datarobot.com/workload":  iw.Name,
			"tokens.datarobot.com/component": "app",
		},
		"spec": map[string]interface{}{
			"roleName": "app",
			"replicas": int64(1),
			"podSpec":  podSpec,
		},
	}

	return clique, nil
}

func (r *InferenceWorkloadReconciler) containerToMap(c corev1.Container) (map[string]interface{}, error) {
	containerMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&c)
	if err != nil {
		return nil, err
	}
	return containerMap, nil
}

func (r *InferenceWorkloadReconciler) updateStatus(ctx context.Context, iw *tokensv1alpha1.InferenceWorkload, phase, message string) error {
	iw.Status.Phase = phase

	// Update condition
	condition := metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		LastTransitionTime: metav1.Now(),
		Reason:             phase,
		Message:            message,
	}
	if phase == "Running" {
		condition.Status = metav1.ConditionTrue
	}

	// Find and update or append condition
	found := false
	for i, c := range iw.Status.Conditions {
		if c.Type == "Ready" {
			iw.Status.Conditions[i] = condition
			found = true
			break
		}
	}
	if !found {
		iw.Status.Conditions = append(iw.Status.Conditions, condition)
	}

	return r.Status().Update(ctx, iw)
}

func (r *InferenceWorkloadReconciler) updateStatusFromPCS(ctx context.Context, iw *tokensv1alpha1.InferenceWorkload, pcsNameStr string) error {
	// Get the PodCliqueSet status
	pcs := &unstructured.Unstructured{}
	pcs.SetGroupVersionKind(podCliqueSetGVK)
	if err := r.Get(ctx, client.ObjectKey{Namespace: iw.Namespace, Name: pcsNameStr}, pcs); err != nil {
		if errors.IsNotFound(err) {
			return r.updateStatus(ctx, iw, "Pending", "PodCliqueSet not found")
		}
		return err
	}

	// Extract status from PCS
	// PodCliqueSet uses availableReplicas/replicas, not a phase field
	status, _, _ := unstructured.NestedMap(pcs.Object, "status")
	phase := "Pending"
	if status != nil {
		availableReplicas, _ := status["availableReplicas"].(int64)
		replicas, _ := status["replicas"].(int64)
		if replicas > 0 && availableReplicas >= replicas {
			phase = "Running"
		}
	}

	iw.Status.Phase = phase
	iw.Status.PodCliqueSetName = pcsNameStr
	iw.Status.Replicas = iw.Spec.Workload.Replicas

	// Check entitlement statuses
	entitlementStatuses := []tokensv1alpha1.InferenceTokenStatus{}
	for _, token := range iw.Spec.Tokens {
		entStatus := tokensv1alpha1.InferenceTokenStatus{
			Name:       token.Name,
			Phase:      "Pending",
			SecretName: fmt.Sprintf("%s-%s-entitlement-api-key", iw.Name, token.Name),
		}

		// Check if secret exists
		secret := &corev1.Secret{}
		secretName := fmt.Sprintf("%s-%s-entitlement-api-key", iw.Name, token.Name)
		if err := r.Get(ctx, client.ObjectKey{Namespace: iw.Namespace, Name: secretName}, secret); err == nil {
			entStatus.Phase = "Bound"
		}

		entitlementStatuses = append(entitlementStatuses, entStatus)
	}
	iw.Status.Entitlements = entitlementStatuses

	// Update ready condition
	return r.updateStatus(ctx, iw, phase, "")
}

// SetupWithManager sets up the controller with the Manager.
func (r *InferenceWorkloadReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Watch owned PodCliqueSets so we re-reconcile when their status changes
	pcs := &unstructured.Unstructured{}
	pcs.SetGroupVersionKind(podCliqueSetGVK)

	return ctrl.NewControllerManagedBy(mgr).
		For(&tokensv1alpha1.InferenceWorkload{}).
		Owns(pcs).
		Owns(&corev1.Secret{}).
		Complete(r)
}
