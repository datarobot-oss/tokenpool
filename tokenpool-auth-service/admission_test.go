package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/apimachinery/pkg/runtime"
)

func testAdmissionService(t *testing.T, pools []*PoolState, ents []*Entitlement) *AdmissionService {
	t.Helper()
	cfg := &Config{
		DefaultConcurrency: 4,
		SpotRetryAfter:     time.Second,
		MaxAuthLatencyMs:   100,
		APIKeyBindingTTL:   time.Hour,
	}

	scheme := runtime.NewScheme()
	client := dynamicfake.NewSimpleDynamicClient(scheme)

	pc := NewPoolCache(client)
	for _, p := range pools {
		pc.pools[key(p.Namespace, p.Name)] = p
	}

	ec := NewEntitlementCache(client, "", cfg.DefaultConcurrency)
	for _, e := range ents {
		ec.Put(e)
	}

	return NewAdmissionService(cfg, NewMemStore(), pc, ec)
}

func postAuth(t *testing.T, svc *AdmissionService, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(body))
	w := httptest.NewRecorder()
	svc.HandleAuth(w, r)
	return w
}

func TestAdmit_GuaranteedHappyPath(t *testing.T) {
	svc := testAdmissionService(t,
		[]*PoolState{{Name: "p", Namespace: "ns", CurrentConcurrency: 10}},
		[]*Entitlement{{Name: "ent", Namespace: "ns", PoolName: "p", Phase: "Bound", ServiceClass: "guaranteed", Concurrency: 4}},
	)

	w := postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var resp AdmitResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Status != "allowed" {
		t.Errorf("status = %q, want allowed", resp.Status)
	}
	if resp.RequestID == "" {
		t.Error("RequestID should be set on allow")
	}
}

func TestAdmit_DedicatedTreatedAsGuaranteed(t *testing.T) {
	// dedicated skips the pool-capacity check in the community build, so it
	// admits even when pool capacity would reject a spot request.
	svc := testAdmissionService(t,
		[]*PoolState{{Name: "p", Namespace: "ns", CurrentConcurrency: 0}},
		[]*Entitlement{{Name: "ent", Namespace: "ns", PoolName: "p", Phase: "Bound", ServiceClass: "dedicated", Concurrency: 4}},
	)

	w := postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestAdmit_MissingEntitlement(t *testing.T) {
	svc := testAdmissionService(t, nil, nil)
	w := postAuth(t, svc, `{"entitlement_name":"ghost","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestAdmit_UnboundPhase(t *testing.T) {
	svc := testAdmissionService(t, nil,
		[]*Entitlement{{Name: "ent", Namespace: "ns", PoolName: "p", Phase: "Pending", ServiceClass: "guaranteed", Concurrency: 4}},
	)
	w := postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	var resp AdmitResponse
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Reason != "entitlement_not_bound" {
		t.Errorf("reason = %q", resp.Reason)
	}
}

func TestAdmit_SpotThrottledWhenPoolFull(t *testing.T) {
	svc := testAdmissionService(t,
		[]*PoolState{{Name: "p", Namespace: "ns", CurrentConcurrency: 1}},
		[]*Entitlement{
			{Name: "gent", Namespace: "ns", PoolName: "p", Phase: "Bound", ServiceClass: "guaranteed", Concurrency: 4},
			{Name: "sent", Namespace: "ns", PoolName: "p", Phase: "Bound", ServiceClass: "spot", Concurrency: 4},
		},
	)

	// Occupy the pool's single slot with a guaranteed admit.
	w := postAuth(t, svc, `{"entitlement_name":"gent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("seed admit failed: %d %s", w.Code, w.Body.String())
	}

	// Spot now has no headroom.
	w = postAuth(t, svc, `{"entitlement_name":"sent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	var resp AdmitResponse
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Reason != "pool_full" {
		t.Errorf("reason = %q, want pool_full", resp.Reason)
	}
	if resp.RetryAfterMs == 0 {
		t.Error("RetryAfterMs should be populated on 429")
	}
	if got := w.Header().Get("Retry-After"); got == "" {
		t.Error("Retry-After header should be set")
	}
}

func TestAdmit_ConcurrencyLimitReached(t *testing.T) {
	svc := testAdmissionService(t,
		[]*PoolState{{Name: "p", Namespace: "ns", CurrentConcurrency: 100}},
		[]*Entitlement{{Name: "ent", Namespace: "ns", PoolName: "p", Phase: "Bound", ServiceClass: "guaranteed", Concurrency: 1}},
	)

	w := postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("first admit failed: %d", w.Code)
	}
	w = postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	var resp AdmitResponse
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Reason != "concurrency_limit" {
		t.Errorf("reason = %q", resp.Reason)
	}
}

func TestCompletion_DecrementsByRequestID(t *testing.T) {
	svc := testAdmissionService(t,
		[]*PoolState{{Name: "p", Namespace: "ns", CurrentConcurrency: 10}},
		[]*Entitlement{{Name: "ent", Namespace: "ns", PoolName: "p", Phase: "Bound", ServiceClass: "guaranteed", Concurrency: 1}},
	)

	w := postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("admit failed: %d", w.Code)
	}
	var resp AdmitResponse
	_ = json.Unmarshal(w.Body.Bytes(), &resp)

	comp := NewCompletionService(svc.store)
	body := `[{"id":"` + resp.RequestID + `","status":"success","total_tokens":10,"response_time":0.1}]`
	r := httptest.NewRequest(http.MethodPost, "/complete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	comp.HandleComplete(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("complete status = %d", rec.Code)
	}

	inFlight, _ := svc.store.EntitlementInFlight(context.Background(), "ns/ent")
	if inFlight != 0 {
		t.Errorf("ent in-flight after release = %d, want 0", inFlight)
	}

	// Re-admit succeeds now that the slot was freed.
	w = postAuth(t, svc, `{"entitlement_name":"ent","namespace":"ns","model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("re-admit after release failed: %d", w.Code)
	}
}
