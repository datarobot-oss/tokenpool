package provider

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestExtractCapacity(t *testing.T) {
	tpw := &TokenPoolWatcher{}

	tests := []struct {
		name             string
		tokenPool        *unstructured.Unstructured
		wantTPS          int32
		wantKV           int32
		wantConcurrency  int32
		wantErr          bool
	}{
		{
			name: "full capacity",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
					"status": map[string]interface{}{
						"currentCapacity": map[string]interface{}{
							"tokensPerSecond":  int64(1000),
							"kvCacheGiB":       int64(16),
							"concurrencySlots": int64(32),
						},
					},
				},
			},
			wantTPS:         1000,
			wantKV:          16,
			wantConcurrency: 32,
			wantErr:         false,
		},
		{
			name: "no status",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
				},
			},
			wantTPS:         0,
			wantKV:          0,
			wantConcurrency: 0,
			wantErr:         false,
		},
		{
			name: "empty status",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
					"status": map[string]interface{}{},
				},
			},
			wantTPS:         0,
			wantKV:          0,
			wantConcurrency: 0,
			wantErr:         false,
		},
		{
			name: "no currentCapacity",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
					"status": map[string]interface{}{
						"phase": "Ready",
					},
				},
			},
			wantTPS:         0,
			wantKV:          0,
			wantConcurrency: 0,
			wantErr:         false,
		},
		{
			name: "partial capacity - only tokens",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
					"status": map[string]interface{}{
						"currentCapacity": map[string]interface{}{
							"tokensPerSecond": int64(500),
						},
					},
				},
			},
			wantTPS:         500,
			wantKV:          0,
			wantConcurrency: 0,
			wantErr:         false,
		},
		{
			name: "partial capacity - only kv cache",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
					"status": map[string]interface{}{
						"currentCapacity": map[string]interface{}{
							"kvCacheGiB": int64(8),
						},
					},
				},
			},
			wantTPS:         0,
			wantKV:          8,
			wantConcurrency: 0,
			wantErr:         false,
		},
		{
			name: "zero values",
			tokenPool: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"metadata": map[string]interface{}{
						"name": "test-pool",
					},
					"status": map[string]interface{}{
						"currentCapacity": map[string]interface{}{
							"tokensPerSecond":  int64(0),
							"kvCacheGiB":       int64(0),
							"concurrencySlots": int64(0),
						},
					},
				},
			},
			wantTPS:         0,
			wantKV:          0,
			wantConcurrency: 0,
			wantErr:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tps, kv, conc, err := tpw.extractCapacity(tt.tokenPool)
			if (err != nil) != tt.wantErr {
				t.Errorf("extractCapacity() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tps != tt.wantTPS {
				t.Errorf("tokensPerSecond = %d, want %d", tps, tt.wantTPS)
			}
			if kv != tt.wantKV {
				t.Errorf("kvCacheGiB = %d, want %d", kv, tt.wantKV)
			}
			if conc != tt.wantConcurrency {
				t.Errorf("concurrencySlots = %d, want %d", conc, tt.wantConcurrency)
			}
		})
	}
}

func TestTokenPoolGVR(t *testing.T) {
	if tokenPoolGVR.Group != "tokens.datarobot.com" {
		t.Errorf("GVR Group = %q, want \"tokens.datarobot.com\"", tokenPoolGVR.Group)
	}
	if tokenPoolGVR.Version != "v1alpha1" {
		t.Errorf("GVR Version = %q, want \"v1alpha1\"", tokenPoolGVR.Version)
	}
	if tokenPoolGVR.Resource != "tokenpools" {
		t.Errorf("GVR Resource = %q, want \"tokenpools\"", tokenPoolGVR.Resource)
	}
}

func TestNewTokenPoolWatcher(t *testing.T) {
	// Just verify construction doesn't panic
	nm := &NodeManager{}
	tpw := NewTokenPoolWatcher(nil, nm)

	if tpw.nodeManager != nm {
		t.Error("nodeManager not set correctly")
	}
}

func TestExtractCapacityWithLargeValues(t *testing.T) {
	tpw := &TokenPoolWatcher{}

	// Test with large values that fit in int32
	tokenPool := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"status": map[string]interface{}{
				"currentCapacity": map[string]interface{}{
					"tokensPerSecond":  int64(2000000000), // 2 billion
					"kvCacheGiB":       int64(1000),
					"concurrencySlots": int64(10000),
				},
			},
		},
	}

	tps, kv, conc, err := tpw.extractCapacity(tokenPool)
	if err != nil {
		t.Fatalf("extractCapacity() error = %v", err)
	}

	if tps != 2000000000 {
		t.Errorf("tokensPerSecond = %d, want 2000000000", tps)
	}
	if kv != 1000 {
		t.Errorf("kvCacheGiB = %d, want 1000", kv)
	}
	if conc != 10000 {
		t.Errorf("concurrencySlots = %d, want 10000", conc)
	}
}

func TestExtractCapacityWithNilObject(t *testing.T) {
	tpw := &TokenPoolWatcher{}

	// Test with nil Object map
	tokenPool := &unstructured.Unstructured{
		Object: nil,
	}

	// Should not panic, should return zeros
	tps, kv, conc, err := tpw.extractCapacity(tokenPool)
	if err != nil {
		t.Fatalf("extractCapacity() error = %v", err)
	}
	if tps != 0 || kv != 0 || conc != 0 {
		t.Errorf("Expected all zeros, got tps=%d, kv=%d, conc=%d", tps, kv, conc)
	}
}
