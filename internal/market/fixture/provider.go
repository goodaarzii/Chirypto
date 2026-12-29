package fixture

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const ProviderID market.ProviderID = "fixture.v1"

const fixtureTime = "2026-01-01T00:00:00Z"

type Adapter struct{}

func New() *Adapter {
	return &Adapter{}
}

func (a *Adapter) Metadata() market.ProviderMetadata {
	return market.ProviderMetadata{
		ID:          ProviderID,
		Name:        "Synthetic local fixture",
		Attribution: "Synthetic sample data; not a licensed market-data source.",
		Synthetic:   true,
	}
}

func (a *Adapter) Capabilities() market.ProviderCapabilities {
	return market.ProviderCapabilities{Assets: true, Quotes: true, Candles: true}
}

func (a *Adapter) FetchAssets(ctx context.Context) ([]market.ProviderAsset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []market.ProviderAsset{
		{ProviderAssetID: "bitcoin-demo", Symbol: "BTC", Name: "Bitcoin sample"},
		{ProviderAssetID: "token-a-demo", Symbol: "TEST", Name: "Sample Token A"},
		{ProviderAssetID: "token-b-demo", Symbol: "TEST", Name: "Sample Token B"},
		{ProviderAssetID: "unmapped-demo", Symbol: "PENDING", Name: "Unmapped Sample Asset"},
	}, nil
}

func (a *Adapter) FetchQuotes(ctx context.Context, providerAssetIDs []string, quoteCurrency string) ([]market.ProviderQuote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(providerAssetIDs) == 0 || len(providerAssetIDs) > 100 || quoteCurrency != "USD" {
		return nil, errors.New("fixture quote request is invalid")
	}
	known := map[string]market.ProviderQuote{
		"bitcoin-demo":  {ProviderAssetID: "bitcoin-demo", QuoteCurrency: "USD", Price: "65000.2500", EventTime: fixtureTime},
		"token-a-demo":  {ProviderAssetID: "token-a-demo", QuoteCurrency: "USD", Price: "1.23456789", EventTime: fixtureTime},
		"token-b-demo":  {ProviderAssetID: "token-b-demo", QuoteCurrency: "USD", Price: "2.50", EventTime: fixtureTime},
		"unmapped-demo": {ProviderAssetID: "unmapped-demo", QuoteCurrency: "USD", Price: "0.75", EventTime: fixtureTime},
	}
	quotes := make([]market.ProviderQuote, 0, len(providerAssetIDs))
	seen := make(map[string]struct{}, len(providerAssetIDs))
	for _, assetID := range providerAssetIDs {
		if _, ok := seen[assetID]; ok {
			continue
		}
		quote, ok := known[assetID]
		if !ok {
			return nil, errors.New("fixture provider asset was not found")
		}
		seen[assetID] = struct{}{}
		quotes = append(quotes, quote)
	}
	return quotes, nil
}

func (a *Adapter) FetchCandles(ctx context.Context, providerAssetIDs []string, quoteCurrency, interval string, startTime, endTime time.Time) ([]market.ProviderCandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(providerAssetIDs) == 0 || len(providerAssetIDs) > 100 || quoteCurrency != "USD" || interval != "1m" ||
		startTime.IsZero() || endTime.IsZero() || !startTime.Before(endTime) {
		return nil, errors.New("fixture candle request is invalid")
	}
	known := map[string]market.ProviderCandle{
		"bitcoin-demo": {
			ProviderAssetID: "bitcoin-demo", QuoteCurrency: "USD", Interval: "1m",
			Open: "64999.00", High: "65010.00", Low: "64990.00", Close: "65000.25", Volume: "0.125",
			OpenTime: fixtureTime, CloseTime: "2026-01-01T00:01:00Z",
		},
		"token-a-demo": {
			ProviderAssetID: "token-a-demo", QuoteCurrency: "USD", Interval: "1m",
			Open: "1.20", High: "1.30", Low: "1.10", Close: "1.25", Volume: "120.5",
			OpenTime: fixtureTime, CloseTime: "2026-01-01T00:01:00Z",
		},
		"token-b-demo": {
			ProviderAssetID: "token-b-demo", QuoteCurrency: "USD", Interval: "1m",
			Open: "2.40", High: "2.60", Low: "2.30", Close: "2.50", Volume: "45",
			OpenTime: fixtureTime, CloseTime: "2026-01-01T00:01:00Z",
		},
	}
	providerIDs := make([]string, 0, len(providerAssetIDs))
	for _, providerAssetID := range providerAssetIDs {
		candle, ok := known[providerAssetID]
		if !ok {
			return nil, errors.New("fixture candle provider asset was not found")
		}
		providerIDs = append(providerIDs, candle.ProviderAssetID)
	}
	openTime := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	closeTime := openTime.Add(time.Minute)
	if openTime.Before(startTime.UTC()) || closeTime.After(endTime.UTC()) {
		return []market.ProviderCandle{}, nil
	}
	candles := make([]market.ProviderCandle, 0, len(providerIDs))
	for _, providerAssetID := range providerIDs {
		candles = append(candles, known[providerAssetID])
	}
	return candles, nil
}

func DemoCatalog() ([]market.Asset, []market.ProviderAssetMapping) {
	bitcoinID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	tokenAID := uuid.MustParse("00000000-0000-4000-8000-000000000002")
	tokenBID := uuid.MustParse("00000000-0000-4000-8000-000000000003")
	reviewedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	bitcoinReviewedAt := reviewedAt
	tokenAReviewedAt := reviewedAt
	tokenBReviewedAt := reviewedAt
	bitcoinMappingAssetID := bitcoinID
	tokenAMappingAssetID := tokenAID
	tokenBMappingAssetID := tokenBID
	return []market.Asset{
			{ID: bitcoinID, Symbol: "BTC", Name: "Bitcoin sample", AssetType: market.AssetTypeCrypto},
			{ID: tokenAID, Symbol: "TEST", Name: "Sample Token A", AssetType: market.AssetTypeCrypto},
			{ID: tokenBID, Symbol: "TEST", Name: "Sample Token B", AssetType: market.AssetTypeCrypto},
		}, []market.ProviderAssetMapping{
			{ProviderID: ProviderID, ProviderAssetID: "bitcoin-demo", AssetID: &bitcoinMappingAssetID, Status: market.MappingApproved, SourceSymbol: "BTC", SourceName: "Bitcoin sample", ReviewedAt: &bitcoinReviewedAt},
			{ProviderID: ProviderID, ProviderAssetID: "token-a-demo", AssetID: &tokenAMappingAssetID, Status: market.MappingApproved, SourceSymbol: "TEST", SourceName: "Sample Token A", ReviewedAt: &tokenAReviewedAt},
			{ProviderID: ProviderID, ProviderAssetID: "token-b-demo", AssetID: &tokenBMappingAssetID, Status: market.MappingApproved, SourceSymbol: "TEST", SourceName: "Sample Token B", ReviewedAt: &tokenBReviewedAt},
			{ProviderID: ProviderID, ProviderAssetID: "unmapped-demo", Status: market.MappingPendingReview, SourceSymbol: "PENDING", SourceName: "Unmapped Sample Asset"},
		}
}
