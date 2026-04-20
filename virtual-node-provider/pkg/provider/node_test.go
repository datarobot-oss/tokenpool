package provider

import (
	"context"
	"runtime"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestIsVirtualNodeName(t *testing.T) {
	tests := []struct {
		name     string
		nodeName string
		want     bool
	}{
		{
			name:     "valid virtual node name",
			nodeName: "tokenpool-my-pool",
			want:     true,
		},
		{
			name:     "valid virtual node with dashes",
			nodeName: "tokenpool-my-cool-pool-v2",
			want:     true,
		},
		{
			name:     "just the prefix is not valid",
			nodeName: "tokenpool-",
			want:     false,
		},
		{
			name:     "regular node name",
			nodeName: "worker-node-1",
			want:     false,
		},
		{
			name:     "empty string",
			nodeName: "",
			want:     false,
		},
		{
			name:     "partial prefix",
			nodeName: "token-pool",
			want:     false,
		},
		{
			name:     "prefix without dash",
			nodeName: "tokenpoolmypool",
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsVirtualNodeName(tt.nodeName)
			if got != tt.want {
				t.Errorf("IsVirtualNodeName(%q) = %v, want %v", tt.nodeName, got, tt.want)
			}
		})
	}
}

func TestExtractPoolNameFromNode(t *testing.T) {
	tests := []struct {
		name         string
		nodeName     string
		wantPoolName string
		wantOK       bool
	}{
		{
			name:         "valid virtual node with namespace",
			nodeName:     "tokenpool-default-my-pool",
			wantPoolName: "default-my-pool", // Legacy behavior returns full suffix
			wantOK:       true,
		},
		{
			name:         "valid with complex name",
			nodeName:     "tokenpool-prod-qwen3-8b",
			wantPoolName: "prod-qwen3-8b",
			wantOK:       true,
		},
		{
			name:         "just prefix returns false",
			nodeName:     "tokenpool-",
			wantPoolName: "",
			wantOK:       false,
		},
		{
			name:         "regular node returns false",
			nodeName:     "worker-node-1",
			wantPoolName: "",
			wantOK:       false,
		},
		{
			name:         "empty string returns false",
			nodeName:     "",
			wantPoolName: "",
			wantOK:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotPoolName, gotOK := ExtractPoolNameFromNode(tt.nodeName)
			if gotPoolName != tt.wantPoolName || gotOK != tt.wantOK {
				t.Errorf("ExtractPoolNameFromNode(%q) = (%q, %v), want (%q, %v)",
					tt.nodeName, gotPoolName, gotOK, tt.wantPoolName, tt.wantOK)
			}
		})
	}
}

func TestExtractPoolInfoFromNode(t *testing.T) {
	tests := []struct {
		name          string
		nodeName      string
		wantNamespace string
		wantPoolName  string
		wantOK        bool
	}{
		{
			name:          "valid namespace-scoped node",
			nodeName:      "tokenpool-default-my-pool",
			wantNamespace: "default",
			wantPoolName:  "my-pool",
			wantOK:        true,
		},
		{
			name:          "namespace with dashes",
			nodeName:      "tokenpool-my-namespace-qwen3-8b",
			wantNamespace: "my",
			wantPoolName:  "namespace-qwen3-8b",
			wantOK:        true,
		},
		{
			name:          "production namespace",
			nodeName:      "tokenpool-prod-llama-70b",
			wantNamespace: "prod",
			wantPoolName:  "llama-70b",
			wantOK:        true,
		},
		{
			name:          "just prefix returns false",
			nodeName:      "tokenpool-",
			wantNamespace: "",
			wantPoolName:  "",
			wantOK:        false,
		},
		{
			name:          "regular node returns false",
			nodeName:      "worker-node-1",
			wantNamespace: "",
			wantPoolName:  "",
			wantOK:        false,
		},
		{
			name:          "empty string returns false",
			nodeName:      "",
			wantNamespace: "",
			wantPoolName:  "",
			wantOK:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotNS, gotPool, gotOK := ExtractPoolInfoFromNode(tt.nodeName)
			if gotNS != tt.wantNamespace || gotPool != tt.wantPoolName || gotOK != tt.wantOK {
				t.Errorf("ExtractPoolInfoFromNode(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tt.nodeName, gotNS, gotPool, gotOK, tt.wantNamespace, tt.wantPoolName, tt.wantOK)
			}
		})
	}
}

