package watchlist

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound     = errors.New("watchlist not found")
	ErrInvalidInput = errors.New("invalid watchlist input")
	ErrLimitReached = errors.New("watchlist limit reached")
	ErrInvalidOrder = errors.New("watchlist item order is invalid")
	ErrUnavailable  = errors.New("watchlist dependency is unavailable")
)

const (
	MaximumWatchlistsPerUser   = 20
	MaximumAssetsPerWatchlist  = 100
	MaximumWatchlistNameLength = 64
)

type Watchlist struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	Name      string
	Items     []Item
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Item struct {
	AssetID  uuid.UUID
	Position int
	AddedAt  time.Time
}

type Repository interface {
	ListWatchlists(context.Context, uuid.UUID) ([]Watchlist, error)
	CreateWatchlist(context.Context, uuid.UUID, string, time.Time) (Watchlist, error)
	RenameWatchlist(context.Context, uuid.UUID, uuid.UUID, string, time.Time) (Watchlist, bool, error)
	DeleteWatchlist(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, error)
	AddAsset(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (Item, bool, error)
	RemoveAsset(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (bool, error)
	ReorderAssets(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, time.Time) ([]Item, bool, error)
}
