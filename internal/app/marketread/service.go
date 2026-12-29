package marketread

import (
	"context"
	"errors"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	DefaultPageSize       = 20
	MaximumPageSize       = 100
	MaximumPageOffset     = 10000
	MaximumSearchSize     = 128
	DefaultCandlePageSize = 100
	MoverPercentagePlaces = 6
)

const MaximumCandleHistory = 365 * 24 * time.Hour

var (
	ErrInvalidRequest        = errors.New("market read request is invalid")
	ErrInvalidStoredData     = errors.New("stored market data is invalid")
	ErrDependencyUnavailable = errors.New("market data dependency is unavailable")
)

type Overview struct {
	QuoteCurrency       string
	CanonicalAssetCount int64
	QuotedAssetCount    int64
	FreshQuoteCount     int64
	DelayedQuoteCount   int64
	StaleQuoteCount     int64
	UnquotedAssetCount  int64
}

type AssetPage struct {
	Assets     []market.Asset
	TotalCount int64
}

type CandlePage struct {
	Candles    []market.Candle
	TotalCount int64
}

type MoverDirection string

const (
	MoverGainers MoverDirection = "gainers"
	MoverLosers  MoverDirection = "losers"
)

type MoverWindow string

const (
	MoverWindow1D  MoverWindow = "1d"
	MoverWindow7D  MoverWindow = "7d"
	MoverWindow30D MoverWindow = "30d"
)

type MoverCandidate struct {
	Asset                     market.Asset
	QuoteCurrency             string
	LatestClose               market.Decimal
	ComparisonClose           market.Decimal
	ProviderID                market.ProviderID
	ProviderAssetID           string
	LatestCandleOpenTime      time.Time
	LatestCandleCloseTime     time.Time
	ComparisonCandleOpenTime  time.Time
	ComparisonCandleCloseTime time.Time
	ReceivedAt                time.Time
	ProcessedAt               time.Time
	Freshness                 market.Freshness
}

type Mover struct {
	Asset                     market.Asset
	QuoteCurrency             string
	Window                    MoverWindow
	LatestClose               market.Decimal
	ComparisonClose           market.Decimal
	PercentChange             market.Decimal
	ProviderID                market.ProviderID
	ProviderAssetID           string
	LatestCandleOpenTime      time.Time
	LatestCandleCloseTime     time.Time
	ComparisonCandleOpenTime  time.Time
	ComparisonCandleCloseTime time.Time
	ReceivedAt                time.Time
	ProcessedAt               time.Time
	Freshness                 market.Freshness
}

type MoverPage struct {
	Movers     []Mover
	TotalCount int64
}

type Repository interface {
	GetMarketOverview(context.Context, string, time.Time, market.FreshnessPolicy) (Overview, error)
	ListCanonicalAssets(context.Context, string, int, int) (AssetPage, error)
	FindCanonicalAsset(context.Context, uuid.UUID) (market.Asset, error)
	FindLatestCanonicalQuote(context.Context, uuid.UUID, string) (market.Quote, error)
	ListCanonicalCandles(context.Context, uuid.UUID, string, string, time.Time, time.Time, int, int) (CandlePage, error)
	ListMoverCandidates(context.Context, int, time.Time) ([]MoverCandidate, error)
}

type Service struct {
	repository Repository
	clock      func() time.Time
	cache      Cache
	observer   QueryObserver
}

func New(repository Repository, clock func() time.Time, cache Cache, observer QueryObserver) (*Service, error) {
	if repository == nil || clock == nil {
		return nil, errors.New("market read service dependencies are required")
	}
	return &Service{repository: repository, clock: clock, cache: cache, observer: observer}, nil
}

func (s *Service) GetOverview(ctx context.Context, quoteCurrency string) (ReadResult[Overview], error) {
	if s == nil || ctx == nil || quoteCurrency != market.QuoteCurrencyUSD {
		return ReadResult[Overview]{}, ErrInvalidRequest
	}
	now := s.clock().UTC()
	if now.IsZero() {
		return ReadResult[Overview]{}, ErrInvalidRequest
	}
	key := versionedCacheKey(QueryOverview, quoteCurrency)
	return readThroughCache(s, ctx, QueryOverview, key, overviewCachePolicy, func() (Overview, error) {
		return s.repository.GetMarketOverview(ctx, quoteCurrency, now, market.DefaultFreshnessPolicy())
	})
}

