package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/fixture"
)

type marketFixturesResponse struct {
	Provider          market.ProviderMetadata                                 `json:"provider"`
	Capabilities      market.ProviderCapabilities                             `json:"capabilities"`
	Assets            []market.Asset                                          `json:"assets"`
	Mappings          []market.ProviderAssetMapping                           `json:"mappings"`
	Quotes            []market.Quote                                          `json:"quotes"`
	Candles           []market.Candle                                         `json:"candles"`
	QualityRejections map[market.ProviderID]map[market.RejectionReason]uint64 `json:"quality_rejections"`
}

type MarketFixturesHandler struct {
	provider market.Provider
	assets   []market.Asset
	mappings []market.ProviderAssetMapping
	clock    func() time.Time
	quality  *market.QualityCounters
}

func NewMarketFixturesHandler(clock func() time.Time) *MarketFixturesHandler {
	assets, mappings := fixture.DemoCatalog()
	if clock == nil {
		clock = time.Now
	}
	return &MarketFixturesHandler{
		provider: fixture.New(),
		assets:   assets,
		mappings: mappings,
		clock:    clock,
		quality:  market.NewQualityCounters(),
	}
}

func (h *MarketFixturesHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/dev/marketdata/fixtures", h.serveFixtures)
}

func (h *MarketFixturesHandler) serveFixtures(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeFixtureError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if r.URL.RawQuery != "" {
		writeFixtureError(w, http.StatusBadRequest, "query_not_supported")
		return
	}
	providerAssets, err := h.provider.FetchAssets(r.Context())
	if err != nil {
		writeFixtureError(w, http.StatusServiceUnavailable, "fixture_unavailable")
		return
	}
	assets := make([]market.Asset, 0, len(h.assets))
	for _, asset := range h.assets {
		if err := asset.Validate(); err != nil {
			writeFixtureError(w, http.StatusInternalServerError, "fixture_invalid")
			return
		}
		assets = append(assets, asset)
	}
	mappingsByProviderID := make(map[string]market.ProviderAssetMapping, len(h.mappings))
	mappings := make([]market.ProviderAssetMapping, 0, len(h.mappings))
	for _, mapping := range h.mappings {
		if err := mapping.Validate(); err != nil {
			writeFixtureError(w, http.StatusInternalServerError, "fixture_invalid")
			return
		}
		mappingsByProviderID[mapping.ProviderAssetID] = mapping
		mappings = append(mappings, mapping)
	}
	quoteIDs := make([]string, 0, len(mappings))
	for _, providerAsset := range providerAssets {
		if err := providerAsset.Validate(); err != nil {
			h.quality.RecordMarketDataRejected(h.provider.Metadata().ID, market.RejectionInvalidMapping)
			continue
		}
		mapping, ok := mappingsByProviderID[providerAsset.ProviderAssetID]
		if !ok {
			mappings = append(mappings, market.ProviderAssetMapping{
				ProviderID: h.provider.Metadata().ID, ProviderAssetID: providerAsset.ProviderAssetID,
				Status: market.MappingPendingReview, SourceSymbol: providerAsset.Symbol, SourceName: providerAsset.Name,
			})
			continue
		}
		if mapping.ProviderID != h.provider.Metadata().ID || mapping.SourceSymbol != providerAsset.Symbol || mapping.SourceName != providerAsset.Name {
			h.quality.RecordMarketDataRejected(h.provider.Metadata().ID, market.RejectionInvalidMapping)
			continue
		}
		if mapping.Status == market.MappingApproved {
			quoteIDs = append(quoteIDs, providerAsset.ProviderAssetID)
		}
	}
	quotes := make([]market.Quote, 0, len(quoteIDs))
	if len(quoteIDs) > 0 {
		providerQuotes, quoteErr := h.provider.FetchQuotes(r.Context(), quoteIDs, "USD")
		if quoteErr != nil {
			writeFixtureError(w, http.StatusServiceUnavailable, "fixture_unavailable")
			return
		}
		for _, providerQuote := range providerQuotes {
			mapping, ok := mappingsByProviderID[providerQuote.ProviderAssetID]
			if !ok {
				h.quality.RecordMarketDataRejected(h.provider.Metadata().ID, market.RejectionInvalidMapping)
				continue
			}
			quote, normalizeErr := market.NormalizeQuote(h.provider.Metadata().ID, mapping, providerQuote, h.clock(), market.DefaultFreshnessPolicy(), h.quality)
			if normalizeErr == nil {
				quotes = append(quotes, quote)
			}
		}
	}
	candleIDs := make([]string, 0, len(quoteIDs))
	for _, providerAssetID := range quoteIDs {
		if providerAssetID == "bitcoin-demo" || providerAssetID == "token-a-demo" || providerAssetID == "token-b-demo" {
			candleIDs = append(candleIDs, providerAssetID)
		}
	}
	candles := make([]market.Candle, 0, len(candleIDs))
	if len(candleIDs) > 0 {
		start, _ := time.Parse(time.RFC3339, "2026-01-01T00:00:00Z")
		end := start.Add(time.Minute)
		providerCandles, candleErr := h.provider.FetchCandles(r.Context(), candleIDs, "USD", "1m", start, end)
		if candleErr != nil {
			writeFixtureError(w, http.StatusServiceUnavailable, "fixture_unavailable")
			return
		}
		for _, providerCandle := range providerCandles {
			mapping, ok := mappingsByProviderID[providerCandle.ProviderAssetID]
			if !ok {
				h.quality.RecordMarketDataRejected(h.provider.Metadata().ID, market.RejectionInvalidMapping)
				continue
			}
			candle, normalizeErr := market.NormalizeCandle(h.provider.Metadata().ID, mapping, providerCandle, h.clock(), market.DefaultFreshnessPolicy(), h.quality)
			if normalizeErr == nil {
				candles = append(candles, candle)
			}
		}
	}
	response := marketFixturesResponse{
		Provider:          h.provider.Metadata(),
		Capabilities:      h.provider.Capabilities(),
		Assets:            assets,
		Mappings:          mappings,
		Quotes:            quotes,
		Candles:           candles,
		QualityRejections: h.quality.Snapshot(),
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func writeFixtureError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code}})
}
