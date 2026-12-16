package ingest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestCollectorDiscoversPendingMappingsAndPersistsOnlyApprovedQuotes(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	approved := approvedMapping("coinlore.v2", "1", uuid.New(), now)
	pending := market.ProviderAssetMapping{
		ProviderID: "coinlore.v2", ProviderAssetID: "2", Status: market.MappingPendingReview,
		SourceSymbol: "BTC", SourceName: "Duplicate Bitcoin",
	}
	provider := &collectorProviderStub{
		assets: []market.ProviderAsset{
			{ProviderAssetID: "1", Symbol: "BTC", Name: "Bitcoin"},
			{ProviderAssetID: "2", Symbol: "BTC", Name: "Duplicate Bitcoin"},
			{ProviderAssetID: "3", Symbol: "NEW", Name: "New Asset"},
		},
		fetchQuotes: func(ids []string, currency string) ([]market.ProviderQuote, error) {
			if currency != "USD" || len(ids) != 1 || ids[0] != "1" {
				t.Fatalf("quote request = (%v, %q), want approved provider ID 1 in USD", ids, currency)
			}
			return []market.ProviderQuote{collectorQuote("1", now.Add(-time.Minute))}, nil
		},
	}
	repository := &collectorMappingRepository{mappings: map[string]market.ProviderAssetMapping{
		mappingKey("coinlore.v2", "1"): approved,
		mappingKey("coinlore.v2", "2"): pending,
	}}
	store := &collectorQuoteStore{}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, market.NewQualityCounters(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err != nil {
		t.Fatalf("poll provider: %v", err)
	}
	if len(repository.created) != 1 {
		t.Fatalf("created pending mappings = %d, want 1", len(repository.created))
	}
	created := repository.created[0]
	if created.ProviderAssetID != "3" || created.Status != market.MappingPendingReview || created.AssetID != nil || created.ReviewedAt != nil {
		t.Fatalf("discovered mapping was not left pending review: %+v", created)
	}
	if created.SourceSymbol != "NEW" || created.SourceName != "New Asset" {
		t.Fatalf("discovered provider identity not preserved: %+v", created)
	}
	if len(provider.quoteRequests) != 1 || len(provider.quoteRequests[0]) != 1 || provider.quoteRequests[0][0] != "1" {
		t.Fatalf("quote requests = %v, want only explicitly approved provider ID 1", provider.quoteRequests)
	}
	if len(store.quotes) != 1 || store.quotes[0].AssetID != *approved.AssetID || store.quotes[0].ProviderID != "coinlore.v2" || store.quotes[0].Price != "12.50" {
		t.Fatalf("persisted quotes = %+v, want the approved normalized quote", store.quotes)
	}
	if err := store.events[0].ValidateForQuote(store.quotes[0]); err != nil {
		t.Fatalf("validate persisted quote event: %v", err)
	}
}

func TestCollectorBatchesApprovedQuotesAtProviderLimit(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{}
	repository := &collectorMappingRepository{mappings: make(map[string]market.ProviderAssetMapping)}
	for index := 0; index < quoteCollectionBatch+1; index++ {
		providerID := fmt.Sprintf("id-%03d", index)
		provider.assets = append(provider.assets, market.ProviderAsset{
			ProviderAssetID: providerID, Symbol: fmt.Sprintf("C%03d", index), Name: fmt.Sprintf("Asset %03d", index),
		})
		repository.mappings[mappingKey("coinlore.v2", providerID)] = approvedMapping("coinlore.v2", providerID, uuid.New(), now)
	}
	provider.fetchQuotes = func(ids []string, currency string) ([]market.ProviderQuote, error) {
		quotes := make([]market.ProviderQuote, 0, len(ids))
		for _, id := range ids {
			quotes = append(quotes, collectorQuote(id, now.Add(-time.Minute)))
		}
		return quotes, nil
	}
	store := &collectorQuoteStore{}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err != nil {
		t.Fatalf("poll provider: %v", err)
	}
	if len(provider.quoteRequests) != 2 || len(provider.quoteRequests[0]) != 100 || len(provider.quoteRequests[1]) != 1 {
		t.Fatalf("quote request batch sizes = %v, want [100 1]", batchSizes(provider.quoteRequests))
	}
	if len(store.quotes) != quoteCollectionBatch+1 {
		t.Fatalf("persisted quotes = %d, want %d", len(store.quotes), quoteCollectionBatch+1)
	}
}

func TestCollectorDiscoversLargeProviderCatalogWithinBound(t *testing.T) {
	const catalogSize = 15_045
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{}
	provider.assets = make([]market.ProviderAsset, catalogSize)
	for index := range provider.assets {
		provider.assets[index] = market.ProviderAsset{
			ProviderAssetID: fmt.Sprintf("%d", index+1),
			Symbol:          fmt.Sprintf("A%05d", index),
			Name:            fmt.Sprintf("Asset %05d", index),
		}
	}
	repository := &collectorMappingRepository{mappings: make(map[string]market.ProviderAssetMapping)}
	store := &collectorQuoteStore{}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err != nil {
		t.Fatalf("poll large provider catalog: %v", err)
	}
	if repository.discoveryCalls != 1 || len(repository.created) != catalogSize {
		t.Fatalf("mapping discovery calls/created = %d/%d, want 1/%d", repository.discoveryCalls, len(repository.created), catalogSize)
	}
	if len(provider.quoteRequests) != 0 || len(store.quotes) != 0 {
		t.Fatalf("unapproved catalog produced quote requests or writes: requests=%d quotes=%d", len(provider.quoteRequests), len(store.quotes))
	}
}

func TestCollectorRejectsProviderCatalogAboveHardBound(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{assets: make([]market.ProviderAsset, market.MaxProviderAssetsPerPoll+1)}
	for index := range provider.assets {
		provider.assets[index] = market.ProviderAsset{
			ProviderAssetID: fmt.Sprintf("%d", index+1),
			Symbol:          fmt.Sprintf("A%05d", index),
			Name:            fmt.Sprintf("Asset %05d", index),
		}
	}
	repository := &collectorMappingRepository{mappings: make(map[string]market.ProviderAssetMapping)}
	ingestor, err := NewQuoteIngestor(&collectorQuoteStore{})
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("expected oversized provider catalog to be rejected")
	}
	if repository.discoveryCalls != 0 {
		t.Fatalf("mapping discovery calls = %d, want 0 for oversized catalog", repository.discoveryCalls)
	}
}

