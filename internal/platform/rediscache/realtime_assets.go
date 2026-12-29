package rediscache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"time"

	"github.com/google/uuid"
)

const (
	maxRealtimeUserAssets  = 100
	maxRealtimeConnections = 100
	maxRealtimeAssetLease  = 17 * time.Minute
)

func (c *Client) AllowRealtimeHandshake(ctx context.Context, userID uuid.UUID, limit int64, window time.Duration) (bool, error) {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil {
		return false, errors.New("invalid realtime handshake rate limit")
	}
	return c.Allow(ctx, realtimeHandshakeKey(userID), limit, window)
}

func (c *Client) AllowRealtimeIPHandshake(ctx context.Context, address string, limit int64, window time.Duration) (bool, error) {
	if c == nil || c.client == nil || ctx == nil {
		return false, errors.New("invalid realtime IP handshake rate limit")
	}
	parsed, err := netip.ParseAddr(address)
	if err != nil || parsed.Zone() != "" || parsed.String() != address {
		return false, errors.New("invalid realtime IP handshake address")
	}
	digest := sha256.Sum256([]byte(address))
	key := "realtime:handshake-ip:v1:" + hex.EncodeToString(digest[:])
	return c.Allow(ctx, key, limit, window)
}

const reserveRealtimeConnectionScript = `
local nowParts = redis.call('TIME')
local now = tonumber(nowParts[1]) * 1000 + math.floor(tonumber(nowParts[2]) / 1000)
local leaseExpiresAt = tonumber(ARGV[1])
local connectionID = ARGV[2]
local limit = tonumber(ARGV[3])
if not leaseExpiresAt or leaseExpiresAt <= now or not limit or limit < 1 then
  return -1
end

local fields = redis.call('HGETALL', KEYS[1])
local activeCount = 0
local maxExpiry = 0
local alreadyReserved = false
for index = 1, #fields, 2 do
  local expiry = tonumber(fields[index + 1])
  if not expiry or expiry <= now then
    redis.call('HDEL', KEYS[1], fields[index])
  else
    activeCount = activeCount + 1
    if expiry > maxExpiry then
      maxExpiry = expiry
    end
    if fields[index] == connectionID then
      alreadyReserved = true
    end
  end
end
if not alreadyReserved and activeCount >= limit then
  if maxExpiry > now then
    redis.call('PEXPIRE', KEYS[1], maxExpiry - now)
  else
    redis.call('DEL', KEYS[1])
  end
  return 0
end

redis.call('HSET', KEYS[1], connectionID, leaseExpiresAt)
if leaseExpiresAt > maxExpiry then
  maxExpiry = leaseExpiresAt
end
redis.call('PEXPIRE', KEYS[1], maxExpiry - now)
return 1
`

const releaseRealtimeConnectionScript = `
local nowParts = redis.call('TIME')
local now = tonumber(nowParts[1]) * 1000 + math.floor(tonumber(nowParts[2]) / 1000)
redis.call('HDEL', KEYS[1], ARGV[1])
local fields = redis.call('HGETALL', KEYS[1])
local maxExpiry = 0
for index = 1, #fields, 2 do
  local expiry = tonumber(fields[index + 1])
  if not expiry or expiry <= now then
    redis.call('HDEL', KEYS[1], fields[index])
  elseif expiry > maxExpiry then
    maxExpiry = expiry
  end
end
if maxExpiry <= now then
  redis.call('DEL', KEYS[1])
else
  redis.call('PEXPIRE', KEYS[1], maxExpiry - now)
end
return 1
`

func (c *Client) ReserveRealtimeConnection(ctx context.Context, userID, connectionID uuid.UUID, limit int, leaseExpiresAt time.Time) (bool, error) {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil || connectionID == uuid.Nil ||
		limit < 1 || limit > maxRealtimeConnections {
		return false, errors.New("invalid realtime connection reservation")
	}
	now := time.Now().UTC()
	if !leaseExpiresAt.After(now) || leaseExpiresAt.After(now.Add(maxRealtimeAssetLease)) {
		return false, errors.New("invalid realtime connection reservation lease")
	}
	result, err := c.client.Eval(ctx, reserveRealtimeConnectionScript,
		[]string{realtimeUserConnectionsKey(userID)}, leaseExpiresAt.UTC().UnixMilli(), connectionID.String(), limit,
	).Int64()
	if err != nil {
		return false, errors.New("Redis realtime connection reservation failed")
	}
	switch result {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, errors.New("Redis realtime connection reservation lease expired")
	}
}

