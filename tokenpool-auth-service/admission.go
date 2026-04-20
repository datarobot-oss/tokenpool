package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// AdmitRequest is the payload the LiteLLM custom-auth hook sends.
type AdmitRequest struct {
	EntitlementName string         `json:"entitlement_name"`
	Namespace       string         `json:"namespace"`
	Model           string         `json:"model"`
	APIKeyHash      string         `json:"api_key_hash,omitempty"`
	Request         *RequestParams `json:"request,omitempty"`
}

// RequestParams holds the per-call parameters we inspect.
type RequestParams struct {
	Messages  []interface{} `json:"messages,omitempty"`
	MaxTokens int           `json:"max_tokens,omitempty"`
}

// AdmitResponse is returned to the caller. The shape matches the existing
// LiteLLM auth hook so enterprise and community responses are interchangeable
// from the client's perspective; community leaves enterprise-only fields
// (priority, effective_allocation, is_burst) unset.
type AdmitResponse struct {
	Status        string `json:"status"`
	RequestID     string `json:"request_id,omitempty"`
	EntitlementID string `json:"entitlement_id,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message,omitempty"`
	RetryAfterMs  int    `json:"retry_after_ms,omitempty"`
}

// AdmissionService wires the admission dependencies.
type AdmissionService struct {
	cfg          *Config
	store        Store
	pools        *PoolCache
	entitlements *EntitlementCache
}

// NewAdmissionService constructs an AdmissionService.
func NewAdmissionService(cfg *Config, store Store, pools *PoolCache, ents *EntitlementCache) *AdmissionService {
	return &AdmissionService{cfg: cfg, store: store, pools: pools, entitlements: ents}
}

// HandleAuth implements POST /auth.
func (a *AdmissionService) HandleAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	start := time.Now()

	var req AdmitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	resp, status, class := a.admit(r.Context(), &req)

	latency := time.Since(start).Seconds()
	if latencyMs := int64(latency * 1000); latencyMs > int64(a.cfg.MaxAuthLatencyMs) {
		log.Printf("auth latency %dms exceeded target %dms (ent=%s)", latencyMs, a.cfg.MaxAuthLatencyMs, req.EntitlementName)
	}

	authRequestsTotal.WithLabelValues(resp.Status, resp.Reason, string(class)).Inc()
	authLatencySeconds.WithLabelValues(string(class)).Observe(latency)
	if resp.Status == "denied" && (resp.Reason == "concurrency_limit" || resp.Reason == "pool_full") {
		throttleTotal.WithLabelValues(resp.EntitlementID, resp.Reason).Inc()
	}

	w.Header().Set("Content-Type", "application/json")
	if resp.RetryAfterMs > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(resp.RetryAfterMs/1000))
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// admit is the core decision. It is exported for testing.
func (a *AdmissionService) admit(ctx context.Context, req *AdmitRequest) (*AdmitResponse, int, ServiceClass) {
	if req.EntitlementName == "" {
		return denied("missing_entitlement", "entitlement_name is required", 0), http.StatusBadRequest, ""
	}
	namespace := req.Namespace
	if namespace == "" {
		namespace = "default"
	}

	ent := a.entitlements.Get(namespace, req.EntitlementName)
	if ent == nil {
		return denied("entitlement_not_found", fmt.Sprintf("no entitlement %s/%s", namespace, req.EntitlementName), 0), http.StatusNotFound, ""
	}
	if ent.Phase != "Bound" {
		return denied("entitlement_not_bound", fmt.Sprintf("phase=%s", ent.Phase), 0), http.StatusForbidden, ""
	}

	class := normalizeServiceClass(ent.ServiceClass)

	var poolCap int64
	if class == classSpot {
		pool := a.pools.Get(ent.Namespace, ent.PoolName)
		if pool == nil {
			return denied("pool_not_found", fmt.Sprintf("no pool %s/%s", ent.Namespace, ent.PoolName), 0), http.StatusServiceUnavailable, class
		}
		poolCap = pool.CurrentConcurrency
	}

	reqID := uuid.New().String()
	outcome, err := a.store.Admit(ctx, AdmitOp{
		RequestID:        reqID,
		EntitlementID:    ent.ID(),
		PoolID:           key(ent.Namespace, ent.PoolName),
		Class:            class,
		ConcurrencyLimit: ent.Concurrency,
		PoolCapacity:     poolCap,
		APIKeyHash:       req.APIKeyHash,
		APIKeyTTL:        a.cfg.APIKeyBindingTTL,
	})
	if err != nil {
		log.Printf("admit(%s/%s): %v", namespace, req.EntitlementName, err)
		return denied("store_unavailable", "admission store unavailable", 0), http.StatusServiceUnavailable, class
	}

	if outcome.Admitted {
		entitlementInFlight.WithLabelValues(ent.ID()).Set(float64(outcome.EntInFlight))
		poolInFlight.WithLabelValues(key(ent.Namespace, ent.PoolName), string(class)).Set(float64(outcome.PoolInFlight))
		return &AdmitResponse{
			Status:        "allowed",
			RequestID:     reqID,
			EntitlementID: ent.ID(),
		}, http.StatusOK, class
	}

	retryMs := 0
	if outcome.Reason == "concurrency_limit" || outcome.Reason == "pool_full" {
		retryMs = int(a.cfg.SpotRetryAfter.Milliseconds())
	}
	resp := denied(outcome.Reason, reasonMessage(outcome, ent, poolCap), retryMs)
	resp.EntitlementID = ent.ID()
	return resp, http.StatusTooManyRequests, class
}

func reasonMessage(o *AdmitOutcome, ent *Entitlement, poolCap int64) string {
	switch o.Reason {
	case "concurrency_limit":
		return fmt.Sprintf("per-entitlement limit %d reached", ent.Concurrency)
	case "pool_full":
		return fmt.Sprintf("pool at capacity (%d/%d)", o.PoolInFlight, poolCap)
	}
	return ""
}

func denied(reason, message string, retryAfterMs int) *AdmitResponse {
	return &AdmitResponse{
		Status:       "denied",
		Reason:       reason,
		Message:      message,
		RetryAfterMs: retryAfterMs,
	}
}