func TestCollectorRejectsInvalidDiscoveryBeforeWritingMappings(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{assets: []market.ProviderAsset{
		{ProviderAssetID: "duplicate", Symbol: "ONE", Name: "First"},
		{ProviderAssetID: "duplicate", Symbol: "TWO", Name: "Second"},
	}}
	repository := &collectorMappingRepository{mappings: make(map[string]market.ProviderAssetMapping)}
	store := &collectorQuoteStore{}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("expected duplicate provider IDs to be rejected")
	}
	if len(repository.created) != 0 || len(provider.quoteRequests) != 0 || len(store.quotes) != 0 {
		t.Fatalf("invalid discovery caused side effects: mappings=%d quote requests=%d quotes=%d", len(repository.created), len(provider.quoteRequests), len(store.quotes))
	}
}

func TestCollectorRejectsIncompleteQuoteResponse(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{
		assets: []market.ProviderAsset{{ProviderAssetID: "1", Symbol: "ONE", Name: "One"}},
		fetchQuotes: func([]string, string) ([]market.ProviderQuote, error) {
			return nil, nil
		},
	}
	repository := &collectorMappingRepository{mappings: map[string]market.ProviderAssetMapping{
		mappingKey("coinlore.v2", "1"): approvedMapping("coinlore.v2", "1", uuid.New(), now),
	}}
	store := &collectorQuoteStore{}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("expected incomplete quote response to be rejected")
	}
	if len(store.quotes) != 0 {
		t.Fatalf("persisted quotes = %d, want none", len(store.quotes))
	}
}

