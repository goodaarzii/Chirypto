package watchlistrepo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/app/watchlist"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/dbgen"
)

type Repository struct {
	pool *pgxpool.Pool
}

const (
	auditWatchlistCreated        = "watchlist_created"
	auditWatchlistRenamed        = "watchlist_renamed"
	auditWatchlistDeleted        = "watchlist_deleted"
	auditWatchlistAssetAdded     = "watchlist_asset_added"
	auditWatchlistAssetRemoved   = "watchlist_asset_removed"
	auditWatchlistItemsReordered = "watchlist_items_reordered"
)

var _ watchlist.Repository = (*Repository)(nil)

func New(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("PostgreSQL pool is required")
	}
	return &Repository{pool: pool}, nil
}

func (r *Repository) ListWatchlists(ctx context.Context, ownerID uuid.UUID) ([]watchlist.Watchlist, error) {
	rows, err := dbgen.New(r.pool).ListWatchlists(ctx, uuidValue(ownerID))
	if err != nil {
		return nil, fmt.Errorf("query watchlists: %w", err)
	}
	if len(rows) == 0 {
		return nil, watchlist.ErrNotFound
	}
	if !rows[0].OwnerID.Valid || uuid.UUID(rows[0].OwnerID.Bytes) != ownerID {
		return nil, errors.New("database watchlist owner is invalid")
	}
	if !rows[0].ID.Valid {
		if len(rows) != 1 {
			return nil, errors.New("database returned an empty watchlist row with additional records")
		}
		return []watchlist.Watchlist{}, nil
	}

	watchlists := make([]watchlist.Watchlist, 0, len(rows))
	for _, row := range rows {
		if !row.OwnerID.Valid || uuid.UUID(row.OwnerID.Bytes) != ownerID {
			return nil, errors.New("database watchlist owner is invalid")
		}
		if !row.ID.Valid {
			return nil, errors.New("database returned an empty watchlist row with additional records")
		}
		listID, err := uuidValueFromDB(row.ID)
		if err != nil {
			return nil, fmt.Errorf("decode watchlist ID: %w", err)
		}
		if len(watchlists) == 0 || watchlists[len(watchlists)-1].ID != listID {
			if !row.Name.Valid {
				return nil, errors.New("database watchlist name is null")
			}
			if !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
				return nil, errors.New("database watchlist timestamp is null")
			}
			watchlists = append(watchlists, watchlist.Watchlist{
				ID:        listID,
				OwnerID:   ownerID,
				Name:      row.Name.String,
				Items:     make([]watchlist.Item, 0),
				CreatedAt: row.CreatedAt.Time.UTC(),
				UpdatedAt: row.UpdatedAt.Time.UTC(),
			})
		}
		if row.AssetID.Valid {
			item, err := itemFromDB(row.AssetID, row.Position, row.AddedAt)
			if err != nil {
				return nil, fmt.Errorf("decode watchlist item: %w", err)
			}
			last := len(watchlists) - 1
			watchlists[last].Items = append(watchlists[last].Items, item)
		} else if row.Position.Valid || row.AddedAt.Valid {
			return nil, errors.New("database watchlist item is incomplete")
		}
	}
	return watchlists, nil
}

func (r *Repository) CreateWatchlist(ctx context.Context, ownerID uuid.UUID, name string, now time.Time) (result watchlist.Watchlist, resultErr error) {
	err := r.transact(ctx, "create watchlist", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		count, err := queries.CountWatchlistsForOwner(ctx, uuidValue(ownerID))
		if err != nil {
			return fmt.Errorf("count owner watchlists: %w", err)
		}
		if count >= watchlist.MaximumWatchlistsPerUser {
			return watchlist.ErrLimitReached
		}
		id, err := uuid.NewRandom()
		if err != nil {
			return fmt.Errorf("generate watchlist ID: %w", err)
		}
		row, err := queries.CreateWatchlist(ctx, dbgen.CreateWatchlistParams{
			ID:        uuidValue(id),
			OwnerID:   uuidValue(ownerID),
			Name:      name,
			CreatedAt: timestampValue(now),
			UpdatedAt: timestampValue(now),
		})
		if err != nil {
			return fmt.Errorf("insert watchlist: %w", err)
		}
		result, err = watchlistFromDB(row)
		if err != nil {
			return err
		}
		return recordAuditEvent(ctx, queries, ownerID, id, auditWatchlistCreated, now)
	})
	if err != nil {
		return watchlist.Watchlist{}, err
	}
	return result, nil
}

