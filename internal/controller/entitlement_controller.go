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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	tokensv1alpha1 "github.com/datarobot-oss/tokenpool/api/v1alpha1"
)

// RedisClient interface for runtime state sync
type RedisClient interface {
	GetInFlight(ctx context.Context, entitlementID string) (int64, error)
}

// EntitlementReconciler reconciles a TokenEntitlement object
type EntitlementReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	Redis  RedisClient // Optional: set to enable runtime state sync
}

// LiteLLMKeyRequest represents a request to generate a LiteLLM virtual key
type LiteLLMKeyRequest struct {
	Models   []string          `json:"models"`
	Metadata map[string]string `json:"metadata"`
	KeyAlias string            `json:"key_alias,omitempty"`
	UserID   string            `json:"user_id"` // Required: use tenant_id for key ownership
	TPMLimit int               `json:"tpm_limit,omitempty"`
	RPMLimit int               `json:"rpm_limit,omitempty"`
	Duration string            `json:"duration,omitempty"`
}

// LiteLLMKeyResponse represents the response from generating a LiteLLM key
type LiteLLMKeyResponse struct {
	Key       string      `json:"key"`
	Token     string      `json:"token,omitempty"`
	ExpiresAt string      `json:"expires,omitempty"`
	Error     interface{} `json:"error,omitempty"`
}

// LiteLLMDeleteKeyRequest represents a request to delete a LiteLLM key
type LiteLLMDeleteKeyRequest struct {
	Keys []string `json:"keys"`
}

//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenentitlements,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenentitlements/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenentitlements/finalizers,verbs=update
//+kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups="",resources=pods/status,verbs=get;update;patch
//+kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete

// Entitlement phases
const (
	EntitlementPhasePending              = "Pending"
	EntitlementPhaseActive               = "Active"
	EntitlementPhaseExpired              = "Expired"
	EntitlementPhaseScheduled            = "Scheduled"
	EntitlementPhaseBound                = "Bound"
	EntitlementPhaseInsufficientCapacity = "InsufficientCapacity"
)

// Constants for lease pod configuration
const (
	PoolNodeLabel            = "tokens.datarobot.com/pool-node"
	EntitlementLabel         = "tokens.datarobot.com/entitlement"
	TokensPerSecondResource  = "ai.datarobot.com/tokens-per-second"
	KvCacheGiBResource       = "ai.datarobot.com/kv-cache-gib"
	ConcurrencySlotsResource = "ai.datarobot.com/concurrency-slots"
	LeaseImageDefault        = "pause:latest"
)

// Annotations for implicit entitlement pattern (Phase 5)
const (
	// CreateEntitlementAnnotation triggers automatic entitlement creation for a pod
	CreateEntitlementAnnotation = "tokens.datarobot.com/create-entitlement"
	// TenantIDAnnotation specifies the tenant ID for the implicit entitlement
	TenantIDAnnotation = "tokens.datarobot.com/tenant-id"
	// PoolAnnotation specifies the pool name for the implicit entitlement
	PoolAnnotation = "tokens.datarobot.com/pool"
	// ServiceClassAnnotation specifies the service class for the implicit entitlement
	ServiceClassAnnotation = "tokens.datarobot.com/service-class"
	// TokensPerSecondAnnotation specifies tokens per second (overrides resource requests)
	TokensPerSecondAnnotation = "tokens.datarobot.com/tokens-per-second"
	// KvCacheGiBAnnotation specifies KV cache in GiB (overrides resource requests)
	KvCacheGiBAnnotation = "tokens.datarobot.com/kv-cache-gib"
	// ConcurrencyAnnotation specifies concurrency limit
	ConcurrencyAnnotation = "tokens.datarobot.com/concurrency"
	// EntitlementNameAnnotation allows specifying a custom entitlement name (for predictable secret names)
	EntitlementNameAnnotation = "tokens.datarobot.com/entitlement-name"
	// APIKeySecretAnnotation is added to lease pods after the API key secret is created
	// This allows app pods to discover the secret name without listing all secrets
	APIKeySecretAnnotation = "tokens.datarobot.com/api-key-secret"
)

