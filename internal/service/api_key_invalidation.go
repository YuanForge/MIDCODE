package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/model"

	"github.com/redis/go-redis/v9"
)

// Pub/sub is shared across Redis databases. Scope notifications to this app
// and database and send only the cache identifier, never the original key.
func apiKeyInvalidationChannel(client *redis.Client) string {
	return fmt.Sprintf("midcode:%d:api-key:invalidate", client.Options().DB)
}

func StartAPIKeyCacheInvalidator(ctx context.Context) {
	sub := cache.Client.Subscribe(ctx, apiKeyInvalidationChannel(cache.Client))
	go func() {
		defer sub.Close()
		messages := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-messages:
				if !ok {
					return
				}
				if len(msg.Payload) == 64 {
					InvalidateAPIKeyHotCache(msg.Payload)
				}
			}
		}
	}()
}

// A DB lookup that started before a pause must not repopulate a cleared
// cache. Only misses and invalidations touch this lock, never cache hits.
// A change to a different key merely skips caching one in-flight read.
var keyCacheFence struct {
	sync.Mutex
	version uint64
}

func apiKeyCacheVersion() uint64 {
	keyCacheFence.Lock()
	defer keyCacheFence.Unlock()
	return keyCacheFence.version
}

func cacheAPIKeyIfCurrent(version uint64, keyHash string, key model.APIKey, ttl time.Duration) {
	keyCacheFence.Lock()
	defer keyCacheFence.Unlock()
	if version == keyCacheFence.version {
		apiKeyHotCache.set(keyHash, *cloneAPIKey(key), ttl)
	}
}
