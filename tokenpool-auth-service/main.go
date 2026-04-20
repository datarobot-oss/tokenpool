package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	cfg := LoadConfig()

	kubeConfig, err := loadKubeConfig(cfg.KubeconfigPath)
	if err != nil {
		log.Fatalf("load kubeconfig: %v", err)
	}
	client, err := dynamic.NewForConfig(kubeConfig)
	if err != nil {
		log.Fatalf("dynamic client: %v", err)
	}

	var store Store
	if cfg.RedisURL != "" {
		store, err = NewRedisStore(cfg.RedisURL)
		if err != nil {
			log.Fatalf("redis store: %v", err)
		}
		log.Printf("redis store: connected to %s", cfg.RedisURL)
	} else {
		store = NewMemStore()
		log.Printf("memory store: using in-process counters (set REDIS_URL for multi-replica)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pools := NewPoolCache(client)
	pools.Start(ctx)

	entitlements := NewEntitlementCache(client, cfg.EntitlementCacheNamespace, cfg.DefaultConcurrency)
	entitlements.Start(ctx)

	admission := NewAdmissionService(cfg, store, pools, entitlements)
	completion := NewCompletionService(store)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", healthHandler)
	mux.HandleFunc("/healthz", healthHandler)
	mux.HandleFunc("/readyz", readyHandler)
	mux.HandleFunc("/auth", admission.HandleAuth)
	mux.HandleFunc("/complete", completion.HandleComplete)
	mux.Handle("/metrics", MetricsHandler())

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("tokenpool-auth-service listening on %s", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func loadKubeConfig(path string) (*rest.Config, error) {
	if cfg, err := rest.InClusterConfig(); err == nil {
		return cfg, nil
	}
	if path == "" {
		path = clientcmd.RecommendedHomeFile
	}
	return clientcmd.BuildConfigFromFlags("", path)
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "healthy"})
}

func readyHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
}
