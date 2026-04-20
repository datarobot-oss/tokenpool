package provider

import (
	"context"
	"fmt"
	"runtime"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const (
	// Dynamic virtual nodes per TokenPool
	VirtualNodePrefix        = "tokenpool-"
	TokensPerSecondResource  = "ai.datarobot.com/tokens-per-second"
	KvCacheGiBResource       = "ai.datarobot.com/kv-cache-gib"
	ConcurrencySlotsResource = "ai.datarobot.com/concurrency-slots"
	PoolNodeLabel            = "tokens.datarobot.com/pool-node"
	PoolNamespaceLabel       = "tokens.datarobot.com/pool-namespace"
	VirtualNodeLabel         = "tokens.datarobot.com/virtual-node"
	PoolNameLabel            = "tokens.datarobot.com/pool-name"
)

// IsVirtualNodeName checks if a node name belongs to our virtual nodes
func IsVirtualNodeName(nodeName string) bool {
	return len(nodeName) > len(VirtualNodePrefix) && nodeName[:len(VirtualNodePrefix)] == VirtualNodePrefix
}

// ExtractPoolNameFromNode extracts the TokenPool name from a virtual node name
// Returns the pool name and true if successful, or empty string and false if not a virtual node
// Deprecated: Use ExtractPoolInfoFromNode instead which also returns namespace
func ExtractPoolNameFromNode(nodeName string) (string, bool) {
	if !IsVirtualNodeName(nodeName) {
		return "", false
	}
	// For backward compatibility, return the full suffix after prefix
	// New format: tokenpool-{namespace}-{poolname}
	// Old format: tokenpool-{poolname}
	return nodeName[len(VirtualNodePrefix):], true
}

// ExtractPoolInfoFromNode extracts namespace and pool name from a virtual node name
// Node name format: tokenpool-{namespace}-{poolName}
// Returns namespace, poolName, and true if successful
func ExtractPoolInfoFromNode(nodeName string) (namespace string, poolName string, ok bool) {
	if !IsVirtualNodeName(nodeName) {
		return "", "", false
	}
	
	suffix := nodeName[len(VirtualNodePrefix):]
	// Find the first dash to split namespace from pool name
	// Format: {namespace}-{poolName}
	for i := 0; i < len(suffix); i++ {
		if suffix[i] == '-' {
			namespace = suffix[:i]
			poolName = suffix[i+1:]
			if namespace != "" && poolName != "" {
				return namespace, poolName, true
			}
		}
	}
	
	// Fallback for old format (no namespace) - treat entire suffix as pool name
	// This provides backward compatibility during transition
	return "", suffix, suffix != ""
}

// NodeManager manages virtual nodes representing TokenPool capacity
type NodeManager struct {
	clientset kubernetes.Interface
}

// NewNodeManager creates a new NodeManager
func NewNodeManager(clientset kubernetes.Interface) *NodeManager {
	return &NodeManager{
		clientset: clientset,
	}
}

// GetNodeNameForPool returns the virtual node name for a TokenPool
// Node name format: tokenpool-{namespace}-{poolName}
func (nm *NodeManager) GetNodeNameForPool(namespace, poolName string) string {
	return fmt.Sprintf("%s%s-%s", VirtualNodePrefix, namespace, poolName)
}

// EnsureNodeForPool creates or updates the virtual node for a specific TokenPool
func (nm *NodeManager) EnsureNodeForPool(ctx context.Context, namespace, poolName string) error {
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	node, err := nm.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		// Create the node if it doesn't exist
		node = nm.buildNodeForPool(namespace, poolName)
		_, err = nm.clientset.CoreV1().Nodes().Create(ctx, node, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("failed to create node %s: %w", nodeName, err)
		}
		return nil
	}

	// Update the node to ensure it has the correct configuration
	node = nm.updateNodeSpecForPool(node, namespace, poolName)
	_, err = nm.clientset.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("failed to update node %s: %w", nodeName, err)
	}

	return nil
}

