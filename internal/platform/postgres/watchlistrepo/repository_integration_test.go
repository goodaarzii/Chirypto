package watchlistrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/app/watchlist"
)

func TestWatchlistRepositoryEnforcesOwnershipLimitsAndOrdering(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_DATABASE_URL to a disposable migrated app_db to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, connectionURL)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	var schemaReady bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('users') IS NOT NULL AND to_regclass('watchlists') IS NOT NULL AND to_regclass('watchlist_items') IS NOT NULL AND to_regclass('watchlist_audit_events') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check watchlist schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("watchlist schema is missing; apply app_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create repository: %v", err)
	}
	ownerID := createIntegrationUser(t, ctx, pool)
	otherOwnerID := createIntegrationUser(t, ctx, pool)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []uuid.UUID{ownerID, otherOwnerID}); err != nil {
			t.Errorf("delete integration users: %v", err)
		}
	})

	empty, err := repository.ListWatchlists(ctx, ownerID)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty owner watchlists=%+v error=%v", empty, err)
	}
	if _, err := repository.ListWatchlists(ctx, uuid.New()); !errors.Is(err, watchlist.ErrNotFound) {
		t.Fatalf("unknown owner list error=%v, want ErrNotFound", err)
	}

	const createAttempts = watchlist.MaximumWatchlistsPerUser + 5
	start := make(chan struct{})
	results := make(chan error, createAttempts)
	var workers sync.WaitGroup
	for i := 0; i < createAttempts; i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			<-start
			_, err := repository.CreateWatchlist(ctx, ownerID, fmt.Sprintf("List %02d", index), time.Now().UTC())
			results <- err
		}(i)
	}
	close(start)
	workers.Wait()
	close(results)
	succeeded, limited := 0, 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, watchlist.ErrLimitReached):
			limited++
		default:
			t.Errorf("concurrent watchlist create error: %v", err)
		}
	}
	if succeeded != watchlist.MaximumWatchlistsPerUser || limited != createAttempts-watchlist.MaximumWatchlistsPerUser {
		t.Fatalf("concurrent create results: succeeded=%d limited=%d", succeeded, limited)
	}
	watchlists, err := repository.ListWatchlists(ctx, ownerID)
	if err != nil || len(watchlists) != watchlist.MaximumWatchlistsPerUser {
		t.Fatalf("owner watchlists count=%d error=%v", len(watchlists), err)
	}
	listID := watchlists[0].ID
	if _, _, err := repository.RenameWatchlist(ctx, otherOwnerID, listID, "forbidden", time.Now().UTC()); !errors.Is(err, watchlist.ErrNotFound) {
		t.Fatalf("cross-owner rename error=%v, want ErrNotFound", err)
	}
	if _, err := repository.DeleteWatchlist(ctx, otherOwnerID, listID, time.Now().UTC()); !errors.Is(err, watchlist.ErrNotFound) {
		t.Fatalf("cross-owner delete error=%v, want ErrNotFound", err)
	}
	if _, changed, err := repository.RenameWatchlist(ctx, ownerID, listID, "Renamed", time.Now().UTC()); err != nil || !changed {
		t.Fatalf("rename watchlist changed=%t error=%v", changed, err)
	}
	if _, changed, err := repository.RenameWatchlist(ctx, ownerID, listID, "Renamed", time.Now().UTC()); err != nil || changed {
		t.Fatalf("unchanged rename changed=%t error=%v; want no-op", changed, err)
	}

	const addAttempts = watchlist.MaximumAssetsPerWatchlist + 5
	type addResult struct {
		item    watchlist.Item
		changed bool
		err     error
	}
	assetIDs := make([]uuid.UUID, watchlist.MaximumAssetsPerWatchlist)
	assetStart := make(chan struct{})
	assetResults := make(chan addResult, addAttempts)
	var addWorkers sync.WaitGroup
	for i := 0; i < addAttempts; i++ {
		assetID := uuid.New()
		addWorkers.Add(1)
		go func(assetID uuid.UUID) {
			defer addWorkers.Done()
			<-assetStart
			item, changed, err := repository.AddAsset(ctx, ownerID, listID, assetID, time.Now().UTC())
			assetResults <- addResult{item: item, changed: changed, err: err}
		}(assetID)
	}
	close(assetStart)
	addWorkers.Wait()
	close(assetResults)
	added, assetLimitErrors := 0, 0
	for result := range assetResults {
		switch {
		case result.err == nil:
			if !result.changed || result.item.Position < 0 || result.item.Position >= len(assetIDs) {
				t.Errorf("concurrent asset add returned invalid result: %+v", result)
				continue
			}
			if assetIDs[result.item.Position] != uuid.Nil {
				t.Errorf("concurrent asset adds shared position %d", result.item.Position)
				continue
			}
			assetIDs[result.item.Position] = result.item.AssetID
			added++
		case errors.Is(result.err, watchlist.ErrLimitReached):
			assetLimitErrors++
		default:
			t.Errorf("concurrent asset add error: %v", result.err)
		}
	}
	if added != watchlist.MaximumAssetsPerWatchlist || assetLimitErrors != addAttempts-watchlist.MaximumAssetsPerWatchlist {
		t.Fatalf("concurrent asset results: added=%d limited=%d", added, assetLimitErrors)
	}
	duplicate, changed, err := repository.AddAsset(ctx, ownerID, listID, assetIDs[0], time.Now().UTC())
	if err != nil || changed || duplicate.AssetID != assetIDs[0] || duplicate.Position != 0 {
		t.Fatalf("duplicate add=%+v changed=%t error=%v", duplicate, changed, err)
	}
	if _, _, err := repository.AddAsset(ctx, ownerID, listID, uuid.New(), time.Now().UTC()); !errors.Is(err, watchlist.ErrLimitReached) {
		t.Fatalf("asset limit error=%v, want ErrLimitReached", err)
	}
	if _, _, err := repository.ReorderAssets(ctx, ownerID, listID, assetIDs[:len(assetIDs)-1], time.Now().UTC()); !errors.Is(err, watchlist.ErrInvalidOrder) {
		t.Fatalf("incomplete reorder error=%v, want ErrInvalidOrder", err)
	}
	reversed := append([]uuid.UUID(nil), assetIDs...)
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	items, changed, err := repository.ReorderAssets(ctx, ownerID, listID, reversed, time.Now().UTC())
	if err != nil || !changed || len(items) != watchlist.MaximumAssetsPerWatchlist || items[0].AssetID != assetIDs[len(assetIDs)-1] || items[0].Position != 0 {
		t.Fatalf("reorder result count=%d changed=%t error=%v first=%+v", len(items), changed, err, firstItem(items))
	}
	if _, err := repository.RemoveAsset(ctx, otherOwnerID, listID, assetIDs[0], time.Now().UTC()); !errors.Is(err, watchlist.ErrNotFound) {
		t.Fatalf("cross-owner remove error=%v, want ErrNotFound", err)
	}
	removedAssetID := reversed[0]
	removed, err := repository.RemoveAsset(ctx, ownerID, listID, removedAssetID, time.Now().UTC())
	if err != nil || !removed {
		t.Fatalf("remove existing asset changed=%t error=%v", removed, err)
	}
	removed, err = repository.RemoveAsset(ctx, ownerID, listID, removedAssetID, time.Now().UTC())
	if err != nil || removed {
		t.Fatalf("remove missing asset changed=%t error=%v; want no-op", removed, err)
	}
	watchlists, err = repository.ListWatchlists(ctx, ownerID)
	if err != nil {
		t.Fatalf("load watchlist snapshot: %v", err)
	}
	if len(watchlists) != watchlist.MaximumWatchlistsPerUser {
		t.Fatalf("snapshot watchlist count=%d, want %d", len(watchlists), watchlist.MaximumWatchlistsPerUser)
	}
	if len(watchlists[0].Items) != watchlist.MaximumAssetsPerWatchlist-1 {
		t.Fatalf("snapshot item count=%d, want %d", len(watchlists[0].Items), watchlist.MaximumAssetsPerWatchlist-1)
	}
	for position, item := range watchlists[0].Items {
		if item.Position != position {
			t.Fatalf("compacted item at index %d has position %d", position, item.Position)
		}
	}
	if deleted, err := repository.DeleteWatchlist(ctx, ownerID, listID, time.Now().UTC()); err != nil || !deleted {
		t.Fatalf("delete watchlist changed=%t error=%v", deleted, err)
	}
	auditRows, err := pool.Query(ctx, `SELECT event_type, count(*) FROM watchlist_audit_events WHERE owner_id = $1 GROUP BY event_type`, ownerID)
	if err != nil {
		t.Fatalf("query watchlist audit events: %v", err)
	}
	defer auditRows.Close()
	auditCounts := make(map[string]int64)
	for auditRows.Next() {
		var eventType string
		var count int64
		if err := auditRows.Scan(&eventType, &count); err != nil {
			t.Fatalf("scan watchlist audit event counts: %v", err)
		}
		auditCounts[eventType] = count
	}
	if err := auditRows.Err(); err != nil {
		t.Fatalf("read watchlist audit event counts: %v", err)
	}
	wantAuditCounts := map[string]int64{
		"watchlist_created":         watchlist.MaximumWatchlistsPerUser,
		"watchlist_renamed":         1,
		"watchlist_deleted":         1,
		"watchlist_asset_added":     watchlist.MaximumAssetsPerWatchlist,
		"watchlist_asset_removed":   1,
		"watchlist_items_reordered": 1,
	}
	if len(auditCounts) != len(wantAuditCounts) {
		t.Fatalf("watchlist audit counts=%v, want event types %v", auditCounts, wantAuditCounts)
	}
	for eventType, count := range wantAuditCounts {
		if auditCounts[eventType] != count {
			t.Errorf("watchlist audit count for %s=%d, want %d", eventType, auditCounts[eventType], count)
		}
	}
}

func createIntegrationUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	userID := uuid.New()
	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash, created_at, updated_at) VALUES ($1, $2, 'integration-hash', $3, $3)`, userID, fmt.Sprintf("watchlist-test-%s@example.invalid", userID), now); err != nil {
		t.Fatalf("insert integration user: %v", err)
	}
	return userID
}

func firstItem(items []watchlist.Item) watchlist.Item {
	if len(items) == 0 {
		return watchlist.Item{}
	}
	return items[0]
}