const entitlementFinalizer = "tokens.datarobot.com/entitlement-finalizer"

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *EntitlementReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Fetch the TokenEntitlement instance
	entitlement := &tokensv1alpha1.TokenEntitlement{}
	err := r.Get(ctx, req.NamespacedName, entitlement)
	if err != nil {
		if errors.IsNotFound(err) {
			logger.Info("TokenEntitlement resource not found, ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get TokenEntitlement")
		return ctrl.Result{}, err
	}

	// Handle deletion with finalizer
	if !entitlement.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(entitlement, entitlementFinalizer) {
			// Run cleanup logic
			logger.Info("Running finalizer for entitlement", "name", entitlement.Name)
			if err := r.cleanupLiteLLMKey(ctx, entitlement); err != nil {
				logger.Error(err, "Failed to cleanup LiteLLM key during deletion")
				// Continue anyway to allow deletion
			}
			if err := r.cleanupLeasePod(ctx, entitlement); err != nil {
				logger.Error(err, "Failed to cleanup lease pod during deletion")
			}

			// Remove finalizer
			controllerutil.RemoveFinalizer(entitlement, entitlementFinalizer)
			if err := r.Update(ctx, entitlement); err != nil {
				return ctrl.Result{}, err
			}
			logger.Info("Finalizer completed for entitlement", "name", entitlement.Name)
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if not present
	if !controllerutil.ContainsFinalizer(entitlement, entitlementFinalizer) {
		controllerutil.AddFinalizer(entitlement, entitlementFinalizer)
		if err := r.Update(ctx, entitlement); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Apply defaults to entitlement spec (for conditional defaults like sloTargetMs)
	defaultsModified, err := r.applyDefaults(ctx, entitlement)
	if err != nil {
		logger.Error(err, "Failed to apply defaults")
		return ctrl.Result{}, err
	}
	if defaultsModified {
		if err := r.Update(ctx, entitlement); err != nil {
			logger.Error(err, "Failed to update entitlement with defaults")
			return ctrl.Result{}, err
		}
		// Requeue to reconcile with updated spec
		return ctrl.Result{Requeue: true}, nil
	}

	logger.Info("Reconciling TokenEntitlement",
		"name", entitlement.Name,
		"namespace", entitlement.Namespace,
		"tenantId", entitlement.Spec.TenantId,
		"phase", entitlement.Status.Phase)

	// Reconcile the TokenEntitlement
	result, err := r.reconcileEntitlement(ctx, entitlement)
	if err != nil {
		logger.Error(err, "Failed to reconcile TokenEntitlement")
		return result, err
	}

	logger.Info("Successfully reconciled TokenEntitlement",
		"name", entitlement.Name,
		"phase", entitlement.Status.Phase)
	return result, nil
}

// reconcileEntitlement handles the main reconciliation logic
func (r *EntitlementReconciler) reconcileEntitlement(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	now := time.Now()

	// Check if now is within [startTime, endTime]
	inTimeRange := r.isInTimeRange(entitlement, now)

	if !inTimeRange {
		// Ensure any existing lease Pod is deleted
		if err := r.cleanupLeasePod(ctx, entitlement); err != nil {
			logger.Error(err, "Failed to cleanup lease pod when out of time range")
			return ctrl.Result{RequeueAfter: time.Minute}, err
		}

		// Set appropriate phase
		newPhase := EntitlementPhasePending
		if entitlement.Spec.LeaseInterval != nil && entitlement.Spec.LeaseInterval.EndTime != nil && now.After(entitlement.Spec.LeaseInterval.EndTime.Time) {
			newPhase = EntitlementPhaseExpired
		}

		if err := r.updatePhase(ctx, entitlement, newPhase); err != nil {
			return ctrl.Result{}, err
		}

		// Schedule for next transition if pending
		if newPhase == EntitlementPhasePending && entitlement.Spec.LeaseInterval != nil && entitlement.Spec.LeaseInterval.StartTime != nil {
			delay := entitlement.Spec.LeaseInterval.StartTime.Sub(now)
			if delay > 0 {
				return ctrl.Result{RequeueAfter: delay}, nil
			}
		}

		return ctrl.Result{}, nil
	}

	// We are in time range - ensure lease pod exists and is correct
	result, err := r.ensureLeasePod(ctx, entitlement)
	if err != nil {
		logger.Error(err, "Failed to ensure lease pod")
		return ctrl.Result{RequeueAfter: time.Minute}, err
	}

	// Check lease pod status and update entitlement phase accordingly
	if err := r.updateStatusFromPod(ctx, entitlement); err != nil {
		logger.Error(err, "Failed to update status from pod")
		return ctrl.Result{RequeueAfter: time.Minute}, err
	}

	// If entitlement is Bound but has no API key secret, try to generate one
	// This handles the case where a previous API key generation failed
	if entitlement.Status.Phase == EntitlementPhaseBound && entitlement.Status.APIKeySecretRef == nil {
		if err := r.generateLiteLLMKey(ctx, entitlement); err != nil {
			logger.Error(err, "Failed to generate LiteLLM key for entitlement", "entitlement", entitlement.Name)
			// Requeue to retry API key generation
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
		logger.Info("Generated LiteLLM key for entitlement", "entitlement", entitlement.Name)
	}

	// Sync runtime state from Redis if available
	if entitlement.Status.Phase == EntitlementPhaseBound && r.Redis != nil {
		if err := r.syncRuntimeState(ctx, entitlement); err != nil {
			logger.Error(err, "Failed to sync runtime state", "entitlement", entitlement.Name)
			// Don't fail reconciliation for runtime state sync errors
		}
	}

	// Schedule for expiration if we have an end time
	if entitlement.Spec.LeaseInterval != nil && entitlement.Spec.LeaseInterval.EndTime != nil {
		delay := entitlement.Spec.LeaseInterval.EndTime.Sub(now)
		if delay > 0 && delay < result.RequeueAfter {
			result.RequeueAfter = delay
		}
	}

	// Requeue every 60 seconds for runtime state sync when bound
	if entitlement.Status.Phase == EntitlementPhaseBound && r.Redis != nil {
		if result.RequeueAfter == 0 || result.RequeueAfter > 60*time.Second {
			result.RequeueAfter = 60 * time.Second
		}
	}

	return result, nil
}

// isInTimeRange checks if current time is within [startTime, endTime]
func (r *EntitlementReconciler) isInTimeRange(entitlement *tokensv1alpha1.TokenEntitlement, now time.Time) bool {
	// If no lease interval is specified, entitlement is always in range
	if entitlement.Spec.LeaseInterval == nil {
		return true
	}

	// Check start time
	if entitlement.Spec.LeaseInterval.StartTime != nil && now.Before(entitlement.Spec.LeaseInterval.StartTime.Time) {
		return false
	}

	// Check end time
	if entitlement.Spec.LeaseInterval.EndTime != nil && now.After(entitlement.Spec.LeaseInterval.EndTime.Time) {
		return false
	}

	return true
}

// updatePhase updates the entitlement phase if it has changed
func (r *EntitlementReconciler) updatePhase(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement, newPhase string) error {
	if entitlement.Status.Phase != newPhase {
		logger := log.FromContext(ctx)
		originalPhase := entitlement.Status.Phase
		entitlement.Status.Phase = newPhase

		// Clean up LiteLLM key and secret when leaving Bound phase
		if originalPhase == EntitlementPhaseBound && newPhase != EntitlementPhaseBound {
			if err := r.cleanupLiteLLMKey(ctx, entitlement); err != nil {
				logger.Error(err, "Failed to cleanup LiteLLM key", "entitlement", entitlement.Name)
				// Continue with phase transition even if cleanup fails
			}
			entitlement.Status.APIKeySecretRef = nil
			logger.Info("Cleared API key reference for entitlement", "entitlement", entitlement.Name)
		}

		if err := r.Status().Update(ctx, entitlement); err != nil {
			return fmt.Errorf("failed to update entitlement phase: %w", err)
		}

		logger.Info("Updated TokenEntitlement phase",
			"name", entitlement.Name,
			"from", originalPhase,
			"to", newPhase)

		// Generate LiteLLM key after transitioning to Bound phase
		// This must happen after the status update so LiteLLM sees the Bound phase
		if newPhase == EntitlementPhaseBound && entitlement.Status.APIKeySecretRef == nil {
			if err := r.generateLiteLLMKey(ctx, entitlement); err != nil {
				logger.Error(err, "Failed to generate LiteLLM key for entitlement", "entitlement", entitlement.Name)
				// Don't fail the phase transition, but log the error
				// The next reconciliation will retry API key generation
			} else {
				logger.Info("Generated LiteLLM key for entitlement", "entitlement", entitlement.Name)
			}
		}
	}
	return nil
}

// validateTokenPool checks that the referenced TokenPool exists
func (r *EntitlementReconciler) validateTokenPool(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) error {
	tokenPool := &tokensv1alpha1.TokenPool{}

	// TokenPool is now namespace-scoped, look in the same namespace as the entitlement
	err := r.Get(ctx, client.ObjectKey{
		Name:      entitlement.Spec.PoolRef.Name,
		Namespace: entitlement.Namespace,
	}, tokenPool)

	if err != nil {
		return fmt.Errorf("referenced TokenPool %q not found in namespace %q: %w", entitlement.Spec.PoolRef.Name, entitlement.Namespace, err)
	}

	return nil
}

// ensureLeasePod creates or updates the lease pod for the entitlement
// For implicit entitlements (with LeasePodRef), it binds to an existing pod instead of creating one
func (r *EntitlementReconciler) ensureLeasePod(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Check if this is an implicit entitlement (pod-triggered)
	if entitlement.Spec.LeasePodRef != nil {
		return r.bindToExistingLeasePod(ctx, entitlement)
	}

	// Standard entitlement: create a lease pod
	podName := fmt.Sprintf("%s-lease", entitlement.Name)

	// Check if pod already exists
	var existingPod corev1.Pod
	podKey := types.NamespacedName{
		Namespace: entitlement.Namespace,
		Name:      podName,
	}

	podExists := true
	if err := r.Get(ctx, podKey, &existingPod); err != nil {
		if errors.IsNotFound(err) {
			podExists = false
		} else {
			return ctrl.Result{}, fmt.Errorf("failed to get lease pod: %w", err)
		}
	}

	// Look up the TokenPool to determine if it's gateway-backed
	isGatewayPool := false
	if entitlement.Spec.PoolRef.Name != "" {
		var tokenPool tokensv1alpha1.TokenPool
		poolKey := types.NamespacedName{
			Namespace: entitlement.Namespace,
			Name:      entitlement.Spec.PoolRef.Name,
		}
		if err := r.Get(ctx, poolKey, &tokenPool); err != nil {
			if !errors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("failed to get token pool %s: %w", poolKey.Name, err)
			}
		} else {
			isGatewayPool = tokenPool.Spec.Gateway != nil
		}
	}

	// If pod doesn't exist or spec is out of date, create/update it
	if !podExists || r.isPodSpecOutdated(&existingPod, entitlement, isGatewayPool) {
		if podExists {
			// Delete the outdated pod first
			logger.Info("Deleting outdated lease pod", "pod", podName)
			if err := r.Delete(ctx, &existingPod); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to delete outdated pod: %w", err)
			}
			// Requeue to recreate the pod
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}

		// Create new lease pod
		pod := r.buildLeasePod(entitlement, podName, isGatewayPool)
		if err := controllerutil.SetControllerReference(entitlement, pod, r.Scheme); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to set controller reference: %w", err)
		}

		logger.Info("Creating lease pod", "pod", podName)
		if err := r.Create(ctx, pod); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to create lease pod: %w", err)
		}

		// Update entitlement status
		entitlement.Status.LeasePod = &tokensv1alpha1.LeasePod{
			Name: podName,
		}
		if err := r.updatePhase(ctx, entitlement, EntitlementPhaseActive); err != nil {
			return ctrl.Result{}, err
		}

		// Requeue to check pod status
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

// bindToExistingLeasePod binds an implicit entitlement to an existing lease pod
func (r *EntitlementReconciler) bindToExistingLeasePod(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	podName := entitlement.Spec.LeasePodRef.Name

	// Get the referenced pod
	var pod corev1.Pod
	podKey := types.NamespacedName{
		Namespace: entitlement.Namespace,
		Name:      podName,
	}

	if err := r.Get(ctx, podKey, &pod); err != nil {
		if errors.IsNotFound(err) {
			// Pod was deleted - the entitlement will be garbage collected via ownerReference
			logger.Info("Referenced lease pod not found", "pod", podName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get referenced lease pod: %w", err)
	}

	// Update entitlement status with the pod reference
	if entitlement.Status.LeasePod == nil || entitlement.Status.LeasePod.Name != podName {
		entitlement.Status.LeasePod = &tokensv1alpha1.LeasePod{
			Name: podName,
		}
		if err := r.Status().Update(ctx, entitlement); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update lease pod status: %w", err)
		}
	}

	logger.V(1).Info("Bound to existing lease pod", "pod", podName, "entitlement", entitlement.Name)
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

// cleanupLeasePod deletes the lease pod for the entitlement
// For implicit entitlements (LeasePodRef set), we do NOT delete the pod since
// it was created externally and the entitlement is owned by the pod, not vice versa.
func (r *EntitlementReconciler) cleanupLeasePod(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) error {
	logger := log.FromContext(ctx)

	if entitlement.Status.LeasePod == nil {
		return nil
	}

	podName := entitlement.Status.LeasePod.Name

	// For implicit entitlements (pod-triggered), do NOT delete the lease pod.
	// The pod was created externally (by Grove/user), and the entitlement is owned
	// by the pod via ownerReference. The pod's lifecycle is controlled by its creator.
	if entitlement.Spec.LeasePodRef != nil {
		logger.Info("Implicit entitlement: not deleting externally-created lease pod",
			"entitlement", entitlement.Name,
			"podName", podName)
		// Just clear the status reference
		entitlement.Status.LeasePod = nil
		if err := r.Status().Update(ctx, entitlement); err != nil {
			return fmt.Errorf("failed to clear lease pod status: %w", err)
		}
		return nil
	}

	// Standard entitlement: delete the lease pod we created
	podKey := types.NamespacedName{
		Namespace: entitlement.Namespace,
		Name:      podName,
	}

	var pod corev1.Pod
	if err := r.Get(ctx, podKey, &pod); err == nil {
		logger.Info("Deleting lease pod", "pod", podName)
		if err := r.Delete(ctx, &pod); err != nil {
			return fmt.Errorf("failed to delete lease pod: %w", err)
		}
	} else if !errors.IsNotFound(err) {
		return fmt.Errorf("failed to get lease pod for deletion: %w", err)
	}

	// Clear the lease pod from status
	entitlement.Status.LeasePod = nil
	if err := r.Status().Update(ctx, entitlement); err != nil {
		return fmt.Errorf("failed to clear lease pod status: %w", err)
	}

	logger.Info("Released pod lease",
		"entitlement", entitlement.Name,
		"podName", podName)

	return nil
}

// buildLeasePod creates a lease pod for the entitlement.
// When isGatewayPool is true, kvCacheGiB is omitted from resource requests
// since external pools have no KV cache dimension.
func (r *EntitlementReconciler) buildLeasePod(entitlement *tokensv1alpha1.TokenEntitlement, podName string, isGatewayPool bool) *corev1.Pod {
	// Build resource requirements
	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{},
		Limits:   corev1.ResourceList{},
	}

	// Extract QoS parameters with defaults
	serviceClass := tokensv1alpha1.ServiceClassGuaranteed
	var concurrency int32 = 4 // default

	if entitlement.Spec.QoS != nil && entitlement.Spec.QoS.ServiceClass != "" {
		serviceClass = entitlement.Spec.QoS.ServiceClass
	}

	if entitlement.Spec.Resources != nil && entitlement.Spec.Resources.Concurrency > 0 {
		concurrency = entitlement.Spec.Resources.Concurrency
	}

	// Protected classes (dedicated, guaranteed, elastic) reserve baseline capacity
	// on the virtual node via lease pod resource requests. This ensures the
	// entitlement only binds when sufficient capacity exists, and drives autoscaling.
	// Elastic entitlements flex at runtime (shrinkage/burst) but require baseline
	// capacity at scheduling time to avoid binding into a pool that cannot serve them.
	//
	// Spot entitlements don't reserve capacity -- they bind immediately and
	// runtime enforcement happens in the auth service.
	isProtected := serviceClass == tokensv1alpha1.ServiceClassDedicated ||
		serviceClass == tokensv1alpha1.ServiceClassGuaranteed ||
		serviceClass == tokensv1alpha1.ServiceClassElastic

	if isProtected {
		tokensPerSecond, kvCacheGiB, _ := getEntitlementResources(entitlement)

		if tokensPerSecond > 0 {
			quantity := resource.NewQuantity(int64(tokensPerSecond), resource.DecimalSI)
			resources.Requests[TokensPerSecondResource] = *quantity
			resources.Limits[TokensPerSecondResource] = *quantity
		}

		if kvCacheGiB > 0 && !isGatewayPool {
			quantity := resource.NewQuantity(int64(kvCacheGiB), resource.DecimalSI)
			resources.Requests[KvCacheGiBResource] = *quantity
			resources.Limits[KvCacheGiBResource] = *quantity
		}

		if concurrency > 0 {
			quantity := resource.NewQuantity(int64(concurrency), resource.DecimalSI)
			resources.Requests[ConcurrencySlotsResource] = *quantity
			resources.Limits[ConcurrencySlotsResource] = *quantity
		}
	}
	// For spot: resources remain empty, pod schedules without reserving capacity

	// Pool node value includes namespace for namespace-scoped virtual nodes
	poolNodeValue := fmt.Sprintf("%s--%s", entitlement.Namespace, entitlement.Spec.PoolRef.Name)
	
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: entitlement.Namespace,
			Labels: map[string]string{
				EntitlementLabel: entitlement.Name,
				"app":            "lease-pod",
				"tenant-id":      entitlement.Spec.TenantId,
			},
		},
		Spec: corev1.PodSpec{
			NodeSelector: map[string]string{
				PoolNodeLabel: poolNodeValue,
			},
			Tolerations: []corev1.Toleration{
				{
					Key:      "tokens.datarobot.com/tokenpool",
					Operator: corev1.TolerationOpEqual,
					Value:    poolNodeValue,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
			Containers: []corev1.Container{
				{
					Name:      "lease",
					Image:     LeaseImageDefault,
					Resources: resources,
				},
			},
			RestartPolicy:                 corev1.RestartPolicyAlways,
			TerminationGracePeriodSeconds: ptr.To[int64](0),
		},
	}
}

// isPodSpecOutdated checks if the pod spec needs to be updated.
// When isGatewayPool is true, kvCacheGiB is not checked since external pools have no KV cache.
func (r *EntitlementReconciler) isPodSpecOutdated(pod *corev1.Pod, entitlement *tokensv1alpha1.TokenEntitlement, isGatewayPool bool) bool {
	// Check if labels match
	if pod.Labels[EntitlementLabel] != entitlement.Name {
		return true
	}

	// Check if node selector matches (namespace-scoped pool node value)
	expectedPoolNodeValue := fmt.Sprintf("%s--%s", entitlement.Namespace, entitlement.Spec.PoolRef.Name)
	if pod.Spec.NodeSelector[PoolNodeLabel] != expectedPoolNodeValue {
		return true
	}

	// Check if resources match (if container exists)
	if len(pod.Spec.Containers) == 0 {
		return true
	}

	container := pod.Spec.Containers[0]

	// Spot entitlements don't reserve resources - pod should have empty resource requests.
	// Protected classes (dedicated, guaranteed, elastic) reserve baseline capacity.
	sc := tokensv1alpha1.ServiceClassGuaranteed
	if entitlement.Spec.QoS != nil && entitlement.Spec.QoS.ServiceClass != "" {
		sc = entitlement.Spec.QoS.ServiceClass
	}
	isProtected := sc == tokensv1alpha1.ServiceClassDedicated ||
		sc == tokensv1alpha1.ServiceClassGuaranteed ||
		sc == tokensv1alpha1.ServiceClassElastic
	if !isProtected {
		// For spot, the pod should NOT have resource requests
		if len(container.Resources.Requests) > 0 {
			return true
		}
		return false
	}

	// Protected entitlements: check if resources match
	tokensPerSecond, kvCacheGiB, _ := getEntitlementResources(entitlement)

	// Check tokens per second resource
	if tokensPerSecond > 0 {
		expected := resource.NewQuantity(int64(tokensPerSecond), resource.DecimalSI)
		if !container.Resources.Requests[TokensPerSecondResource].Equal(*expected) {
			return true
		}
	}

	// Check kv cache resource
	if isGatewayPool {
		// Gateway pools have no KV cache dimension — pod should not request it
		if _, hasKvCache := container.Resources.Requests[KvCacheGiBResource]; hasKvCache {
			return true
		}
	} else if kvCacheGiB > 0 {
		expected := resource.NewQuantity(int64(kvCacheGiB), resource.DecimalSI)
		if !container.Resources.Requests[KvCacheGiBResource].Equal(*expected) {
			return true
		}
	}

	// Check concurrency slots resource
	var concurrency int32 = 4 // default
	if entitlement.Spec.Resources != nil && entitlement.Spec.Resources.Concurrency > 0 {
		concurrency = entitlement.Spec.Resources.Concurrency
	}
	if concurrency > 0 {
		expected := resource.NewQuantity(int64(concurrency), resource.DecimalSI)
		if !container.Resources.Requests[ConcurrencySlotsResource].Equal(*expected) {
			return true
		}
	}

	return false
}

// updateStatusFromPod checks the pod status and updates entitlement accordingly
func (r *EntitlementReconciler) updateStatusFromPod(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) error {
	logger := log.FromContext(ctx)

	if entitlement.Status.LeasePod == nil {
		return nil
	}

	podKey := types.NamespacedName{
		Namespace: entitlement.Namespace,
		Name:      entitlement.Status.LeasePod.Name,
	}

	var pod corev1.Pod
	if err := r.Get(ctx, podKey, &pod); err != nil {
		if errors.IsNotFound(err) {
			// Pod was deleted - update status
			logger.Info("Lease pod was deleted", "pod", entitlement.Status.LeasePod.Name)
			entitlement.Status.LeasePod = nil
			return r.updatePhase(ctx, entitlement, EntitlementPhasePending)
		}
		return fmt.Errorf("failed to get lease pod: %w", err)
	}

	// Update phase based on pod status
	switch pod.Status.Phase {
	case corev1.PodRunning:
		return r.updatePhase(ctx, entitlement, EntitlementPhaseBound)
	case corev1.PodPending:
		// Check if it's due to insufficient resources
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
				if condition.Reason == "Unschedulable" {
					return r.updatePhase(ctx, entitlement, EntitlementPhaseInsufficientCapacity)
				}
			}
		}
		return r.updatePhase(ctx, entitlement, EntitlementPhasePending)
	case corev1.PodFailed:
		logger.Info("Lease pod failed, cleaning up", "pod", pod.Name)
		// Clean up failed pod and reset status
		if err := r.Delete(ctx, &pod); err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("failed to delete failed pod: %w", err)
		}
		entitlement.Status.LeasePod = nil
		return r.updatePhase(ctx, entitlement, EntitlementPhasePending)
	default:
		return r.updatePhase(ctx, entitlement, EntitlementPhasePending)
	}
}