func (s *Service) ListAssets(ctx context.Context, search string, pageSize, offset int) (ReadResult[AssetPage], error) {
	if s == nil || ctx == nil || !ValidAssetSearch(search) {
		return ReadResult[AssetPage]{}, ErrInvalidRequest
	}
	if pageSize == 0 {
		pageSize = DefaultPageSize
	}
	if pageSize < 1 || pageSize > MaximumPageSize || offset < 0 || offset > MaximumPageOffset {
		return ReadResult[AssetPage]{}, ErrInvalidRequest
	}
	key := versionedCacheKey(QueryAssetList, search, strconv.Itoa(pageSize), strconv.Itoa(offset))
	return readThroughCache(s, ctx, QueryAssetList, key, assetListCachePolicy, func() (AssetPage, error) {
		return s.repository.ListCanonicalAssets(ctx, search, pageSize, offset)
	})
}

func (s *Service) GetAsset(ctx context.Context, assetID uuid.UUID) (ReadResult[market.Asset], error) {
	if s == nil || ctx == nil || assetID == uuid.Nil {
		return ReadResult[market.Asset]{}, ErrInvalidRequest
	}
	key := versionedCacheKey(QueryAsset, assetID.String())
	return readThroughCache(s, ctx, QueryAsset, key, assetCachePolicy, func() (market.Asset, error) {
		asset, err := s.repository.FindCanonicalAsset(ctx, assetID)
		if err != nil {
			return market.Asset{}, err
		}
		if asset.ID != assetID || asset.Validate() != nil {
			return market.Asset{}, ErrInvalidStoredData
		}
		return asset, nil
	})
}

func (s *Service) GetQuote(ctx context.Context, assetID uuid.UUID, quoteCurrency string) (ReadResult[market.Quote], error) {
	if s == nil || ctx == nil || assetID == uuid.Nil || quoteCurrency != market.QuoteCurrencyUSD {
		return ReadResult[market.Quote]{}, ErrInvalidRequest
	}
	key := versionedCacheKey(QueryQuote, assetID.String(), quoteCurrency)
	result, err := readThroughCache(s, ctx, QueryQuote, key, quoteCachePolicy, func() (market.Quote, error) {
		return s.repository.FindLatestCanonicalQuote(ctx, assetID, quoteCurrency)
	})
	if err != nil {
		return ReadResult[market.Quote]{}, err
	}
	quote := result.Value
	if err := quote.Validate(); err != nil || quote.AssetID != assetID || quote.QuoteCurrency != quoteCurrency {
		return ReadResult[market.Quote]{}, ErrInvalidStoredData
	}
	now := s.clock().UTC()
	freshness, err := market.ClassifyFreshness(quote.EventTime, now, market.DefaultFreshnessPolicy())
	if err != nil {
		return ReadResult[market.Quote]{}, ErrInvalidStoredData
	}
	if observer, ok := s.observer.(FreshnessObserver); ok {
		age := now.Sub(quote.EventTime)
		if age < 0 {
			age = 0
		}
		observer.ObserveQuoteFreshness(quote.ProviderID, freshness, age)
	}
	quote.Freshness = freshness
	return ReadResult[market.Quote]{Value: quote, IsStaleCache: result.IsStaleCache}, nil
}

func (s *Service) GetCandles(ctx context.Context, assetID uuid.UUID, quoteCurrency, interval string, startTime, endTime time.Time, pageSize, offset int) (ReadResult[CandlePage], error) {
	if s == nil || ctx == nil || assetID == uuid.Nil || quoteCurrency != market.QuoteCurrencyUSD || interval != market.CandleIntervalDaily ||
		startTime.IsZero() || endTime.IsZero() || !startTime.Before(endTime) || !isUTC(startTime) || !isUTC(endTime) ||
		endTime.Sub(startTime) > MaximumCandleHistory {
		return ReadResult[CandlePage]{}, ErrInvalidRequest
	}
	if pageSize == 0 {
		pageSize = DefaultCandlePageSize
	}
	if pageSize < 1 || pageSize > MaximumPageSize || offset < 0 || offset > MaximumPageOffset {
		return ReadResult[CandlePage]{}, ErrInvalidRequest
	}
	if _, err := s.GetAsset(ctx, assetID); err != nil {
		return ReadResult[CandlePage]{}, err
	}
	key := versionedCacheKey(QueryCandles, assetID.String(), quoteCurrency, interval,
		startTime.UTC().Format(time.RFC3339Nano), endTime.UTC().Format(time.RFC3339Nano), strconv.Itoa(pageSize), strconv.Itoa(offset))
	result, err := readThroughCache(s, ctx, QueryCandles, key, candleCachePolicy, func() (CandlePage, error) {
		return s.repository.ListCanonicalCandles(ctx, assetID, quoteCurrency, interval, startTime.UTC(), endTime.UTC(), pageSize, offset)
	})
	if err != nil {
		return ReadResult[CandlePage]{}, err
	}
	page := result.Value
	if page.TotalCount < 0 || len(page.Candles) > pageSize || int64(len(page.Candles)) > page.TotalCount {
		return ReadResult[CandlePage]{}, ErrInvalidStoredData
	}
	for _, candle := range page.Candles {
		if err := candle.Validate(); err != nil || candle.AssetID != assetID || candle.QuoteCurrency != quoteCurrency ||
			candle.Interval != interval || candle.OpenTime.Before(startTime) || !candle.OpenTime.Before(endTime) {
			return ReadResult[CandlePage]{}, ErrInvalidStoredData
		}
	}
	return ReadResult[CandlePage]{Value: page, IsStaleCache: result.IsStaleCache}, nil
}

