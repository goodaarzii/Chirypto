package ingest

import (
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	CollectionQuotes  = "quotes"
	CollectionCandles = "candles"
)

type MetricsObserver interface {
	ObserveCollection(market.ProviderID, string, time.Duration, error)
	RecordPersisted(market.ProviderID, string, int)
	ObserveOutboxRelay(time.Duration, int, error)
	RecordOutboxRetry()
	ObserveRetention(RetentionResult, error)
}
