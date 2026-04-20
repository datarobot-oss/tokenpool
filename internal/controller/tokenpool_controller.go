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
	stderrors "errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	tokensv1alpha1 "github.com/datarobot-oss/tokenpool/api/v1alpha1"
)

var dynamoGraphDeploymentGVK = schema.GroupVersionKind{
	Group:   "nvidia.com",
	Version: "v1alpha1",
	Kind:    "DynamoGraphDeployment",
}

// TokenPoolReconciler reconciles a TokenPool object
type TokenPoolReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// Autoscaling constants
const (
	// MaxReplicaSafetyLimit prevents runaway autoscaling by capping the maximum
	// number of replicas that can be requested. This is a safety bound, not a
	// performance limit. Production deployments may override via HPA maxReplicas.
	MaxReplicaSafetyLimit int32 = 100

	// DefaultMinReplicas is the default minimum replica count when MinReplicas is not set on the spec.
	DefaultMinReplicas int32 = 1
)

// getEffectiveMinReplicas returns the effective minimum replicas for a TokenPool.
// If MinReplicas is explicitly set on the spec, that value is used.
// Otherwise, DefaultMinReplicas (1) is returned for backward compatibility.
func getEffectiveMinReplicas(tokenPool *tokensv1alpha1.TokenPool) int32 {
	if tokenPool.Spec.MinReplicas != nil {
		return *tokenPool.Spec.MinReplicas
	}
	return DefaultMinReplicas
}

// computeRequiredReplicas is a pure function that calculates the number of replicas
// needed to satisfy the desired capacity given per-replica limits.
// It considers tokens/sec, KV cache, and concurrency, taking the max across all dimensions.
func computeRequiredReplicas(desired tokensv1alpha1.Capacity, perReplica PerReplicaCapacity, minReplicas int32) int32 {
	required := minReplicas

	if desired.TokensPerSecond > 0 && perReplica.TokensPerSecond > 0 {
		r := (desired.TokensPerSecond + perReplica.TokensPerSecond - 1) / perReplica.TokensPerSecond
		if r > required {
			required = r
		}
	}
	if desired.KvCacheGiB > 0 && perReplica.KvCacheGiB > 0 {
		r := (desired.KvCacheGiB + perReplica.KvCacheGiB - 1) / perReplica.KvCacheGiB
		if r > required {
			required = r
		}
	}
	if desired.ConcurrencySlots > 0 && perReplica.MaxConcurrency > 0 {
		r := (desired.ConcurrencySlots + perReplica.MaxConcurrency - 1) / perReplica.MaxConcurrency
		if r > required {
			required = r
		}
	}

	if required < minReplicas {
		required = minReplicas
	}
	if required > MaxReplicaSafetyLimit {
		required = MaxReplicaSafetyLimit
	}
	return required
}

