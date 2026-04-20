package provider

import (
	"context"
	"fmt"
	"hash/fnv"
	"log"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// podIPCounter is used to generate unique pod IPs
var podIPCounter uint64

// PodManager handles pods scheduled to virtual nodes
type PodManager struct {
	clientset kubernetes.Interface
}

// NewPodManager creates a new PodManager
func NewPodManager(clientset kubernetes.Interface) *PodManager {
	return &PodManager{
		clientset: clientset,
	}
}

// isVirtualNode checks if a node name belongs to our virtual nodes
func (pm *PodManager) isVirtualNode(nodeName string) bool {
	return IsVirtualNodeName(nodeName)
}

// Start begins watching for pods scheduled to any virtual node
func (pm *PodManager) Start(ctx context.Context) error {
	// Handle existing pods on startup
	if err := pm.handleExistingPods(ctx); err != nil {
		log.Printf("Error handling existing pods: %v", err)
	}

	// Use iterative loop with backoff instead of recursion
	backoff := time.Second
	maxBackoff := 30 * time.Second

	for {
		select {
		case <-ctx.Done():
			log.Printf("Stopping pod watcher")
			return ctx.Err()
		default:
		}

		// Watch for all pods - we'll filter by node name in the event handler
		watcher, err := pm.clientset.CoreV1().Pods(metav1.NamespaceAll).Watch(ctx, metav1.ListOptions{})
		if err != nil {
			log.Printf("Failed to start watching pods: %v, retrying in %v", err, backoff)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
				backoff = minDuration(backoff*2, maxBackoff)
				continue
			}
		}

		log.Printf("Started watching pods for all virtual nodes")
		backoff = time.Second // Reset backoff on successful watch

		// Process events until channel closes
		if err := pm.processWatchEvents(ctx, watcher); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Printf("Pod watcher error: %v, restarting...", err)
		}
	}
}

// processWatchEvents handles events from the watcher until it closes
func (pm *PodManager) processWatchEvents(ctx context.Context, watcher watch.Interface) error {
	defer watcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return fmt.Errorf("watch channel closed")
			}

			if err := pm.handlePodEvent(ctx, event); err != nil {
				log.Printf("Error handling pod event: %v", err)
			}
		}
	}
}



// handleExistingPods processes pods that are already assigned to any virtual node
func (pm *PodManager) handleExistingPods(ctx context.Context) error {
	pods, err := pm.clientset.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("failed to list existing pods: %w", err)
	}

	for _, pod := range pods.Items {
		if pm.isVirtualNode(pod.Spec.NodeName) {
			// Make a copy to avoid pointer issues
			podCopy := pod
			if err := pm.processPod(ctx, &podCopy); err != nil {
				log.Printf("Error processing existing pod %s/%s: %v", pod.Namespace, pod.Name, err)
			}
		}
	}

	return nil
}

// handlePodEvent processes pod watch events
func (pm *PodManager) handlePodEvent(ctx context.Context, event watch.Event) error {
	if event.Type == watch.Error {
		return fmt.Errorf("received error event from pod watch")
	}

	pod, ok := event.Object.(*corev1.Pod)
	if !ok {
		return fmt.Errorf("unexpected object type in pod watch event")
	}

	// Only log events for pods on virtual nodes to reduce noise
	if pm.isVirtualNode(pod.Spec.NodeName) {
		log.Printf("Pod %s/%s event: %s", pod.Namespace, pod.Name, event.Type)
	}

	switch event.Type {
	case watch.Added, watch.Modified:
		return pm.processPod(ctx, pod)
	case watch.Deleted:
		// Nothing special to do for deletions - K8s handles cleanup
	default:
		log.Printf("Unhandled pod event type: %s", event.Type)
	}

	return nil
}

// processPod handles a pod assigned to any virtual node
func (pm *PodManager) processPod(ctx context.Context, pod *corev1.Pod) error {
	// Skip if not assigned to a virtual node
	if !pm.isVirtualNode(pod.Spec.NodeName) {
		return nil
	}

	// If pod is being deleted, handle termination
	// For virtual kubelets, we must force delete the pod because there's no
	// real kubelet to acknowledge termination to the API server
	if pod.DeletionTimestamp != nil {
		log.Printf("Pod %s/%s is being deleted, force deleting from virtual node", pod.Namespace, pod.Name)
		return pm.deletePod(ctx, pod)
	}

	// Skip if pod is already running or completed
	if pod.Status.Phase == corev1.PodRunning ||
	   pod.Status.Phase == corev1.PodSucceeded ||
	   pod.Status.Phase == corev1.PodFailed {
		return nil
	}

	log.Printf("Processing pod %s/%s scheduled to virtual node", pod.Namespace, pod.Name)

	// Immediately mark the pod as running since we're a virtual node
	return pm.markPodRunning(ctx, pod)
}

