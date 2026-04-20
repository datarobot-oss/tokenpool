package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodManagerIsVirtualNode(t *testing.T) {
	pm := NewPodManager(fake.NewSimpleClientset())

	tests := []struct {
		nodeName string
		want     bool
	}{
		{"tokenpool-my-pool", true},
		{"tokenpool-qwen3-8b", true},
		{"worker-node-1", false},
		{"", false},
		{"tokenpool-", false},
	}

	for _, tt := range tests {
		t.Run(tt.nodeName, func(t *testing.T) {
			got := pm.isVirtualNode(tt.nodeName)
			if got != tt.want {
				t.Errorf("isVirtualNode(%q) = %v, want %v", tt.nodeName, got, tt.want)
			}
		})
	}
}

func TestGenerateVirtualPodIP(t *testing.T) {
	// Test that IPs are in valid range
	for i := 0; i < 100; i++ {
		ip := generateVirtualPodIP("test-ns", "test-pod")

		if !strings.HasPrefix(ip, "10.244.") {
			t.Errorf("IP %q should start with 10.244.", ip)
		}

		// Parse octets
		var o1, o2, o3, o4 int
		n, err := parseIP(ip, &o1, &o2, &o3, &o4)
		if err != nil || n != 4 {
			t.Errorf("Failed to parse IP %q", ip)
			continue
		}

		if o3 < 1 || o3 > 254 {
			t.Errorf("Third octet %d out of range [1,254]", o3)
		}
		if o4 < 1 || o4 > 254 {
			t.Errorf("Fourth octet %d out of range [1,254]", o4)
		}
	}
}

func TestGenerateVirtualPodIP_Uniqueness(t *testing.T) {
	// Generate IPs for different pods and verify good distribution
	seen := make(map[string]int)

	// Generate IPs for 100 different pod names
	for i := 0; i < 100; i++ {
		ip := generateVirtualPodIP("ns", fmt.Sprintf("pod-%d", i))
		seen[ip]++
	}

	// With different pod names, we should have good distribution
	// Allow some collisions due to hash function, but not too many
	uniqueIPs := len(seen)
	if uniqueIPs < 50 {
		t.Errorf("Too few unique IPs: %d out of 100 different pods", uniqueIPs)
	}
}

func TestGenerateVirtualPodIP_SamePodDifferentCalls(t *testing.T) {
	// Multiple calls for the same pod should generate different IPs
	// due to the counter
	seen := make(map[string]bool)

	for i := 0; i < 10; i++ {
		ip := generateVirtualPodIP("ns", "same-pod")
		if seen[ip] {
			t.Errorf("Duplicate IP %s generated for same pod on call %d", ip, i)
		}
		seen[ip] = true
	}
}

func TestGenerateVirtualPodIP_Concurrent(t *testing.T) {
	// Test concurrent IP generation doesn't panic
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = generateVirtualPodIP("ns", "pod")
		}(i)
	}
	wg.Wait()
}

func TestProcessPod_NotVirtualNode(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "regular-worker-1", // Not a virtual node
		},
	}

	// Should return nil without doing anything
	err := pm.processPod(ctx, pod)
	if err != nil {
		t.Errorf("processPod() error = %v, want nil for non-virtual node", err)
	}
}

func TestProcessPod_AlreadyRunning(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "running-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "tokenpool-test-pool",
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}

	// Create the pod first
	_, err := clientset.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	// Should return nil without modifying
	err = pm.processPod(ctx, pod)
	if err != nil {
		t.Errorf("processPod() error = %v, want nil for running pod", err)
	}
}

func TestProcessPod_MarksRunning(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pending-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "tokenpool-test-pool",
			Containers: []corev1.Container{
				{Name: "main", Image: "nginx:latest"},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
		},
	}

	// Create the pod first
	_, err := clientset.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	// Process should mark it running
	err = pm.processPod(ctx, pod)
	if err != nil {
		t.Fatalf("processPod() error = %v", err)
	}

	// Verify pod is now running
	updatedPod, err := clientset.CoreV1().Pods("default").Get(ctx, "pending-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Failed to get pod: %v", err)
	}

	if updatedPod.Status.Phase != corev1.PodRunning {
		t.Errorf("Pod phase = %v, want Running", updatedPod.Status.Phase)
	}

	// Check container statuses
	if len(updatedPod.Status.ContainerStatuses) != 1 {
		t.Fatalf("Expected 1 container status, got %d", len(updatedPod.Status.ContainerStatuses))
	}

	cs := updatedPod.Status.ContainerStatuses[0]
	if !cs.Ready {
		t.Error("Container should be ready")
	}
	if cs.State.Running == nil {
		t.Error("Container should be in Running state")
	}
	if !strings.HasPrefix(cs.ContainerID, "virtual://") {
		t.Errorf("ContainerID should start with virtual://, got %q", cs.ContainerID)
	}

	// Check conditions
	foundReady := false
	for _, c := range updatedPod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
			foundReady = true
			break
		}
	}
	if !foundReady {
		t.Error("Pod should have Ready condition set to True")
	}

	// Check pod IP
	if updatedPod.Status.PodIP == "" {
		t.Error("Pod should have an IP assigned")
	}
	if len(updatedPod.Status.PodIPs) == 0 {
		t.Error("Pod should have PodIPs set")
	}
}