//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenpools,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenpools/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenpools/finalizers,verbs=update
//+kubebuilder:rbac:groups=tokens.datarobot.com,resources=tokenentitlements,verbs=get;list;watch
//+kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;update;patch
//+kubebuilder:rbac:groups=nvidia.com,resources=dynamographdeployments,verbs=get;list;watch;update;patch

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *TokenPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Fetch the TokenPool instance
	tokenPool := &tokensv1alpha1.TokenPool{}
	err := r.Get(ctx, req.NamespacedName, tokenPool)
	if err != nil {
		if errors.IsNotFound(err) {
			logger.Info("TokenPool resource not found, ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get TokenPool")
		return ctrl.Result{}, err
	}

	logger.Info("Reconciling TokenPool", "name", tokenPool.Name, "model", tokenPool.Spec.Model)

	// Reconcile the TokenPool
	if err := r.reconcileTokenPool(ctx, tokenPool); err != nil {
		logger.Error(err, "Failed to reconcile TokenPool")
		return ctrl.Result{RequeueAfter: time.Minute}, err
	}

	logger.Info("Successfully reconciled TokenPool", "name", tokenPool.Name)
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// reconcileTokenPool handles the main reconciliation logic
func (r *TokenPoolReconciler) reconcileTokenPool(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) error {
	logger := log.FromContext(ctx)

	// Step 1: Aggregate demand from active entitlements
	demand, err := r.aggregateTokenEntitlementDemand(ctx, tokenPool)
	if err != nil {
		return fmt.Errorf("failed to aggregate entitlement demand: %w", err)
	}

	logger.Info("Aggregated demand",
		"tokenPool", tokenPool.Name,
		"demandTokensPerSecond", demand.TokensPerSecond,
		"demandKvCacheGiB", demand.KvCacheGiB,
		"demandConcurrencySlots", demand.ConcurrencySlots)

	// Step 2: Set desired capacity based on aggregated demand
	tokenPool.Status.DesiredCapacity = demand
	logger.Info("Set desired capacity from aggregated demand",
		"tokenPool", tokenPool.Name,
		"tokensPerSecond", demand.TokensPerSecond,
		"kvCacheGiB", demand.KvCacheGiB)

	// Step 3: Scale backend if autoscale is enabled
	if r.shouldAutoscale(tokenPool) {
		if err := r.scaleBackendToDesiredCapacity(ctx, tokenPool); err != nil {
			logger.Error(err, "Failed to scale backend deployment")
			// Don't return error, continue with reconciliation
		}
	}

	// Step 4: Determine current capacity from backend or heuristics
	aggregatedCapacity, err := r.determineAggregatedCapacity(ctx, tokenPool)
	if err != nil {
		// Missing annotations is a configuration state (e.g. awaiting benchmark),
		// not a runtime error — log as warning instead of error.
		var missingErr *MissingAnnotationError
		if stderrors.As(err, &missingErr) {
			logger.Info("Backend missing capacity annotations, setting status to unavailable",
				"backend", tokenPool.Spec.BackendRef.Name,
				"missingKeys", missingErr.MissingKeys)
		} else {
			logger.Error(err, "Failed to determine current capacity, setting status to unavailable")
		}
		// Update status with error information while preserving DesiredCapacity.
		// Zero out ALL capacity-related fields to avoid stale values.
		desiredCapacity := tokenPool.Status.DesiredCapacity // Preserve the desired capacity
		tokenPool.Status.CurrentCapacity = tokensv1alpha1.Capacity{}
		tokenPool.Status.GuaranteedCapacity = tokensv1alpha1.Capacity{}
		tokenPool.Status.SpotCapacity = tokensv1alpha1.Capacity{}
		tokenPool.Status.AvailableForSpot = tokensv1alpha1.Capacity{}
		tokenPool.Status.Shape = tokensv1alpha1.Shape{NumWorkers: 0}
		tokenPool.Status.DefaultSLOTargetMs = 0
		tokenPool.Status.DesiredCapacity = desiredCapacity // Restore the desired capacity

		if statusErr := r.Status().Update(ctx, tokenPool); statusErr != nil {
			logger.Error(statusErr, "Failed to update TokenPool status with error state")
		}
		return fmt.Errorf("failed to determine current capacity: %w", err)
	}
	currentCapacity := &aggregatedCapacity.Capacity

	// Step 5: Calculate deployment shape
	shape, err := r.calculateShape(ctx, tokenPool)
	if err != nil {
		logger.Error(err, "Failed to calculate shape for TokenPool, skipping shape update",
			"tokenPool", tokenPool.Name,
			"backend", tokenPool.Spec.BackendRef.Name)
		// Use empty shape rather than failing reconciliation entirely
		shape = &tokensv1alpha1.Shape{ComputedBy: "tokenpool-controller", NumWorkers: 0}
	}

	// Step 6: Aggregate capacity by service class
	guaranteedCapacity, spotCapacity, err := r.aggregateCapacityByClass(ctx, tokenPool)
	if err != nil {
		logger.Error(err, "Failed to aggregate capacity by class, continuing with zeros")
		// Don't fail reconciliation, just continue with zero values
	}

	// Calculate available for spot: CurrentCapacity minus GuaranteedCapacity
	// Represents headroom available for spot workloads
	availableForSpot := tokensv1alpha1.Capacity{
		TokensPerSecond:  currentCapacity.TokensPerSecond - guaranteedCapacity.TokensPerSecond,
		KvCacheGiB:       currentCapacity.KvCacheGiB - guaranteedCapacity.KvCacheGiB,
		ConcurrencySlots: currentCapacity.ConcurrencySlots - guaranteedCapacity.ConcurrencySlots,
	}
	if availableForSpot.TokensPerSecond < 0 {
		availableForSpot.TokensPerSecond = 0
	}
	if availableForSpot.KvCacheGiB < 0 {
		availableForSpot.KvCacheGiB = 0
	}
	if availableForSpot.ConcurrencySlots < 0 {
		availableForSpot.ConcurrencySlots = 0
	}

	// Step 7: Update status
	originalStatus := tokenPool.Status.DeepCopy()
	tokenPool.Status.CurrentCapacity = *currentCapacity
	tokenPool.Status.Shape = *shape
	tokenPool.Status.GuaranteedCapacity = guaranteedCapacity
	tokenPool.Status.SpotCapacity = spotCapacity
	tokenPool.Status.AvailableForSpot = availableForSpot
	// DefaultSLOTargetMs is taken as-is (max across pods, not sum - it's a latency bound)
	tokenPool.Status.DefaultSLOTargetMs = aggregatedCapacity.DefaultSLOTargetMs
	// Note: DesiredCapacity was already set in step 2, preserve it
	// Note: ConcurrencySlots is now part of Capacity struct (in CurrentCapacity, AvailableForSpot, etc.)

	logger.Info("Status comparison",
		"originalDesiredTokens", originalStatus.DesiredCapacity.TokensPerSecond,
		"newDesiredTokens", tokenPool.Status.DesiredCapacity.TokensPerSecond,
		"statusChanged", !statusEquals(originalStatus, &tokenPool.Status))

	// Always update status to ensure persistence (temporarily remove optimization)
	if err := r.updateTokenPoolStatus(ctx, tokenPool, currentCapacity, shape, guaranteedCapacity, spotCapacity, availableForSpot); err != nil {
		return fmt.Errorf("failed to update TokenPool status: %w", err)
	}
	logger.Info("Updated TokenPool status",
		"name", tokenPool.Name,
		"currentTokensPerSecond", currentCapacity.TokensPerSecond,
		"currentKvCacheGiB", currentCapacity.KvCacheGiB,
		"desiredTokensPerSecond", tokenPool.Status.DesiredCapacity.TokensPerSecond,
		"guaranteedTokensPerSecond", guaranteedCapacity.TokensPerSecond,
		"spotTokensPerSecond", spotCapacity.TokensPerSecond,
		"workers", shape.NumWorkers)

	return nil
}

// updateTokenPoolStatus updates the TokenPool status with retry logic to handle race conditions
func (r *TokenPoolReconciler) updateTokenPoolStatus(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool, currentCapacity *tokensv1alpha1.Capacity, shape *tokensv1alpha1.Shape, guaranteedCapacity, spotCapacity, availableForSpot tokensv1alpha1.Capacity) error {
	logger := log.FromContext(ctx)

	// Store values we want to set
	desiredCapacity := tokenPool.Status.DesiredCapacity
	defaultSLOTargetMs := tokenPool.Status.DefaultSLOTargetMs

	// Retry up to 3 times for conflict resolution
	for attempt := 0; attempt < 3; attempt++ {
		// Fetch the latest version of the TokenPool to avoid conflicts
		latestTokenPool := &tokensv1alpha1.TokenPool{}
		if err := r.Get(ctx, client.ObjectKeyFromObject(tokenPool), latestTokenPool); err != nil {
			return fmt.Errorf("failed to get latest TokenPool for status update: %w", err)
		}

		// Update the status fields on the latest version
		latestTokenPool.Status.DesiredCapacity = desiredCapacity
		latestTokenPool.Status.CurrentCapacity = *currentCapacity
		latestTokenPool.Status.Shape = *shape
		latestTokenPool.Status.GuaranteedCapacity = guaranteedCapacity
		latestTokenPool.Status.SpotCapacity = spotCapacity
		latestTokenPool.Status.AvailableForSpot = availableForSpot
		latestTokenPool.Status.DefaultSLOTargetMs = defaultSLOTargetMs

		// Attempt to update the status
		if err := r.Status().Update(ctx, latestTokenPool); err != nil {
			if !errors.IsConflict(err) {
				// Non-conflict error, return immediately
				return fmt.Errorf("status update failed (attempt %d): %w", attempt+1, err)
			}
			// Conflict error, retry
			logger.V(1).Info("Status update conflict, retrying",
				"attempt", attempt+1,
				"tokenPool", tokenPool.Name,
				"error", err.Error())
			continue
		}

		// Success
		logger.V(1).Info("Status update successful",
			"attempt", attempt+1,
			"tokenPool", tokenPool.Name,
			"desiredTokensPerSecond", desiredCapacity.TokensPerSecond)
		return nil
	}

	return fmt.Errorf("failed to update TokenPool status after 3 attempts due to conflicts")
}

// aggregateTokenEntitlementDemand sums up demand from active guaranteed entitlements for this TokenPool.
// Only guaranteed entitlements are included because spot entitlements are opportunistic
// and should not drive scaling decisions.
func (r *TokenPoolReconciler) aggregateTokenEntitlementDemand(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (tokensv1alpha1.Capacity, error) {
	now := time.Now()
	var totalDemand tokensv1alpha1.Capacity

	// List all entitlements across all namespaces
	var entitlementList tokensv1alpha1.TokenEntitlementList
	if err := r.List(ctx, &entitlementList); err != nil {
		return totalDemand, fmt.Errorf("failed to list entitlements: %w", err)
	}

	// Filter entitlements that reference this TokenPool and are currently active
	for _, entitlement := range entitlementList.Items {
		// Check if this entitlement references our TokenPool and is in the same namespace
		if entitlement.Spec.PoolRef.Name != tokenPool.Name || entitlement.Namespace != tokenPool.Namespace {
			continue
		}

		// Check if entitlement is currently active (within time window)
		if !r.isTokenEntitlementActive(&entitlement, now) {
			continue
		}

		// Only protected classes drive scaling decisions.
		// Dedicated, guaranteed, and elastic all reserve baseline capacity
		// at scheduling time via lease pods with resource requests.
		// Spot entitlements are opportunistic and should not drive scaling.
		serviceClass := getEntitlementServiceClass(&entitlement)
		if serviceClass != tokensv1alpha1.ServiceClassGuaranteed &&
			serviceClass != tokensv1alpha1.ServiceClassDedicated &&
			serviceClass != tokensv1alpha1.ServiceClassElastic {
			continue
		}

		// Add to total demand using nested resources with defaults
		tokensPerSecond, kvCacheGiB, concurrency := getEntitlementResources(&entitlement)
		totalDemand.TokensPerSecond += tokensPerSecond
		totalDemand.KvCacheGiB += kvCacheGiB
		totalDemand.ConcurrencySlots += concurrency
	}

	return totalDemand, nil
}

// aggregateCapacityByClass sums capacity from bound entitlements, separated by service class
func (r *TokenPoolReconciler) aggregateCapacityByClass(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (guaranteed, spot tokensv1alpha1.Capacity, err error) {
	var entitlementList tokensv1alpha1.TokenEntitlementList
	if err := r.List(ctx, &entitlementList); err != nil {
		return guaranteed, spot, fmt.Errorf("failed to list entitlements: %w", err)
	}

	for _, ent := range entitlementList.Items {
		// Skip entitlements not bound to this pool
		if ent.Spec.PoolRef.Name != tokenPool.Name {
			continue
		}
		if ent.Namespace != tokenPool.Namespace {
			continue
		}

		// Only count Bound entitlements for capacity tracking
		if ent.Status.Phase != "Bound" {
			continue
		}

		// Read resources from nested block (with defaults applied)
		tokensPerSecond, kvCacheGiB, concurrency := getEntitlementResources(&ent)
		capacity := tokensv1alpha1.Capacity{
			TokensPerSecond:  tokensPerSecond,
			KvCacheGiB:       kvCacheGiB,
			ConcurrencySlots: concurrency,
		}

		// Default to guaranteed if not specified
		serviceClass := getEntitlementServiceClass(&ent)

		switch serviceClass {
		case tokensv1alpha1.ServiceClassDedicated, tokensv1alpha1.ServiceClassGuaranteed,
			tokensv1alpha1.ServiceClassElastic:
			// All protected classes count toward guaranteed capacity.
			// Dedicated/guaranteed reserve via scheduling; elastic also reserves
			// baseline at scheduling time but flexes at runtime (shrinkage/burst).
			// All three have baselines that take precedence over spot.
			guaranteed.TokensPerSecond += capacity.TokensPerSecond
			guaranteed.KvCacheGiB += capacity.KvCacheGiB
			guaranteed.ConcurrencySlots += capacity.ConcurrencySlots
		case tokensv1alpha1.ServiceClassSpot:
			spot.TokensPerSecond += capacity.TokensPerSecond
			spot.KvCacheGiB += capacity.KvCacheGiB
			spot.ConcurrencySlots += capacity.ConcurrencySlots
		default:
			// Treat unknown service class as guaranteed (safe default)
			guaranteed.TokensPerSecond += capacity.TokensPerSecond
			guaranteed.KvCacheGiB += capacity.KvCacheGiB
			guaranteed.ConcurrencySlots += capacity.ConcurrencySlots
		}
	}

	return guaranteed, spot, nil
}

// getEntitlementResources returns tokensPerSecond, kvCacheGiB, and concurrency with defaults applied
func getEntitlementResources(ent *tokensv1alpha1.TokenEntitlement) (tokensPerSecond, kvCacheGiB, concurrency int32) {
	// Default values per spec
	tokensPerSecond = 100
	kvCacheGiB = 2
	concurrency = 4

	if ent.Spec.Resources != nil {
		if ent.Spec.Resources.TokensPerSecond > 0 {
			tokensPerSecond = ent.Spec.Resources.TokensPerSecond
		}
		if ent.Spec.Resources.KvCacheGiB > 0 {
			kvCacheGiB = ent.Spec.Resources.KvCacheGiB
		}
		if ent.Spec.Resources.Concurrency > 0 {
			concurrency = ent.Spec.Resources.Concurrency
		}
	}
	return
}

// getEntitlementServiceClass returns the service class with default applied
func getEntitlementServiceClass(ent *tokensv1alpha1.TokenEntitlement) tokensv1alpha1.ServiceClass {
	if ent.Spec.QoS != nil && ent.Spec.QoS.ServiceClass != "" {
		return ent.Spec.QoS.ServiceClass
	}
	return tokensv1alpha1.ServiceClassGuaranteed
}

// isTokenEntitlementActive checks if an entitlement is currently within its time window
func (r *TokenPoolReconciler) isTokenEntitlementActive(entitlement *tokensv1alpha1.TokenEntitlement, now time.Time) bool {
	// If no lease interval is specified, entitlement is always active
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

// determineAggregatedCapacity gets all capacity metrics from backend deployment annotations
func (r *TokenPoolReconciler) determineAggregatedCapacity(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (*AggregatedCapacity, error) {
	logger := log.FromContext(ctx)

	// External pools: use static capacity from spec
	if tokenPool.Spec.Gateway != nil {
		if tokenPool.Spec.Capacity == nil {
			return nil, fmt.Errorf("external pool %s missing required spec.capacity", tokenPool.Name)
		}
		logger.Info("Using static capacity for external pool",
			"tokenPool", tokenPool.Name,
			"tokensPerSecond", tokenPool.Spec.Capacity.TokensPerSecond,
			"concurrencySlots", tokenPool.Spec.Capacity.ConcurrencySlots)
		return &AggregatedCapacity{
			Capacity: tokensv1alpha1.Capacity{
				TokensPerSecond:  tokenPool.Spec.Capacity.TokensPerSecond,
				KvCacheGiB:       0, // Not applicable for third-party models
				ConcurrencySlots: tokenPool.Spec.Capacity.ConcurrencySlots,
			},
			DefaultSLOTargetMs: tokenPool.Spec.Capacity.DefaultSLOTargetMs,
		}, nil
	}

	// Existing backend path
	if tokenPool.Spec.BackendRef.Name == "" {
		return nil, fmt.Errorf("no backend reference configured")
	}

	aggregated, err := r.getAggregatedCapacityFromBackend(ctx, tokenPool)
	if err != nil {
		return nil, fmt.Errorf("failed to get capacity from backend: %w", err)
	}

	logger.Info("Retrieved capacity from backend",
		"backend", tokenPool.Spec.BackendRef.Name,
		"tokensPerSecond", aggregated.Capacity.TokensPerSecond,
		"kvCacheGiB", aggregated.Capacity.KvCacheGiB,
		"concurrencySlots", aggregated.Capacity.ConcurrencySlots,
		"defaultSLOTargetMs", aggregated.DefaultSLOTargetMs)
	return aggregated, nil
}

// AggregatedCapacity contains all capacity metrics from the backend
type AggregatedCapacity struct {
	// Capacity is the summed capacity across replicas (includes ConcurrencySlots)
	Capacity tokensv1alpha1.Capacity
	// DefaultSLOTargetMs is the max SLO target (taken as max, not sum, since it's a latency bound)
	DefaultSLOTargetMs int32
}

// getAggregatedCapacityFromBackend extracts all capacity metrics from the backend resource
func (r *TokenPoolReconciler) getAggregatedCapacityFromBackend(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (*AggregatedCapacity, error) {
	backendRef := tokenPool.Spec.BackendRef

	switch backendRef.Kind {
	case "Deployment":
		return r.getAggregatedCapacityFromDeployment(ctx, tokenPool)
	case "DynamoGraphDeployment":
		return r.getAggregatedCapacityFromDGD(ctx, tokenPool)
	default:
		return nil, fmt.Errorf("unsupported backend kind: %s", backendRef.Kind)
	}
}

func (r *TokenPoolReconciler) getAggregatedCapacityFromDeployment(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (*AggregatedCapacity, error) {
	var deployment appsv1.Deployment
	key := types.NamespacedName{
		Namespace: tokenPool.Namespace,
		Name:      tokenPool.Spec.BackendRef.Name,
	}

	if err := r.Get(ctx, key, &deployment); err != nil {
		return nil, fmt.Errorf("failed to get backend deployment: %w", err)
	}

	perReplicaCapacity, err := getPerReplicaCapacityFromAnnotations(deployment.Name, deployment.Namespace, deployment.GetAnnotations())
	if err != nil {
		return nil, fmt.Errorf("failed to get capacity from deployment annotations: %w", err)
	}

	replicas := deployment.Status.ReadyReplicas

	return &AggregatedCapacity{
		Capacity: tokensv1alpha1.Capacity{
			TokensPerSecond:  perReplicaCapacity.TokensPerSecond * replicas,
			KvCacheGiB:       perReplicaCapacity.KvCacheGiB * replicas,
			ConcurrencySlots: perReplicaCapacity.MaxConcurrency * replicas,
		},
		DefaultSLOTargetMs: perReplicaCapacity.DefaultSLOTargetMs,
	}, nil
}

func (r *TokenPoolReconciler) getAggregatedCapacityFromDGD(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (*AggregatedCapacity, error) {
	dgd, err := r.getDynamoGraphDeployment(ctx, tokenPool.Namespace, tokenPool.Spec.BackendRef.Name)
	if err != nil {
		return nil, err
	}

	perReplicaCapacity, err := getPerReplicaCapacityFromAnnotations(dgd.GetName(), dgd.GetNamespace(), dgd.GetAnnotations())
	if err != nil {
		return nil, fmt.Errorf("failed to get capacity from DynamoGraphDeployment annotations: %w", err)
	}

	workerName, err := findWorkerServiceName(dgd)
	if err != nil {
		return nil, err
	}

	// Try readyReplicas first, fall back to availableReplicas (PodCliqueScalingGroup only has availableReplicas)
	readyReplicas, found, _ := unstructured.NestedInt64(dgd.Object, "status", "services", workerName, "readyReplicas")
	if !found {
		readyReplicas, _, _ = unstructured.NestedInt64(dgd.Object, "status", "services", workerName, "availableReplicas")
	}
	replicas := int32(readyReplicas)

	return &AggregatedCapacity{
		Capacity: tokensv1alpha1.Capacity{
			TokensPerSecond:  perReplicaCapacity.TokensPerSecond * replicas,
			KvCacheGiB:       perReplicaCapacity.KvCacheGiB * replicas,
			ConcurrencySlots: perReplicaCapacity.MaxConcurrency * replicas,
		},
		DefaultSLOTargetMs: perReplicaCapacity.DefaultSLOTargetMs,
	}, nil
}

// Annotation keys for backend deployment capacity configuration
const (
	AnnotationTokensPerSecond    = "tokens.datarobot.com/tokens-per-second"
	AnnotationKvCacheGiB         = "tokens.datarobot.com/kv-cache-gib"
	AnnotationMaxConcurrency     = "tokens.datarobot.com/max-concurrent-requests"
	AnnotationDefaultSLOTargetMs = "tokens.datarobot.com/default-slo-ms"
)

// PerReplicaCapacity defines the capacity and limits for a single backend replica
type PerReplicaCapacity struct {
	// TokensPerSecond is the token throughput capacity per replica
	TokensPerSecond int32
	// KvCacheGiB is the KV cache capacity in GiB per replica
	KvCacheGiB int32
	// MaxConcurrency is the maximum concurrent requests per replica (from --max-num-seqs)
	MaxConcurrency int32
	// DefaultSLOTargetMs is the default P99 latency target in milliseconds
	DefaultSLOTargetMs int32
}

// MissingAnnotationError represents an error when required annotations are missing
type MissingAnnotationError struct {
	ResourceName string
	Namespace    string
	MissingKeys  []string
}

func (e *MissingAnnotationError) Error() string {
	return fmt.Sprintf("backend %s/%s is missing required annotations: %v. "+
		"Backend resources must have '%s', '%s', '%s', and '%s' annotations set to specify per-replica capacity",
		e.Namespace, e.ResourceName, e.MissingKeys,
		AnnotationTokensPerSecond, AnnotationKvCacheGiB, AnnotationMaxConcurrency, AnnotationDefaultSLOTargetMs)
}

// InvalidAnnotationError represents an error when annotation values are invalid
type InvalidAnnotationError struct {
	ResourceName  string
	Namespace     string
	AnnotationKey string
	Value         string
	Reason        string
}

func (e *InvalidAnnotationError) Error() string {
	return fmt.Sprintf("backend %s/%s has invalid annotation %s=%q: %s",
		e.Namespace, e.ResourceName, e.AnnotationKey, e.Value, e.Reason)
}

// getDynamoGraphDeployment fetches a DynamoGraphDeployment using the unstructured client
func (r *TokenPoolReconciler) getDynamoGraphDeployment(ctx context.Context, namespace, name string) (*unstructured.Unstructured, error) {
	dgd := &unstructured.Unstructured{}
	dgd.SetGroupVersionKind(dynamoGraphDeploymentGVK)
	key := types.NamespacedName{Namespace: namespace, Name: name}
	if err := r.Get(ctx, key, dgd); err != nil {
		return nil, fmt.Errorf("failed to get DynamoGraphDeployment %s/%s: %w", namespace, name, err)
	}
	return dgd, nil
}

// findWorkerServiceName finds the service with componentType "worker" in a DynamoGraphDeployment
func findWorkerServiceName(dgd *unstructured.Unstructured) (string, error) {
	services, found, err := unstructured.NestedMap(dgd.Object, "spec", "services")
	if err != nil || !found {
		return "", fmt.Errorf("DynamoGraphDeployment has no spec.services")
	}
	for name, svc := range services {
		svcMap, ok := svc.(map[string]interface{})
		if !ok {
			continue
		}
		if ct, _ := svcMap["componentType"].(string); ct == "worker" {
			return name, nil
		}
	}
	return "", fmt.Errorf("no service with componentType 'worker' found in DynamoGraphDeployment")
}

// getPerReplicaCapacityFromAnnotations reads capacity from a backend resource's annotations
func getPerReplicaCapacityFromAnnotations(name, namespace string, annotations map[string]string) (*PerReplicaCapacity, error) {

	// Check for missing annotations - all four are required
	requiredAnnotations := []string{
		AnnotationTokensPerSecond,
		AnnotationKvCacheGiB,
		AnnotationMaxConcurrency,
		AnnotationDefaultSLOTargetMs,
	}

	var missingKeys []string
	if annotations == nil {
		missingKeys = requiredAnnotations
	} else {
		for _, key := range requiredAnnotations {
			if _, exists := annotations[key]; !exists {
				missingKeys = append(missingKeys, key)
			}
		}
	}

	if len(missingKeys) > 0 {
		return nil, &MissingAnnotationError{
			ResourceName: name,
			Namespace:    namespace,
			MissingKeys:  missingKeys,
		}
	}

	// Helper to parse and validate positive numeric annotations.
	// Accepts both integer ("320") and float ("7.000000000000002") strings,
	// truncating floats toward zero to produce an int32.
	parsePositiveInt := func(key string) (int32, error) {
		valueStr := annotations[key]
		// Try integer first (common case)
		if intVal, err := strconv.ParseInt(valueStr, 10, 32); err == nil {
			if intVal <= 0 {
				return 0, &InvalidAnnotationError{
					ResourceName:  name,
					Namespace:     namespace,
					AnnotationKey: key,
					Value:         valueStr,
					Reason:        "must be a positive number",
				}
			}
			return int32(intVal), nil
		}
		// Fall back to float parsing for values like "7.000000000000002"
		floatVal, err := strconv.ParseFloat(valueStr, 64)
		if err != nil {
			return 0, &InvalidAnnotationError{
				ResourceName:  name,
				Namespace:     namespace,
				AnnotationKey: key,
				Value:         valueStr,
				Reason:        fmt.Sprintf("must be a valid number: %v", err),
			}
		}
		truncated := math.Trunc(floatVal)
		if math.IsNaN(truncated) || truncated <= 0 || truncated > math.MaxInt32 {
			return 0, &InvalidAnnotationError{
				ResourceName:  name,
				Namespace:     namespace,
				AnnotationKey: key,
				Value:         valueStr,
				Reason:        "must be a positive number that fits in int32",
			}
		}
		return int32(truncated), nil
	}

	// Parse all required annotations
	tokensPerSecond, err := parsePositiveInt(AnnotationTokensPerSecond)
	if err != nil {
		return nil, err
	}

	kvCacheGiB, err := parsePositiveInt(AnnotationKvCacheGiB)
	if err != nil {
		return nil, err
	}

	maxConcurrency, err := parsePositiveInt(AnnotationMaxConcurrency)
	if err != nil {
		return nil, err
	}

	defaultSLOTargetMs, err := parsePositiveInt(AnnotationDefaultSLOTargetMs)
	if err != nil {
		return nil, err
	}

	return &PerReplicaCapacity{
		TokensPerSecond:    tokensPerSecond,
		KvCacheGiB:         kvCacheGiB,
		MaxConcurrency:     maxConcurrency,
		DefaultSLOTargetMs: defaultSLOTargetMs,
	}, nil
}

// capacityEquals compares two Capacity objects for equality
func capacityEquals(a, b *tokensv1alpha1.Capacity) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.TokensPerSecond == b.TokensPerSecond &&
		a.KvCacheGiB == b.KvCacheGiB &&
		a.ConcurrencySlots == b.ConcurrencySlots
}

// calculateShape determines the optimal deployment shape for the given capacity.
// Returns an error if backend deployment is missing required capacity annotations.
func (r *TokenPoolReconciler) calculateShape(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (*tokensv1alpha1.Shape, error) {
	// External pools have no replicas to shape
	if tokenPool.Spec.Gateway != nil {
		return &tokensv1alpha1.Shape{
			ComputedBy: "static",
			NumWorkers: 0,
		}, nil
	}

	// Shape calculation requires backend deployment annotations
	if tokenPool.Spec.BackendRef.Name == "" {
		return nil, fmt.Errorf("no backend reference configured for TokenPool %s", tokenPool.Name)
	}

	var perReplicaCapacity *PerReplicaCapacity
	var err error
	switch tokenPool.Spec.BackendRef.Kind {
	case "Deployment":
		var deployment appsv1.Deployment
		key := types.NamespacedName{
			Namespace: tokenPool.Namespace,
			Name:      tokenPool.Spec.BackendRef.Name,
		}
		if getErr := r.Get(ctx, key, &deployment); getErr != nil {
			return nil, fmt.Errorf("failed to get backend deployment: %w", getErr)
		}
		perReplicaCapacity, err = getPerReplicaCapacityFromAnnotations(deployment.Name, deployment.Namespace, deployment.GetAnnotations())
	case "DynamoGraphDeployment":
		dgd, dgdErr := r.getDynamoGraphDeployment(ctx, tokenPool.Namespace, tokenPool.Spec.BackendRef.Name)
		if dgdErr != nil {
			return nil, dgdErr
		}
		perReplicaCapacity, err = getPerReplicaCapacityFromAnnotations(dgd.GetName(), dgd.GetNamespace(), dgd.GetAnnotations())
	default:
		return nil, fmt.Errorf("unsupported backend kind: %s", tokenPool.Spec.BackendRef.Kind)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot calculate shape: %w", err)
	}

	desired := tokenPool.Status.DesiredCapacity
	minReplicas := getEffectiveMinReplicas(tokenPool)
	numWorkers := computeRequiredReplicas(desired, *perReplicaCapacity, minReplicas)

	return &tokensv1alpha1.Shape{
		ComputedBy: "tokenpool-controller",
		NumWorkers: numWorkers,
	}, nil
}

// statusEquals compares two TokenPoolStatus objects for equality
func statusEquals(a, b *tokensv1alpha1.TokenPoolStatus) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}

	return capacityEquals(&a.CurrentCapacity, &b.CurrentCapacity) &&
		capacityEquals(&a.DesiredCapacity, &b.DesiredCapacity) &&
		capacityEquals(&a.GuaranteedCapacity, &b.GuaranteedCapacity) &&
		capacityEquals(&a.SpotCapacity, &b.SpotCapacity) &&
		capacityEquals(&a.AvailableForSpot, &b.AvailableForSpot) &&
		a.DefaultSLOTargetMs == b.DefaultSLOTargetMs &&
		a.Shape.ComputedBy == b.Shape.ComputedBy &&
		a.Shape.NumWorkers == b.Shape.NumWorkers
}

// SetupWithManager sets up the controller with the Manager.
func (r *TokenPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	builder := ctrl.NewControllerManagedBy(mgr).
		For(&tokensv1alpha1.TokenPool{}).
		Watches(
			&tokensv1alpha1.TokenEntitlement{},
			handler.EnqueueRequestsFromMapFunc(r.entitlementToTokenPoolRequests),
		)

	// Only watch DynamoGraphDeployment if the CRD is installed on the cluster.
	// When the Dynamo operator is not deployed (the default), the GVK won't be
	// known to the API server, and an unconditional watch would prevent the
	// controller-runtime cache from syncing, blocking the entire manager.
	if _, err := mgr.GetRESTMapper().RESTMapping(dynamoGraphDeploymentGVK.GroupKind(), dynamoGraphDeploymentGVK.Version); err == nil {
		dgd := &unstructured.Unstructured{}
		dgd.SetGroupVersionKind(dynamoGraphDeploymentGVK)
		builder = builder.Watches(
			dgd,
			handler.EnqueueRequestsFromMapFunc(r.dgdToTokenPoolRequests),
		)
	} else {
		setupLog := ctrl.Log.WithName("setup")
		setupLog.Info("DynamoGraphDeployment CRD not found, skipping watch",
			"gvk", dynamoGraphDeploymentGVK.String())
	}

	return builder.Complete(r)
}

// dgdToTokenPoolRequests maps DynamoGraphDeployment events to TokenPool reconcile requests
func (r *TokenPoolReconciler) dgdToTokenPoolRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	var tokenPools tokensv1alpha1.TokenPoolList
	if err := r.List(ctx, &tokenPools, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}

	var requests []reconcile.Request
	for _, tp := range tokenPools.Items {
		if tp.Spec.BackendRef.Kind == "DynamoGraphDeployment" && tp.Spec.BackendRef.Name == obj.GetName() {
			requests = append(requests, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Name:      tp.Name,
					Namespace: tp.Namespace,
				},
			})
		}
	}
	return requests
}

// entitlementToTokenPoolRequests maps entitlement events to TokenPool reconcile requests
func (r *TokenPoolReconciler) entitlementToTokenPoolRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	entitlement, ok := obj.(*tokensv1alpha1.TokenEntitlement)
	if !ok {
		return nil
	}

	// Get the referenced TokenPool name
	poolName := entitlement.Spec.PoolRef.Name
	if poolName == "" {
		return nil
	}

	// Return reconcile request for the TokenPool (namespace-scoped)
	return []reconcile.Request{
		{
			NamespacedName: types.NamespacedName{
				Name:      poolName,
				Namespace: entitlement.Namespace, // TokenPool is in same namespace as entitlement
			},
		},
	}
}

// shouldAutoscale determines if the TokenPool should autoscale its backend
func (r *TokenPoolReconciler) shouldAutoscale(tokenPool *tokensv1alpha1.TokenPool) bool {
	// Check if autoscale is enabled
	if !tokenPool.Spec.Autoscale {
		return false
	}

	// External pools cannot autoscale
	if tokenPool.Spec.Gateway != nil {
		return false
	}

	// Only support Deployment and DynamoGraphDeployment backends
	if tokenPool.Spec.BackendRef.Kind != "Deployment" && tokenPool.Spec.BackendRef.Kind != "DynamoGraphDeployment" {
		return false
	}

	// Must have a backend reference
	if tokenPool.Spec.BackendRef.Name == "" {
		return false
	}

	return true
}

// scaleBackendToDesiredCapacity scales the backend to match desired capacity
func (r *TokenPoolReconciler) scaleBackendToDesiredCapacity(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) error {
	logger := log.FromContext(ctx)

	requiredReplicas, err := r.calculateRequiredReplicas(ctx, tokenPool)
	if err != nil {
		return fmt.Errorf("failed to calculate required replicas: %w", err)
	}

	switch tokenPool.Spec.BackendRef.Kind {
	case "Deployment":
		return r.scaleDeployment(ctx, logger, tokenPool, requiredReplicas)
	case "DynamoGraphDeployment":
		return r.scaleDGD(ctx, logger, tokenPool, requiredReplicas)
	default:
		return fmt.Errorf("unsupported backend kind for scaling: %s", tokenPool.Spec.BackendRef.Kind)
	}
}

func (r *TokenPoolReconciler) scaleDeployment(ctx context.Context, logger logr.Logger, tokenPool *tokensv1alpha1.TokenPool, requiredReplicas int32) error {
	var deployment appsv1.Deployment
	key := types.NamespacedName{
		Namespace: tokenPool.Namespace,
		Name:      tokenPool.Spec.BackendRef.Name,
	}

	if err := r.Get(ctx, key, &deployment); err != nil {
		return fmt.Errorf("failed to get backend deployment: %w", err)
	}

	currentReplicas := int32(0)
	if deployment.Spec.Replicas != nil {
		currentReplicas = *deployment.Spec.Replicas
	}

	if currentReplicas == requiredReplicas {
		logger.V(1).Info("Deployment already at desired scale",
			"deployment", deployment.Name,
			"replicas", currentReplicas)
		return nil
	}

	originalReplicas := currentReplicas
	deployment.Spec.Replicas = &requiredReplicas

	if err := r.Update(ctx, &deployment); err != nil {
		return fmt.Errorf("failed to update deployment replicas: %w", err)
	}

	logger.Info("Scaled backend deployment",
		"deployment", deployment.Name,
		"from", originalReplicas,
		"to", requiredReplicas,
		"desiredTokensPerSecond", tokenPool.Status.DesiredCapacity.TokensPerSecond,
		"desiredConcurrencySlots", tokenPool.Status.DesiredCapacity.ConcurrencySlots)

	return nil
}

func (r *TokenPoolReconciler) scaleDGD(ctx context.Context, logger logr.Logger, tokenPool *tokensv1alpha1.TokenPool, requiredReplicas int32) error {
	dgd, err := r.getDynamoGraphDeployment(ctx, tokenPool.Namespace, tokenPool.Spec.BackendRef.Name)
	if err != nil {
		return err
	}

	workerName, err := findWorkerServiceName(dgd)
	if err != nil {
		return err
	}

	currentReplicas, _, _ := unstructured.NestedInt64(dgd.Object, "spec", "services", workerName, "replicas")

	if int32(currentReplicas) == requiredReplicas {
		logger.V(1).Info("DynamoGraphDeployment already at desired scale",
			"dgd", dgd.GetName(),
			"worker", workerName,
			"replicas", currentReplicas)
		return nil
	}

	if err := unstructured.SetNestedField(dgd.Object, int64(requiredReplicas), "spec", "services", workerName, "replicas"); err != nil {
		return fmt.Errorf("failed to set replicas on DynamoGraphDeployment: %w", err)
	}

	if err := r.Update(ctx, dgd); err != nil {
		return fmt.Errorf("failed to update DynamoGraphDeployment replicas: %w", err)
	}

	logger.Info("Scaled DynamoGraphDeployment worker",
		"dgd", dgd.GetName(),
		"worker", workerName,
		"from", currentReplicas,
		"to", requiredReplicas,
		"desiredTokensPerSecond", tokenPool.Status.DesiredCapacity.TokensPerSecond,
		"desiredConcurrencySlots", tokenPool.Status.DesiredCapacity.ConcurrencySlots)

	return nil
}

// calculateRequiredReplicas determines how many replicas are needed for desired capacity
func (r *TokenPoolReconciler) calculateRequiredReplicas(ctx context.Context, tokenPool *tokensv1alpha1.TokenPool) (int32, error) {
	var perReplicaCapacity *PerReplicaCapacity
	var err error

	switch tokenPool.Spec.BackendRef.Kind {
	case "Deployment":
		var deployment appsv1.Deployment
		key := types.NamespacedName{
			Namespace: tokenPool.Namespace,
			Name:      tokenPool.Spec.BackendRef.Name,
		}
		if err = r.Get(ctx, key, &deployment); err != nil {
			return 0, fmt.Errorf("failed to get backend deployment: %w", err)
		}
		perReplicaCapacity, err = getPerReplicaCapacityFromAnnotations(deployment.Name, deployment.Namespace, deployment.GetAnnotations())
	case "DynamoGraphDeployment":
		var dgd *unstructured.Unstructured
		dgd, err = r.getDynamoGraphDeployment(ctx, tokenPool.Namespace, tokenPool.Spec.BackendRef.Name)
		if err != nil {
			return 0, err
		}
		perReplicaCapacity, err = getPerReplicaCapacityFromAnnotations(dgd.GetName(), dgd.GetNamespace(), dgd.GetAnnotations())
	default:
		return 0, fmt.Errorf("unsupported backend kind: %s", tokenPool.Spec.BackendRef.Kind)
	}
	if err != nil {
		return 0, fmt.Errorf("failed to get per-replica capacity from annotations: %w", err)
	}

	desired := tokenPool.Status.DesiredCapacity
	minReplicas := getEffectiveMinReplicas(tokenPool)

	return computeRequiredReplicas(desired, *perReplicaCapacity, minReplicas), nil
}
