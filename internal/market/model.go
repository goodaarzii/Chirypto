package market

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrAssetNotFound           = errors.New("market asset not found")
	ErrQuoteNotFound           = errors.New("market quote not found")
	ErrProviderMappingNotFound = errors.New("provider asset mapping not found")
)

const QuoteCurrencyUSD = "USD"
const CandleIntervalDaily = "1d"

type AssetType string

const AssetTypeCrypto AssetType = "crypto"

type Asset struct {
	ID        uuid.UUID `json:"id"`
	Symbol    string    `json:"symbol"`
	Name      string    `json:"name"`
	AssetType AssetType `json:"asset_type"`
}

func (a Asset) Validate() error {
	if a.ID == uuid.Nil {
		return errors.New("asset ID is required")
	}
	if !ValidAssetSymbol(a.Symbol) {
		return errors.New("asset symbol is invalid")
	}
	if a.Name == "" || len(a.Name) > 128 || strings.TrimSpace(a.Name) != a.Name {
		return errors.New("asset name is invalid")
	}
	if a.AssetType != AssetTypeCrypto {
		return errors.New("asset type is unsupported")
	}
	return nil
}

func ValidAssetSymbol(value string) bool {
	return validSymbol(value)
}

func ValidProviderAssetID(value string) bool {
	return validProviderAssetID(value)
}

type ProviderID string

func (id ProviderID) Valid() bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, char := range id {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}

type MappingStatus string

const (
	MappingPendingReview MappingStatus = "pending_review"
	MappingApproved      MappingStatus = "approved"
	MappingRejected      MappingStatus = "rejected"
)

type ProviderAssetMapping struct {
	ProviderID      ProviderID    `json:"provider_id"`
	ProviderAssetID string        `json:"provider_asset_id"`
	AssetID         *uuid.UUID    `json:"asset_id,omitempty"`
	Status          MappingStatus `json:"status"`
	SourceSymbol    string        `json:"source_symbol"`
	SourceName      string        `json:"source_name"`
	ReviewedAt      *time.Time    `json:"reviewed_at,omitempty"`
}

func (a ProviderAsset) Validate() error {
	if !validProviderAssetID(a.ProviderAssetID) || !validProviderSymbol(a.Symbol) || a.Name == "" || len(a.Name) > 128 || strings.TrimSpace(a.Name) != a.Name {
		return errors.New("provider asset is invalid")
	}
	return nil
}

func (m ProviderAssetMapping) Validate() error {
	if !m.ProviderID.Valid() || !validProviderAssetID(m.ProviderAssetID) {
		return errors.New("provider asset identity is invalid")
	}
	if !validProviderSymbol(m.SourceSymbol) || m.SourceName == "" || len(m.SourceName) > 128 || strings.TrimSpace(m.SourceName) != m.SourceName {
		return errors.New("provider asset details are invalid")
	}
	switch m.Status {
	case MappingPendingReview:
		if m.AssetID != nil || m.ReviewedAt != nil {
			return errors.New("pending mapping cannot have a canonical asset or review time")
		}
	case MappingApproved:
		if m.AssetID == nil || *m.AssetID == uuid.Nil || m.ReviewedAt == nil || m.ReviewedAt.IsZero() {
			return errors.New("approved mapping requires a canonical asset and review time")
		}
	case MappingRejected:
		if m.AssetID != nil || m.ReviewedAt == nil || m.ReviewedAt.IsZero() {
			return errors.New("rejected mapping requires a review time and no canonical asset")
		}
	default:
		return errors.New("provider asset mapping status is invalid")
	}
	return nil
}

type Freshness string

const (
	FreshnessFresh   Freshness = "fresh"
	FreshnessDelayed Freshness = "delayed"
	FreshnessStale   Freshness = "stale"
)

type Quote struct {
	AssetID       uuid.UUID  `json:"asset_id"`
	QuoteCurrency string     `json:"quote_currency"`
	Price         Decimal    `json:"price"`
	ProviderID    ProviderID `json:"provider_id"`
	EventTime     time.Time  `json:"event_time"`
	ReceivedAt    time.Time  `json:"received_at"`
	ProcessedAt   time.Time  `json:"processed_at"`
	Freshness     Freshness  `json:"freshness"`
}

func (q Quote) Validate() error {
	return validateQuote(q)
}

type Candle struct {
	AssetID         uuid.UUID  `json:"asset_id"`
	QuoteCurrency   string     `json:"quote_currency"`
	Interval        string     `json:"interval"`
	Open            Decimal    `json:"open"`
	High            Decimal    `json:"high"`
	Low             Decimal    `json:"low"`
	Close           Decimal    `json:"close"`
	Volume          Decimal    `json:"volume"`
	OpenTime        time.Time  `json:"open_time"`
	CloseTime       time.Time  `json:"close_time"`
	ProviderID      ProviderID `json:"provider_id"`
	ProviderAssetID string     `json:"provider_asset_id"`
	ReceivedAt      time.Time  `json:"received_at"`
	ProcessedAt     time.Time  `json:"processed_at"`
	Freshness       Freshness  `json:"freshness"`
}

func (c Candle) Validate() error {
	return validateCandle(c)
}

func validSymbol(value string) bool {
	if len(value) == 0 || len(value) > 16 || strings.TrimSpace(value) != value {
		return false
	}
	for _, char := range value {
		if (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '.' && char != '-' && char != '_' {
			return false
		}
	}
	return true
}

func validProviderAssetID(value string) bool {
	if len(value) == 0 || len(value) > 128 || strings.TrimSpace(value) != value {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '-' && char != '_' && char != '.' && char != ':' {
			return false
		}
	}
	return true
}

func validProviderSymbol(value string) bool {
	if len(value) == 0 || len(value) > 16 || strings.TrimSpace(value) != value {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '.' && char != '-' && char != '_' {
			return false
		}
	}
	return true
}