func (s *Service) GetMovers(ctx context.Context, direction MoverDirection, window MoverWindow, quoteCurrency string, pageSize, offset int) (ReadResult[MoverPage], error) {
	windowDays, ok := moverWindowDays(window)
	if s == nil || ctx == nil || !ok || (direction != MoverGainers && direction != MoverLosers) || quoteCurrency != market.QuoteCurrencyUSD {
		return ReadResult[MoverPage]{}, ErrInvalidRequest
	}
	if pageSize == 0 {
		pageSize = DefaultPageSize
	}
	if pageSize < 1 || pageSize > MaximumPageSize || offset < 0 || offset > MaximumPageOffset {
		return ReadResult[MoverPage]{}, ErrInvalidRequest
	}
	key := versionedCacheKey(QueryMovers, string(direction), string(window), quoteCurrency, strconv.Itoa(pageSize), strconv.Itoa(offset))
	return readThroughCache(s, ctx, QueryMovers, key, moverCachePolicy, func() (MoverPage, error) {
		asOf := s.clock().UTC()
		if asOf.IsZero() {
			return MoverPage{}, ErrInvalidRequest
		}
		candidates, err := s.repository.ListMoverCandidates(ctx, windowDays, asOf)
		if err != nil {
			return MoverPage{}, err
		}
		ranked := make([]rankedMover, 0, len(candidates))
		for _, candidate := range candidates {
			mover, exactChange, err := calculateMover(candidate, direction, window, windowDays)
			if err != nil {
				return MoverPage{}, ErrInvalidStoredData
			}
			if exactChange.Sign() == 0 || (direction == MoverGainers && exactChange.Sign() < 0) || (direction == MoverLosers && exactChange.Sign() > 0) {
				continue
			}
			roundedChange, ok := new(big.Rat).SetString(string(mover.PercentChange))
			if !ok {
				return MoverPage{}, ErrInvalidStoredData
			}
			ranked = append(ranked, rankedMover{mover: mover, rankedChange: roundedChange})
		}
		sort.Slice(ranked, func(i, j int) bool {
			comparison := ranked[i].rankedChange.Cmp(ranked[j].rankedChange)
			if comparison != 0 {
				if direction == MoverGainers {
					return comparison > 0
				}
				return comparison < 0
			}
			if ranked[i].mover.Asset.ID != ranked[j].mover.Asset.ID {
				return ranked[i].mover.Asset.ID.String() < ranked[j].mover.Asset.ID.String()
			}
			if ranked[i].mover.ProviderID != ranked[j].mover.ProviderID {
				return ranked[i].mover.ProviderID < ranked[j].mover.ProviderID
			}
			return ranked[i].mover.ProviderAssetID < ranked[j].mover.ProviderAssetID
		})
		totalCount := int64(len(ranked))
		if offset >= len(ranked) {
			return MoverPage{Movers: []Mover{}, TotalCount: totalCount}, nil
		}
		end := offset + pageSize
		if end > len(ranked) {
			end = len(ranked)
		}
		movers := make([]Mover, 0, end-offset)
		for _, result := range ranked[offset:end] {
			movers = append(movers, result.mover)
		}
		return MoverPage{Movers: movers, TotalCount: totalCount}, nil
	})
}

type rankedMover struct {
	mover        Mover
	rankedChange *big.Rat
}

func moverWindowDays(window MoverWindow) (int, bool) {
	switch window {
	case MoverWindow1D:
		return 1, true
	case MoverWindow7D:
		return 7, true
	case MoverWindow30D:
		return 30, true
	default:
		return 0, false
	}
}