// generateLiteLLMKey creates a LiteLLM virtual key for the entitlement and stores it in a Secret
func (r *EntitlementReconciler) generateLiteLLMKey(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) error {
	logger := log.FromContext(ctx)

	liteLLMURL := os.Getenv("LITELLM_URL")
	if liteLLMURL == "" {
		liteLLMURL = "http://litellm-proxy:4000"
	}

	masterKey := os.Getenv("LITELLM_MASTER_KEY")
	if masterKey == "" {
		masterKey = "sk-test-master-key"
	}

	// Get the TokenPool to determine the model
	tokenPool := &tokensv1alpha1.TokenPool{}
	if err := r.Get(ctx, client.ObjectKey{
		Name:      entitlement.Spec.PoolRef.Name,
		Namespace: entitlement.Namespace,
	}, tokenPool); err != nil {
		return fmt.Errorf("failed to get TokenPool: %w", err)
	}

	// Calculate rate limits from entitlement spec (using nested resources with defaults)
	tokensPerSecond, _, _ := getEntitlementResources(entitlement)
	tpmLimit := int(tokensPerSecond) * 60 // tokens per second -> tokens per minute
	rpmLimit := 480                       // default requests per minute

	// Get service class with nil-safe default
	serviceClass := tokensv1alpha1.ServiceClassGuaranteed
	if entitlement.Spec.QoS != nil && entitlement.Spec.QoS.ServiceClass != "" {
		serviceClass = entitlement.Spec.QoS.ServiceClass
	}

	// Calculate duration if end time is specified
	var duration string
	if entitlement.Spec.LeaseInterval != nil && entitlement.Spec.LeaseInterval.EndTime != nil {
		remaining := time.Until(entitlement.Spec.LeaseInterval.EndTime.Time)
		if remaining > 0 {
			// LiteLLM accepts duration like "30d", "24h", "60m"
			if remaining.Hours() >= 24 {
				days := int(remaining.Hours() / 24)
				duration = fmt.Sprintf("%dd", days)
			} else {
				duration = fmt.Sprintf("%dh", int(remaining.Hours()))
			}
		}
	}

	// Prepare LiteLLM key request with metadata for auth service
	// UserID is set to tenant_id - this enables:
	// 1. Key ownership: tenant can query/manage their own keys
	// 2. Key deletion: master key can delete keys with user_id set
	// 3. Audit trail: keys are associated with the tenant
	keyReq := LiteLLMKeyRequest{
		Models: []string{tokenPool.Spec.Model},
		Metadata: map[string]string{
			"tenant_id":        entitlement.Spec.TenantId,
			"entitlement_name": entitlement.Name,
			"namespace":        entitlement.Namespace,
			"pool":             entitlement.Spec.PoolRef.Name,
			"service_class":    string(serviceClass),
		},
		KeyAlias: fmt.Sprintf("entitlement-%s-%s", entitlement.Namespace, entitlement.Name),
		UserID:   entitlement.Spec.TenantId, // Use tenant_id for key ownership
		TPMLimit: tpmLimit,
		RPMLimit: rpmLimit,
		Duration: duration,
	}

	reqBody, err := json.Marshal(keyReq)
	if err != nil {
		return fmt.Errorf("failed to marshal LiteLLM key request: %w", err)
	}

	// Make HTTP request to LiteLLM
	httpReq, err := http.NewRequestWithContext(ctx, "POST", liteLLMURL+"/key/generate", bytes.NewBuffer(reqBody))
	if err != nil {
		return fmt.Errorf("failed to create HTTP request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+masterKey)

	httpClient := &http.Client{Timeout: 30 * time.Second}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("failed to call LiteLLM: %w", err)
	}
	defer resp.Body.Close()

	var keyResp LiteLLMKeyResponse
	if err := json.NewDecoder(resp.Body).Decode(&keyResp); err != nil {
		return fmt.Errorf("failed to decode LiteLLM response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		// Handle "alias already exists" by deleting only the conflicting key and retrying
		errMsg := fmt.Sprintf("%v", keyResp.Error)
		if resp.StatusCode == http.StatusBadRequest && strings.Contains(errMsg, "already exists") {
			logger.Info("LiteLLM key alias already exists, deleting conflicting key and retrying",
				"entitlement", entitlement.Name, "alias", keyReq.KeyAlias)
			if err := r.deleteLiteLLMKeyByAlias(ctx, liteLLMURL, masterKey, keyReq.KeyAlias); err != nil {
				logger.Error(err, "Failed to delete conflicting LiteLLM key by alias")
			}
			// Retry key generation
			retryReq, _ := http.NewRequestWithContext(ctx, "POST", liteLLMURL+"/key/generate", bytes.NewBuffer(reqBody))
			retryReq.Header.Set("Content-Type", "application/json")
			retryReq.Header.Set("Authorization", "Bearer "+masterKey)
			retryResp, retryErr := httpClient.Do(retryReq)
			if retryErr != nil {
				return fmt.Errorf("failed to retry LiteLLM key generation: %w", retryErr)
			}
			defer retryResp.Body.Close()
			keyResp = LiteLLMKeyResponse{}
			if err := json.NewDecoder(retryResp.Body).Decode(&keyResp); err != nil {
				return fmt.Errorf("failed to decode LiteLLM retry response: %w", err)
			}
			if retryResp.StatusCode != http.StatusOK {
				return fmt.Errorf("LiteLLM retry returned error (status %d): %v", retryResp.StatusCode, keyResp.Error)
			}
		} else {
			return fmt.Errorf("LiteLLM returned error (status %d): %v", resp.StatusCode, keyResp.Error)
		}
	}

	if keyResp.Key == "" {
		return fmt.Errorf("LiteLLM returned empty key")
	}

	// Create a Secret to store the API key
	secretName := fmt.Sprintf("%s-api-key", entitlement.Name)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: entitlement.Namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "tokenpool-controller",
				"tokens.datarobot.com/entitlement": entitlement.Name,
			},
		},
		Type: corev1.SecretTypeOpaque,
		StringData: map[string]string{
			"api-key": keyResp.Key,
		},
	}

	// Set owner reference so the secret is deleted when the entitlement is deleted
	if err := controllerutil.SetControllerReference(entitlement, secret, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on secret: %w", err)
	}

	// Create or update the secret
	if err := r.Create(ctx, secret); err != nil {
		if errors.IsAlreadyExists(err) {
			// Update existing secret
			existingSecret := &corev1.Secret{}
			if err := r.Get(ctx, client.ObjectKey{Name: secretName, Namespace: entitlement.Namespace}, existingSecret); err != nil {
				return fmt.Errorf("failed to get existing secret: %w", err)
			}
			existingSecret.StringData = secret.StringData
			if err := r.Update(ctx, existingSecret); err != nil {
				return fmt.Errorf("failed to update secret: %w", err)
			}
		} else {
			return fmt.Errorf("failed to create secret: %w", err)
		}
	}

	// Update entitlement status with secret reference only
	// Note: API key is stored ONLY in the Secret, not in the entitlement status
	entitlement.Status.APIKeySecretRef = &tokensv1alpha1.SecretReference{
		Name: secretName,
		Key:  "api-key",
	}

	if err := r.Status().Update(ctx, entitlement); err != nil {
		return fmt.Errorf("failed to update entitlement status: %w", err)
	}

	logger.Info("Created LiteLLM virtual key",
		"entitlement", entitlement.Name,
		"secret", secretName,
		"tpm_limit", tpmLimit,
		"rpm_limit", rpmLimit,
		"model", tokenPool.Spec.Model)

	// For implicit entitlements, annotate the lease pod with the secret name
	// This allows app pods to discover the secret without needing to list all secrets
	if entitlement.Spec.LeasePodRef != nil {
		var leasePod corev1.Pod
		podKey := types.NamespacedName{
			Namespace: entitlement.Namespace,
			Name:      entitlement.Spec.LeasePodRef.Name,
		}
		if err := r.Get(ctx, podKey, &leasePod); err == nil {
			if leasePod.Annotations == nil {
				leasePod.Annotations = make(map[string]string)
			}
			if leasePod.Annotations[APIKeySecretAnnotation] != secretName {
				leasePod.Annotations[APIKeySecretAnnotation] = secretName
				if err := r.Update(ctx, &leasePod); err != nil {
					logger.Error(err, "Failed to annotate lease pod with secret name",
						"pod", leasePod.Name, "secret", secretName)
					// Don't fail - the secret was created successfully
				} else {
					logger.Info("Annotated lease pod with API key secret",
						"pod", leasePod.Name, "secret", secretName)
				}
			}
		}
	}

	return nil
}