func (r *Repository) RenameWatchlist(ctx context.Context, ownerID, watchlistID uuid.UUID, name string, now time.Time) (result watchlist.Watchlist, changed bool, resultErr error) {
	err := r.transact(ctx, "rename watchlist", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		current, err := lockWatchlist(ctx, queries, ownerID, watchlistID)
		if err != nil {
			return err
		}
		if current.Name == name {
			result, err = watchlistFromDB(current)
			if err != nil {
				return err
			}
			result.Items, err = listItems(ctx, queries, watchlistID)
			return err
		}
		row, err := queries.RenameWatchlist(ctx, dbgen.RenameWatchlistParams{
			Name:        name,
			UpdatedAt:   timestampValue(now),
			WatchlistID: uuidValue(watchlistID),
			OwnerID:     uuidValue(ownerID),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return watchlist.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("update watchlist name: %w", err)
		}
		result, err = watchlistFromDB(row)
		if err != nil {
			return err
		}
		result.Items, err = listItems(ctx, queries, watchlistID)
		if err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, watchlistID, auditWatchlistRenamed, now); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return watchlist.Watchlist{}, false, err
	}
	return result, changed, nil
}

func (r *Repository) DeleteWatchlist(ctx context.Context, ownerID, watchlistID uuid.UUID, now time.Time) (changed bool, resultErr error) {
	err := r.transact(ctx, "delete watchlist", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		if _, err := lockWatchlist(ctx, queries, ownerID, watchlistID); err != nil {
			return err
		}
		count, err := queries.DeleteWatchlist(ctx, dbgen.DeleteWatchlistParams{
			WatchlistID: uuidValue(watchlistID),
			OwnerID:     uuidValue(ownerID),
		})
		if err != nil {
			return fmt.Errorf("delete watchlist row: %w", err)
		}
		if count != 1 {
			return watchlist.ErrNotFound
		}
		if err := recordAuditEvent(ctx, queries, ownerID, watchlistID, auditWatchlistDeleted, now); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}

func (r *Repository) AddAsset(ctx context.Context, ownerID, watchlistID, assetID uuid.UUID, now time.Time) (result watchlist.Item, changed bool, resultErr error) {
	err := r.transact(ctx, "add watchlist asset", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		if _, err := lockWatchlist(ctx, queries, ownerID, watchlistID); err != nil {
			return err
		}
		row, err := queries.FindWatchlistItem(ctx, dbgen.FindWatchlistItemParams{
			WatchlistID: uuidValue(watchlistID),
			AssetID:     uuidValue(assetID),
		})
		if err == nil {
			result, err = itemFromDB(row.AssetID, pgtype.Int4{Int32: row.Position, Valid: true}, row.AddedAt)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("find existing watchlist asset: %w", err)
		}
		count, err := queries.CountWatchlistItems(ctx, uuidValue(watchlistID))
		if err != nil {
			return fmt.Errorf("count watchlist assets: %w", err)
		}
		if count >= watchlist.MaximumAssetsPerWatchlist {
			return watchlist.ErrLimitReached
		}
		row, err = queries.CreateWatchlistItem(ctx, dbgen.CreateWatchlistItemParams{
			WatchlistID: uuidValue(watchlistID),
			AssetID:     uuidValue(assetID),
			Position:    int32(count),
			AddedAt:     timestampValue(now),
		})
		if err != nil {
			return fmt.Errorf("insert watchlist asset: %w", err)
		}
		result, err = itemFromDB(row.AssetID, pgtype.Int4{Int32: row.Position, Valid: true}, row.AddedAt)
		if err != nil {
			return err
		}
		if err := touchWatchlist(ctx, queries, ownerID, watchlistID, now); err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, watchlistID, auditWatchlistAssetAdded, now); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return watchlist.Item{}, false, err
	}
	return result, changed, nil
}

