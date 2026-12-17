package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"fanapi/internal/cache"
	"golang.org/x/sync/singleflight"
)

var usageReads singleflight.Group

type usageResult struct {
	records []usageRecord
	hit     bool
}

// Share only aggregate rows across API replicas. Include the user, optional
// key, both comparison boundaries and granularity. Never round custom ranges.
func cachedUsageRecords(ctx context.Context, args []any, load func(context.Context) ([]usageRecord, error)) ([]usageRecord, bool, error) {
	params, err := json.Marshal(args)
	if err != nil {
		return nil, false, err
	}
	key := fmt.Sprintf("midcode:usage:v1:%x", sha256.Sum256(params))
	ch := usageReads.DoChan(key, func() (any, error) {
		// One cancelled browser request must not cancel other waiters.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		client := cache.Client
		if client != nil {
			getCtx, stop := context.WithTimeout(readCtx, 300*time.Millisecond)
			data, err := client.Get(getCtx, key).Bytes()
			stop()
			var rows []usageRecord
			if err == nil && json.Unmarshal(data, &rows) == nil && rows != nil {
				return usageResult{rows, true}, nil
			}
		}
		rows, err := load(readCtx)
		if err != nil {
			return nil, err
		}
		if client != nil {
			if data, err := json.Marshal(rows); err == nil && len(data) <= 2<<20 {
				setCtx, stop := context.WithTimeout(readCtx, 300*time.Millisecond)
				_ = client.Set(setCtx, key, data, time.Minute).Err()
				stop()
			}
		}
		return usageResult{rows, false}, nil
	})
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case result := <-ch:
		if result.Err != nil {
			return nil, false, result.Err
		}
		r := result.Val.(usageResult)
		return r.records, r.hit, nil
	}
}
