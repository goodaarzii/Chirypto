package market

import (
	"context"
	"time"
)

// MaxProviderAssetsPerPoll bounds provider catalog work in a single collection.
const MaxProviderAssetsPerPoll = 20_000

type ProviderMetadata struct {
	ID          ProviderID `json:"id"`
	Name        string     `json:"name"`
	Attribution string     `json:"attribution"`
	Synthetic   bool       `json:"synthetic"`
}

type ProviderCapabilities struct {
	Assets  bool `json:"assets"`
	Quotes  bool `json:"quotes"`
	Candles bool `json:"candles"`
}

type Provider interface {
	Metadata() ProviderMetadata
	Capabilities() ProviderCapabilities
	FetchAssets(context.Context) ([]ProviderAsset, error)
	FetchQuotes(context.Context, []string, string) ([]ProviderQuote, error)
	FetchCandles(context.Context, []string, string, string, time.Time, time.Time) ([]ProviderCandle, error)
}

type ProviderAsset struct {
	ProviderAssetID string `json:"provider_asset_id"`
	Symbol          string `json:"symbol"`
	Name            string `json:"name"`
}

type ProviderQuote struct {
	ProviderAssetID string `json:"provider_asset_id"`
	QuoteCurrency   string `json:"quote_currency"`
	Price           string `json:"price"`
	EventTime       string `json:"event_time"`
}

type ProviderCandle struct {
	ProviderAssetID string `json:"provider_asset_id"`
	QuoteCurrency   string `json:"quote_currency"`
	Interval        string `json:"interval"`
	Open            string `json:"open"`
	High            string `json:"high"`
	Low             string `json:"low"`
	Close           string `json:"close"`
	Volume          string `json:"volume"`
	OpenTime        string `json:"open_time"`
	CloseTime       string `json:"close_time"`
}
