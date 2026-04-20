package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
)

// StandardLoggingPayload matches LiteLLM's GenericAPILogger payload shape.
// The community service only reads ID and Metadata; the remaining fields are
// accepted and ignored so that callers can keep their existing logging hooks
// unchanged.
type StandardLoggingPayload struct {
	ID               string                   `json:"id"`
	Status           string                   `json:"status"`
	TotalTokens      int                      `json:"total_tokens"`
	PromptTokens     int                      `json:"prompt_tokens"`
	CompletionTokens int                      `json:"completion_tokens"`
	StartTime        float64                  `json:"startTime"`
	EndTime          float64                  `json:"endTime"`
	ResponseTime     float64                  `json:"response_time"`
	Metadata         *StandardLoggingMetadata `json:"metadata,omitempty"`
}

// StandardLoggingMetadata carries the hashed API key so completions can be
// matched to an entitlement even when LiteLLM dropped the request ID.
type StandardLoggingMetadata struct {
	UserAPIKeyHash   string `json:"user_api_key_hash"`
	UserAPIKey       string `json:"user_api_key"`
	UserAPIKeyUserID string `json:"user_api_key_user_id"`
}

// CompleteResponse is returned for every /complete call.
type CompleteResponse struct {
	Status    string `json:"status"`
	Processed int    `json:"processed"`
}

// CompletionService decrements per-entitlement and per-pool counters when
// LiteLLM signals a request has finished.
type CompletionService struct {
	store Store
}

// NewCompletionService constructs a CompletionService.
func NewCompletionService(store Store) *CompletionService {
	return &CompletionService{store: store}
}

// HandleComplete implements POST /complete. LiteLLM batches callbacks as a
// JSON array by default but sometimes posts a single object; we accept both.
func (c *CompletionService) HandleComplete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}

	payloads, err := parseCompletions(body)
	if err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	processed := 0
	for i := range payloads {
		if c.release(r.Context(), &payloads[i]) {
			processed++
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&CompleteResponse{Status: "recorded", Processed: processed})
}

func parseCompletions(body []byte) ([]StandardLoggingPayload, error) {
	var arr []StandardLoggingPayload
	if err := json.Unmarshal(body, &arr); err == nil {
		return arr, nil
	}
	var one StandardLoggingPayload
	if err := json.Unmarshal(body, &one); err != nil {
		return nil, err
	}
	return []StandardLoggingPayload{one}, nil
}

// release applies the decrement for a single payload. Returns true when a
// counter was actually decremented (either via request_id or api-key fallback).
func (c *CompletionService) release(ctx context.Context, p *StandardLoggingPayload) bool {
	// Fast path: caller returned the request_id we issued.
	if p.ID != "" {
		if err := c.store.Release(ctx, p.ID); err == nil {
			return true
		} else if !errors.Is(err, errRequestNotFound) {
			log.Printf("release(%s): %v", p.ID, err)
		}
	}

	// Fallback: attribute by API-key hash. Pool counters are left unchanged in
	// this path because we do not know which pool/class serviced the request,
	// so operators should treat auth_pool_in_flight as an upper bound when
	// many completions fall back here.
	if p.Metadata != nil && p.Metadata.UserAPIKeyHash != "" {
		entID, err := c.store.ReleaseByAPIKey(ctx, p.Metadata.UserAPIKeyHash)
		if err != nil {
			if !errors.Is(err, errRequestNotFound) {
				log.Printf("release by api key: %v", err)
			}
			return false
		}
		log.Printf("completion attributed to %s by api-key fallback", entID)
		return true
	}
	return false
}