// markPodRunning updates the pod status to Running with simulated container statuses
func (pm *PodManager) markPodRunning(ctx context.Context, pod *corev1.Pod) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// Get the latest version of the pod
		currentPod, err := pm.clientset.CoreV1().Pods(pod.Namespace).Get(ctx, pod.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("failed to get pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}

		// Skip if already running or completed
		if currentPod.Status.Phase == corev1.PodRunning ||
		   currentPod.Status.Phase == corev1.PodSucceeded ||
		   currentPod.Status.Phase == corev1.PodFailed {
			return nil
		}

		now := metav1.NewTime(time.Now())

		// Set pod phase to Running
		currentPod.Status.Phase = corev1.PodRunning
		currentPod.Status.StartTime = &now

		// Set pod conditions
		currentPod.Status.Conditions = []corev1.PodCondition{
			{
				Type:               corev1.PodScheduled,
				Status:             corev1.ConditionTrue,
				LastTransitionTime: now,
				Reason:             "Scheduled",
				Message:            "Pod scheduled to virtual node",
			},
			{
				Type:               corev1.PodInitialized,
				Status:             corev1.ConditionTrue,
				LastTransitionTime: now,
				Reason:             "InitCompleted",
				Message:            "All init containers completed",
			},
			{
				Type:               corev1.PodReady,
				Status:             corev1.ConditionTrue,
				LastTransitionTime: now,
				Reason:             "VirtualPodReady",
				Message:            "Virtual pod is ready",
			},
			{
				Type:               corev1.ContainersReady,
				Status:             corev1.ConditionTrue,
				LastTransitionTime: now,
				Reason:             "VirtualContainersReady",
				Message:            "All virtual containers are ready",
			},
		}

		// Set container statuses to Running
		containerStatuses := make([]corev1.ContainerStatus, len(currentPod.Spec.Containers))
		for i, container := range currentPod.Spec.Containers {
			containerStatuses[i] = corev1.ContainerStatus{
				Name:    container.Name,
				Ready:   true,
				Started: &[]bool{true}[0], // pointer to true
				RestartCount: 0,
				Image:   container.Image,
				ImageID: fmt.Sprintf("virtual://%s", container.Image),
				ContainerID: fmt.Sprintf("virtual://%s-%s-%d", pod.Name, container.Name, time.Now().Unix()),
				State: corev1.ContainerState{
					Running: &corev1.ContainerStateRunning{
						StartedAt: now,
					},
				},
			}
		}
		currentPod.Status.ContainerStatuses = containerStatuses

		// Set init container statuses if any
		if len(currentPod.Spec.InitContainers) > 0 {
			initContainerStatuses := make([]corev1.ContainerStatus, len(currentPod.Spec.InitContainers))
			for i, initContainer := range currentPod.Spec.InitContainers {
				initContainerStatuses[i] = corev1.ContainerStatus{
					Name:         initContainer.Name,
					Ready:        true,
					RestartCount: 0,
					Image:        initContainer.Image,
					ImageID:      fmt.Sprintf("virtual://%s", initContainer.Image),
					ContainerID:  fmt.Sprintf("virtual://%s-%s-init-%d", pod.Name, initContainer.Name, time.Now().Unix()),
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode:   0,
							Reason:     "Completed",
							Message:    "Virtual init container completed",
							StartedAt:  now,
							FinishedAt: now,
						},
					},
				}
			}
			currentPod.Status.InitContainerStatuses = initContainerStatuses
		}

		// Set pod IP (virtual) - use hash of pod name + counter for uniqueness
		currentPod.Status.PodIP = generateVirtualPodIP(currentPod.Namespace, currentPod.Name)
		currentPod.Status.PodIPs = []corev1.PodIP{
			{IP: currentPod.Status.PodIP},
		}

		// Update the pod status
		_, err = pm.clientset.CoreV1().Pods(currentPod.Namespace).UpdateStatus(ctx, currentPod, metav1.UpdateOptions{})
		if err != nil {
			return fmt.Errorf("failed to update pod status: %w", err)
		}

		log.Printf("Marked pod %s/%s as Running on virtual node", currentPod.Namespace, currentPod.Name)
		return nil
	})
}

// deletePod force deletes a pod from the API server
// For virtual kubelets, we must explicitly delete the pod because there's no
// real kubelet to acknowledge termination to the API server
func (pm *PodManager) deletePod(ctx context.Context, pod *corev1.Pod) error {
	log.Printf("Force deleting pod %s/%s from virtual node", pod.Namespace, pod.Name)
	gracePeriod := int64(0)
	deleteOpts := metav1.DeleteOptions{
		GracePeriodSeconds: &gracePeriod,
	}
	err := pm.clientset.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, deleteOpts)
	if err != nil && !errors.IsNotFound(err) {
		return fmt.Errorf("failed to delete pod %s/%s: %w", pod.Namespace, pod.Name, err)
	}

	log.Printf("Successfully deleted pod %s/%s from virtual node", pod.Namespace, pod.Name)
	return nil
}

// generateVirtualPodIP generates a unique virtual IP for a pod
// Uses FNV hash of namespace/name plus an atomic counter for uniqueness
func generateVirtualPodIP(namespace, name string) string {
	// Increment counter for uniqueness even with same pod name
	counter := atomic.AddUint64(&podIPCounter, 1)

	// Hash the pod identifier for distribution
	h := fnv.New32a()
	h.Write([]byte(fmt.Sprintf("%s/%s/%d", namespace, name, counter)))
	hash := h.Sum32()

	// Generate IP in 10.244.0.0/16 range (virtual pod CIDR)
	// Avoid .0 and .255 for each octet
	octet3 := (hash>>8)%254 + 1   // 1-254
	octet4 := (hash&0xFF)%254 + 1 // 1-254

	return fmt.Sprintf("10.244.%d.%d", octet3, octet4)
}