func (c *Client) ReleaseRealtimeConnection(ctx context.Context, userID, connectionID uuid.UUID) error {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil || connectionID == uuid.Nil {
		return errors.New("invalid realtime connection release")
	}
	if err := c.client.Eval(ctx, releaseRealtimeConnectionScript,
		[]string{realtimeUserConnectionsKey(userID)}, connectionID.String(),
	).Err(); err != nil {
		return errors.New("Redis realtime connection release failed")
	}
	return nil
}

const consumeRealtimeUserMessageTokenScript = `
local nowParts = redis.call('TIME')
local now = tonumber(nowParts[1]) * 1000 + math.floor(tonumber(nowParts[2]) / 1000)
local capacity = tonumber(ARGV[1])
local refillPerSecond = tonumber(ARGV[2])
local stored = redis.call('HMGET', KEYS[1], 'tokens', 'updated_at_ms')
local tokens = tonumber(stored[1])
local updatedAt = tonumber(stored[2])
if not tokens and not updatedAt then
  tokens = capacity
  updatedAt = now
elseif not tokens or not updatedAt or tokens < 0 or tokens > capacity or updatedAt < 0 then
  return -1
end

local elapsed = math.max(0, now - updatedAt)
tokens = math.min(capacity, tokens + elapsed * refillPerSecond / 1000)
local allowed = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
end
redis.call('HSET', KEYS[1], 'tokens', tokens, 'updated_at_ms', now)
redis.call('PEXPIRE', KEYS[1], math.ceil(capacity * 1000 / refillPerSecond))
return allowed
`

func (c *Client) AllowRealtimeMessage(ctx context.Context, userID uuid.UUID, ratePerSecond, burst int) (bool, error) {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil ||
		ratePerSecond < 1 || ratePerSecond > 10000 || burst < 1 || burst > 10000 {
		return false, errors.New("invalid realtime user message rate limit")
	}
	result, err := c.client.Eval(ctx, consumeRealtimeUserMessageTokenScript,
		[]string{realtimeUserMessagesKey(userID)}, burst, ratePerSecond,
	).Int64()
	if err != nil {
		return false, errors.New("Redis realtime user message rate limit failed")
	}
	switch result {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, errors.New("invalid Redis realtime user message rate limit state")
	}
}

const reserveRealtimeAssetsScript = `
local nowParts = redis.call('TIME')
local now = tonumber(nowParts[1]) * 1000 + math.floor(tonumber(nowParts[2]) / 1000)
local leaseExpiresAt = tonumber(ARGV[1])
if not leaseExpiresAt or leaseExpiresAt <= now then
  return -1
end

local connectionPrefix = ARGV[2] .. '|'
local limit = tonumber(ARGV[3])
local fields = redis.call('HGETALL', KEYS[1])
local activeCount = 0
local maxExpiry = 0
for index = 1, #fields, 2 do
  local expiry = tonumber(fields[index + 1])
  if not expiry or expiry <= now then
    redis.call('HDEL', KEYS[1], fields[index])
  else
    activeCount = activeCount + 1
    if expiry > maxExpiry then
      maxExpiry = expiry
    end
  end
end

local additions = 0
for index = 4, #ARGV do
  local field = connectionPrefix .. ARGV[index]
  if redis.call('HEXISTS', KEYS[1], field) == 0 then
    additions = additions + 1
  end
end
if activeCount + additions > limit then
  if maxExpiry > now then
    redis.call('PEXPIRE', KEYS[1], maxExpiry - now)
  else
    redis.call('DEL', KEYS[1])
  end
  return 0
end

for index = 4, #ARGV do
  local field = connectionPrefix .. ARGV[index]
  redis.call('HSET', KEYS[1], field, leaseExpiresAt)
end
if leaseExpiresAt > maxExpiry then
  maxExpiry = leaseExpiresAt
end
redis.call('PEXPIRE', KEYS[1], maxExpiry - now)
return 1
`

const releaseRealtimeAssetsScript = `
local nowParts = redis.call('TIME')
local now = tonumber(nowParts[1]) * 1000 + math.floor(tonumber(nowParts[2]) / 1000)
local connectionPrefix = ARGV[1] .. '|'
local releaseAll = ARGV[2] == '1'
local selected = {}
for index = 3, #ARGV do
  selected[connectionPrefix .. ARGV[index]] = true
end

local fields = redis.call('HGETALL', KEYS[1])
local activeCount = 0
local maxExpiry = 0
local released = 0
for index = 1, #fields, 2 do
  local field = fields[index]
  local expiry = tonumber(fields[index + 1])
  if not expiry or expiry <= now then
    redis.call('HDEL', KEYS[1], field)
  elseif string.sub(field, 1, #connectionPrefix) == connectionPrefix and
      (releaseAll or selected[field]) then
    redis.call('HDEL', KEYS[1], field)
    released = released + 1
  else
    activeCount = activeCount + 1
    if expiry > maxExpiry then
      maxExpiry = expiry
    end
  end
end
if activeCount == 0 then
  redis.call('DEL', KEYS[1])
else
  redis.call('PEXPIRE', KEYS[1], maxExpiry - now)
end
return released
`

