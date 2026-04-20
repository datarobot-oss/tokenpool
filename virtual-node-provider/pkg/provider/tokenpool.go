package provider

import (
	"context"
	"fmt"
	"log"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
)

// TokenPool GroupVersionResource
var tokenPoolGVR = schema.GroupVersionResource{
	Group:    "tokens.datarobot.com",
	Version:  "v1alpha1",
	Resource: "tokenpools",
}

// TokenPoolWatcher watches TokenPool resources and syncs total capacity to the virtual node
type TokenPoolWatcher struct {
	dynamicClient dynamic.Interface
	nodeManager   *NodeManager
}

// NewTokenPoolWatcher creates a new TokenPoolWatcher
func NewTokenPoolWatcher(dynamicClient dynamic.Interface, nodeManager *NodeManager) *TokenPoolWatcher {
	return &TokenPoolWatcher{
		dynamicClient: dynamicClient,
		nodeManager:   nodeManager,
	}
}

// Start begins watching the TokenPool and syncing capacity
func (tpw *TokenPoolWatcher) Start(ctx context.Context) error {
	// Get the TokenPool resource client
	tokenPoolClient := tpw.dynamicClient.Resource(tokenPoolGVR)

	// Initial sync - get current state of all TokenPools
	if err := tpw.syncAllTokenPools(ctx, tokenPoolClient); err != nil {
		log.Printf("Failed to sync initial TokenPool capacity: %v", err)
		// Don't return error here, continue with watch
	}

	// Use iterative loop with backoff instead of recursion
	backoff := time.Second
	maxBackoff := 30 * time.Second

	for {
		select {
		case <-ctx.Done():
			log.Printf("Stopping TokenPool watcher")
			return ctx.Err()
		default:
		}

		// Start watching for changes on ALL TokenPools
		watcher, err := tokenPoolClient.Watch(ctx, metav1.ListOptions{})
		if err != nil {
			log.Printf("Failed to start watching TokenPools: %v, retrying in %v", err, backoff)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
				backoff = minDuration(backoff*2, maxBackoff)
				continue
			}
		}

		log.Printf("Started watching all TokenPools")
		backoff = time.Second // Reset backoff on successful watch

		// Process events until channel closes
		if err := tpw.processWatchEvents(ctx, watcher); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Printf("TokenPool watcher error: %v, restarting...", err)
		}
	}
}

// processWatchEvents handles events from the watcher until it closes
func (tpw *TokenPoolWatcher) processWatchEvents(ctx context.Context, watcher watch.Interface) error {
	defer watcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return fmt.Errorf("watch channel closed")
			}

			if err := tpw.handleTokenPoolEvent(ctx, event); err != nil {
				log.Printf("Error handling TokenPool event: %v", err)
			}
		}
	}
}

// minDuration returns the smaller of two durations
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// syncAllTokenPools gets the current state of all TokenPools and ensures nodes exist for each
func (tpw *TokenPoolWatcher) syncAllTokenPools(ctx context.Context, tokenPoolClient dynamic.ResourceInterface) error {
	// List all TokenPools
	tokenPoolList, err := tokenPoolClient.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("failed to list TokenPools: %w", err)
	}

	// Ensure a virtual node exists for each TokenPool
	for _, tokenPoolItem := range tokenPoolList.Items {
		poolName := tokenPoolItem.GetName()
		namespace := tokenPoolItem.GetNamespace()
		log.Printf("Syncing virtual node for TokenPool: %s/%s", namespace, poolName)

		// Ensure virtual node exists
		if err := tpw.nodeManager.EnsureNodeForPool(ctx, namespace, poolName); err != nil {
			log.Printf("Failed to ensure node for TokenPool %s/%s: %v", namespace, poolName, err)
			continue
		}

		// Update node capacity and mark ready only if capacity > 0
		if err := tpw.updateNodeCapacityAndReadinessForPool(ctx, namespace, poolName, &tokenPoolItem); err != nil {
			log.Printf("Failed to update capacity for TokenPool %s/%s: %v", namespace, poolName, err)
			continue
		}
	}

	return nil
}

