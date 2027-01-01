package inputaudit

import (
	"context"
	"database/sql"
	_ "embed"
	"log"
	"sync/atomic"
	"time"
)

//go:embed schema.sql
var Schema string

type entry struct {
	user int64
	corr string
	part int
	at   time.Time
	text Text
}

type writer struct {
	db      *sql.DB
	queue   chan entry
	dropped atomic.Uint64
}

var active atomic.Pointer[writer]

func Enabled() bool { return active.Load() != nil }

func Start(ctx context.Context, db *sql.DB) {
	w := &writer{db: db, queue: make(chan entry, 256)}
	if !active.CompareAndSwap(nil, w) {
		return
	}
	go w.run(ctx)
	go runReviews(ctx, db)
}

// Submit never blocks billing or copies an entire request into the queue.
func Submit(user int64, corr string, part int, text Text) {
	w := active.Load()
	if w == nil || user <= 0 || corr == "" || text.Value == "" {
		return
	}
	select {
	case w.queue <- entry{user, corr, part, time.Now(), text}:
	default:
		w.dropped.Add(1)
	}
}

func (w *writer) save(e entry) error {
	clean := e.text.clean()
	if clean.Value == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := w.db.ExecContext(ctx, `INSERT INTO user_input_texts(user_id,corr_id,part,created_at,input_text,truncated)
 VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT(corr_id,part) DO NOTHING`,
		e.user, e.corr, e.part, e.at, clean.Value, clean.Truncated)
	return err
}

func (w *writer) expire(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := w.db.ExecContext(ctx, "DELETE FROM input_review_runs WHERE checked_at<=statement_timestamp()-interval '24 hours'"); err != nil {
		return err
	}
	// Multiple API nodes can sweep concurrently without waiting on each other.
	for {
		res, err := w.db.ExecContext(ctx, `DELETE FROM user_input_texts WHERE (corr_id,part) IN (
   SELECT corr_id,part FROM user_input_texts
   WHERE created_at<=statement_timestamp()-interval '24 hours'
   ORDER BY created_at LIMIT 500 FOR UPDATE SKIP LOCKED)`)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n < 500 {
			return err
		}
	}
}

func (w *writer) run(ctx context.Context) {
	defer active.CompareAndSwap(w, nil)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	sweep := func() {
		if err := w.expire(ctx); err != nil && ctx.Err() == nil {
			log.Print("[input-audit] expiry failed")
		}
		if n := w.dropped.Swap(0); n != 0 {
			log.Printf("[input-audit] skipped %d records", n)
		}
	}
	sweep()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sweep()
		case e := <-w.queue:
			if err := w.save(e); err != nil {
				// Retries are idempotent. Database error details may contain parameters.
				if w.save(e) != nil {
					w.dropped.Add(1)
				}
			}
		}
	}
}