func (c *Client) Reserve(ctx context.Context, userID, connectionID uuid.UUID, assetIDs []string, limit int, leaseExpiresAt time.Time) (bool, error) {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil || connectionID == uuid.Nil ||
		len(assetIDs) == 0 || len(assetIDs) > maxRealtimeUserAssets || limit < 1 || limit > maxRealtimeUserAssets {
		return false, errors.New("invalid realtime asset reservation")
	}
	assetIDs, err := canonicalAssetIDs(assetIDs)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	if !leaseExpiresAt.After(now) || leaseExpiresAt.After(now.Add(maxRealtimeAssetLease)) {
		return false, errors.New("invalid realtime asset reservation lease")
	}
	arguments := make([]any, 0, len(assetIDs)+3)
	arguments = append(arguments, leaseExpiresAt.UTC().UnixMilli(), connectionID.String(), limit)
	for _, assetID := range assetIDs {
		arguments = append(arguments, assetID)
	}
	result, err := c.client.Eval(ctx, reserveRealtimeAssetsScript, []string{realtimeUserAssetsKey(userID)}, arguments...).Int64()
	if err != nil {
		return false, errors.New("Redis realtime asset reservation failed")
	}
	switch result {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, errors.New("Redis realtime asset reservation lease expired")
	}
}

func (c *Client) Release(ctx context.Context, userID, connectionID uuid.UUID, assetIDs []string) error {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil || connectionID == uuid.Nil ||
		len(assetIDs) > maxRealtimeUserAssets {
		return errors.New("invalid realtime asset release")
	}
	if len(assetIDs) == 0 {
		return nil
	}
	assetIDs, err := canonicalAssetIDs(assetIDs)
	if err != nil {
		return err
	}
	if err := c.release(ctx, userID, connectionID, false, assetIDs); err != nil {
		return err
	}
	return nil
}

func (c *Client) ReleaseConnection(ctx context.Context, userID, connectionID uuid.UUID) error {
	if c == nil || c.client == nil || ctx == nil || userID == uuid.Nil || connectionID == uuid.Nil {
		return errors.New("invalid realtime connection asset release")
	}
	return c.release(ctx, userID, connectionID, true, nil)
}

func (c *Client) release(ctx context.Context, userID, connectionID uuid.UUID, all bool, assetIDs []string) error {
	releaseAll := "0"
	if all {
		releaseAll = "1"
	}
	arguments := make([]any, 0, len(assetIDs)+2)
	arguments = append(arguments, connectionID.String(), releaseAll)
	for _, assetID := range assetIDs {
		arguments = append(arguments, assetID)
	}
	if _, err := c.client.Eval(ctx, releaseRealtimeAssetsScript, []string{realtimeUserAssetsKey(userID)}, arguments...).Int64(); err != nil {
		return errors.New("Redis realtime asset release failed")
	}
	return nil
}

func canonicalAssetIDs(assetIDs []string) ([]string, error) {
	canonical := make([]string, len(assetIDs))
	seen := make(map[string]struct{}, len(assetIDs))
	for index, assetID := range assetIDs {
		parsed, err := uuid.Parse(assetID)
		if err != nil || parsed == uuid.Nil || parsed.String() != assetID {
			return nil, errors.New("invalid realtime asset identifier")
		}
		if _, exists := seen[assetID]; exists {
			return nil, errors.New("duplicate realtime asset identifier")
		}
		seen[assetID] = struct{}{}
		canonical[index] = assetID
	}
	return canonical, nil
}

func realtimeUserAssetsKey(userID uuid.UUID) string {
	return "chirypto:realtime:user-assets:v1:" + userID.String()
}

func realtimeHandshakeKey(userID uuid.UUID) string {
	return "chirypto:realtime:handshakes:v1:" + userID.String()
}

func realtimeUserMessagesKey(userID uuid.UUID) string {
	return "chirypto:realtime:user-messages:v1:" + userID.String()
}

func realtimeUserConnectionsKey(userID uuid.UUID) string {
	return "chirypto:realtime:user-connections:v1:" + userID.String()
}
