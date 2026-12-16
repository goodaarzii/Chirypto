package market

import "sync"

type RejectionReason string

const (
	RejectionInvalidMapping       RejectionReason = "invalid_mapping"
	RejectionInvalidDecimal       RejectionReason = "invalid_decimal"
	RejectionInvalidCurrency      RejectionReason = "invalid_currency"
	RejectionInvalidTime          RejectionReason = "invalid_time"
	RejectionFutureTime           RejectionReason = "future_time"
	RejectionInvalidQuote         RejectionReason = "invalid_quote"
	RejectionInvalidCandle        RejectionReason = "invalid_candle"
	RejectionInvalidProviderAsset RejectionReason = "invalid_provider_asset"
)

type QualityObserver interface {
	RecordMarketDataRejected(ProviderID, RejectionReason)
}

type qualityObserverGroup []QualityObserver

// CombineQualityObservers forwards each rejection to all configured observers.
func CombineQualityObservers(observers ...QualityObserver) QualityObserver {
	group := make(qualityObserverGroup, 0, len(observers))
	for _, observer := range observers {
		if observer != nil {
			group = append(group, observer)
		}
	}
	if len(group) == 0 {
		return nil
	}
	return group
}

func (g qualityObserverGroup) RecordMarketDataRejected(provider ProviderID, reason RejectionReason) {
	for _, observer := range g {
		observer.RecordMarketDataRejected(provider, reason)
	}
}

type QualityCounters struct {
	mu       sync.RWMutex
	rejected map[ProviderID]map[RejectionReason]uint64
}

func NewQualityCounters() *QualityCounters {
	return &QualityCounters{rejected: make(map[ProviderID]map[RejectionReason]uint64)}
}

func (c *QualityCounters) RecordMarketDataRejected(provider ProviderID, reason RejectionReason) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rejected == nil {
		c.rejected = make(map[ProviderID]map[RejectionReason]uint64)
	}
	if c.rejected[provider] == nil {
		c.rejected[provider] = make(map[RejectionReason]uint64)
	}
	c.rejected[provider][reason]++
}

func (c *QualityCounters) Snapshot() map[ProviderID]map[RejectionReason]uint64 {
	result := make(map[ProviderID]map[RejectionReason]uint64)
	if c == nil {
		return result
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for provider, reasons := range c.rejected {
		result[provider] = make(map[RejectionReason]uint64, len(reasons))
		for reason, count := range reasons {
			result[provider][reason] = count
		}
	}
	return result
}