func (r *Repository) RemoveAsset(ctx context.Context, ownerID, watchlistID, assetID uuid.UUID, now time.Time) (changed bool, resultErr error) {
	err := r.transact(ctx, "remove watchlist asset", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		if _, err := lockWatchlist(ctx, queries, ownerID, watchlistID); err != nil {
			return err
		}
		count, err := queries.DeleteWatchlistItem(ctx, dbgen.DeleteWatchlistItemParams{
			WatchlistID: uuidValue(watchlistID),
			AssetID:     uuidValue(assetID),
		})
		if err != nil {
			return fmt.Errorf("delete watchlist asset: %w", err)
		}
		if count == 0 {
			return nil
		}
		if err := queries.CompactWatchlistItems(ctx, uuidValue(watchlistID)); err != nil {
			return fmt.Errorf("compact watchlist positions: %w", err)
		}
		if err := touchWatchlist(ctx, queries, ownerID, watchlistID, now); err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, watchlistID, auditWatchlistAssetRemoved, now); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}

func (r *Repository) ReorderAssets(ctx context.Context, ownerID, watchlistID uuid.UUID, assetIDs []uuid.UUID, now time.Time) (result []watchlist.Item, changed bool, resultErr error) {
	err := r.transact(ctx, "reorder watchlist assets", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		if _, err := lockWatchlist(ctx, queries, ownerID, watchlistID); err != nil {
			return err
		}
		current, err := listItems(ctx, queries, watchlistID)
		if err != nil {
			return err
		}
		if len(current) != len(assetIDs) || len(assetIDs) > watchlist.MaximumAssetsPerWatchlist {
			return watchlist.ErrInvalidOrder
		}
		byID := make(map[uuid.UUID]watchlist.Item, len(current))
		for _, item := range current {
			byID[item.AssetID] = item
		}
		result = make([]watchlist.Item, 0, len(assetIDs))
		assetIDsDB := make([]pgtype.UUID, 0, len(assetIDs))
		seen := make(map[uuid.UUID]struct{}, len(assetIDs))
		for position, assetID := range assetIDs {
			item, ok := byID[assetID]
			if !ok || assetID == uuid.Nil {
				return watchlist.ErrInvalidOrder
			}
			if _, exists := seen[assetID]; exists {
				return watchlist.ErrInvalidOrder
			}
			seen[assetID] = struct{}{}
			if item.Position != position {
				changed = true
			}
			item.Position = position
			result = append(result, item)
			assetIDsDB = append(assetIDsDB, uuidValue(assetID))
		}
		if !changed {
			return nil
		}
		updated, err := queries.ReorderWatchlistItems(ctx, dbgen.ReorderWatchlistItemsParams{
			WatchlistID: uuidValue(watchlistID),
			AssetIds:    assetIDsDB,
		})
		if err != nil {
			return fmt.Errorf("update watchlist item positions: %w", err)
		}
		if updated != int64(len(assetIDs)) {
			return watchlist.ErrInvalidOrder
		}
		if err := touchWatchlist(ctx, queries, ownerID, watchlistID, now); err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, watchlistID, auditWatchlistItemsReordered, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return result, changed, nil
}

func (r *Repository) transact(ctx context.Context, operation string, run func(*dbgen.Queries) error) (resultErr error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin %s transaction: %w", operation, err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			resultErr = errors.Join(resultErr, fmt.Errorf("rollback %s transaction: %w", operation, err))
		}
	}()
	if err := run(dbgen.New(tx)); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s transaction: %w", operation, err)
	}
	committed = true
	return nil
}

func lockOwner(ctx context.Context, queries *dbgen.Queries, ownerID uuid.UUID) error {
	if _, err := queries.LockWatchlistOwner(ctx, uuidValue(ownerID)); errors.Is(err, pgx.ErrNoRows) {
		return watchlist.ErrNotFound
	} else if err != nil {
		return fmt.Errorf("lock watchlist owner: %w", err)
	}
	return nil
}

