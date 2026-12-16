package ingest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	quoteCollectionCurrency  = "USD"
	quoteCollectionBatch     = 100
	maxProviderAssetsPerPoll = 10_000
)

type Collector struct {
	provider   market.Provider
	providerID market.ProviderID
	mappings   market.ProviderMappingRepository
	ingestor   *QuoteIngestor
	observer   market.QualityObserver
	metrics    MetricsObserver
	clock      func() time.Time
}

func NewCollector(provider market.Provider, mappings market.ProviderMappingRepository, ingestor *QuoteIngestor, observer market.QualityObserver, clock func() time.Time, metrics ...MetricsObserver) (*Collector, error) {
	if provider == nil {
		return nil, errors.New("market data provider is required")
	}
	metadata := provider.Metadata()
	capabilities := provider.Capabilities()
	if !metadata.ID.Valid() || !capabilities.Assets || !capabilities.Quotes {
		return nil, errors.New("market data provider must have a valid ID and support assets and quotes")
	}
	if mappings == nil {
		return nil, errors.New("market provider mapping repository is required")
	}
	if ingestor == nil {
		return nil, errors.New("market quote ingestor is required")
	}
	if clock == nil {
		return nil, errors.New("market collection clock is required")
	}
	if len(metrics) > 1 {
		return nil, errors.New("at most one market metrics observer may be configured")
	}
	var metricsObserver MetricsObserver
	if len(metrics) == 1 {
		metricsObserver = metrics[0]
	}
	return &Collector{
		provider: provider, providerID: metadata.ID, mappings: mappings,
		ingestor: ingestor, observer: observer, metrics: metricsObserver, clock: clock,
	}, nil
}

// Poll discovers provider identities and persists quotes only for mappings that
// have already been explicitly approved. Unknown provider identities remain in
// pending review; ticker symbols are never used to infer canonical assets.
func (c *Collector) Poll(ctx context.Context) (pollErr error) {
	if c == nil || c.provider == nil || c.mappings == nil || c.ingestor == nil || c.clock == nil {
		return errors.New("market collector is not initialized")
	}
	if ctx == nil {
		return errors.New("market collection context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	started := time.Now()
	defer func() {
		if c.metrics != nil {
			c.metrics.ObserveCollection(c.providerID, CollectionQuotes, time.Since(started), pollErr)
		}
	}()

	assets, err := c.provider.FetchAssets(ctx)
	if err != nil {
		return fmt.Errorf("fetch market provider assets: %w", err)
	}
	if len(assets) == 0 || len(assets) > maxProviderAssetsPerPoll {
		return errors.New("market provider asset count is outside the supported bound")
	}
	seen := make(map[string]struct{}, len(assets))
	for _, asset := range assets {
		if err := asset.Validate(); err != nil {
			return fmt.Errorf("validate discovered market provider asset: %w", err)
		}
		if _, duplicate := seen[asset.ProviderAssetID]; duplicate {
			return errors.New("market provider asset response contains a duplicate provider ID")
		}
		seen[asset.ProviderAssetID] = struct{}{}
	}

	approved := make(map[string]market.ProviderAssetMapping)
	for _, asset := range assets {
		if err := ctx.Err(); err != nil {
			return err
		}
		mapping, err := c.mappings.FindProviderMapping(ctx, c.providerID, asset.ProviderAssetID)
		if errors.Is(err, market.ErrProviderMappingNotFound) {
			pending := market.ProviderAssetMapping{
				ProviderID: c.providerID, ProviderAssetID: asset.ProviderAssetID,
				Status: market.MappingPendingReview, SourceSymbol: asset.Symbol, SourceName: asset.Name,
			}
			if err := c.mappings.CreateProviderMapping(ctx, pending, c.clock().UTC()); err != nil {
				return fmt.Errorf("record pending market provider mapping: %w", err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("find market provider mapping: %w", err)
		}
		if err := mapping.Validate(); err != nil || mapping.ProviderID != c.providerID || mapping.ProviderAssetID != asset.ProviderAssetID {
			return errors.New("market provider mapping does not match the discovered provider identity")
		}
		if mapping.Status == market.MappingApproved {
			approved[asset.ProviderAssetID] = mapping
		}
	}
	if len(approved) == 0 {
		return nil
	}

	providerAssetIDs := make([]string, 0, len(approved))
	for providerAssetID := range approved {
		providerAssetIDs = append(providerAssetIDs, providerAssetID)
	}
	sort.Strings(providerAssetIDs)
	correlationID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate market collection correlation ID: %w", err)
	}
	for start := 0; start < len(providerAssetIDs); start += quoteCollectionBatch {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := start + quoteCollectionBatch
		if end > len(providerAssetIDs) {
			end = len(providerAssetIDs)
		}
		batch := providerAssetIDs[start:end]
		rawQuotes, err := c.provider.FetchQuotes(ctx, batch, quoteCollectionCurrency)
		if err != nil {
			return fmt.Errorf("fetch market provider quotes: %w", err)
		}
		quotesByID := make(map[string]market.ProviderQuote, len(rawQuotes))
		for _, raw := range rawQuotes {
			if _, requested := approved[raw.ProviderAssetID]; !requested || !containsProviderAssetID(batch, raw.ProviderAssetID) {
				return errors.New("market provider quote response contains an unrequested provider ID")
			}
			if _, duplicate := quotesByID[raw.ProviderAssetID]; duplicate {
				return errors.New("market provider quote response contains a duplicate provider ID")
			}
			if raw.QuoteCurrency != quoteCollectionCurrency {
				return errors.New("market provider quote response has an unsupported quote currency")
			}
			quotesByID[raw.ProviderAssetID] = raw
		}
		if len(quotesByID) != len(batch) {
			return errors.New("market provider quote response did not contain every requested asset")
		}
		normalizedQuotes := make([]market.Quote, 0, len(batch))
		for _, providerAssetID := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			quote, err := market.NormalizeQuote(
				c.providerID, approved[providerAssetID], quotesByID[providerAssetID],
				c.clock().UTC(), market.DefaultFreshnessPolicy(), c.observer,
			)
			if err != nil {
				return fmt.Errorf("normalize market provider quote: %w", err)
			}
			normalizedQuotes = append(normalizedQuotes, quote)
		}
		for _, quote := range normalizedQuotes {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := c.ingestor.PersistNormalizedQuote(ctx, quote, correlationID.String()); err != nil {
				return fmt.Errorf("persist collected market quote: %w", err)
			}
			if c.metrics != nil {
				c.metrics.RecordPersisted(c.providerID, CollectionQuotes, 1)
			}
		}
	}
	return nil
}

func containsProviderAssetID(ids []string, target string) bool {
	index := sort.SearchStrings(ids, target)
	return index < len(ids) && ids[index] == target
}
