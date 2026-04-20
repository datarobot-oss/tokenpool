package main

import (
	"context"
	"testing"
	"time"
)

func TestMemStore_AdmitUnderLimit(t *testing.T) {
	s := NewMemStore()

	out, err := s.Admit(context.Background(), AdmitOp{
		RequestID:        "r1",
		EntitlementID:    "ns/ent",
		PoolID:           "ns/pool",
		Class:            classGuaranteed,
		ConcurrencyLimit: 2,
	})
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	if !out.Admitted {
		t.Fatalf("want admitted, got denied: %q", out.Reason)
	}
	if out.EntInFlight != 1 {
		t.Errorf("ent in-flight = %d, want 1", out.EntInFlight)
	}
}

func TestMemStore_AdmitConcurrencyLimit(t *testing.T) {
	s := NewMemStore()
	op := AdmitOp{
		EntitlementID:    "ns/ent",
		PoolID:           "ns/pool",
		Class:            classGuaranteed,
		ConcurrencyLimit: 1,
	}
	op.RequestID = "r1"
	if out, _ := s.Admit(context.Background(), op); !out.Admitted {
		t.Fatalf("first Admit should succeed")
	}
	op.RequestID = "r2"
	out, _ := s.Admit(context.Background(), op)
	if out.Admitted {
		t.Fatalf("second Admit should hit concurrency_limit")
	}
	if out.Reason != "concurrency_limit" {
		t.Errorf("reason = %q, want concurrency_limit", out.Reason)
	}
}

func TestMemStore_SpotPoolFull(t *testing.T) {
	s := NewMemStore()

	// Fill the pool with a guaranteed admission first.
	_, _ = s.Admit(context.Background(), AdmitOp{
		RequestID: "g1", EntitlementID: "ns/g", PoolID: "ns/pool",
		Class: classGuaranteed, ConcurrencyLimit: 5,
	})

	// Spot should be rejected because pool cap == 1 and 1 guaranteed slot is already taken.
	out, _ := s.Admit(context.Background(), AdmitOp{
		RequestID: "s1", EntitlementID: "ns/s", PoolID: "ns/pool",
		Class: classSpot, ConcurrencyLimit: 5, PoolCapacity: 1,
	})
	if out.Admitted {
		t.Fatalf("spot should be denied when pool full")
	}
	if out.Reason != "pool_full" {
		t.Errorf("reason = %q, want pool_full", out.Reason)
	}
}

func TestMemStore_ReleaseRestoresCapacity(t *testing.T) {
	s := NewMemStore()

	_, _ = s.Admit(context.Background(), AdmitOp{
		RequestID: "r1", EntitlementID: "ns/ent", PoolID: "ns/pool",
		Class: classGuaranteed, ConcurrencyLimit: 1,
	})

	if err := s.Release(context.Background(), "r1"); err != nil {
		t.Fatalf("Release: %v", err)
	}

	out, _ := s.Admit(context.Background(), AdmitOp{
		RequestID: "r2", EntitlementID: "ns/ent", PoolID: "ns/pool",
		Class: classGuaranteed, ConcurrencyLimit: 1,
	})
	if !out.Admitted {
		t.Fatalf("re-admission after release should succeed")
	}
}

func TestMemStore_ReleaseByAPIKey(t *testing.T) {
	s := NewMemStore()

	_, _ = s.Admit(context.Background(), AdmitOp{
		RequestID: "r1", EntitlementID: "ns/ent", PoolID: "ns/pool",
		Class: classGuaranteed, ConcurrencyLimit: 5,
		APIKeyHash: "hash-A", APIKeyTTL: time.Minute,
	})

	entID, err := s.ReleaseByAPIKey(context.Background(), "hash-A")
	if err != nil {
		t.Fatalf("ReleaseByAPIKey: %v", err)
	}
	if entID != "ns/ent" {
		t.Errorf("entID = %q, want ns/ent", entID)
	}

	inFlight, _ := s.EntitlementInFlight(context.Background(), "ns/ent")
	if inFlight != 0 {
		t.Errorf("ent in-flight = %d, want 0 after fallback release", inFlight)
	}
}

func TestMemStore_ReleaseByAPIKey_Expired(t *testing.T) {
	s := NewMemStore()

	_, _ = s.Admit(context.Background(), AdmitOp{
		RequestID: "r1", EntitlementID: "ns/ent", PoolID: "ns/pool",
		Class: classGuaranteed, ConcurrencyLimit: 5,
		APIKeyHash: "hash-A", APIKeyTTL: time.Nanosecond,
	})
	time.Sleep(2 * time.Millisecond)

	if _, err := s.ReleaseByAPIKey(context.Background(), "hash-A"); err == nil {
		t.Fatalf("expected errRequestNotFound for expired api key")
	}
}

func TestMemStore_PoolCountersByClass(t *testing.T) {
	s := NewMemStore()

	_, _ = s.Admit(context.Background(), AdmitOp{
		RequestID: "g1", EntitlementID: "ns/g", PoolID: "ns/pool",
		Class: classGuaranteed, ConcurrencyLimit: 5,
	})
	_, _ = s.Admit(context.Background(), AdmitOp{
		RequestID: "s1", EntitlementID: "ns/s", PoolID: "ns/pool",
		Class: classSpot, ConcurrencyLimit: 5, PoolCapacity: 10,
	})

	g, sp, err := s.PoolInFlight(context.Background(), "ns/pool")
	if err != nil {
		t.Fatalf("PoolInFlight: %v", err)
	}
	if g != 1 || sp != 1 {
		t.Errorf("(guar=%d, spot=%d), want (1, 1)", g, sp)
	}
}
