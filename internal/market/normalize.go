package market

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type FreshnessPolicy struct {
	FreshFor          time.Duration
	DelayedFor        time.Duration
	MaximumFutureSkew time.Duration
}

func DefaultFreshnessPolicy() FreshnessPolicy {
	return FreshnessPolicy{FreshFor: 2 * time.Minute, DelayedFor: 10 * time.Minute, MaximumFutureSkew: 30 * time.Second}
}

func (p FreshnessPolicy) Validate() error {
	if p.FreshFor <= 0 || p.DelayedFor < p.FreshFor || p.MaximumFutureSkew < 0 {
		return errors.New("freshness policy is invalid")
	}
	return nil
}

type ValidationError struct {
	Reason RejectionReason
}

func (e *ValidationError) Error() string {
	return "market data rejected: " + string(e.Reason)
}

func NormalizeQuote(provider ProviderID, mapping ProviderAssetMapping, raw ProviderQuote, now time.Time, policy FreshnessPolicy, observer QualityObserver) (Quote, error) {
	if err := validateMappingIdentity(provider, mapping, raw.ProviderAssetID); err != nil {
		return Quote{}, reject(observer, provider, RejectionInvalidMapping)
	}
	if err := policy.Validate(); err != nil || now.IsZero() {
		return Quote{}, reject(observer, provider, RejectionInvalidQuote)
	}
	if !validCurrency(raw.QuoteCurrency) {
		return Quote{}, reject(observer, provider, RejectionInvalidCurrency)
	}
	price, err := ParseDecimal(raw.Price)
	if err != nil || !price.positive() {
		return Quote{}, reject(observer, provider, RejectionInvalidDecimal)
	}
	eventTime, err := ParseTimestamp(raw.EventTime)
	if err != nil {
		return Quote{}, reject(observer, provider, RejectionInvalidTime)
	}
	freshness, err := ClassifyFreshness(eventTime, now, policy)
	if err != nil {
		return Quote{}, reject(observer, provider, RejectionFutureTime)
	}
	quote := Quote{
		AssetID:       *mapping.AssetID,
		QuoteCurrency: raw.QuoteCurrency,
		Price:         price,
		ProviderID:    provider,
		EventTime:     eventTime,
		ReceivedAt:    now.UTC(),
		ProcessedAt:   now.UTC(),
		Freshness:     freshness,
	}
	if err := validateQuote(quote); err != nil {
		return Quote{}, reject(observer, provider, RejectionInvalidQuote)
	}
	return quote, nil
}