// handleTokenPoolEvent processes TokenPool watch events
func (tpw *TokenPoolWatcher) handleTokenPoolEvent(ctx context.Context, event watch.Event) error {
	if event.Type == watch.Error {
		return fmt.Errorf("received error event from TokenPool watch")
	}

	tokenPool, ok := event.Object.(*unstructured.Unstructured)
	if !ok {
		return fmt.Errorf("unexpected object type in TokenPool watch event")
	}

	poolName := tokenPool.GetName()
	namespace := tokenPool.GetNamespace()
	log.Printf("TokenPool %s/%s event: %s", namespace, poolName, event.Type)

	switch event.Type {
	case watch.Added:
		// Create virtual node for new TokenPool
		log.Printf("Creating virtual node for new TokenPool: %s/%s", namespace, poolName)
		if err := tpw.nodeManager.EnsureNodeForPool(ctx, namespace, poolName); err != nil {
			return fmt.Errorf("failed to create node for TokenPool %s/%s: %w", namespace, poolName, err)
		}
		if err := tpw.updateNodeCapacityAndReadinessForPool(ctx, namespace, poolName, tokenPool); err != nil {
			return fmt.Errorf("failed to update capacity for TokenPool %s/%s: %w", namespace, poolName, err)
		}

	case watch.Modified:
		// Update virtual node capacity for modified TokenPool
		log.Printf("Updating capacity for modified TokenPool: %s/%s", namespace, poolName)
		if err := tpw.updateNodeCapacityAndReadinessForPool(ctx, namespace, poolName, tokenPool); err != nil {
			return fmt.Errorf("failed to update capacity for TokenPool %s/%s: %w", namespace, poolName, err)
		}

	case watch.Deleted:
		// Delete virtual node for deleted TokenPool
		log.Printf("Deleting virtual node for deleted TokenPool: %s/%s", namespace, poolName)
		if err := tpw.nodeManager.DeleteNodeForPool(ctx, namespace, poolName); err != nil {
			log.Printf("Warning: Failed to delete node for TokenPool %s/%s: %v", namespace, poolName, err)
		}

	default:
		log.Printf("Unhandled TokenPool event type: %s", event.Type)
	}

	return nil
}

// updateNodeCapacityAndReadinessForPool updates the capacity for a specific TokenPool's virtual node
// and marks it as ready only if capacity is available (> 0)
func (tpw *TokenPoolWatcher) updateNodeCapacityAndReadinessForPool(ctx context.Context, namespace, poolName string, tokenPool *unstructured.Unstructured) error {
	// Extract capacity from the TokenPool
	tokensPerSecond, kvCacheGiB, concurrencySlots, err := tpw.extractCapacity(tokenPool)
	if err != nil {
		return fmt.Errorf("failed to extract capacity from TokenPool %s/%s: %w", namespace, poolName, err)
	}

	log.Printf("TokenPool %s/%s capacity: tokens/sec=%d, kvCache=%dGiB, concurrency=%d",
		namespace, poolName, tokensPerSecond, kvCacheGiB, concurrencySlots)

	// Update the virtual node's allocatable resources with TokenPool capacity
	if err := tpw.nodeManager.UpdateNodeCapacityForPool(ctx, namespace, poolName, tokensPerSecond, kvCacheGiB, concurrencySlots); err != nil {
		return err
	}

	// Only mark the node as ready if it has capacity
	// This prevents the scheduler from placing pods on nodes with 0 capacity
	if tokensPerSecond > 0 || kvCacheGiB > 0 {
		if err := tpw.nodeManager.MarkNodeReadyForPool(ctx, namespace, poolName); err != nil {
			log.Printf("Warning: Failed to mark node ready for TokenPool %s/%s: %v", namespace, poolName, err)
		}
	} else {
		log.Printf("TokenPool %s/%s has no capacity yet, keeping node not ready", namespace, poolName)
	}

	return nil
}

// extractCapacity extracts capacity values from the TokenPool status
func (tpw *TokenPoolWatcher) extractCapacity(tokenPool *unstructured.Unstructured) (int32, int32, int32, error) {
	// Navigate to status.currentCapacity
	status, found, err := unstructured.NestedMap(tokenPool.Object, "status")
	if err != nil {
		return 0, 0, 0, fmt.Errorf("failed to get status from TokenPool: %w", err)
	}
	if !found {
		// No status yet, return zeros
		return 0, 0, 0, nil
	}

	currentCapacity, found, err := unstructured.NestedMap(status, "currentCapacity")
	if err != nil {
		return 0, 0, 0, fmt.Errorf("failed to get currentCapacity from TokenPool status: %w", err)
	}
	if !found {
		// No current capacity yet, return zeros
		return 0, 0, 0, nil
	}

	// Extract tokensPerSecond
	tokensPerSecondRaw, found, err := unstructured.NestedInt64(currentCapacity, "tokensPerSecond")
	if err != nil {
		return 0, 0, 0, fmt.Errorf("failed to get tokensPerSecond: %w", err)
	}
	tokensPerSecond := int32(0)
	if found {
		tokensPerSecond = int32(tokensPerSecondRaw)
	}

	// Extract kvCacheGiB
	kvCacheGiBRaw, found, err := unstructured.NestedInt64(currentCapacity, "kvCacheGiB")
	if err != nil {
		return 0, 0, 0, fmt.Errorf("failed to get kvCacheGiB: %w", err)
	}
	kvCacheGiB := int32(0)
	if found {
		kvCacheGiB = int32(kvCacheGiBRaw)
	}

	// Extract concurrencySlots
	concurrencySlotsRaw, found, err := unstructured.NestedInt64(currentCapacity, "concurrencySlots")
	if err != nil {
		return 0, 0, 0, fmt.Errorf("failed to get concurrencySlots: %w", err)
	}
	concurrencySlots := int32(0)
	if found {
		concurrencySlots = int32(concurrencySlotsRaw)
	}

	return tokensPerSecond, kvCacheGiB, concurrencySlots, nil
}