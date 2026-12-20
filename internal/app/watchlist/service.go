package watchlist

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Service struct {
	repository Repository
	now        func() time.Time
}

func NewService(repository Repository, now func() time.Time) (*Service, error) {
	if repository == nil || now == nil {
		return nil, errors.New("watchlist service dependencies are required")
	}
	return &Service{repository: repository, now: now}, nil
}

func (s *Service) List(ctx context.Context, ownerID uuid.UUID) ([]Watchlist, error) {
	if ownerID == uuid.Nil {
		return nil, ErrInvalidInput
	}
	watchlists, err := s.repository.ListWatchlists(ctx, ownerID)
	if err != nil {
		return nil, fmt.Errorf("list watchlists: %w", err)
	}
	return watchlists, nil
}

func (s *Service) Create(ctx context.Context, ownerID uuid.UUID, name string) (Watchlist, error) {
	if ownerID == uuid.Nil {
		return Watchlist{}, ErrInvalidInput
	}
	name, err := normalizeName(name)
	if err != nil {
		return Watchlist{}, err
	}
	watchlist, err := s.repository.CreateWatchlist(ctx, ownerID, name, s.now().UTC())
	if err != nil {
		return Watchlist{}, fmt.Errorf("create watchlist: %w", err)
	}
	return watchlist, nil
}

func (s *Service) Rename(ctx context.Context, ownerID, watchlistID uuid.UUID, name string) (Watchlist, bool, error) {
	if ownerID == uuid.Nil || watchlistID == uuid.Nil {
		return Watchlist{}, false, ErrInvalidInput
	}
	name, err := normalizeName(name)
	if err != nil {
		return Watchlist{}, false, err
	}
	watchlist, changed, err := s.repository.RenameWatchlist(ctx, ownerID, watchlistID, name, s.now().UTC())
	if err != nil {
		return Watchlist{}, false, fmt.Errorf("rename watchlist: %w", err)
	}
	return watchlist, changed, nil
}

func (s *Service) Delete(ctx context.Context, ownerID, watchlistID uuid.UUID) (bool, error) {
	if ownerID == uuid.Nil || watchlistID == uuid.Nil {
		return false, ErrInvalidInput
	}
	changed, err := s.repository.DeleteWatchlist(ctx, ownerID, watchlistID)
	if err != nil {
		return false, fmt.Errorf("delete watchlist: %w", err)
	}
	return changed, nil
}

func (s *Service) AddAsset(ctx context.Context, ownerID, watchlistID, assetID uuid.UUID) (Item, bool, error) {
	if ownerID == uuid.Nil || watchlistID == uuid.Nil || assetID == uuid.Nil {
		return Item{}, false, ErrInvalidInput
	}
	item, changed, err := s.repository.AddAsset(ctx, ownerID, watchlistID, assetID, s.now().UTC())
	if err != nil {
		return Item{}, false, fmt.Errorf("add watchlist asset: %w", err)
	}
	return item, changed, nil
}

func (s *Service) RemoveAsset(ctx context.Context, ownerID, watchlistID, assetID uuid.UUID) (bool, error) {
	if ownerID == uuid.Nil || watchlistID == uuid.Nil || assetID == uuid.Nil {
		return false, ErrInvalidInput
	}
	changed, err := s.repository.RemoveAsset(ctx, ownerID, watchlistID, assetID, s.now().UTC())
	if err != nil {
		return false, fmt.Errorf("remove watchlist asset: %w", err)
	}
	return changed, nil
}

func (s *Service) ReorderAssets(ctx context.Context, ownerID, watchlistID uuid.UUID, assetIDs []uuid.UUID) ([]Item, bool, error) {
	if ownerID == uuid.Nil || watchlistID == uuid.Nil || len(assetIDs) > MaximumAssetsPerWatchlist {
		return nil, false, ErrInvalidInput
	}
	seen := make(map[uuid.UUID]struct{}, len(assetIDs))
	for _, assetID := range assetIDs {
		if assetID == uuid.Nil {
			return nil, false, ErrInvalidOrder
		}
		if _, ok := seen[assetID]; ok {
			return nil, false, ErrInvalidOrder
		}
		seen[assetID] = struct{}{}
	}
	items, changed, err := s.repository.ReorderAssets(ctx, ownerID, watchlistID, assetIDs, s.now().UTC())
	if err != nil {
		return nil, false, fmt.Errorf("reorder watchlist assets: %w", err)
	}
	return items, changed, nil
}

func normalizeName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", ErrInvalidInput
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaximumWatchlistNameLength {
		return "", ErrInvalidInput
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return "", ErrInvalidInput
		}
	}
	return name, nil
}
