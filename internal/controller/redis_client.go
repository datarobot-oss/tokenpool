package controller

import (
	"context"
	"fmt"
	"os"

	"github.com/redis/go-redis/v9"
)

// RedisKeyPrefix is the prefix for all token-factory Redis keys to avoid collisions with other PCS consumers
const RedisKeyPrefix = "token-factory:"

// SimpleRedisClient is a minimal Redis client for reading runtime state
type SimpleRedisClient struct {
	client *redis.Client
}

// NewSimpleRedisClient creates a new Redis client from environment config
func NewSimpleRedisClient() (*SimpleRedisClient, error) {
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		return nil, nil // Redis not configured
	}

	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse REDIS_URL: %w", err)
	}

	client := redis.NewClient(opts)

	// Test connection
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("failed to connect to Redis: %w", err)
	}

	return &SimpleRedisClient{client: client}, nil
}

// GetInFlight returns the in-flight request count for an entitlement
func (r *SimpleRedisClient) GetInFlight(ctx context.Context, entitlementID string) (int64, error) {
	key := RedisKeyPrefix + fmt.Sprintf("in_flight:%s", entitlementID)
	result, err := r.client.Get(ctx, key).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return result, err
}

// Close closes the Redis connection
func (r *SimpleRedisClient) Close() error {
	return r.client.Close()
}
