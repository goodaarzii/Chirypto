package fixture

import (
	"context"
	"testing"
	"time"
)

func TestAdapterReturnsDistinctProviderIdentitiesForDuplicateSymbols(t *testing.T) {
	assets, err := New().FetchAssets(context.Background())
	if err != nil {
		t.Fatalf("fetch fixture assets: %v", err)
	}
	if len(assets) != 4 {
		t.Fatalf("fixture asset count = %d, want 4", len(assets))
	}
	if assets[1].Symbol != assets[2].Symbol || assets[1].ProviderAssetID == assets[2].ProviderAssetID {
		t.Fatalf("duplicate ticker fixture identities were not kept distinct: %+v / %+v", assets[1], assets[2])
	}
	if !New().Metadata().Synthetic || New().Metadata().ID != ProviderID {
		t.Fatal("fixture metadata must identify a synthetic source")
	}
}

func TestAdapterHonorsContextAndSupportedCandleBounds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New().FetchAssets(ctx); err == nil {
		t.Fatal("expected canceled context error")
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	candles, err := New().FetchCandles(context.Background(), []string{"bitcoin-demo"}, "USD", "1m", start, start.Add(time.Minute))
	if err != nil {
		t.Fatalf("fetch fixture candles: %v", err)
	}
	if len(candles) != 1 || candles[0].ProviderAssetID != "bitcoin-demo" {
		t.Fatalf("fixture candles = %+v, want the Bitcoin sample candle", candles)
	}
}