// UpdateNodeCapacityForPool updates a specific node's allocatable resources based on TokenPool capacity
func (nm *NodeManager) UpdateNodeCapacityForPool(ctx context.Context, namespace, poolName string, tokensPerSecond, kvCacheGiB, concurrencySlots int32) error {
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// Get the latest version of the node
		node, err := nm.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("failed to get node %s: %w", nodeName, err)
		}

		// Update allocatable resources
		if node.Status.Allocatable == nil {
			node.Status.Allocatable = make(corev1.ResourceList)
		}

		node.Status.Allocatable[TokensPerSecondResource] = *resource.NewQuantity(int64(tokensPerSecond), resource.DecimalSI)
		node.Status.Allocatable[KvCacheGiBResource] = *resource.NewQuantity(int64(kvCacheGiB), resource.DecimalSI)
		node.Status.Allocatable[ConcurrencySlotsResource] = *resource.NewQuantity(int64(concurrencySlots), resource.DecimalSI)

		// Virtual nodes need basic resources for scheduler compatibility
		node.Status.Allocatable["cpu"] = *resource.NewQuantity(0, resource.DecimalSI)              // 0 cores - no traditional compute
		node.Status.Allocatable["memory"] = *resource.NewQuantity(0, resource.BinarySI)            // 0 memory - no traditional memory
		node.Status.Allocatable["ephemeral-storage"] = *resource.NewQuantity(0, resource.BinarySI) // 0 storage - no traditional storage
		node.Status.Allocatable["pods"] = *resource.NewQuantity(110, resource.DecimalSI)           // Allow up to 110 pods (standard K8s default)

		// Also update capacity to match allocatable
		if node.Status.Capacity == nil {
			node.Status.Capacity = make(corev1.ResourceList)
		}
		node.Status.Capacity[TokensPerSecondResource] = node.Status.Allocatable[TokensPerSecondResource]
		node.Status.Capacity[KvCacheGiBResource] = node.Status.Allocatable[KvCacheGiBResource]
		node.Status.Capacity[ConcurrencySlotsResource] = node.Status.Allocatable[ConcurrencySlotsResource]
		node.Status.Capacity["cpu"] = node.Status.Allocatable["cpu"]
		node.Status.Capacity["memory"] = node.Status.Allocatable["memory"]
		node.Status.Capacity["ephemeral-storage"] = node.Status.Allocatable["ephemeral-storage"]
		node.Status.Capacity["pods"] = node.Status.Allocatable["pods"]

		// Update node status
		_, err = nm.clientset.CoreV1().Nodes().UpdateStatus(ctx, node, metav1.UpdateOptions{})
		return err
	})
}

// MarkNodeReadyForPool marks a specific node as ready and available for scheduling
func (nm *NodeManager) MarkNodeReadyForPool(ctx context.Context, namespace, poolName string) error {
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, err := nm.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
		if err != nil {
			return err
		}

		// Update node conditions to mark it as ready
		now := metav1.NewTime(time.Now())
		conditions := []corev1.NodeCondition{
			{
				Type:               corev1.NodeReady,
				Status:             corev1.ConditionTrue,
				LastHeartbeatTime:  now,
				LastTransitionTime: now,
				Reason:             "VirtualNodeReady",
				Message:            fmt.Sprintf("Virtual node is ready for TokenPool %s workloads", poolName),
			},
			{
				Type:               corev1.NodeMemoryPressure,
				Status:             corev1.ConditionFalse,
				LastHeartbeatTime:  now,
				LastTransitionTime: now,
				Reason:             "VirtualNodeNoPressure",
				Message:            "Virtual node has no memory pressure",
			},
			{
				Type:               corev1.NodeDiskPressure,
				Status:             corev1.ConditionFalse,
				LastHeartbeatTime:  now,
				LastTransitionTime: now,
				Reason:             "VirtualNodeNoPressure",
				Message:            "Virtual node has no disk pressure",
			},
			{
				Type:               corev1.NodePIDPressure,
				Status:             corev1.ConditionFalse,
				LastHeartbeatTime:  now,
				LastTransitionTime: now,
				Reason:             "VirtualNodeNoPressure",
				Message:            "Virtual node has no PID pressure",
			},
		}

		node.Status.Conditions = conditions

		// Ensure the node has addresses - required for scheduler to consider it schedulable
		if len(node.Status.Addresses) == 0 {
			node.Status.Addresses = []corev1.NodeAddress{
				{
					Type:    corev1.NodeInternalIP,
					Address: "127.0.0.1", // Virtual nodes use localhost
				},
				{
					Type:    corev1.NodeInternalDNS,
					Address: nodeName,
				},
			}
		}

		_, err = nm.clientset.CoreV1().Nodes().UpdateStatus(ctx, node, metav1.UpdateOptions{})
		return err
	})
}

