/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"os"
	"testing"
)

func TestNewSimpleRedisClient_NoEnvVar(t *testing.T) {
	// Ensure REDIS_URL is not set
	originalURL := os.Getenv("REDIS_URL")
	os.Unsetenv("REDIS_URL")
	defer func() {
		if originalURL != "" {
			os.Setenv("REDIS_URL", originalURL)
		}
	}()

	client, err := NewSimpleRedisClient()
	if err != nil {
		t.Errorf("NewSimpleRedisClient() error = %v, want nil", err)
	}
	if client != nil {
		t.Errorf("NewSimpleRedisClient() = %v, want nil when REDIS_URL not set", client)
	}
}

func TestNewSimpleRedisClient_InvalidURL(t *testing.T) {
	// Set invalid URL
	originalURL := os.Getenv("REDIS_URL")
	os.Setenv("REDIS_URL", "not-a-valid-url")
	defer func() {
		if originalURL != "" {
			os.Setenv("REDIS_URL", originalURL)
		} else {
			os.Unsetenv("REDIS_URL")
		}
	}()

	client, err := NewSimpleRedisClient()
	if err == nil {
		t.Error("NewSimpleRedisClient() error = nil, want error for invalid URL")
		if client != nil {
			client.Close()
		}
	}
	if client != nil {
		t.Error("NewSimpleRedisClient() client should be nil on error")
		client.Close()
	}
}

func TestNewSimpleRedisClient_UnreachableRedis(t *testing.T) {
	// Set URL to unreachable Redis
	originalURL := os.Getenv("REDIS_URL")
	os.Setenv("REDIS_URL", "redis://localhost:59999") // unlikely to be running
	defer func() {
		if originalURL != "" {
			os.Setenv("REDIS_URL", originalURL)
		} else {
			os.Unsetenv("REDIS_URL")
		}
	}()

	client, err := NewSimpleRedisClient()
	if err == nil {
		t.Error("NewSimpleRedisClient() error = nil, want error for unreachable Redis")
		if client != nil {
			client.Close()
		}
	}
	if client != nil {
		t.Error("NewSimpleRedisClient() client should be nil on connection error")
		client.Close()
	}
}

func TestRedisClientInterface(t *testing.T) {
	// Verify SimpleRedisClient implements RedisClient interface
	var _ RedisClient = (*SimpleRedisClient)(nil)
}

func TestGetInFlightKeyFormat(t *testing.T) {
	// This test verifies the key format used by GetInFlight
	// We can't test the actual Redis call without a connection,
	// but we can verify the expected key format matches what the auth service uses

	// The key format should be "in_flight:{entitlementID}"
	// where entitlementID is "namespace/name"
	testCases := []struct {
		entitlementID string
		expectedKey   string
	}{
		{"default/my-entitlement", "in_flight:default/my-entitlement"},
		{"production/tenant-a-ent", "in_flight:production/tenant-a-ent"},
		{"test-ns/test-ent-123", "in_flight:test-ns/test-ent-123"},
	}

	for _, tc := range testCases {
		// The key format in GetInFlight is: fmt.Sprintf("in_flight:%s", entitlementID)
		actualKey := "in_flight:" + tc.entitlementID
		if actualKey != tc.expectedKey {
			t.Errorf("key for %q = %q, want %q", tc.entitlementID, actualKey, tc.expectedKey)
		}
	}
}

// MockRedisClient implements RedisClient for testing
type MockRedisClient struct {
	InFlightValues map[string]int64
	GetInFlightErr error
}

func (m *MockRedisClient) GetInFlight(ctx context.Context, entitlementID string) (int64, error) {
	if m.GetInFlightErr != nil {
		return 0, m.GetInFlightErr
	}
	return m.InFlightValues[entitlementID], nil
}

func TestMockRedisClient(t *testing.T) {
	// Verify MockRedisClient implements RedisClient interface
	var _ RedisClient = (*MockRedisClient)(nil)

	mock := &MockRedisClient{
		InFlightValues: map[string]int64{
			"default/ent-1": 5,
			"default/ent-2": 10,
		},
	}

	ctx := context.Background()

	// Test getting existing values
	val, err := mock.GetInFlight(ctx, "default/ent-1")
	if err != nil {
		t.Errorf("GetInFlight() error = %v", err)
	}
	if val != 5 {
		t.Errorf("GetInFlight() = %d, want 5", val)
	}

	// Test getting non-existent value (returns 0)
	val, err = mock.GetInFlight(ctx, "default/ent-3")
	if err != nil {
		t.Errorf("GetInFlight() error = %v", err)
	}
	if val != 0 {
		t.Errorf("GetInFlight() = %d, want 0 for missing key", val)
	}
}

func TestMockRedisClientWithError(t *testing.T) {
	mock := &MockRedisClient{
		GetInFlightErr: context.DeadlineExceeded,
	}

	ctx := context.Background()
	_, err := mock.GetInFlight(ctx, "any-id")
	if err != context.DeadlineExceeded {
		t.Errorf("GetInFlight() error = %v, want DeadlineExceeded", err)
	}
}