func calculateMover(candidate MoverCandidate, direction MoverDirection, window MoverWindow, windowDays int) (Mover, *big.Rat, error) {
	if err := candidate.Asset.Validate(); err != nil || candidate.QuoteCurrency != market.QuoteCurrencyUSD ||
		!candidate.ProviderID.Valid() || !market.ValidProviderAssetID(candidate.ProviderAssetID) ||
		!validMoverFreshness(candidate.Freshness) || !validUTCInstant(candidate.LatestCandleOpenTime) ||
		!validUTCInstant(candidate.LatestCandleCloseTime) || !validUTCInstant(candidate.ComparisonCandleOpenTime) ||
		!validUTCInstant(candidate.ComparisonCandleCloseTime) || !validUTCInstant(candidate.ReceivedAt) || !validUTCInstant(candidate.ProcessedAt) ||
		candidate.ProcessedAt.Before(candidate.ReceivedAt) ||
		candidate.LatestCandleCloseTime.Sub(candidate.LatestCandleOpenTime) != 24*time.Hour ||
		candidate.ComparisonCandleCloseTime.Sub(candidate.ComparisonCandleOpenTime) != 24*time.Hour ||
		candidate.LatestCandleOpenTime.Sub(candidate.ComparisonCandleOpenTime) != time.Duration(windowDays)*24*time.Hour {
		return Mover{}, nil, ErrInvalidStoredData
	}
	latestClose, err := parsePositiveMarketDecimal(candidate.LatestClose)
	if err != nil {
		return Mover{}, nil, err
	}
	comparisonClose, err := parsePositiveMarketDecimal(candidate.ComparisonClose)
	if err != nil {
		return Mover{}, nil, err
	}
	change := new(big.Rat).Sub(latestClose, comparisonClose)
	change.Quo(change, comparisonClose)
	change.Mul(change, big.NewRat(100, 1))
	percent, err := roundPercentChange(change, MoverPercentagePlaces)
	if err != nil {
		return Mover{}, nil, err
	}
	return Mover{
		Asset: candidate.Asset, QuoteCurrency: candidate.QuoteCurrency, Window: window,
		LatestClose: candidate.LatestClose, ComparisonClose: candidate.ComparisonClose, PercentChange: percent,
		ProviderID: candidate.ProviderID, ProviderAssetID: candidate.ProviderAssetID,
		LatestCandleOpenTime: candidate.LatestCandleOpenTime, LatestCandleCloseTime: candidate.LatestCandleCloseTime,
		ComparisonCandleOpenTime: candidate.ComparisonCandleOpenTime, ComparisonCandleCloseTime: candidate.ComparisonCandleCloseTime,
		ReceivedAt: candidate.ReceivedAt, ProcessedAt: candidate.ProcessedAt, Freshness: candidate.Freshness,
	}, change, nil
}

func parsePositiveMarketDecimal(value market.Decimal) (*big.Rat, error) {
	if _, err := market.ParseDecimal(string(value)); err != nil {
		return nil, err
	}
	rational, ok := new(big.Rat).SetString(string(value))
	if !ok || rational.Sign() <= 0 {
		return nil, ErrInvalidStoredData
	}
	return rational, nil
}

func roundPercentChange(value *big.Rat, decimalPlaces int) (market.Decimal, error) {
	if value == nil || decimalPlaces < 0 || decimalPlaces > MoverPercentagePlaces {
		return "", ErrInvalidStoredData
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimalPlaces)), nil)
	scaled := new(big.Rat).Mul(value, new(big.Rat).SetInt(scale))
	numerator := new(big.Int).Abs(new(big.Int).Set(scaled.Num()))
	denominator := scaled.Denom()
	quotient, remainder := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	if new(big.Int).Lsh(remainder, 1).Cmp(denominator) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	digits := quotient.String()
	if decimalPlaces > 0 {
		for len(digits) <= decimalPlaces {
			digits = "0" + digits
		}
		point := len(digits) - decimalPlaces
		digits = digits[:point] + "." + digits[point:]
	}
	if scaled.Sign() < 0 && quotient.Sign() != 0 {
		digits = "-" + digits
	}
	return market.ParseDecimal(digits)
}

func validMoverFreshness(freshness market.Freshness) bool {
	switch freshness {
	case market.FreshnessFresh, market.FreshnessDelayed, market.FreshnessStale:
		return true
	default:
		return false
	}
}

func validUTCInstant(value time.Time) bool {
	if value.IsZero() {
		return false
	}
	_, offset := value.Zone()
	return offset == 0
}

func isUTC(value time.Time) bool {
	_, offset := value.Zone()
	return offset == 0
}

func ValidAssetSearch(search string) bool {
	if len(search) > MaximumSearchSize || !utf8.ValidString(search) || strings.TrimSpace(search) != search {
		return false
	}
	for _, value := range search {
		if unicode.IsControl(value) {
			return false
		}
	}
	return true
}
