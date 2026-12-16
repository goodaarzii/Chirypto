package market

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseDecimalPreservesExactInputAndRejectsNonDecimalFormats(t *testing.T) {
	for _, value := range []string{"0", "0.00000001", "65000.2500", "-12.5"} {
		parsed, err := ParseDecimal(value)
		if err != nil || string(parsed) != value {
			t.Errorf("ParseDecimal(%q) = %q, %v; want exact input", value, parsed, err)
		}
	}
	for _, value := range []string{"", ".1", "1.", "01", "1e8", "+1", " 1", "1/2", "--1", "-0", "-0.00"} {
		if _, err := ParseDecimal(value); err == nil {
			t.Errorf("ParseDecimal(%q) unexpectedly succeeded", value)
		}
	}
	left, _ := ParseDecimal("0.10")
	right, _ := ParseDecimal("0.1")
	if comparison, err := left.compare(right); err != nil || comparison != 0 {
		t.Fatalf("exact decimal compare = %d, %v; want equal", comparison, err)
	}
}

func TestNormalizeQuoteRequiresApprovedProviderIdentityAndCountsRejectedData(t *testing.T) {
	assetID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	reviewedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mapping := ProviderAssetMapping{
		ProviderID: "fixture.v1", ProviderAssetID: "bitcoin-demo", AssetID: &assetID,
		Status: MappingApproved, SourceSymbol: "BTC", SourceName: "Bitcoin", ReviewedAt: &reviewedAt,
	}
	now := time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)
	observer := NewQualityCounters()
	quote, err := NormalizeQuote("fixture.v1", mapping, ProviderQuote{
		ProviderAssetID: "bitcoin-demo", QuoteCurrency: "USD", Price: "65000.2500", EventTime: "2026-01-01T01:00:00+01:00",
	}, now, DefaultFreshnessPolicy(), observer)
	if err != nil {
		t.Fatalf("normalize valid quote: %v", err)
	}
	if quote.AssetID != assetID || quote.Price != "65000.2500" || quote.Freshness != FreshnessFresh || quote.EventTime.Location() != time.UTC {
		t.Fatalf("normalized quote = %+v", quote)
	}

	pending := ProviderAssetMapping{ProviderID: "fixture.v1", ProviderAssetID: "unmapped-demo", Status: MappingPendingReview, SourceSymbol: "BTC", SourceName: "Possible Bitcoin"}
	if _, err := NormalizeQuote("fixture.v1", pending, ProviderQuote{
		ProviderAssetID: "unmapped-demo", QuoteCurrency: "USD", Price: "1", EventTime: now.Format(time.RFC3339),
	}, now, DefaultFreshnessPolicy(), observer); err == nil {
		t.Fatal("unreviewed mapping unexpectedly normalized")
	}
	if _, err := NormalizeQuote("fixture.v1", mapping, ProviderQuote{
		ProviderAssetID: "bitcoin-demo", QuoteCurrency: "USD", Price: "NaN", EventTime: now.Format(time.RFC3339),
	}, now, DefaultFreshnessPolicy(), observer); err == nil {
		t.Fatal("invalid decimal unexpectedly normalized")
	}
	counts := observer.Snapshot()[ProviderID("fixture.v1")]
	if counts[RejectionInvalidMapping] != 1 || counts[RejectionInvalidDecimal] != 1 {
		t.Fatalf("rejection counters = %+v", counts)
	}
}

func TestNormalizeCandleValidatesOHLCVAndTimeBounds(t *testing.T) {
	assetID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	reviewedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mapping := ProviderAssetMapping{
		ProviderID: "fixture.v1", ProviderAssetID: "bitcoin-demo", AssetID: &assetID,
		Status: MappingApproved, SourceSymbol: "BTC", SourceName: "Bitcoin", ReviewedAt: &reviewedAt,
	}
	now := time.Date(2026, 1, 1, 0, 2, 0, 0, time.UTC)
	raw := ProviderCandle{
		ProviderAssetID: "bitcoin-demo", QuoteCurrency: "USD", Interval: "1m",
		Open: "10", High: "12", Low: "9", Close: "11", Volume: "0",
		OpenTime: "2026-01-01T00:00:00Z", CloseTime: "2026-01-01T00:01:00Z",
	}
	if candle, err := NormalizeCandle("fixture.v1", mapping, raw, now, DefaultFreshnessPolicy(), nil); err != nil || candle.Close != "11" || candle.Freshness != FreshnessFresh || candle.ProviderAssetID != raw.ProviderAssetID {
		t.Fatalf("normalize valid candle = %+v, %v", candle, err)
	}
	raw.High = "8"
	observer := NewQualityCounters()
	if _, err := NormalizeCandle("fixture.v1", mapping, raw, now, DefaultFreshnessPolicy(), observer); err == nil {
		t.Fatal("invalid OHLC relationship unexpectedly normalized")
	}
	if observer.Snapshot()[ProviderID("fixture.v1")][RejectionInvalidCandle] != 1 {
		t.Fatal("invalid candle was not recorded in rejection metrics")
	}
}

func TestFreshnessClassifierBoundariesAndFutureSkew(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	policy := DefaultFreshnessPolicy()
	tests := []struct {
		name string
		age  time.Duration
		want Freshness
	}{
		{name: "fresh boundary", age: policy.FreshFor, want: FreshnessFresh},
		{name: "delayed boundary", age: policy.DelayedFor, want: FreshnessDelayed},
		{name: "stale", age: policy.DelayedFor + time.Second, want: FreshnessStale},
		{name: "within future skew", age: -policy.MaximumFutureSkew, want: FreshnessFresh},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ClassifyFreshness(now.Add(-test.age), now, policy)
			if err != nil || got != test.want {
				t.Fatalf("ClassifyFreshness = %q, %v; want %q", got, err, test.want)
			}
		})
	}
	_, err := ClassifyFreshness(now.Add(policy.MaximumFutureSkew+time.Second), now, policy)
	if err == nil {
		t.Fatal("timestamp beyond future skew should be rejected")
	}
}