func TestCollectorRejectsInvalidQuoteAndRecordsQualityReason(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{
		assets: []market.ProviderAsset{{ProviderAssetID: "1", Symbol: "ONE", Name: "One"}},
		fetchQuotes: func([]string, string) ([]market.ProviderQuote, error) {
			quote := collectorQuote("1", now.Add(-time.Minute))
			quote.Price = "not-a-decimal"
			return []market.ProviderQuote{quote}, nil
		},
	}
	repository := &collectorMappingRepository{mappings: map[string]market.ProviderAssetMapping{
		mappingKey("coinlore.v2", "1"): approvedMapping("coinlore.v2", "1", uuid.New(), now),
	}}
	store := &collectorQuoteStore{}
	observer := market.NewQualityCounters()
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, observer, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("expected malformed quote to be rejected")
	}
	if got := observer.Snapshot()[market.ProviderID("coinlore.v2")][market.RejectionInvalidDecimal]; got != 1 {
		t.Fatalf("invalid decimal rejections = %d, want 1", got)
	}
	if len(store.quotes) != 0 {
		t.Fatalf("persisted quotes = %d, want none", len(store.quotes))
	}
}

func TestCollectorValidatesEntireBatchBeforePersistence(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	provider := &collectorProviderStub{
		assets: []market.ProviderAsset{
			{ProviderAssetID: "1", Symbol: "ONE", Name: "One"},
			{ProviderAssetID: "2", Symbol: "TWO", Name: "Two"},
		},
		fetchQuotes: func([]string, string) ([]market.ProviderQuote, error) {
			valid := collectorQuote("1", now.Add(-time.Minute))
			invalid := collectorQuote("2", now.Add(-time.Minute))
			invalid.Price = "invalid"
			return []market.ProviderQuote{valid, invalid}, nil
		},
	}
	repository := &collectorMappingRepository{mappings: map[string]market.ProviderAssetMapping{
		mappingKey("coinlore.v2", "1"): approvedMapping("coinlore.v2", "1", uuid.New(), now),
		mappingKey("coinlore.v2", "2"): approvedMapping("coinlore.v2", "2", uuid.New(), now),
	}}
	store := &collectorQuoteStore{}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create market collector: %v", err)
	}

	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("expected malformed quote to reject the whole provider batch")
	}
	if len(store.quotes) != 0 {
		t.Fatalf("persisted quotes = %d, want none for a malformed batch", len(store.quotes))
	}
}

type collectorProviderStub struct {
	assets        []market.ProviderAsset
	assetErr      error
	quoteErr      error
	fetchQuotes   func([]string, string) ([]market.ProviderQuote, error)
	quoteRequests [][]string
}

func (p *collectorProviderStub) Metadata() market.ProviderMetadata {
	return market.ProviderMetadata{ID: "coinlore.v2", Name: "test provider"}
}

func (p *collectorProviderStub) Capabilities() market.ProviderCapabilities {
	return market.ProviderCapabilities{Assets: true, Quotes: true}
}

func (p *collectorProviderStub) FetchAssets(context.Context) ([]market.ProviderAsset, error) {
	return append([]market.ProviderAsset(nil), p.assets...), p.assetErr
}

func (p *collectorProviderStub) FetchQuotes(_ context.Context, ids []string, currency string) ([]market.ProviderQuote, error) {
	p.quoteRequests = append(p.quoteRequests, append([]string(nil), ids...))
	if p.quoteErr != nil {
		return nil, p.quoteErr
	}
	if p.fetchQuotes != nil {
		return p.fetchQuotes(ids, currency)
	}
	quotes := make([]market.ProviderQuote, 0, len(ids))
	for _, id := range ids {
		quotes = append(quotes, collectorQuote(id, time.Date(2026, 12, 16, 17, 59, 0, 0, time.UTC)))
	}
	return quotes, nil
}

