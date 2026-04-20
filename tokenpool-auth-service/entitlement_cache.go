package main

import (
	"context"
	"log"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
)

// Entitlement is the minimal projection of TokenEntitlement that admission uses.
type Entitlement struct {
	Name         string
	Namespace    string
	PoolName     string
	Phase        string
	ServiceClass string
	Concurrency  int32
}

// ID returns "namespace/name", used as the key in the counter store.
func (e *Entitlement) ID() string {
	return key(e.Namespace, e.Name)
}

// EntitlementCache is a watch-backed lookup for TokenEntitlement objects.
type EntitlementCache struct {
	mu               sync.RWMutex
	items            map[string]*Entitlement
	client           dynamic.Interface
	namespace        string
	defaultConcur    int32
}

var entitlementGVR = schema.GroupVersionResource{
	Group:    "tokens.datarobot.com",
	Version:  "v1alpha1",
	Resource: "tokenentitlements",
}

// NewEntitlementCache returns an empty cache. Pass an empty namespace to watch
// all namespaces.
func NewEntitlementCache(client dynamic.Interface, namespace string, defaultConcurrency int32) *EntitlementCache {
	return &EntitlementCache{
		items:         make(map[string]*Entitlement),
		client:        client,
		namespace:     namespace,
		defaultConcur: defaultConcurrency,
	}
}

// Get returns the cached entitlement for namespace/name, or nil.
func (c *EntitlementCache) Get(namespace, name string) *Entitlement {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.items[key(namespace, name)]
}

// Put inserts or updates an entitlement (used by tests and by the watch loop).
func (c *EntitlementCache) Put(e *Entitlement) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items[e.ID()] = e
}

// Start launches the watch loop until ctx is cancelled.
func (c *EntitlementCache) Start(ctx context.Context) {
	go c.run(ctx)
}

func (c *EntitlementCache) run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		w, err := c.client.Resource(entitlementGVR).Namespace(c.namespace).Watch(ctx, metav1.ListOptions{})
		if err != nil {
			log.Printf("entitlement watch: %v; retry in 5s", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		log.Printf("entitlement watch started (namespace=%q)", c.namespace)
		c.consume(ctx, w)
		log.Printf("entitlement watch disconnected")
	}
}

func (c *EntitlementCache) consume(ctx context.Context, w watch.Interface) {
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
				c.Put(c.parse(obj))
			case watch.Deleted:
				c.mu.Lock()
				delete(c.items, k)
				c.mu.Unlock()
			}
		}
	}
}

func (c *EntitlementCache) parse(obj *unstructured.Unstructured) *Entitlement {
	e := &Entitlement{
		Name:         obj.GetName(),
		Namespace:    obj.GetNamespace(),
		PoolName:     nestedString(obj.Object, "spec", "poolRef", "name"),
		Phase:        nestedString(obj.Object, "status", "phase"),
		ServiceClass: nestedString(obj.Object, "spec", "qos", "serviceClass"),
		Concurrency:  nestedInt32(obj.Object, "spec", "resources", "concurrency"),
	}
	if e.Concurrency <= 0 {
		e.Concurrency = c.defaultConcur
	}
	return e
}