func TestGetNodeNameForPool(t *testing.T) {
	nm := NewNodeManager(fake.NewSimpleClientset())

	tests := []struct {
		namespace string
		poolName  string
		want      string
	}{
		{"default", "my-pool", "tokenpool-default-my-pool"},
		{"prod", "qwen3-8b", "tokenpool-prod-qwen3-8b"},
		{"token-factory", "test", "tokenpool-token-factory-test"},
	}

	for _, tt := range tests {
		t.Run(tt.namespace+"/"+tt.poolName, func(t *testing.T) {
			got := nm.GetNodeNameForPool(tt.namespace, tt.poolName)
			if got != tt.want {
				t.Errorf("GetNodeNameForPool(%q, %q) = %q, want %q", tt.namespace, tt.poolName, got, tt.want)
			}
		})
	}
}

func TestBuildNodeForPool(t *testing.T) {
	nm := NewNodeManager(fake.NewSimpleClientset())
	namespace := "default"
	poolName := "test-pool"
	expectedPoolNodeValue := "default--test-pool"

	node := nm.buildNodeForPool(namespace, poolName)

	// Check name includes namespace
	expectedName := "tokenpool-default-test-pool"
	if node.Name != expectedName {
		t.Errorf("node.Name = %q, want %q", node.Name, expectedName)
	}

	// Check labels
	if node.Labels[VirtualNodeLabel] != "true" {
		t.Errorf("VirtualNodeLabel = %q, want \"true\"", node.Labels[VirtualNodeLabel])
	}
	if node.Labels[PoolNodeLabel] != expectedPoolNodeValue {
		t.Errorf("PoolNodeLabel = %q, want %q", node.Labels[PoolNodeLabel], expectedPoolNodeValue)
	}
	if node.Labels[PoolNamespaceLabel] != namespace {
		t.Errorf("PoolNamespaceLabel = %q, want %q", node.Labels[PoolNamespaceLabel], namespace)
	}
	if node.Labels[PoolNameLabel] != poolName {
		t.Errorf("PoolNameLabel = %q, want %q", node.Labels[PoolNameLabel], poolName)
	}
	if node.Labels["kubernetes.io/role"] != "tokenpool" {
		t.Errorf("kubernetes.io/role = %q, want \"tokenpool\"", node.Labels["kubernetes.io/role"])
	}
	if node.Labels["kubernetes.io/arch"] != runtime.GOARCH {
		t.Errorf("kubernetes.io/arch = %q, want %q", node.Labels["kubernetes.io/arch"], runtime.GOARCH)
	}
	if node.Labels["kubernetes.io/os"] != runtime.GOOS {
		t.Errorf("kubernetes.io/os = %q, want %q", node.Labels["kubernetes.io/os"], runtime.GOOS)
	}

	// Check taints - value should be namespace-scoped
	if len(node.Spec.Taints) != 1 {
		t.Fatalf("expected 1 taint, got %d", len(node.Spec.Taints))
	}
	taint := node.Spec.Taints[0]
	if taint.Key != "tokens.datarobot.com/tokenpool" {
		t.Errorf("taint.Key = %q, want \"tokens.datarobot.com/tokenpool\"", taint.Key)
	}
	if taint.Value != expectedPoolNodeValue {
		t.Errorf("taint.Value = %q, want %q", taint.Value, expectedPoolNodeValue)
	}
	if taint.Effect != corev1.TaintEffectNoSchedule {
		t.Errorf("taint.Effect = %v, want NoSchedule", taint.Effect)
	}
}

func TestUpdateNodeSpecForPool(t *testing.T) {
	nm := NewNodeManager(fake.NewSimpleClientset())
	namespace := "default"
	poolName := "updated-pool"
	expectedPoolNodeValue := "default--updated-pool"

	// Start with a node that has no labels or taints
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tokenpool-default-updated-pool",
		},
	}

	updated := nm.updateNodeSpecForPool(node, namespace, poolName)

	// Check labels were added
	if updated.Labels[VirtualNodeLabel] != "true" {
		t.Errorf("VirtualNodeLabel not set")
	}
	if updated.Labels[PoolNodeLabel] != expectedPoolNodeValue {
		t.Errorf("PoolNodeLabel = %q, want %q", updated.Labels[PoolNodeLabel], expectedPoolNodeValue)
	}
	if updated.Labels[PoolNamespaceLabel] != namespace {
		t.Errorf("PoolNamespaceLabel = %q, want %q", updated.Labels[PoolNamespaceLabel], namespace)
	}
	if updated.Labels["kubernetes.io/arch"] != runtime.GOARCH {
		t.Errorf("kubernetes.io/arch = %q, want %q", updated.Labels["kubernetes.io/arch"], runtime.GOARCH)
	}

	// Check taints were added
	if len(updated.Spec.Taints) != 1 {
		t.Fatalf("expected 1 taint, got %d", len(updated.Spec.Taints))
	}
}

