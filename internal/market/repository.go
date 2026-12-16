package market

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type AssetRepository interface {
	CreateAsset(context.Context, Asset, time.Time) error
	FindAsset(context.Context, uuid.UUID) (Asset, error)
	FindAssetsBySymbol(context.Context, string) ([]Asset, error)
}

type ProviderMappingRepository interface {
	CreateProviderMapping(context.Context, ProviderAssetMapping, time.Time) error
	FindProviderMapping(context.Context, ProviderID, string) (ProviderAssetMapping, error)
	// DiscoverProviderAssets atomically creates pending rows for unknown identities
	// and returns existing review states unchanged.
	DiscoverProviderAssets(context.Context, ProviderID, []ProviderAsset, time.Time) ([]ProviderAssetMapping, error)
	ReviewProviderMapping(context.Context, ProviderID, string, MappingStatus, *uuid.UUID, time.Time) error
}
