package billing

import (
	"context"
	"sync"
	"time"

	"fanapi/internal/db"
	"xorm.io/xorm/core"
)

// Queue locally before taking a database connection so a single busy user
// cannot occupy the entire lock pool. Collisions only serialize short charges.
var chargeQueues [4096]chan struct{}

func init() {
	for i := range chargeQueues {
		chargeQueues[i] = make(chan struct{}, 1)
	}
}

// Charge also needs a regular connection for its lease transactions. Keeping
// advisory locks on a separate bounded pool avoids nested pool starvation.
var chargeLockPool = sync.OnceValues(func() (*core.DB, error) {
	pool, err := db.Engine.NewDB()
	if err == nil {
		pool.SetMaxOpenConns(16)
		pool.SetMaxIdleConns(4)
	}
	return pool, err
})

// ChargeTiming is request-local. Lock includes the PostgreSQL round trip.
type ChargeTiming struct {
	LocalQueue, Begin, Lock, Debit time.Duration
}

func withChargeLock(ctx context.Context, userID int64, timing *ChargeTiming, charge func() error) error {
	var started time.Time
	if timing != nil {
		started = time.Now()
	}
	queue := chargeQueues[uint64(userID)%uint64(len(chargeQueues))]
	select {
	case queue <- struct{}{}:
		defer func() { <-queue }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if timing != nil {
		now := time.Now()
		timing.LocalQueue = now.Sub(started)
		started = now
	}
	pool, err := chargeLockPool()
	if err != nil {
		return err
	}
	// Keep the lock until the charge finishes, including compensation after a
	// caller cancellation. Rollback releases the transaction-scoped lock.
	conn, err := pool.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if timing != nil {
		now := time.Now()
		timing.Begin = now.Sub(started)
		started = now
	}
	// Single-bigint advisory locks are disjoint from the two-int lease locks.
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1::bigint)", userID); err != nil {
		return err
	}
	if timing != nil {
		now := time.Now()
		timing.Lock = now.Sub(started)
		started = now
	}
	err = charge()
	if timing != nil {
		timing.Debit = time.Since(started)
	}
	return err
}
