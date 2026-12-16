package marketleader

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/market/ingest"
)

const (
	marketDataPollLockID   int64 = 0x4348525950544F
	keepaliveInterval            = 5 * time.Second
	keepaliveTimeout             = 3 * time.Second
	connectionCloseTimeout       = 5 * time.Second
)

type Leader struct {
	pool *pgxpool.Pool
}

var _ ingest.LeadershipLocker = (*Leader)(nil)

func New(pool *pgxpool.Pool) (*Leader, error) {
	if pool == nil {
		return nil, errors.New("PostgreSQL pool is required for market data leadership")
	}
	return &Leader{pool: pool}, nil
}

func (l *Leader) TryAcquire(ctx context.Context) (ingest.LeadershipLease, bool, error) {
	if l == nil || l.pool == nil {
		return nil, false, errors.New("market data leader is not initialized")
	}
	if ctx == nil {
		return nil, false, errors.New("market data leader context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	connection, err := l.pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("acquire PostgreSQL connection for market leadership: %w", err)
	}
	var acquired bool
	if err := connection.QueryRow(ctx, `SELECT pg_try_advisory_lock($1::bigint)`, marketDataPollLockID).Scan(&acquired); err != nil {
		discardErr := discardConnection(connection)
		return nil, false, errors.Join(fmt.Errorf("try PostgreSQL market leadership lock: %w", err), discardErr)
	}
	if !acquired {
		connection.Release()
		return nil, false, nil
	}

	leaseCtx, cancel := context.WithCancelCause(ctx)
	lease := &sessionLease{
		connection: connection,
		ctx:        leaseCtx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	go lease.keepalive()
	return lease, true, nil
}

type sessionLease struct {
	connection *pgxpool.Conn
	ctx        context.Context
	cancel     context.CancelCauseFunc
	done       chan struct{}
	releaseOne sync.Once
	releaseErr error
}

func (l *sessionLease) Context() context.Context {
	if l == nil {
		return nil
	}
	return l.ctx
}

func (l *sessionLease) Release(ctx context.Context) error {
	if l == nil {
		return errors.New("market data leadership lease is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.releaseOne.Do(func() {
		l.cancel(errors.New("market data leadership released"))
		<-l.done

		releaseCtx, cancel := context.WithTimeout(ctx, connectionCloseTimeout)
		defer cancel()
		var unlocked bool
		if err := l.connection.QueryRow(releaseCtx, `SELECT pg_advisory_unlock($1::bigint)`, marketDataPollLockID).Scan(&unlocked); err != nil {
			l.releaseErr = errors.Join(fmt.Errorf("release PostgreSQL market leadership lock: %w", err), discardConnection(l.connection))
			return
		}
		if !unlocked {
			l.releaseErr = errors.Join(errors.New("PostgreSQL market leadership lock was not held by its session"), discardConnection(l.connection))
			return
		}
		l.connection.Release()
	})
	return l.releaseErr
}

func (l *sessionLease) keepalive() {
	defer close(l.done)
	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(l.ctx, keepaliveTimeout)
			_, err := l.connection.Exec(pingCtx, `SELECT 1`)
			cancel()
			if err != nil && l.ctx.Err() == nil {
				l.cancel(fmt.Errorf("PostgreSQL market leadership session failed: %w", err))
				return
			}
		}
	}
}

func discardConnection(connection *pgxpool.Conn) error {
	if connection == nil {
		return nil
	}
	rawConnection := connection.Hijack()
	closeCtx, cancel := context.WithTimeout(context.Background(), connectionCloseTimeout)
	defer cancel()
	if err := rawConnection.Close(closeCtx); err != nil {
		return fmt.Errorf("close discarded PostgreSQL market leadership connection: %w", err)
	}
	return nil
}