func (p *collectorProviderStub) FetchCandles(context.Context, []string, string, string, time.Time, time.Time) ([]market.ProviderCandle, error) {
	return nil, nil
}

type collectorMappingRepository struct {
	mappings       map[string]market.ProviderAssetMapping
	created        []market.ProviderAssetMapping
	findErr        error
	createErr      error
	discoveryErr   error
	discoveryCalls int
}

func (r *collectorMappingRepository) DiscoverProviderAssets(_ context.Context, provider market.ProviderID, assets []market.ProviderAsset, seenAt time.Time) ([]market.ProviderAssetMapping, error) {
	r.discoveryCalls++
	if r.discoveryErr != nil {
		return nil, r.discoveryErr
	}
	mappings := make([]market.ProviderAssetMapping, 0, len(assets))
	for _, asset := range assets {
		key := mappingKey(provider, asset.ProviderAssetID)
		mapping, ok := r.mappings[key]
		if !ok {
			mapping = market.ProviderAssetMapping{
				ProviderID: provider, ProviderAssetID: asset.ProviderAssetID,
				Status: market.MappingPendingReview, SourceSymbol: asset.Symbol, SourceName: asset.Name,
			}
			r.created = append(r.created, mapping)
			r.mappings[key] = mapping
		}
		mappings = append(mappings, mapping)
	}
	return mappings, nil
}

func (r *collectorMappingRepository) CreateProviderMapping(_ context.Context, mapping market.ProviderAssetMapping, _ time.Time) error {
	if r.createErr != nil {
		return r.createErr
	}
	r.created = append(r.created, mapping)
	r.mappings[mappingKey(mapping.ProviderID, mapping.ProviderAssetID)] = mapping
	return nil
}

func (r *collectorMappingRepository) FindProviderMapping(_ context.Context, provider market.ProviderID, providerAssetID string) (market.ProviderAssetMapping, error) {
	if r.findErr != nil {
		return market.ProviderAssetMapping{}, r.findErr
	}
	mapping, ok := r.mappings[mappingKey(provider, providerAssetID)]
	if !ok {
		return market.ProviderAssetMapping{}, market.ErrProviderMappingNotFound
	}
	return mapping, nil
}

func (*collectorMappingRepository) ReviewProviderMapping(context.Context, market.ProviderID, string, market.MappingStatus, *uuid.UUID, time.Time) error {
	return errors.New("not implemented")
}

type collectorQuoteStore struct {
	quotes []market.Quote
	events []QuoteEvent
	err    error
}

func (s *collectorQuoteStore) PersistLatestQuote(_ context.Context, quote market.Quote, event QuoteEvent) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	s.quotes = append(s.quotes, quote)
	s.events = append(s.events, event)
	return true, nil
}

func approvedMapping(provider market.ProviderID, providerAssetID string, assetID uuid.UUID, reviewedAt time.Time) market.ProviderAssetMapping {
	asset := assetID
	review := reviewedAt
	return market.ProviderAssetMapping{
		ProviderID: provider, ProviderAssetID: providerAssetID, AssetID: &asset,
		Status: market.MappingApproved, SourceSymbol: "ONE", SourceName: "One", ReviewedAt: &review,
	}
}

func collectorQuote(providerAssetID string, eventTime time.Time) market.ProviderQuote {
	return market.ProviderQuote{
		ProviderAssetID: providerAssetID, QuoteCurrency: "USD", Price: "12.50",
		EventTime: eventTime.Format(time.RFC3339Nano),
	}
}

func mappingKey(provider market.ProviderID, providerAssetID string) string {
	return string(provider) + ":" + providerAssetID
}

func batchSizes(batches [][]string) []int {
	sizes := make([]int, len(batches))
	for index := range batches {
		sizes[index] = len(batches[index])
	}
	return sizes
}