// cleanupLiteLLMKey deletes the LiteLLM virtual key and associated secret
func (r *EntitlementReconciler) cleanupLiteLLMKey(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) error {
	logger := log.FromContext(ctx)

	// Only cleanup if we have a key to delete
	if entitlement.Status.APIKeySecretRef == nil {
		return nil
	}

	liteLLMURL := os.Getenv("LITELLM_URL")
	if liteLLMURL == "" {
		liteLLMURL = "http://litellm-proxy:4000"
	}

	masterKey := os.Getenv("LITELLM_MASTER_KEY")
	if masterKey == "" {
		masterKey = "sk-test-master-key"
	}

	// Try to get the API key from the secret for deletion by key value.
	// If the secret was deleted out-of-band, fall back to deletion by alias.
	var apiKey string
	secret := &corev1.Secret{}
	err := r.Get(ctx, client.ObjectKey{
		Name:      entitlement.Status.APIKeySecretRef.Name,
		Namespace: entitlement.Namespace,
	}, secret)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("failed to get secret: %w", err)
		}
		// Secret deleted out-of-band: delete by alias to ensure upstream key is revoked
		logger.Info("Secret not found, deleting LiteLLM key by alias", "entitlement", entitlement.Name)
		alias := fmt.Sprintf("entitlement-%s-%s", entitlement.Namespace, entitlement.Name)
		if err := r.deleteLiteLLMKeyByAlias(ctx, liteLLMURL, masterKey, alias); err != nil {
			logger.Error(err, "Failed to delete LiteLLM key by alias", "alias", alias)
		}
	} else {
		apiKey = string(secret.Data[entitlement.Status.APIKeySecretRef.Key])
	}

	// Delete the key in LiteLLM by key value if we have it
	if apiKey != "" {
		deleteReq := LiteLLMDeleteKeyRequest{Keys: []string{apiKey}}

		reqBody, err := json.Marshal(deleteReq)
		if err != nil {
			return fmt.Errorf("failed to marshal delete request: %w", err)
		}

		httpReq, err := http.NewRequestWithContext(ctx, "POST", liteLLMURL+"/key/delete", bytes.NewBuffer(reqBody))
		if err != nil {
			return fmt.Errorf("failed to create HTTP request: %w", err)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+masterKey)

		httpClient := &http.Client{Timeout: 10 * time.Second}
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			logger.Error(err, "Failed to delete LiteLLM key", "entitlement", entitlement.Name)
			// Continue to delete secret even if LiteLLM delete fails
		} else {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				logger.Info("Deleted LiteLLM virtual key", "entitlement", entitlement.Name)
			} else {
				logger.Info("LiteLLM key delete returned non-OK status", "status", resp.StatusCode)
			}
		}
	}

	// Delete the secret (it should be garbage collected via owner reference,
	// but we delete it explicitly to ensure cleanup)
	if entitlement.Status.APIKeySecretRef != nil {
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      entitlement.Status.APIKeySecretRef.Name,
				Namespace: entitlement.Namespace,
			},
		}
		if err := r.Delete(ctx, secret); err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("failed to delete secret: %w", err)
		}
		logger.Info("Deleted API key secret", "secret", entitlement.Status.APIKeySecretRef.Name)
	}

	return nil
}

