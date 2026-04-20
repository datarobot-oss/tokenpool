package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// AdmitOp captures the inputs to a single admission decision.
type AdmitOp struct {
	RequestID        string
	EntitlementID    string
	PoolID           string
	Class            ServiceClass
	ConcurrencyLimit int32
	PoolCapacity     int64 // only consulted for classSpot
	APIKeyHash       string
	APIKeyTTL        time.Duration
}

// AdmitOutcome describes whether a request was admitted and the observed counters.
type AdmitOutcome struct {
	Admitted     bool
	Reason       string // empty when admitted; e.g. "concurrency_limit", "pool_full"
	EntInFlight  int64
	PoolInFlight int64
}

// Store is the counter backend used by admission. Implementations must be safe
// for concurrent callers.
type Store interface {
	Admit(ctx context.Context, op AdmitOp) (*AdmitOutcome, error)
	Release(ctx context.Context, requestID string) error
	ReleaseByAPIKey(ctx context.Context, apiKeyHash string) (entID string, err error)
	EntitlementInFlight(ctx context.Context, entitlementID string) (int64, error)
	PoolInFlight(ctx context.Context, poolID string) (guaranteed, spot int64, err error)
}

// ---- in-memory ----

type memStore struct {
	mu           sync.Mutex
	entCounters  map[string]int64         // entitlementID -> in-flight
	poolGuar     map[string]int64         // poolID -> guaranteed in-flight
	poolSpot     map[string]int64         // poolID -> spot in-flight
	requests     map[string]*requestMeta  // requestID -> meta
	apiKeyToEnt  map[string]string        // apiKeyHash -> entitlementID
	apiKeyExpiry map[string]time.Time     // apiKeyHash -> expiry
}

type requestMeta struct {
	entitlementID string
	poolID        string
	class         ServiceClass
}

// NewMemStore returns an in-process store suitable for single-replica deployments.
func NewMemStore() Store {
	return &memStore{
		entCounters:  map[string]int64{},
		poolGuar:     map[string]int64{},
		poolSpot:     map[string]int64{},
		requests:     map[string]*requestMeta{},
		apiKeyToEnt:  map[string]string{},
		apiKeyExpiry: map[string]time.Time{},
	}
}

func (s *memStore) Admit(_ context.Context, op AdmitOp) (*AdmitOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	inFlight := s.entCounters[op.EntitlementID]
	if int32(inFlight) >= op.ConcurrencyLimit {
		return &AdmitOutcome{Reason: "concurrency_limit", EntInFlight: inFlight}, nil
	}

	if op.Class == classSpot {
		total := s.poolGuar[op.PoolID] + s.poolSpot[op.PoolID]
		if op.PoolCapacity > 0 && total >= op.PoolCapacity {
			return &AdmitOutcome{Reason: "pool_full", EntInFlight: inFlight, PoolInFlight: total}, nil
		}
		s.poolSpot[op.PoolID]++
	} else {
		s.poolGuar[op.PoolID]++
	}

	s.entCounters[op.EntitlementID] = inFlight + 1
	s.requests[op.RequestID] = &requestMeta{
		entitlementID: op.EntitlementID,
		poolID:        op.PoolID,
		class:         op.Class,
	}
	if op.APIKeyHash != "" {
		s.apiKeyToEnt[op.APIKeyHash] = op.EntitlementID
		if op.APIKeyTTL > 0 {
			s.apiKeyExpiry[op.APIKeyHash] = time.Now().Add(op.APIKeyTTL)
		}
	}

	return &AdmitOutcome{
		Admitted:     true,
		EntInFlight:  inFlight + 1,
		PoolInFlight: s.poolGuar[op.PoolID] + s.poolSpot[op.PoolID],
	}, nil
}

func (s *memStore) Release(_ context.Context, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, ok := s.requests[requestID]
	if !ok {
		return errRequestNotFound
	}
	s.releaseLocked(meta)
	delete(s.requests, requestID)
	return nil
}