func TestEnsureNodeForPool_Create(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "new-pool"

	err := nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}

	// Verify node was created
	nodeName := nm.GetNodeNameForPool(namespace, poolName)
	node, err := clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Failed to get created node: %v", err)
	}

	if node.Labels[PoolNameLabel] != poolName {
		t.Errorf("Created node has wrong pool label: %q", node.Labels[PoolNameLabel])
	}
	
	if node.Labels[PoolNamespaceLabel] != namespace {
		t.Errorf("Created node has wrong namespace label: %q", node.Labels[PoolNamespaceLabel])
	}
}

func TestEnsureNodeForPool_Update(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "existing-pool"

	// Pre-create a node with minimal config
	existingNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: nm.GetNodeNameForPool(namespace, poolName),
		},
	}
	_, err := clientset.CoreV1().Nodes().Create(ctx, existingNode, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create existing node: %v", err)
	}

	// Call EnsureNodeForPool - should update
	err = nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}

	// Verify node was updated with labels
	node, err := clientset.CoreV1().Nodes().Get(ctx, nm.GetNodeNameForPool(namespace, poolName), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Failed to get node: %v", err)
	}

	if node.Labels[VirtualNodeLabel] != "true" {
		t.Errorf("Node was not updated with VirtualNodeLabel")
	}
}

func TestUpdateNodeCapacityForPool(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "capacity-pool"

	// Create node first
	err := nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}

	// Update capacity
	err = nm.UpdateNodeCapacityForPool(ctx, namespace, poolName, 1000, 16, 32)
	if err != nil {
		t.Fatalf("UpdateNodeCapacityForPool() error = %v", err)
	}

	// Verify capacity
	node, err := clientset.CoreV1().Nodes().Get(ctx, nm.GetNodeNameForPool(namespace, poolName), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Failed to get node: %v", err)
	}

	// Check allocatable
	tps := node.Status.Allocatable[TokensPerSecondResource]
	if tps.Value() != 1000 {
		t.Errorf("TokensPerSecond allocatable = %d, want 1000", tps.Value())
	}

	kv := node.Status.Allocatable[KvCacheGiBResource]
	if kv.Value() != 16 {
		t.Errorf("KvCacheGiB allocatable = %d, want 16", kv.Value())
	}

	conc := node.Status.Allocatable[ConcurrencySlotsResource]
	if conc.Value() != 32 {
		t.Errorf("ConcurrencySlots allocatable = %d, want 32", conc.Value())
	}

	// Check capacity matches allocatable
	if !node.Status.Capacity[TokensPerSecondResource].Equal(tps) {
		t.Error("Capacity should match Allocatable for TokensPerSecond")
	}

	// Check pods limit
	pods := node.Status.Allocatable["pods"]
	if pods.Value() != 110 {
		t.Errorf("pods allocatable = %d, want 110", pods.Value())
	}
}

func TestMarkNodeReadyForPool(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "ready-pool"

	// Create node first
	err := nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}

	// Mark ready
	err = nm.MarkNodeReadyForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("MarkNodeReadyForPool() error = %v", err)
	}

	// Verify conditions
	node, err := clientset.CoreV1().Nodes().Get(ctx, nm.GetNodeNameForPool(namespace, poolName), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Failed to get node: %v", err)
	}

	// Check Ready condition
	var readyCondition *corev1.NodeCondition
	for i := range node.Status.Conditions {
		if node.Status.Conditions[i].Type == corev1.NodeReady {
			readyCondition = &node.Status.Conditions[i]
			break
		}
	}

	if readyCondition == nil {
		t.Fatal("NodeReady condition not found")
	}
	if readyCondition.Status != corev1.ConditionTrue {
		t.Errorf("NodeReady status = %v, want True", readyCondition.Status)
	}

	// Check addresses were set
	if len(node.Status.Addresses) == 0 {
		t.Error("Node addresses should be set")
	}
}

func TestDeleteNodeForPool(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "delete-pool"

	// Create node first
	err := nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}

	// Delete it
	err = nm.DeleteNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("DeleteNodeForPool() error = %v", err)
	}

	// Verify it's gone
	_, err = clientset.CoreV1().Nodes().Get(ctx, nm.GetNodeNameForPool(namespace, poolName), metav1.GetOptions{})
	if err == nil {
		t.Error("Node should have been deleted")
	}
}

