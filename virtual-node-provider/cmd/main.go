package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"virtual-node-provider/pkg/provider"
)

func main() {
	var kubeconfig string
	var nodeName string

	flag.StringVar(&kubeconfig, "kubeconfig", "", "Path to kubeconfig file (optional, uses in-cluster config if not provided)")
	flag.StringVar(&nodeName, "node-name", "tokenpool-virtual-node", "Name of the virtual node (deprecated - nodes are now created dynamically)")
	flag.Parse()

	log.Printf("Starting Virtual Node Provider")
	log.Printf("Node Name: %s", nodeName)

	// Create Kubernetes clients
	config, err := getKubeConfig(kubeconfig)
	if err != nil {
		log.Fatalf("Failed to get Kubernetes config: %v", err)
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		log.Fatalf("Failed to create Kubernetes clientset: %v", err)
	}

	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		log.Fatalf("Failed to create dynamic client: %v", err)
	}

	// Create providers
	nodeManager := provider.NewNodeManager(clientset)
	tokenPoolWatcher := provider.NewTokenPoolWatcher(dynamicClient, nodeManager)
	podManager := provider.NewPodManager(clientset)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Setup graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Note: Virtual nodes will be created dynamically by the TokenPool watcher
	log.Printf("Starting virtual node provider - nodes will be created per TokenPool")

	// Start components concurrently
	var wg sync.WaitGroup

	// Start TokenPool watcher
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("Starting TokenPool watcher")
		if err := tokenPoolWatcher.Start(ctx); err != nil && ctx.Err() == nil {
			log.Printf("TokenPool watcher error: %v", err)
		}
	}()

	// Start Pod manager
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("Starting Pod manager")
		if err := podManager.Start(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Pod manager error: %v", err)
		}
	}()

	// Start heartbeat to keep node alive
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("Starting node heartbeat")
		runHeartbeat(ctx, nodeManager)
	}()

	log.Printf("Virtual Node Provider started successfully")

	// Wait for shutdown signal
	<-sigChan
	log.Printf("Received shutdown signal, cleaning up...")

	// Cancel context to stop all goroutines
	cancel()

	// Wait for all goroutines to finish with timeout
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Printf("All components stopped gracefully")
	case <-time.After(30 * time.Second):
		log.Printf("Timeout waiting for components to stop")
	}

	// Clean up all managed virtual nodes
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cleanupCancel()

	log.Printf("Cleaning up all virtual nodes")
	nodeNames, err := nodeManager.ListManagedNodes(cleanupCtx)
	if err != nil {
		log.Printf("Warning: Failed to list managed nodes: %v", err)
	} else {
		for _, nodeName := range nodeNames {
			if namespace, poolName, ok := provider.ExtractPoolInfoFromNode(nodeName); ok {
				log.Printf("Deleting virtual node: %s", nodeName)
				if err := nodeManager.DeleteNodeForPool(cleanupCtx, namespace, poolName); err != nil {
					log.Printf("Warning: Failed to delete virtual node %s: %v", nodeName, err)
				}
			}
		}
		log.Printf("Virtual node cleanup complete")
	}

	log.Printf("Virtual Node Provider shutdown complete")
}



// getKubeConfig creates a Kubernetes config from kubeconfig file or in-cluster config
func getKubeConfig(kubeconfigPath string) (*rest.Config, error) {
	if kubeconfigPath != "" {
		// Use kubeconfig file
		return clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	}

	// Try in-cluster config first
	if config, err := rest.InClusterConfig(); err == nil {
		return config, nil
	}

	// Fall back to default kubeconfig
	return clientcmd.BuildConfigFromFlags("", clientcmd.RecommendedHomeFile)
}

// runHeartbeat periodically updates all managed nodes to keep them alive
func runHeartbeat(ctx context.Context, nodeManager *provider.NodeManager) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Get all managed nodes and update their heartbeat
			nodeNames, err := nodeManager.ListManagedNodes(ctx)
			if err != nil {
				log.Printf("Heartbeat failed to list nodes: %v", err)
				continue
			}

			for _, nodeName := range nodeNames {
				if namespace, poolName, ok := provider.ExtractPoolInfoFromNode(nodeName); ok {
					// Use UpdateHeartbeatForPool instead of MarkNodeReadyForPool
					// to avoid marking nodes with 0 capacity as Ready
					if err := nodeManager.UpdateHeartbeatForPool(ctx, namespace, poolName); err != nil {
						log.Printf("Heartbeat failed for node %s: %v", nodeName, err)
					}
				}
			}
		}
	}
}