// deleteLiteLLMKeyByAlias deletes a single LiteLLM key by its alias.
// This is used to resolve alias conflicts without affecting other keys
// belonging to the same tenant.
func (r *EntitlementReconciler) deleteLiteLLMKeyByAlias(ctx context.Context, liteLLMURL, masterKey, alias string) error {
	deleteReq := struct {
		KeyAliases []string `json:"key_aliases"`
	}{
		KeyAliases: []string{alias},
	}

	reqBody, err := json.Marshal(deleteReq)
	if err != nil {
		return fmt.Errorf("failed to marshal delete request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", liteLLMURL+"/key/delete", bytes.NewBuffer(reqBody))
	if err != nil {
		return fmt.Errorf("failed to create delete request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+masterKey)

	httpClient := &http.Client{Timeout: 10 * time.Second}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("failed to delete key by alias: %w", err)
	}
	resp.Body.Close()

	return nil
}

// applyDefaults applies default values to entitlement fields that require conditional logic
func (r *EntitlementReconciler) applyDefaults(ctx context.Context, ent *tokensv1alpha1.TokenEntitlement) (bool, error) {
	modified := false
	logger := log.FromContext(ctx)

	// Initialize QoS block if nil
	if ent.Spec.QoS == nil {
		ent.Spec.QoS = &tokensv1alpha1.QoSSpec{}
		modified = true
	}

	// Default service class to guaranteed
	if ent.Spec.QoS.ServiceClass == "" {
		ent.Spec.QoS.ServiceClass = tokensv1alpha1.ServiceClassGuaranteed
		modified = true
	}

	// Default SLO for guaranteed class only (conditional default)
	if ent.Spec.QoS.ServiceClass == tokensv1alpha1.ServiceClassGuaranteed && ent.Spec.QoS.SLOTargetMs == 0 {
		ent.Spec.QoS.SLOTargetMs = 500
		modified = true
	}

	// Initialize resources block if nil
	if ent.Spec.Resources == nil {
		ent.Spec.Resources = &tokensv1alpha1.EntitlementResources{}
		modified = true
	}

	// Default tokens per second
	if ent.Spec.Resources.TokensPerSecond == 0 {
		ent.Spec.Resources.TokensPerSecond = 100
		modified = true
	}

	// Default KV cache
	if ent.Spec.Resources.KvCacheGiB == 0 {
		ent.Spec.Resources.KvCacheGiB = 2
		modified = true
	}

	// Default concurrency
	if ent.Spec.Resources.Concurrency == 0 {
		ent.Spec.Resources.Concurrency = 4
		modified = true
	}

	if modified {
		logger.Info("Applied defaults to entitlement",
			"name", ent.Name,
			"serviceClass", ent.Spec.QoS.ServiceClass,
			"tokensPerSecond", ent.Spec.Resources.TokensPerSecond,
			"kvCacheGiB", ent.Spec.Resources.KvCacheGiB,
			"concurrency", ent.Spec.Resources.Concurrency)
	}

	return modified, nil
}

// syncRuntimeState syncs runtime state from Redis to entitlement status
func (r *EntitlementReconciler) syncRuntimeState(ctx context.Context, entitlement *tokensv1alpha1.TokenEntitlement) error {
	logger := log.FromContext(ctx)

	// Build entitlement ID as used by auth service
	entitlementID := fmt.Sprintf("%s/%s", entitlement.Namespace, entitlement.Name)

	inFlight, err := r.Redis.GetInFlight(ctx, entitlementID)
	if err != nil {
		return fmt.Errorf("failed to get in-flight count: %w", err)
	}

	now := metav1.Now()
	newState := &tokensv1alpha1.RuntimeState{
		InFlight:     int32(inFlight),
		LastSyncTime: &now,
	}

	// Check if update is needed
	if entitlement.Status.RuntimeState != nil &&
		entitlement.Status.RuntimeState.InFlight == newState.InFlight {
		// Only update LastSyncTime periodically to reduce API calls
		if entitlement.Status.RuntimeState.LastSyncTime != nil &&
			time.Since(entitlement.Status.RuntimeState.LastSyncTime.Time) < 30*time.Second {
			return nil
		}
	}

	entitlement.Status.RuntimeState = newState
	if err := r.Status().Update(ctx, entitlement); err != nil {
		return fmt.Errorf("failed to update runtime state: %w", err)
	}

	logger.V(1).Info("Synced runtime state",
		"entitlement", entitlement.Name,
		"inFlight", inFlight)

	return nil
}

// reconcilePodTriggeredEntitlement creates or updates an entitlement for a pod with the create-entitlement annotation
func (r *EntitlementReconciler) reconcilePodTriggeredEntitlement(ctx context.Context, pod *corev1.Pod) error {
	logger := log.FromContext(ctx)

	// Check if pod has the create-entitlement annotation
	if pod.Annotations == nil || pod.Annotations[CreateEntitlementAnnotation] != "true" {
		return nil
	}

	// Extract required annotations
	tenantID := pod.Annotations[TenantIDAnnotation]
	poolName := pod.Annotations[PoolAnnotation]

	if tenantID == "" || poolName == "" {
		logger.Info("Pod has create-entitlement annotation but missing required annotations",
			"pod", pod.Name,
			"tenantId", tenantID,
			"pool", poolName)
		return nil
	}

	// Determine entitlement name: use custom name annotation if provided, otherwise derive from pod name
	entitlementName := pod.Annotations[EntitlementNameAnnotation]
	if entitlementName == "" {
		entitlementName = fmt.Sprintf("%s-entitlement", pod.Name)
	}

	// Check if entitlement already exists
	existingEnt := &tokensv1alpha1.TokenEntitlement{}
	err := r.Get(ctx, types.NamespacedName{
		Namespace: pod.Namespace,
		Name:      entitlementName,
	}, existingEnt)

	if err == nil {
		// Entitlement already exists, nothing to do
		logger.V(1).Info("Entitlement already exists for pod", "pod", pod.Name, "entitlement", entitlementName)
		return nil
	}

	if !errors.IsNotFound(err) {
		return fmt.Errorf("failed to check for existing entitlement: %w", err)
	}

	// Build entitlement from pod annotations
	entitlement := r.buildEntitlementFromPod(pod, entitlementName, tenantID, poolName)

	// Set owner reference so entitlement is deleted when pod is deleted
	if err := controllerutil.SetOwnerReference(pod, entitlement, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference: %w", err)
	}

	// Create the entitlement
	if err := r.Create(ctx, entitlement); err != nil {
		return fmt.Errorf("failed to create entitlement for pod: %w", err)
	}

	logger.Info("Created entitlement for annotated pod",
		"pod", pod.Name,
		"entitlement", entitlementName,
		"tenantId", tenantID,
		"pool", poolName)

	return nil
}

// buildEntitlementFromPod creates an entitlement spec from pod annotations and resource requests
func (r *EntitlementReconciler) buildEntitlementFromPod(pod *corev1.Pod, entitlementName, tenantID, poolName string) *tokensv1alpha1.TokenEntitlement {
	// Extract resource values from annotations (preferred) or pod resource requests
	var tokensPerSecond, kvCacheGiB, concurrency int32

	// Check annotations first
	if tps := pod.Annotations[TokensPerSecondAnnotation]; tps != "" {
		if v, err := strconv.ParseInt(tps, 10, 32); err == nil {
			tokensPerSecond = int32(v)
		}
	}
	if kv := pod.Annotations[KvCacheGiBAnnotation]; kv != "" {
		if v, err := strconv.ParseInt(kv, 10, 32); err == nil {
			kvCacheGiB = int32(v)
		}
	}
	if conc := pod.Annotations[ConcurrencyAnnotation]; conc != "" {
		if v, err := strconv.ParseInt(conc, 10, 32); err == nil {
			concurrency = int32(v)
		}
	}

	// Fall back to resource requests if not in annotations
	if len(pod.Spec.Containers) > 0 {
		container := pod.Spec.Containers[0]
		if tokensPerSecond == 0 {
			if q, ok := container.Resources.Requests[TokensPerSecondResource]; ok {
				tokensPerSecond = int32(q.Value())
			}
		}
		if kvCacheGiB == 0 {
			if q, ok := container.Resources.Requests[KvCacheGiBResource]; ok {
				kvCacheGiB = int32(q.Value())
			}
		}
		if concurrency == 0 {
			if q, ok := container.Resources.Requests[ConcurrencySlotsResource]; ok {
				concurrency = int32(q.Value())
			}
		}
	}

	// Get service class from annotation, default to guaranteed
	serviceClass := tokensv1alpha1.ServiceClassGuaranteed
	if sc := pod.Annotations[ServiceClassAnnotation]; sc != "" {
		switch tokensv1alpha1.ServiceClass(sc) {
		case tokensv1alpha1.ServiceClassDedicated:
			serviceClass = tokensv1alpha1.ServiceClassDedicated
		case tokensv1alpha1.ServiceClassGuaranteed:
			serviceClass = tokensv1alpha1.ServiceClassGuaranteed
		case tokensv1alpha1.ServiceClassElastic:
			serviceClass = tokensv1alpha1.ServiceClassElastic
		case tokensv1alpha1.ServiceClassSpot:
			serviceClass = tokensv1alpha1.ServiceClassSpot
		}
		// Unknown values default to guaranteed (already set)
	}

	entitlement := &tokensv1alpha1.TokenEntitlement{
		ObjectMeta: metav1.ObjectMeta{
			Name:      entitlementName,
			Namespace: pod.Namespace,
			Labels: map[string]string{
				"tokens.datarobot.com/created-from-pod": pod.Name,
			},
		},
		Spec: tokensv1alpha1.TokenEntitlementSpec{
			TenantId: tenantID,
			PoolRef: tokensv1alpha1.PoolReference{
				Name: poolName,
			},
			LeasePodRef: &tokensv1alpha1.LeasePodReference{
				Name: pod.Name,
			},
			QoS: &tokensv1alpha1.QoSSpec{
				ServiceClass: serviceClass,
			},
		},
	}

	// Only set resources if any were specified
	if tokensPerSecond > 0 || kvCacheGiB > 0 || concurrency > 0 {
		entitlement.Spec.Resources = &tokensv1alpha1.EntitlementResources{}
		if tokensPerSecond > 0 {
			entitlement.Spec.Resources.TokensPerSecond = tokensPerSecond
		}
		if kvCacheGiB > 0 {
			entitlement.Spec.Resources.KvCacheGiB = kvCacheGiB
		}
		if concurrency > 0 {
			entitlement.Spec.Resources.Concurrency = concurrency
		}
	}

	return entitlement
}

// podToEntitlementRequests maps pods to entitlement reconcile requests
func (r *EntitlementReconciler) podToEntitlementRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return nil
	}

	// Check if this pod has the create-entitlement annotation
	if pod.Annotations == nil || pod.Annotations[CreateEntitlementAnnotation] != "true" {
		return nil
	}

	// Create entitlement if needed
	if err := r.reconcilePodTriggeredEntitlement(ctx, pod); err != nil {
		logger := log.FromContext(ctx)
		logger.Error(err, "Failed to reconcile pod-triggered entitlement", "pod", pod.Name)
	}

	// Return request to reconcile the entitlement (if it exists)
	// Use custom name if provided, otherwise derive from pod name
	entitlementName := pod.Annotations[EntitlementNameAnnotation]
	if entitlementName == "" {
		entitlementName = fmt.Sprintf("%s-entitlement", pod.Name)
	}
	return []reconcile.Request{
		{
			NamespacedName: types.NamespacedName{
				Namespace: pod.Namespace,
				Name:      entitlementName,
			},
		},
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *EntitlementReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&tokensv1alpha1.TokenEntitlement{}).
		Owns(&corev1.Pod{}).    // Watch pods owned by entitlements
		Owns(&corev1.Secret{}). // Watch secrets owned by entitlements
		// Watch all pods for create-entitlement annotation (implicit entitlement pattern)
		Watches(
			&corev1.Pod{},
			handler.EnqueueRequestsFromMapFunc(r.podToEntitlementRequests),
		).
		Complete(r)
}