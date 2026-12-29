package marketread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	QueryOverview  = "overview"
	QueryAssetList = "asset_list"
	QueryAsset     = "asset"
	QueryQuote     = "quote"
	QueryCandles   = "candles"
	QueryMovers    = "movers"

	QuerySuccess = "success"
	QueryFailure = "failure"

	CacheDisabled       = "disabled"
	CacheHit            = "hit"
	CacheMiss           = "miss"
	CacheReadError      = "read_error"
	CacheStaleCandidate = "stale_candidate"
	CacheStale          = "stale"
	CacheWriteError     = "write_error"
	CacheCorrupt        = "corrupt"
)

const staleIfErrorTTL = 2 * time.Minute

var (
	overviewCachePolicy  = cachePolicy{freshTTL: 15 * time.Second}
	assetListCachePolicy = cachePolicy{freshTTL: 5 * time.Minute}
	assetCachePolicy     = cachePolicy{freshTTL: 5 * time.Minute}
	quoteCachePolicy     = cachePolicy{freshTTL: 15 * time.Second}
	candleCachePolicy    = cachePolicy{freshTTL: time.Minute}
	moverCachePolicy     = cachePolicy{freshTTL: 30 * time.Second}
)

type Cache interface {
	Get(context.Context, string) ([]byte, bool, error)
	Set(context.Context, string, []byte, time.Duration) error
}

type QueryObserver interface {
	ObserveMarketQuery(string, string, string, time.Duration)
}

type FreshnessObserver interface {
	ObserveQuoteFreshness(market.ProviderID, market.Freshness, time.Duration)
}

type ReadResult[T any] struct {
	Value        T
	IsStaleCache bool
}

type cachePolicy struct {
	freshTTL time.Duration
}

type cacheEnvelope[T any] struct {
	Value      T         `json:"value"`
	FreshUntil time.Time `json:"fresh_until"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func readThroughCache[T any](service *Service, ctx context.Context, operation, key string, policy cachePolicy, load func() (T, error)) (ReadResult[T], error) {
	var zero T
	startedAt := time.Now()
	cacheOutcome := CacheDisabled
	record := func(err error, cacheResult string) {
		if service.observer == nil {
			return
		}
		outcome := QuerySuccess
		if err != nil {
			outcome = QueryFailure
		}
		service.observer.ObserveMarketQuery(operation, outcome, cacheResult, time.Since(startedAt))
	}
	now := service.clock().UTC()
	var staleValue *cacheEnvelope[T]
	if service.cache != nil {
		payload, found, err := service.cache.Get(ctx, key)
		if err != nil {
			cacheOutcome = CacheReadError
		} else if !found {
			cacheOutcome = CacheMiss
		} else {
			var envelope cacheEnvelope[T]
			if json.Unmarshal(payload, &envelope) != nil || !envelope.ExpiresAt.After(envelope.FreshUntil) || envelope.FreshUntil.IsZero() {
				cacheOutcome = CacheCorrupt
			} else if envelope.FreshUntil.After(now) && envelope.ExpiresAt.After(now) {
				cacheOutcome = CacheHit
				record(nil, cacheOutcome)
				return ReadResult[T]{Value: envelope.Value}, nil
			} else if envelope.ExpiresAt.After(now) {
				staleValue = &envelope
				cacheOutcome = CacheStaleCandidate
			} else {
				cacheOutcome = CacheMiss
			}
		}
	}
	value, err := load()
	if err != nil {
		if staleValue != nil && errors.Is(err, ErrDependencyUnavailable) && ctx.Err() == nil {
			record(nil, CacheStale)
			return ReadResult[T]{Value: staleValue.Value, IsStaleCache: true}, nil
		}
		record(err, cacheOutcome)
		return ReadResult[T]{Value: zero}, err
	}
	if service.cache != nil {
		freshUntil := now.Add(policy.freshTTL)
		expiresAt := freshUntil.Add(staleIfErrorTTL)
		payload, marshalErr := json.Marshal(cacheEnvelope[T]{Value: value, FreshUntil: freshUntil, ExpiresAt: expiresAt})
		if marshalErr != nil {
			cacheOutcome = CacheWriteError
		} else if err := service.cache.Set(ctx, key, payload, policy.freshTTL+staleIfErrorTTL); err != nil {
			cacheOutcome = CacheWriteError
		} else if cacheOutcome == CacheReadError || cacheOutcome == CacheCorrupt || cacheOutcome == CacheStaleCandidate {
			cacheOutcome = CacheMiss
		}
	}
	record(nil, cacheOutcome)
	return ReadResult[T]{Value: value}, nil
}

func versionedCacheKey(operation string, parameters ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parameters, "\x00")))
	return "market:read:v1:" + operation + ":" + hex.EncodeToString(hash[:])
}
