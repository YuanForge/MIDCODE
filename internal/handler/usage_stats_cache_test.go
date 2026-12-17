package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"fanapi/internal/cache"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestUsageRecordsCacheScopeExpiryAndErrors(t *testing.T) {
	r := miniredis.RunT(t)
	old := cache.Client
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	cache.Client = client
	t.Cleanup(func() { cache.Client = old; client.Close() })
	ctx := context.Background()
	at := time.Date(2026, 12, 17, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	rows := []usageRecord{{Period: 1, At: at, Model: "a", usageMetrics: usageMetrics{Requests: 3, Credits: 11}},
		{Period: 1, At: at, Model: "b", usageMetrics: usageMetrics{Requests: 5, Credits: 17}}}
	load := func(context.Context) ([]usageRecord, error) { return rows, nil }
	args := []any{int64(1), "previous", "end", "start", "day"}
	if _, hit, err := cachedUsageRecords(ctx, args, load); err != nil || hit {
		t.Fatal("unexpected hit", err)
	}
	fail := func(context.Context) ([]usageRecord, error) { return nil, errors.New("read failed") }
	got, hit, err := cachedUsageRecords(ctx, args, fail)
	if err != nil || !hit {
		t.Fatal("missing hit", err)
	}
	report := buildUsageResponse(got, at, at.Add(time.Hour), "day", "a")
	if report.Points[0].Credits != 11 || report.Summary.Requests != 3 || len(report.AvailableModels) != 2 {
		t.Fatal(report)
	}
	for _, other := range [][]any{
		{2, "previous", "end", "start", "day"},
		{1, "start", "end", "start", "day"},
		{1, "previous", "different", "start", "day"},
		{1, "previous", "end", "start", "hour"},
		{1, "previous", "end", "start", "day", 9},
	} {
		if _, hit, err := cachedUsageRecords(ctx, other, fail); hit || err == nil {
			t.Fatal("cache scope", other)
		}
	}
	if len(r.Keys()) != 1 {
		t.Fatal("cached an error")
	}
	r.FastForward(time.Minute)
	if _, hit, err := cachedUsageRecords(ctx, args, load); hit || err != nil {
		t.Fatal("expected refresh", err)
	}
}