func (s *memStore) ReleaseByAPIKey(_ context.Context, apiKeyHash string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if exp, ok := s.apiKeyExpiry[apiKeyHash]; ok && time.Now().After(exp) {
		delete(s.apiKeyToEnt, apiKeyHash)
		delete(s.apiKeyExpiry, apiKeyHash)
		return "", errRequestNotFound
	}
	entID, ok := s.apiKeyToEnt[apiKeyHash]
	if !ok {
		return "", errRequestNotFound
	}
	// Without request metadata we don't know which pool or class to decrement.
	// Best-effort: decrement only the entitlement counter; pool counters will
	// drift but the operator can watch auth_pool_in_flight for skew.
	if s.entCounters[entID] > 0 {
		s.entCounters[entID]--
	}
	return entID, nil
}

func (s *memStore) releaseLocked(meta *requestMeta) {
	if s.entCounters[meta.entitlementID] > 0 {
		s.entCounters[meta.entitlementID]--
	}
	switch meta.class {
	case classSpot:
		if s.poolSpot[meta.poolID] > 0 {
			s.poolSpot[meta.poolID]--
		}
	default:
		if s.poolGuar[meta.poolID] > 0 {
			s.poolGuar[meta.poolID]--
		}
	}
}

func (s *memStore) EntitlementInFlight(_ context.Context, entitlementID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entCounters[entitlementID], nil
}

func (s *memStore) PoolInFlight(_ context.Context, poolID string) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.poolGuar[poolID], s.poolSpot[poolID], nil
}

// ---- redis ----

// admitScript atomically enforces per-entitlement concurrency and pool capacity.
//
// KEYS[1] = per-entitlement counter
// KEYS[2] = pool guaranteed counter
// KEYS[3] = pool spot counter
// KEYS[4] = request meta hash
// KEYS[5] = api-key → entitlement mapping (empty string to skip)
//
// ARGV[1] = concurrency limit
// ARGV[2] = pool capacity (0 disables the pool check; set for spot only)
// ARGV[3] = class ("guaranteed" or "spot")
// ARGV[4] = request meta JSON-like string (ent|pool|class)
// ARGV[5] = api-key TTL seconds (0 to skip)
// ARGV[6] = entitlement ID (stored in api-key mapping)
//
// Returns: {admitted (1/0), reason, entInFlight, poolInFlight}
const admitScript = `
local entKey      = KEYS[1]
local poolGuarKey = KEYS[2]
local poolSpotKey = KEYS[3]
local reqKey      = KEYS[4]
local apiKey      = KEYS[5]

local limit   = tonumber(ARGV[1])
local poolCap = tonumber(ARGV[2])
local class   = ARGV[3]
local meta    = ARGV[4]
local apiTTL  = tonumber(ARGV[5])
local entID   = ARGV[6]

local entIF = tonumber(redis.call('GET', entKey) or '0')
if entIF >= limit then
  return {0, 'concurrency_limit', entIF, 0}
end

local guar = tonumber(redis.call('GET', poolGuarKey) or '0')
local spot = tonumber(redis.call('GET', poolSpotKey) or '0')
local total = guar + spot

if class == 'spot' and poolCap > 0 and total >= poolCap then
  return {0, 'pool_full', entIF, total}
end

redis.call('INCR', entKey)
if class == 'spot' then
  redis.call('INCR', poolSpotKey)
else
  redis.call('INCR', poolGuarKey)
end
redis.call('HSET', reqKey, 'meta', meta)
redis.call('EXPIRE', reqKey, 3600)
if apiKey ~= '' and apiTTL > 0 then
  redis.call('SET', apiKey, entID, 'EX', apiTTL)
end

return {1, '', entIF + 1, total + 1}
`

type redisStore struct {
	client *redis.Client
	admit  *redis.Script
}

// NewRedisStore dials the configured Redis URL and returns a shared-state store.
func NewRedisStore(url string) (Store, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	c := redis.NewClient(opts)
	if err := c.Ping(context.Background()).Err(); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return &redisStore{
		client: c,
		admit:  redis.NewScript(admitScript),
	}, nil
}

