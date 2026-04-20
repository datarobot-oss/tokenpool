package main

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
)

// PoolState is the subset of TokenPool status that admission control needs.
type PoolState struct {
	Name               string
	Namespace          string
	Model              string
	CurrentConcurrency int64
	LastUpdated        time.Time
}

// PoolCache keeps a watch-backed cache of TokenPool state keyed by
// "namespace/name". Capacity changes are observed sub-second via the watch.
type PoolCache struct {
	mu     sync.RWMutex
	pools  map[string]*PoolState
	client dynamic.Interface
}

var tokenPoolGVR = schema.GroupVersionResource{
	Group:    "tokens.datarobot.com",
	Version:  "v1alpha1",
	Resource: "tokenpools",
}

// NewPoolCache returns an empty cache. Call Start to begin watching.
func NewPoolCache(client dynamic.Interface) *PoolCache {
	return &PoolCache{
		pools:  make(map[string]*PoolState),
		client: client,
	}
}

// Get returns the cached state for a pool, or nil if none is known.
func (pc *PoolCache) Get(namespace, name string) *PoolState {
	pc.mu.RLock()
	defer pc.mu.RUnlock()
	return pc.pools[key(namespace, name)]
}

// Start runs the watch loop until ctx is cancelled.
func (pc *PoolCache) Start(ctx context.Context) {
	go pc.run(ctx)
}

func (pc *PoolCache) run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		w, err := pc.client.Resource(tokenPoolGVR).Namespace("").Watch(ctx, metav1.ListOptions{})
		if err != nil {
			log.Printf("pool watch: %v; retry in 5s", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		log.Printf("pool watch started")
		pc.consume(ctx, w)
		log.Printf("pool watch disconnected")
	}
}

func (pc *PoolCache) consume(ctx context.Context, w watch.Interface) {
	defer w.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.ResultChan():
			if !ok {
				return
			}
			obj, ok := ev.Object.(*unstructured.Unstructured)
			if !ok {
				continue
			}
			k := key(obj.GetNamespace(), obj.GetName())
			switch ev.Type {
			case watch.Added, watch.Modified:
				state := parsePool(obj)
				state.LastUpdated = time.Now()
				pc.mu.Lock()
				pc.pools[k] = state
				pc.mu.Unlock()
			case watch.Deleted:
				pc.mu.Lock()
				delete(pc.pools, k)
				pc.mu.Unlock()
			}
		}
	}
}

func parsePool(pool *unstructured.Unstructured) *PoolState {
	s := &PoolState{
		Name:      pool.GetName(),
		Namespace: pool.GetNamespace(),
		Model:     nestedString(pool.Object, "spec", "model"),
	}
	if cur, found, _ := unstructured.NestedMap(pool.Object, "status", "currentCapacity"); found {
		if slots, ok, _ := unstructured.NestedInt64(cur, "concurrencySlots"); ok {
			s.CurrentConcurrency = slots
		}
	}
	return s
}

func key(namespace, name string) string {
	return fmt.Sprintf("%s/%s", namespace, name)
}

func nestedString(obj map[string]interface{}, keys ...string) string {
	if v, found, _ := unstructured.NestedString(obj, keys...); found {
		return v
	}
	return ""
}

func nestedInt32(obj map[string]interface{}, keys ...string) int32 {
	if v, found, _ := unstructured.NestedInt64(obj, keys...); found {
		return int32(v)
	}
	return 0
}
