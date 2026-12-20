package watchlist

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCreateNormalizesNameAndUsesUTC(t *testing.T) {
	now := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.FixedZone("test", 2*60*60))
	repository := &repositoryStub{}
	service, err := NewService(repository, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	ownerID := uuid.New()
	created, err := service.Create(context.Background(), ownerID, "  Favorites  ")
	if err != nil {
		t.Fatalf("create watchlist: %v", err)
	}
	if repository.createdName != "Favorites" || !repository.createdAt.Equal(now.UTC()) || created.Name != "Favorites" {
		t.Fatalf("created name/time = %q/%s, want Favorites/%s", repository.createdName, repository.createdAt, now.UTC())
	}
}

func TestCreateAndRenameRejectInvalidNames(t *testing.T) {
	service, err := NewService(&repositoryStub{}, time.Now)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	for _, test := range []struct {
		name  string
		value string
	}{
		{name: "empty", value: ""},
		{name: "whitespace", value: "   "},
		{name: "too long", value: strings.Repeat("a", MaximumWatchlistNameLength+1)},
		{name: "control character", value: "bad\nname"},
		{name: "invalid UTF-8", value: string([]byte{0xff})},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := service.Create(context.Background(), uuid.New(), test.value); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("create error = %v, want invalid input", err)
			}
			if _, _, err := service.Rename(context.Background(), uuid.New(), uuid.New(), test.value); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("rename error = %v, want invalid input", err)
			}
		})
	}
}

func TestDuplicateAddAndMissingRemoveAreNoOps(t *testing.T) {
	assetID := uuid.New()
	repository := &repositoryStub{
		addedItem: Item{AssetID: assetID, Position: 3},
		removed:   false,
	}
	service, err := NewService(repository, time.Now)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	item, changed, err := service.AddAsset(context.Background(), uuid.New(), uuid.New(), assetID)
	if err != nil || changed || item.AssetID != assetID || item.Position != 3 {
		t.Fatalf("duplicate add = %+v, changed=%t, error=%v", item, changed, err)
	}
	removed, err := service.RemoveAsset(context.Background(), uuid.New(), uuid.New(), uuid.New())
	if err != nil || removed {
		t.Fatalf("missing remove changed=%t, error=%v; want no-op", removed, err)
	}
}

func TestLimitErrorsArePreserved(t *testing.T) {
	repository := &repositoryStub{createErr: ErrLimitReached, addErr: ErrLimitReached}
	service, err := NewService(repository, time.Now)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	if _, err := service.Create(context.Background(), uuid.New(), "Overflow"); !errors.Is(err, ErrLimitReached) {
		t.Fatalf("create limit error = %v, want limit reached", err)
	}
	if _, _, err := service.AddAsset(context.Background(), uuid.New(), uuid.New(), uuid.New()); !errors.Is(err, ErrLimitReached) {
		t.Fatalf("asset limit error = %v, want limit reached", err)
	}
}

func TestRepositoryFailuresAreMarkedUnavailable(t *testing.T) {
	cause := errors.New("database connection failed")
	repository := &repositoryStub{listErr: cause}
	service, err := NewService(repository, time.Now)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	if _, err := service.List(context.Background(), uuid.New()); !errors.Is(err, ErrUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("repository failure = %v, want unavailable and original cause", err)
	}
}

func TestReorderRejectsDuplicateAndInvalidAssetIDs(t *testing.T) {
	service, err := NewService(&repositoryStub{}, time.Now)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	assetID := uuid.New()
	for _, assetIDs := range [][]uuid.UUID{
		{assetID, assetID},
		{uuid.Nil},
		make([]uuid.UUID, MaximumAssetsPerWatchlist+1),
	} {
		if _, _, err := service.ReorderAssets(context.Background(), uuid.New(), uuid.New(), assetIDs); !errors.Is(err, ErrInvalidOrder) && !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("reorder %v error = %v, want invalid order/input", assetIDs, err)
		}
	}
}

type repositoryStub struct {
	listErr     error
	createdName string
	createdAt   time.Time
	createErr   error
	addErr      error
	addedItem   Item
	removed     bool
}

func (r *repositoryStub) ListWatchlists(context.Context, uuid.UUID) ([]Watchlist, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return []Watchlist{}, nil
}

func (r *repositoryStub) CreateWatchlist(_ context.Context, ownerID uuid.UUID, name string, now time.Time) (Watchlist, error) {
	r.createdName = name
	r.createdAt = now
	if r.createErr != nil {
		return Watchlist{}, r.createErr
	}
	return Watchlist{ID: uuid.New(), OwnerID: ownerID, Name: name, CreatedAt: now, UpdatedAt: now}, nil
}

func (r *repositoryStub) RenameWatchlist(_ context.Context, ownerID, watchlistID uuid.UUID, name string, now time.Time) (Watchlist, bool, error) {
	return Watchlist{ID: watchlistID, OwnerID: ownerID, Name: name, UpdatedAt: now}, true, nil
}

func (*repositoryStub) DeleteWatchlist(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return true, nil
}

func (r *repositoryStub) AddAsset(_ context.Context, _, _, _ uuid.UUID, _ time.Time) (Item, bool, error) {
	if r.addErr != nil {
		return Item{}, false, r.addErr
	}
	return r.addedItem, false, nil
}

func (r *repositoryStub) RemoveAsset(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return r.removed, nil
}

func (*repositoryStub) ReorderAssets(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, time.Time) ([]Item, bool, error) {
	return nil, false, nil
}