func (s *redisStore) Admit(ctx context.Context, op AdmitOp) (*AdmitOutcome, error) {
	entKey := "ent:" + op.EntitlementID + ":inflight"
	guarKey := "pool:" + op.PoolID + ":guaranteed"
	spotKey := "pool:" + op.PoolID + ":spot"
	reqKey := "req:" + op.RequestID
	apiKey := ""
	if op.APIKeyHash != "" {
		apiKey = "apikey:" + op.APIKeyHash
	}

	meta := fmt.Sprintf("%s|%s|%s", op.EntitlementID, op.PoolID, op.Class)
	apiTTL := int64(op.APIKeyTTL.Seconds())

	res, err := s.admit.Run(ctx, s.client,
		[]string{entKey, guarKey, spotKey, reqKey, apiKey},
		int64(op.ConcurrencyLimit), op.PoolCapacity, string(op.Class), meta, apiTTL, op.EntitlementID,
	).Result()
	if err != nil {
		return nil, fmt.Errorf("redis admit: %w", err)
	}

	arr, ok := res.([]interface{})
	if !ok || len(arr) != 4 {
		return nil, fmt.Errorf("redis admit: unexpected reply shape %T", res)
	}
	admitted, _ := arr[0].(int64)
	reason, _ := arr[1].(string)
	entIF, _ := arr[2].(int64)
	poolIF, _ := arr[3].(int64)

	return &AdmitOutcome{
		Admitted:     admitted == 1,
		Reason:       reason,
		EntInFlight:  entIF,
		PoolInFlight: poolIF,
	}, nil
}

func (s *redisStore) Release(ctx context.Context, requestID string) error {
	reqKey := "req:" + requestID
	metaStr, err := s.client.HGet(ctx, reqKey, "meta").Result()
	if err == redis.Nil {
		return errRequestNotFound
	}
	if err != nil {
		return fmt.Errorf("redis hget: %w", err)
	}
	entID, poolID, class, err := parseMeta(metaStr)
	if err != nil {
		return err
	}

	pipe := s.client.TxPipeline()
	pipe.Decr(ctx, "ent:"+entID+":inflight")
	if class == classSpot {
		pipe.Decr(ctx, "pool:"+poolID+":spot")
	} else {
		pipe.Decr(ctx, "pool:"+poolID+":guaranteed")
	}
	pipe.Del(ctx, reqKey)
	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("redis release: %w", err)
	}
	return nil
}

func (s *redisStore) ReleaseByAPIKey(ctx context.Context, apiKeyHash string) (string, error) {
	entID, err := s.client.Get(ctx, "apikey:"+apiKeyHash).Result()
	if err == redis.Nil {
		return "", errRequestNotFound
	}
	if err != nil {
		return "", fmt.Errorf("redis get apikey: %w", err)
	}
	// Best-effort decrement of the entitlement counter only; pool counters are
	// left alone because we do not know which class/pool owned this request.
	if _, err := s.client.Decr(ctx, "ent:"+entID+":inflight").Result(); err != nil {
		return "", fmt.Errorf("redis decr: %w", err)
	}
	return entID, nil
}

func (s *redisStore) EntitlementInFlight(ctx context.Context, entitlementID string) (int64, error) {
	n, err := s.client.Get(ctx, "ent:"+entitlementID+":inflight").Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return n, err
}

func (s *redisStore) PoolInFlight(ctx context.Context, poolID string) (int64, int64, error) {
	pipe := s.client.Pipeline()
	g := pipe.Get(ctx, "pool:"+poolID+":guaranteed")
	sp := pipe.Get(ctx, "pool:"+poolID+":spot")
	_, err := pipe.Exec(ctx)
	if err != nil && err != redis.Nil {
		return 0, 0, err
	}
	guarN, _ := g.Int64()
	spotN, _ := sp.Int64()
	return guarN, spotN, nil
}

// ---- helpers ----

var errRequestNotFound = errors.New("request not found")

func parseMeta(s string) (string, string, ServiceClass, error) {
	// format: ent|pool|class
	parts := splitMeta(s)
	if len(parts) != 3 {
		return "", "", "", fmt.Errorf("bad meta %q", s)
	}
	return parts[0], parts[1], ServiceClass(parts[2]), nil
}

func splitMeta(s string) []string {
	out := make([]string, 0, 3)
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '|' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}
