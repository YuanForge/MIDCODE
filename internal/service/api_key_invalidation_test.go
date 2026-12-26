package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/model"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestAPIKeyCacheRemotePause(t *testing.T) {
	address := miniredis.RunT(t).Addr()
	client := redis.NewClient(&redis.Options{Addr: address, DB: 3})
	defer client.Close()
	peer := redis.NewClient(&redis.Options{Addr: address, DB: 3})
	defer peer.Close()
	previous := cache.Client
	cache.Client = client
	defer func() { cache.Client = previous }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartAPIKeyCacheInvalidator(ctx)
	hash, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	defer InvalidateAPIKeyHotCache(hash, other)
	apiKeyHotCache.set(hash, model.APIKey{IsActive: true}, time.Minute)
	apiKeyHotCache.set(other, model.APIKey{IsActive: true}, time.Minute)
	version := apiKeyCacheVersion()
	channel := apiKeyInvalidationChannel(peer)
	deadline := time.Now().Add(2 * time.Second)
	for {
		count, err := peer.Publish(ctx, channel, hash).Result()
		if err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no cache subscriber")
		}
		time.Sleep(time.Millisecond)
	}
	for {
		if _, ok := apiKeyHotCache.get(hash); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("remote pause did not invalidate the cache")
		}
		time.Sleep(time.Millisecond)
	}
	cacheAPIKeyIfCurrent(version, hash, model.APIKey{IsActive: true}, time.Minute)
	if _, ok := apiKeyHotCache.get(hash); ok {
		t.Fatal("a previous lookup reinserted the paused key")
	}
	if _, ok := apiKeyHotCache.get(other); !ok {
		t.Fatal("unrelated key was evicted")
	}
}