func NormalizeCandle(provider ProviderID, mapping ProviderAssetMapping, raw ProviderCandle, now time.Time, policy FreshnessPolicy, observer QualityObserver) (Candle, error) {
	if err := validateMappingIdentity(provider, mapping, raw.ProviderAssetID); err != nil {
		return Candle{}, reject(observer, provider, RejectionInvalidMapping)
	}
	if err := policy.Validate(); err != nil || now.IsZero() {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	if !validCurrency(raw.QuoteCurrency) {
		return Candle{}, reject(observer, provider, RejectionInvalidCurrency)
	}
	open, openErr := ParseDecimal(raw.Open)
	high, highErr := ParseDecimal(raw.High)
	low, lowErr := ParseDecimal(raw.Low)
	close, closeErr := ParseDecimal(raw.Close)
	volume, volumeErr := ParseDecimal(raw.Volume)
	if openErr != nil || highErr != nil || lowErr != nil || closeErr != nil || volumeErr != nil ||
		!open.positive() || !high.positive() || !low.positive() || !close.positive() || !volume.nonNegative() {
		return Candle{}, reject(observer, provider, RejectionInvalidDecimal)
	}
	openTime, openTimeErr := ParseTimestamp(raw.OpenTime)
	closeTime, closeTimeErr := ParseTimestamp(raw.CloseTime)
	if openTimeErr != nil || closeTimeErr != nil {
		return Candle{}, reject(observer, provider, RejectionInvalidTime)
	}
	if openTime.After(closeTime) || closeTime.After(now.Add(policy.MaximumFutureSkew)) {
		return Candle{}, reject(observer, provider, RejectionFutureTime)
	}
	freshness, err := ClassifyFreshness(closeTime, now, policy)
	if err != nil {
		return Candle{}, reject(observer, provider, RejectionFutureTime)
	}
	if !validInterval(raw.Interval) {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	if highLow, _ := high.compare(low); highLow < 0 {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	if openLow, _ := open.compare(low); openLow < 0 {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	if closeLow, _ := close.compare(low); closeLow < 0 {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	if openHigh, _ := open.compare(high); openHigh > 0 {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	if closeHigh, _ := close.compare(high); closeHigh > 0 {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	candle := Candle{
		AssetID:         *mapping.AssetID,
		QuoteCurrency:   raw.QuoteCurrency,
		Interval:        raw.Interval,
		Open:            open,
		High:            high,
		Low:             low,
		Close:           close,
		Volume:          volume,
		OpenTime:        openTime,
		CloseTime:       closeTime,
		ProviderID:      provider,
		ProviderAssetID: raw.ProviderAssetID,
		ReceivedAt:      now.UTC(),
		ProcessedAt:     now.UTC(),
		Freshness:       freshness,
	}
	if err := candle.Validate(); err != nil {
		return Candle{}, reject(observer, provider, RejectionInvalidCandle)
	}
	return candle, nil
}

func ClassifyFreshness(eventTime, now time.Time, policy FreshnessPolicy) (Freshness, error) {
	if err := policy.Validate(); err != nil || eventTime.IsZero() || now.IsZero() {
		return "", errors.New("freshness inputs are invalid")
	}
	age := now.Sub(eventTime)
	if age < -policy.MaximumFutureSkew {
		return "", errors.New("event time is in the future")
	}
	if age < 0 {
		age = 0
	}
	switch {
	case age <= policy.FreshFor:
		return FreshnessFresh, nil
	case age <= policy.DelayedFor:
		return FreshnessDelayed, nil
	default:
		return FreshnessStale, nil
	}
}

func ParseTimestamp(value string) (time.Time, error) {
	if len(value) == 0 || len(value) > 64 {
		return time.Time{}, errors.New("timestamp length is invalid")
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse RFC3339 timestamp: %w", err)
	}
	return parsed.UTC(), nil
}

func validateMappingIdentity(provider ProviderID, mapping ProviderAssetMapping, providerAssetID string) error {
	if err := mapping.Validate(); err != nil || mapping.Status != MappingApproved || mapping.ProviderID != provider || mapping.ProviderAssetID != providerAssetID {
		return errors.New("provider asset is not explicitly mapped")
	}
	return nil
}

func validCurrency(value string) bool {
	if len(value) < 3 || len(value) > 8 {
		return false
	}
	for _, char := range value {
		if char < 'A' || char > 'Z' {
			return false
		}
	}
	return true
}

func validInterval(value string) bool {
	if len(value) < 2 || len(value) > 8 || value != strings.TrimSpace(value) || value[0] == '0' {
		return false
	}
	unit := value[len(value)-1]
	if unit != 'm' && unit != 'h' && unit != 'd' && unit != 'w' {
		return false
	}
	for _, digit := range value[:len(value)-1] {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func validateQuote(quote Quote) error {
	validFreshness := quote.Freshness == FreshnessFresh || quote.Freshness == FreshnessDelayed || quote.Freshness == FreshnessStale
	if quote.AssetID == uuid.Nil || !validCurrency(quote.QuoteCurrency) || !quote.Price.positive() ||
		!quote.ProviderID.Valid() || quote.EventTime.IsZero() || quote.ReceivedAt.IsZero() || quote.ProcessedAt.IsZero() ||
		!validFreshness || quote.ProcessedAt.Before(quote.ReceivedAt) {
		return errors.New("canonical quote is invalid")
	}
	return nil
}

func validateCandle(candle Candle) error {
	validFreshness := candle.Freshness == FreshnessFresh || candle.Freshness == FreshnessDelayed || candle.Freshness == FreshnessStale
	if candle.AssetID == uuid.Nil || !validCurrency(candle.QuoteCurrency) || !validInterval(candle.Interval) ||
		!candle.ProviderID.Valid() || !validProviderAssetID(candle.ProviderAssetID) ||
		candle.OpenTime.IsZero() || candle.CloseTime.IsZero() || !candle.CloseTime.After(candle.OpenTime) ||
		candle.ReceivedAt.IsZero() || candle.ProcessedAt.IsZero() || candle.ProcessedAt.Before(candle.ReceivedAt) || !validFreshness {
		return errors.New("canonical candle is invalid")
	}
	if !candle.Open.positive() || !candle.High.positive() || !candle.Low.positive() || !candle.Close.positive() || !candle.Volume.nonNegative() {
		return errors.New("canonical candle decimal values are invalid")
	}
	if highLow, _ := candle.High.compare(candle.Low); highLow < 0 {
		return errors.New("canonical candle high is below low")
	}
	if openLow, _ := candle.Open.compare(candle.Low); openLow < 0 {
		return errors.New("canonical candle open is below low")
	}
	if closeLow, _ := candle.Close.compare(candle.Low); closeLow < 0 {
		return errors.New("canonical candle close is below low")
	}
	if openHigh, _ := candle.Open.compare(candle.High); openHigh > 0 {
		return errors.New("canonical candle open is above high")
	}
	if closeHigh, _ := candle.Close.compare(candle.High); closeHigh > 0 {
		return errors.New("canonical candle close is above high")
	}
	return nil
}

func reject(observer QualityObserver, provider ProviderID, reason RejectionReason) error {
	if observer != nil {
		observer.RecordMarketDataRejected(provider, reason)
	}
	return &ValidationError{Reason: reason}
}
