package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestClaimJobInterval(t *testing.T) {
	server := miniredis.RunT(t)
	prev := Client
	Client = redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { Client.Close(); Client = prev }()
	var winners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := ClaimJobInterval(context.Background(), "audit", time.Hour)
			if err != nil {
				t.Error(err)
			}
			if ok {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("expected one winner, got %d", winners.Load())
	}
	for _, tc := range []struct {
		job     string
		elapsed time.Duration
		want    bool
	}{
		{"rebates", 0, true}, {"audit", 59 * time.Minute, false}, {"audit", time.Minute, true},
	} {
		server.FastForward(tc.elapsed)
		if ok, err := ClaimJobInterval(context.Background(), tc.job, time.Hour); err != nil || ok != tc.want {
			t.Fatalf("%+v: got %v err %v", tc, ok, err)
		}
	}
}