func TestProcessPod_WithInitContainers(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "init-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "tokenpool-test-pool",
			InitContainers: []corev1.Container{
				{Name: "init-1", Image: "busybox"},
				{Name: "init-2", Image: "busybox"},
			},
			Containers: []corev1.Container{
				{Name: "main", Image: "nginx:latest"},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
		},
	}

	_, err := clientset.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	err = pm.processPod(ctx, pod)
	if err != nil {
		t.Fatalf("processPod() error = %v", err)
	}

	updatedPod, _ := clientset.CoreV1().Pods("default").Get(ctx, "init-pod", metav1.GetOptions{})

	// Check init container statuses
	if len(updatedPod.Status.InitContainerStatuses) != 2 {
		t.Fatalf("Expected 2 init container statuses, got %d", len(updatedPod.Status.InitContainerStatuses))
	}

	for _, ics := range updatedPod.Status.InitContainerStatuses {
		if ics.State.Terminated == nil {
			t.Errorf("Init container %s should be terminated", ics.Name)
		}
		if ics.State.Terminated != nil && ics.State.Terminated.ExitCode != 0 {
			t.Errorf("Init container %s should have exit code 0", ics.Name)
		}
	}
}

func TestProcessPod_DeletedPod(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	now := metav1.Now()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "deleting-pod",
			Namespace:         "default",
			DeletionTimestamp: &now,
		},
		Spec: corev1.PodSpec{
			NodeName: "tokenpool-test-pool",
		},
	}

	_, err := clientset.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	// Process should attempt to force delete
	err = pm.processPod(ctx, pod)
	if err != nil {
		t.Errorf("processPod() error = %v", err)
	}
}

func TestDeletePod(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "to-delete",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "tokenpool-test-pool",
		},
	}

	_, err := clientset.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	err = pm.deletePod(ctx, pod)
	if err != nil {
		t.Fatalf("deletePod() error = %v", err)
	}

	// Verify pod is deleted
	_, err = clientset.CoreV1().Pods("default").Get(ctx, "to-delete", metav1.GetOptions{})
	if err == nil {
		t.Error("Pod should have been deleted")
	}
}

func TestDeletePod_AlreadyDeleted(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "nonexistent",
			Namespace: "default",
		},
	}

	// Should not error even if pod doesn't exist
	err := pm.deletePod(ctx, pod)
	if err != nil {
		t.Errorf("deletePod() error = %v, want nil for already deleted pod", err)
	}
}

func TestHandleExistingPods(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	pm := NewPodManager(clientset)
	ctx := context.Background()

	// Create some pods
	pods := []*corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "virtual-pod-1", Namespace: "default"},
			Spec: corev1.PodSpec{
				NodeName:   "tokenpool-pool-1",
				Containers: []corev1.Container{{Name: "main", Image: "nginx"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "virtual-pod-2", Namespace: "default"},
			Spec: corev1.PodSpec{
				NodeName:   "tokenpool-pool-2",
				Containers: []corev1.Container{{Name: "main", Image: "nginx"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "regular-pod", Namespace: "default"},
			Spec: corev1.PodSpec{
				NodeName:   "worker-1",
				Containers: []corev1.Container{{Name: "main", Image: "nginx"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
	}

	for _, pod := range pods {
		_, err := clientset.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("Failed to create pod %s: %v", pod.Name, err)
		}
	}

	// Handle existing pods
	err := pm.handleExistingPods(ctx)
	if err != nil {
		t.Fatalf("handleExistingPods() error = %v", err)
	}

	// Check virtual pods are running
	for _, podName := range []string{"virtual-pod-1", "virtual-pod-2"} {
		pod, _ := clientset.CoreV1().Pods("default").Get(ctx, podName, metav1.GetOptions{})
		if pod.Status.Phase != corev1.PodRunning {
			t.Errorf("Pod %s should be Running, got %v", podName, pod.Status.Phase)
		}
	}

	// Check regular pod is still pending
	regularPod, _ := clientset.CoreV1().Pods("default").Get(ctx, "regular-pod", metav1.GetOptions{})
	if regularPod.Status.Phase != corev1.PodPending {
		t.Errorf("Regular pod should still be Pending, got %v", regularPod.Status.Phase)
	}
}

// Helper to parse IP string
func parseIP(ip string, octets ...*int) (int, error) {
	n := 0
	for _, o := range octets {
		if n > 0 {
			if len(ip) == 0 || ip[0] != '.' {
				return n, nil
			}
			ip = ip[1:]
		}
		val := 0
		for len(ip) > 0 && ip[0] >= '0' && ip[0] <= '9' {
			val = val*10 + int(ip[0]-'0')
			ip = ip[1:]
		}
		*o = val
		n++
	}
	return n, nil
}