func lockWatchlist(ctx context.Context, queries *dbgen.Queries, ownerID, watchlistID uuid.UUID) (dbgen.Watchlist, error) {
	row, err := queries.LockWatchlistForOwner(ctx, dbgen.LockWatchlistForOwnerParams{
		WatchlistID: uuidValue(watchlistID),
		OwnerID:     uuidValue(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.Watchlist{}, watchlist.ErrNotFound
	}
	if err != nil {
		return dbgen.Watchlist{}, fmt.Errorf("lock owner watchlist: %w", err)
	}
	return row, nil
}

func watchlistFromDB(row dbgen.Watchlist) (watchlist.Watchlist, error) {
	id, err := uuidValueFromDB(row.ID)
	if err != nil {
		return watchlist.Watchlist{}, fmt.Errorf("decode watchlist ID: %w", err)
	}
	ownerID, err := uuidValueFromDB(row.OwnerID)
	if err != nil {
		return watchlist.Watchlist{}, fmt.Errorf("decode watchlist owner ID: %w", err)
	}
	if !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return watchlist.Watchlist{}, errors.New("database watchlist timestamp is null")
	}
	return watchlist.Watchlist{
		ID:        id,
		OwnerID:   ownerID,
		Name:      row.Name,
		Items:     make([]watchlist.Item, 0),
		CreatedAt: row.CreatedAt.Time.UTC(),
		UpdatedAt: row.UpdatedAt.Time.UTC(),
	}, nil
}

func listItems(ctx context.Context, queries *dbgen.Queries, watchlistID uuid.UUID) ([]watchlist.Item, error) {
	rows, err := queries.ListWatchlistItems(ctx, uuidValue(watchlistID))
	if err != nil {
		return nil, fmt.Errorf("list watchlist items: %w", err)
	}
	items := make([]watchlist.Item, 0, len(rows))
	for _, row := range rows {
		item, err := itemFromDB(row.AssetID, pgtype.Int4{Int32: row.Position, Valid: true}, row.AddedAt)
		if err != nil {
			return nil, fmt.Errorf("decode watchlist item: %w", err)
		}
		items = append(items, item)
	}
	return items, nil
}

func itemFromDB(assetID pgtype.UUID, position pgtype.Int4, addedAt pgtype.Timestamptz) (watchlist.Item, error) {
	assetUUID, err := uuidValueFromDB(assetID)
	if err != nil {
		return watchlist.Item{}, fmt.Errorf("decode asset ID: %w", err)
	}
	if !position.Valid || position.Int32 < 0 || position.Int32 >= watchlist.MaximumAssetsPerWatchlist {
		return watchlist.Item{}, errors.New("database watchlist item position is invalid")
	}
	if !addedAt.Valid {
		return watchlist.Item{}, errors.New("database watchlist item timestamp is null")
	}
	return watchlist.Item{AssetID: assetUUID, Position: int(position.Int32), AddedAt: addedAt.Time.UTC()}, nil
}

func touchWatchlist(ctx context.Context, queries *dbgen.Queries, ownerID, watchlistID uuid.UUID, now time.Time) error {
	if err := queries.TouchWatchlist(ctx, dbgen.TouchWatchlistParams{
		UpdatedAt:   timestampValue(now),
		WatchlistID: uuidValue(watchlistID),
		OwnerID:     uuidValue(ownerID),
	}); err != nil {
		return fmt.Errorf("update watchlist timestamp: %w", err)
	}
	return nil
}

func recordAuditEvent(ctx context.Context, queries *dbgen.Queries, ownerID, watchlistID uuid.UUID, eventType string, occurredAt time.Time) error {
	eventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate watchlist audit event ID: %w", err)
	}
	if err := queries.RecordWatchlistAuditEvent(ctx, dbgen.RecordWatchlistAuditEventParams{
		ID:          uuidValue(eventID),
		OwnerID:     uuidValue(ownerID),
		WatchlistID: uuidValue(watchlistID),
		EventType:   eventType,
		OccurredAt:  timestampValue(occurredAt),
	}); err != nil {
		return fmt.Errorf("insert watchlist audit event: %w", err)
	}
	return nil
}

func uuidValue(value uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte(value), Valid: true}
}

func uuidValueFromDB(value pgtype.UUID) (uuid.UUID, error) {
	if !value.Valid {
		return uuid.Nil, errors.New("database UUID is null")
	}
	return uuid.UUID(value.Bytes), nil
}

func timestampValue(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value.UTC(), Valid: true}
}