// buildNodeForPool creates the initial node object for a specific TokenPool
// poolNodeValue uses "--" separator instead of "/" since "/" is invalid in labels/taints
func (nm *NodeManager) buildNodeForPool(namespace, poolName string) *corev1.Node {
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	poolNodeValue := fmt.Sprintf("%s--%s", namespace, poolName)
	return &corev1.Node{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "v1",
			Kind:       "Node",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: nodeName,
			Labels: map[string]string{
				VirtualNodeLabel:                   "true",
				PoolNodeLabel:                      poolNodeValue,
				PoolNamespaceLabel:                 namespace,
				PoolNameLabel:                      poolName,
				"kubernetes.io/role":               "tokenpool",
				"node.kubernetes.io/instance-type": "virtual-tokenpool",
				"kubernetes.io/arch":               runtime.GOARCH,
				"kubernetes.io/os":                 runtime.GOOS,
			},
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{
					Key:    "tokens.datarobot.com/tokenpool",
					Value:  poolNodeValue,
					Effect: corev1.TaintEffectNoSchedule,
				},
			},
		},
	}
}

// updateNodeSpecForPool ensures the node has the correct spec configuration for a specific TokenPool
// poolNodeValue uses "--" separator instead of "/" since "/" is invalid in labels/taints
func (nm *NodeManager) updateNodeSpecForPool(node *corev1.Node, namespace, poolName string) *corev1.Node {
	poolNodeValue := fmt.Sprintf("%s--%s", namespace, poolName)
	
	// Ensure labels are set
	if node.Labels == nil {
		node.Labels = make(map[string]string)
	}
	node.Labels[VirtualNodeLabel] = "true"
	node.Labels[PoolNodeLabel] = poolNodeValue
	node.Labels[PoolNamespaceLabel] = namespace
	node.Labels[PoolNameLabel] = poolName
	node.Labels["kubernetes.io/role"] = "tokenpool"
	node.Labels["node.kubernetes.io/instance-type"] = "virtual-tokenpool"
	node.Labels["kubernetes.io/arch"] = runtime.GOARCH
	node.Labels["kubernetes.io/os"] = runtime.GOOS

	// Ensure taints are set
	node.Spec.Taints = []corev1.Taint{
		{
			Key:    "tokens.datarobot.com/tokenpool",
			Value:  poolNodeValue,
			Effect: corev1.TaintEffectNoSchedule,
		},
	}

	return node
}

// UpdateHeartbeatForPool updates the heartbeat timestamp for a node without changing its Ready status
// This should be called periodically to keep nodes alive
func (nm *NodeManager) UpdateHeartbeatForPool(ctx context.Context, namespace, poolName string) error {
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, err := nm.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
		if err != nil {
			return err
		}

		now := metav1.NewTime(time.Now())

		// Update heartbeat timestamps on existing conditions without changing status
		for i := range node.Status.Conditions {
			node.Status.Conditions[i].LastHeartbeatTime = now
		}

		// If no conditions exist, the node is not ready yet - don't add Ready condition
		if len(node.Status.Conditions) == 0 {
			return nil
		}

		_, err = nm.clientset.CoreV1().Nodes().UpdateStatus(ctx, node, metav1.UpdateOptions{})
		return err
	})
}

// DeleteNodeForPool removes the virtual node for a specific TokenPool
func (nm *NodeManager) DeleteNodeForPool(ctx context.Context, namespace, poolName string) error {
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	err := nm.clientset.CoreV1().Nodes().Delete(ctx, nodeName, metav1.DeleteOptions{})
	if err != nil {
		return fmt.Errorf("failed to delete node %s: %w", nodeName, err)
	}
	return nil
}

// ListManagedNodes returns all virtual nodes managed by this provider
func (nm *NodeManager) ListManagedNodes(ctx context.Context) ([]string, error) {
	nodes, err := nm.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{
		LabelSelector: VirtualNodeLabel + "=true",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list managed nodes: %w", err)
	}

	var nodeNames []string
	for _, node := range nodes.Items {
		nodeNames = append(nodeNames, node.Name)
	}
	return nodeNames, nil
}
