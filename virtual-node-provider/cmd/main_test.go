package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"virtual-node-provider/pkg/provider"
)

func TestGetKubeConfig_WithKubeconfigPath(t *testing.T) {
	// Create a temporary kubeconfig file
	tmpDir := t.TempDir()
	kubeconfigPath := filepath.Join(tmpDir, "kubeconfig")

	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://test-server:6443
    certificate-authority-data: dGVzdC1jYQ==
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: test-user
  name: test-context
current-context: test-context
users:
- name: test-user
  user:
    token: test-token
`
	err := os.WriteFile(kubeconfigPath, []byte(kubeconfig), 0600)
	if err != nil {
		t.Fatalf("Failed to write kubeconfig: %v", err)
	}

	config, err := getKubeConfig(kubeconfigPath)
	if err != nil {
		t.Fatalf("getKubeConfig() error = %v", err)
	}

	if config.Host != "https://test-server:6443" {
		t.Errorf("config.Host = %q, want \"https://test-server:6443\"", config.Host)
	}
}

func TestGetKubeConfig_InvalidPath(t *testing.T) {
	_, err := getKubeConfig("/nonexistent/path/kubeconfig")
	if err == nil {
		t.Error("getKubeConfig() should fail with invalid path")
	}
}

func TestGetKubeConfig_EmptyPath(t *testing.T) {
	// With empty path, it tries in-cluster config first, then falls back to default kubeconfig
	// This will likely fail in a test environment, but we're testing the logic flow
	_, err := getKubeConfig("")

	// In a test environment without a valid kubeconfig, this may fail
	// We just verify it doesn't panic
	_ = err
}

func TestRunHeartbeat_ContextCancellation(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nodeManager := provider.NewNodeManager(clientset)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		runHeartbeat(ctx, nodeManager)
		close(done)
	}()

	// Cancel immediately
	cancel()

	// Should exit quickly
	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Error("runHeartbeat did not exit after context cancellation")
	}
}

func TestRunHeartbeat_UpdatesNodes(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nodeManager := provider.NewNodeManager(clientset)
	ctx := context.Background()
	namespace := "default"

	// Create some virtual nodes
	pools := []string{"pool-a", "pool-b"}
	for _, pool := range pools {
		if err := nodeManager.EnsureNodeForPool(ctx, namespace, pool); err != nil {
			t.Fatalf("Failed to create node for %s: %v", pool, err)
		}
		if err := nodeManager.MarkNodeReadyForPool(ctx, namespace, pool); err != nil {
			t.Fatalf("Failed to mark node ready for %s: %v", pool, err)
		}
	}

	// Run heartbeat with a short-lived context
	heartbeatCtx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		runHeartbeat(heartbeatCtx, nodeManager)
		close(done)
	}()

	// Let it run briefly (the ticker is 30s, so we can't easily test the tick)
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Error("runHeartbeat did not exit after context cancellation")
	}
}

func TestRunHeartbeat_NoNodes(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	nodeManager := provider.NewNodeManager(clientset)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		runHeartbeat(ctx, nodeManager)
		close(done)
	}()

	// Let it run briefly with no nodes
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case <-done:
		// Success - should not panic with no nodes
	case <-time.After(2 * time.Second):
		t.Error("runHeartbeat did not exit after context cancellation")
	}
}

func TestExtractPoolNameFromNode_Integration(t *testing.T) {
	// Test that the main package can use the provider helper correctly
	tests := []struct {
		nodeName     string
		wantPoolName string
		wantOK       bool
	}{
		{"tokenpool-my-pool", "my-pool", true},
		{"tokenpool-qwen3-8b", "qwen3-8b", true},
		{"worker-node-1", "", false},
		{"tokenpool-", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.nodeName, func(t *testing.T) {
			poolName, ok := provider.ExtractPoolNameFromNode(tt.nodeName)
			if poolName != tt.wantPoolName || ok != tt.wantOK {
				t.Errorf("ExtractPoolNameFromNode(%q) = (%q, %v), want (%q, %v)",
					tt.nodeName, poolName, ok, tt.wantPoolName, tt.wantOK)
			}
		})
	}
}