func TestListManagedNodes(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"

	// Create some virtual nodes
	pools := []string{"pool-a", "pool-b", "pool-c"}
	for _, pool := range pools {
		if err := nm.EnsureNodeForPool(ctx, namespace, pool); err != nil {
			t.Fatalf("Failed to create node for %s: %v", pool, err)
		}
	}

	// Create a non-virtual node
	regularNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "regular-worker-1",
		},
	}
	_, err := clientset.CoreV1().Nodes().Create(ctx, regularNode, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create regular node: %v", err)
	}

	// List managed nodes
	nodeNames, err := nm.ListManagedNodes(ctx)
	if err != nil {
		t.Fatalf("ListManagedNodes() error = %v", err)
	}

	if len(nodeNames) != len(pools) {
		t.Errorf("ListManagedNodes() returned %d nodes, want %d", len(nodeNames), len(pools))
	}

	// Verify only virtual nodes are returned
	for _, name := range nodeNames {
		if !IsVirtualNodeName(name) {
			t.Errorf("ListManagedNodes() returned non-virtual node: %s", name)
		}
	}
}

func TestUpdateHeartbeatForPool(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "heartbeat-pool"

	// Create and mark ready
	err := nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}
	err = nm.MarkNodeReadyForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("MarkNodeReadyForPool() error = %v", err)
	}

	// Get initial heartbeat time
	node, _ := clientset.CoreV1().Nodes().Get(ctx, nm.GetNodeNameForPool(namespace, poolName), metav1.GetOptions{})
	var initialHeartbeat metav1.Time
	for _, c := range node.Status.Conditions {
		if c.Type == corev1.NodeReady {
			initialHeartbeat = c.LastHeartbeatTime
			break
		}
	}

	// Update heartbeat
	err = nm.UpdateHeartbeatForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("UpdateHeartbeatForPool() error = %v", err)
	}

	// Verify heartbeat was updated
	node, _ = clientset.CoreV1().Nodes().Get(ctx, nm.GetNodeNameForPool(namespace, poolName), metav1.GetOptions{})
	for _, c := range node.Status.Conditions {
		if c.Type == corev1.NodeReady {
			if !c.LastHeartbeatTime.After(initialHeartbeat.Time) && c.LastHeartbeatTime != initialHeartbeat {
				t.Error("Heartbeat time should be updated")
			}
			break
		}
	}
}

func TestUpdateHeartbeatForPool_NoConditions(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nm := NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"
	poolName := "no-conditions-pool"

	// Create node but don't mark ready (no conditions)
	err := nm.EnsureNodeForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("EnsureNodeForPool() error = %v", err)
	}

	// Update heartbeat should not fail even with no conditions
	err = nm.UpdateHeartbeatForPool(ctx, namespace, poolName)
	if err != nil {
		t.Fatalf("UpdateHeartbeatForPool() error = %v", err)
	}
}

func TestNodeConstants(t *testing.T) {
	// Verify constants have expected values
	if VirtualNodePrefix != "tokenpool-" {
		t.Errorf("VirtualNodePrefix = %q, want \"tokenpool-\"", VirtualNodePrefix)
	}
	if TokensPerSecondResource != "ai.datarobot.com/tokens-per-second" {
		t.Errorf("TokensPerSecondResource = %q", TokensPerSecondResource)
	}
	if KvCacheGiBResource != "ai.datarobot.com/kv-cache-gib" {
		t.Errorf("KvCacheGiBResource = %q", KvCacheGiBResource)
	}
	if ConcurrencySlotsResource != "ai.datarobot.com/concurrency-slots" {
		t.Errorf("ConcurrencySlotsResource = %q", ConcurrencySlotsResource)
	}
	if VirtualNodeLabel != "tokens.datarobot.com/virtual-node" {
		t.Errorf("VirtualNodeLabel = %q", VirtualNodeLabel)
	}
	if PoolNodeLabel != "tokens.datarobot.com/pool-node" {
		t.Errorf("PoolNodeLabel = %q", PoolNodeLabel)
	}
}

func TestMinDuration(t *testing.T) {
	tests := []struct {
		a, b time.Duration
		want time.Duration
	}{
		{time.Second, time.Minute, time.Second},
		{time.Minute, time.Second, time.Second},
		{time.Second, time.Second, time.Second},
		{0, time.Second, 0},
		{time.Second, 0, 0},
	}

	for _, tt := range tests {
		got := minDuration(tt.a, tt.b)
		if got != tt.want {
			t.Errorf("minDuration(%v, %v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}
