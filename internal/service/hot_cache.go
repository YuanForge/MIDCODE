package service

import (
	"context"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"

	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
	"xorm.io/xorm"
)

const (
	apiKeyHotCacheTTL          = 5 * time.Second
	authUserHotCacheTTL        = 5 * time.Second
	systemSettingHotCacheTTL   = 15 * time.Second
	vipDiscountHotCacheTTL     = 30 * time.Second
	modelGroupRouteHotCacheTTL = 10 * time.Second
	poolKeyHotCacheTTL         = 10 * time.Second
	channelHealthHotCacheTTL   = 3 * time.Second

	apiKeyLastUsedThrottle = 60 * time.Second
	apiKeyLastUsedFlush    = 5 * time.Second
	apiKeyLastUsedBatch    = 200
	apiKeyLastUsedChanCap  = 4096

	channelEventChanCap = 4096
)

type hotCacheEntry[V any] struct {
	value     V
	expiresAt time.Time
}

// dbScopedTTLCache is a bounded in-process TTL cache scoped to the current
// db.Engine pointer so unit tests that swap db.Engine never observe stale data.
type dbScopedTTLCache[K comparable, V any] struct {
	mu         sync.RWMutex
	engine     *xorm.Engine
	entries    map[K]hotCacheEntry[V]
	maxEntries int
	sf         singleflight.Group
}

func newDBScopedTTLCache[K comparable, V any](maxEntries int) *dbScopedTTLCache[K, V] {
	return &dbScopedTTLCache[K, V]{
		entries:    make(map[K]hotCacheEntry[V]),
		maxEntries: maxEntries,
	}
}

func (c *dbScopedTTLCache[K, V]) get(key K) (V, bool) {
	var zero V
	engine := db.Engine
	now := time.Now()
	c.mu.RLock()
	if c.engine != engine {
		c.mu.RUnlock()
		return zero, false
	}
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		return zero, false
	}
	return entry.value, true
}

func (c *dbScopedTTLCache[K, V]) set(key K, value V, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	engine := db.Engine
	now := time.Now()
	c.mu.Lock()
	if c.engine != engine {
		c.entries = make(map[K]hotCacheEntry[V])
		c.engine = engine
	}
	if len(c.entries) >= c.maxEntries {
		for k, e := range c.entries {
			if now.After(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			c.entries = make(map[K]hotCacheEntry[V])
		}
	}
	c.entries[key] = hotCacheEntry[V]{value: value, expiresAt: now.Add(ttl)}
	c.mu.Unlock()
}

func (c *dbScopedTTLCache[K, V]) delete(key K) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func (c *dbScopedTTLCache[K, V]) deleteMatching(match func(K) bool) {
	c.mu.Lock()
	for k := range c.entries {
		if match(k) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *dbScopedTTLCache[K, V]) clear() {
	c.mu.Lock()
	c.entries = make(map[K]hotCacheEntry[V])
	c.mu.Unlock()
}

// redisScopedTTLCache is scoped to cache.Client so Redis-swapping tests stay isolated.
type redisScopedTTLCache[K comparable, V any] struct {
	mu         sync.RWMutex
	client     *redis.Client
	entries    map[K]hotCacheEntry[V]
	maxEntries int
	sf         singleflight.Group
}

func newRedisScopedTTLCache[K comparable, V any](maxEntries int) *redisScopedTTLCache[K, V] {
	return &redisScopedTTLCache[K, V]{
		entries:    make(map[K]hotCacheEntry[V]),
		maxEntries: maxEntries,
	}
}

func (c *redisScopedTTLCache[K, V]) get(key K) (V, bool) {
	var zero V
	client := cache.Client
	now := time.Now()
	c.mu.RLock()
	if c.client != client {
		c.mu.RUnlock()
		return zero, false
	}
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		return zero, false
	}
	return entry.value, true
}

func (c *redisScopedTTLCache[K, V]) set(key K, value V, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	client := cache.Client
	now := time.Now()
	c.mu.Lock()
	if c.client != client {
		c.entries = make(map[K]hotCacheEntry[V])
		c.client = client
	}
	if len(c.entries) >= c.maxEntries {
		for k, e := range c.entries {
			if now.After(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			c.entries = make(map[K]hotCacheEntry[V])
		}
	}
	c.entries[key] = hotCacheEntry[V]{value: value, expiresAt: now.Add(ttl)}
	c.mu.Unlock()
}

func (c *redisScopedTTLCache[K, V]) deleteMatching(match func(K) bool) {
	c.mu.Lock()
	for k := range c.entries {
		if match(k) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *redisScopedTTLCache[K, V]) clear() {
	c.mu.Lock()
	c.entries = make(map[K]hotCacheEntry[V])
	c.mu.Unlock()
}

// UserAuthMeta caches minimal auth attributes read on every API-key request.
type UserAuthMeta struct {
	Group    string
	IsActive bool
	Found    bool
}

type modelGroupRouteCacheKey struct {
	apiKeyID     int64
	routingModel string
	protocol     string
}

type poolKeyCacheKey struct {
	poolID   int64
	entityID int64
}

type channelHealthCacheKey struct {
	channelID int64
	window    int64
}

var (
	apiKeyHotCache          = newDBScopedTTLCache[string, model.APIKey](8192)
	authUserHotCache        = newDBScopedTTLCache[int64, UserAuthMeta](8192)
	systemSettingHotCache   = newDBScopedTTLCache[string, string](256)
	vipDiscountHotCache     = newDBScopedTTLCache[string, int64](256)
	modelGroupRouteHotCache = newDBScopedTTLCache[modelGroupRouteCacheKey, []ModelGroupRoute](4096)
	poolKeyHotCache         = newDBScopedTTLCache[poolKeyCacheKey, model.PoolKey](8192)
	channelHealthHotCache   = newRedisScopedTTLCache[channelHealthCacheKey, bool](2048)
)

// LookupAuthUser returns a user's active status and VIP group with short-TTL in-process caching.
func LookupAuthUser(ctx context.Context, userID int64) (UserAuthMeta, error) {
	if userID <= 0 || db.Engine == nil {
		return UserAuthMeta{}, nil
	}
	if cached, ok := authUserHotCache.get(userID); ok {
		return cached, nil
	}
	if err := ctx.Err(); err != nil {
		return UserAuthMeta{}, err
	}
	key := "u:" + itoa64(userID)
	v, err, _ := authUserHotCache.sf.Do(key, func() (interface{}, error) {
		if cached, ok := authUserHotCache.get(userID); ok {
			return cached, nil
		}
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		user := &model.User{}
		found, err := db.Engine.Context(qctx).ID(userID).Cols("group", "is_active").Get(user)
		if err != nil {
			return UserAuthMeta{}, err
		}
		meta := UserAuthMeta{Group: user.Group, IsActive: user.IsActive, Found: found}
		if found {
			authUserHotCache.set(userID, meta, authUserHotCacheTTL)
		}
		return meta, nil
	})
	if err != nil {
		return UserAuthMeta{}, err
	}
	return v.(UserAuthMeta), nil
}

// LowPriceKeysDisabled reads system_settings['show_low_price_key'] with short-TTL caching.
func LowPriceKeysDisabled() bool {
	val, ok := lookupSystemSettingCached("show_low_price_key")
	return ok && strings.EqualFold(strings.TrimSpace(val), "false")
}

func lookupSystemSettingCached(key string) (string, bool) {
	if key == "" || db.Engine == nil {
		return "", false
	}
	if cached, ok := systemSettingHotCache.get(key); ok {
		return cached, true
	}
	v, err, _ := systemSettingHotCache.sf.Do(key, func() (interface{}, error) {
		if cached, ok := systemSettingHotCache.get(key); ok {
			return cached, nil
		}
		var setting model.SystemSetting
		found, err := db.Engine.Where("key = ?", key).Cols("value").Get(&setting)
		if err != nil {
			return "", err
		}
		if !found {
			systemSettingHotCache.set(key, "", systemSettingHotCacheTTL)
			return "", nil
		}
		systemSettingHotCache.set(key, setting.Value, systemSettingHotCacheTTL)
		return setting.Value, nil
	})
	if err != nil {
		return "", false
	}
	val := v.(string)
	return val, val != ""
}

// Invalidation helpers called from admin/service write paths.
func InvalidateAPIKeyHotCache(keyHash ...string) {
	keyCacheFence.Lock()
	defer keyCacheFence.Unlock()
	keyCacheFence.version++
	if len(keyHash) == 0 {
		apiKeyHotCache.clear()
		return
	}
	for _, h := range keyHash {
		if h != "" {
			apiKeyHotCache.sf.Forget(h)
			apiKeyHotCache.delete(h)
		}
	}
}

func InvalidateAuthUserCache(userIDs ...int64) {
	if len(userIDs) == 0 {
		authUserHotCache.clear()
		return
	}
	for _, id := range userIDs {
		if id > 0 {
			authUserHotCache.delete(id)
		}
	}
}

func InvalidateSystemSettingCache(keys ...string) {
	if len(keys) == 0 {
		systemSettingHotCache.clear()
		return
	}
	for _, k := range keys {
		if k != "" {
			systemSettingHotCache.delete(k)
		}
	}
}

func InvalidateVIPDiscountCache() {
	vipDiscountHotCache.clear()
}

func InvalidateModelGroupRouteCache(apiKeyIDs ...int64) {
	if len(apiKeyIDs) == 0 {
		modelGroupRouteHotCache.clear()
		return
	}
	set := make(map[int64]struct{}, len(apiKeyIDs))
	for _, id := range apiKeyIDs {
		if id > 0 {
			set[id] = struct{}{}
		}
	}
	modelGroupRouteHotCache.deleteMatching(func(k modelGroupRouteCacheKey) bool {
		_, ok := set[k.apiKeyID]
		return ok
	})
}

func invalidatePoolKeyEntityCache(poolID, entityID int64) {
	poolKeyHotCache.delete(poolKeyCacheKey{poolID: poolID, entityID: entityID})
}

func invalidatePoolKeyPoolCache(poolID int64) {
	if poolID <= 0 {
		poolKeyHotCache.clear()
		return
	}
	poolKeyHotCache.deleteMatching(func(k poolKeyCacheKey) bool {
		return k.poolID == poolID
	})
}

// InvalidatePoolKeyCache evicts cached pool key assignments for poolID (or all pools when <= 0).
func InvalidatePoolKeyCache(poolID int64) {
	invalidatePoolKeyPoolCache(poolID)
}

func invalidateChannelHealthCache(channelID int64) {
	if channelID <= 0 {
		channelHealthHotCache.clear()
		return
	}
	channelHealthHotCache.deleteMatching(func(k channelHealthCacheKey) bool {
		return k.channelID == channelID
	})
}

func resetHotPathCaches() {
	apiKeyHotCache.clear()
	authUserHotCache.clear()
	systemSettingHotCache.clear()
	vipDiscountHotCache.clear()
	modelGroupRouteHotCache.clear()
	poolKeyHotCache.clear()
	channelHealthHotCache.clear()
}

// Cloning helpers prevent callers from mutating cached slices/maps/pointers.
func cloneAPIKey(src model.APIKey) *model.APIKey {
	cp := src
	if src.ExpiresAt != nil {
		t := *src.ExpiresAt
		cp.ExpiresAt = &t
	}
	if src.LastUsedAt != nil {
		t := *src.LastUsedAt
		cp.LastUsedAt = &t
	}
	return &cp
}

func clonePoolKey(src model.PoolKey) *model.PoolKey {
	cp := src
	if src.VendorID != nil {
		v := *src.VendorID
		cp.VendorID = &v
	}
	return &cp
}

func cloneJSONMap(src model.JSON) model.JSON {
	if src == nil {
		return nil
	}
	out := make(model.JSON, len(src))
	for k, v := range src {
		out[k] = cloneJSONValue(v)
	}
	return out
}

func cloneJSONValue(v interface{}) interface{} {
	switch typed := v.(type) {
	case map[string]interface{}:
		cp := make(map[string]interface{}, len(typed))
		for k, val := range typed {
			cp[k] = cloneJSONValue(val)
		}
		return cp
	case model.JSON:
		return cloneJSONMap(typed)
	case []interface{}:
		cp := make([]interface{}, len(typed))
		for i, val := range typed {
			cp[i] = cloneJSONValue(val)
		}
		return cp
	default:
		return v
	}
}

func cloneModelGroupRoutes(src []ModelGroupRoute) []ModelGroupRoute {
	if len(src) == 0 {
		return nil
	}
	out := make([]ModelGroupRoute, len(src))
	for i, r := range src {
		ch := r.Channel
		ch.Headers = cloneJSONMap(ch.Headers)
		ch.BillingConfig = cloneJSONMap(ch.BillingConfig)
		ch.Groups = slices.Clone(ch.Groups)
		r.Channel = ch
		out[i] = r
	}
	return out
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	neg := v < 0
	var u uint64
	if neg {
		u = uint64(-v)
	} else {
		u = uint64(v)
	}
	i := len(buf)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ── Async coalesced api_keys.last_used_at updater ──────────────────────────────

var (
	apiKeyLastUsedMu      sync.Mutex
	apiKeyLastUsedAt      = make(map[int64]time.Time)
	apiKeyLastUsedCh      chan int64
	apiKeyLastUsedStarted bool
)

// StartAPIKeyLastUsedUpdater starts a background batch updater for api_keys.last_used_at
// so hot-path API key authentication never takes row write locks on api_keys.
func StartAPIKeyLastUsedUpdater(ctx context.Context) {
	apiKeyLastUsedMu.Lock()
	if apiKeyLastUsedStarted {
		apiKeyLastUsedMu.Unlock()
		return
	}
	ch := make(chan int64, apiKeyLastUsedChanCap)
	apiKeyLastUsedCh = ch
	apiKeyLastUsedStarted = true
	apiKeyLastUsedMu.Unlock()

	go runAPIKeyLastUsedUpdater(ctx, ch)
	log.Printf("[apikey-last-used] updater started (throttle=%s flush=%s batch=%d)", apiKeyLastUsedThrottle, apiKeyLastUsedFlush, apiKeyLastUsedBatch)
}

func touchAPIKeyLastUsed(keyID int64) {
	if keyID <= 0 {
		return
	}
	now := time.Now()
	apiKeyLastUsedMu.Lock()
	ch := apiKeyLastUsedCh
	if ch == nil {
		apiKeyLastUsedMu.Unlock()
		return
	}
	if prev, ok := apiKeyLastUsedAt[keyID]; ok && now.Sub(prev) < apiKeyLastUsedThrottle {
		apiKeyLastUsedMu.Unlock()
		return
	}
	if len(apiKeyLastUsedAt) >= 16384 {
		for k, t := range apiKeyLastUsedAt {
			if now.Sub(t) >= apiKeyLastUsedThrottle {
				delete(apiKeyLastUsedAt, k)
			}
		}
		if len(apiKeyLastUsedAt) >= 16384 {
			apiKeyLastUsedAt = make(map[int64]time.Time)
		}
	}
	apiKeyLastUsedAt[keyID] = now
	apiKeyLastUsedMu.Unlock()

	select {
	case ch <- keyID:
	default:
	}
}

func runAPIKeyLastUsedUpdater(ctx context.Context, ch <-chan int64) {
	ticker := time.NewTicker(apiKeyLastUsedFlush)
	defer ticker.Stop()

	pending := make(map[int64]struct{}, apiKeyLastUsedBatch)
	flush := func() {
		if len(pending) == 0 || db.Engine == nil {
			clear(pending)
			return
		}
		ids := make([]int64, 0, len(pending))
		for id := range pending {
			ids = append(ids, id)
		}
		clear(pending)
		qctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Engine.DB().ExecContext(qctx,
			`UPDATE api_keys SET last_used_at = (CURRENT_TIMESTAMP AT TIME ZONE 'UTC') WHERE id = ANY($1)`,
			pq.Array(ids),
		); err != nil {
			log.Printf("[apikey-last-used] batch update (%d keys) failed: %v", len(ids), err)
		}
	}

	for {
		select {
		case id := <-ch:
			pending[id] = struct{}{}
			if len(pending) >= apiKeyLastUsedBatch {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case id := <-ch:
					pending[id] = struct{}{}
				default:
					flush()
					return
				}
			}
		}
	}
}

// ── Async pipelined channel health event recorder ────────────────────────────

type channelEventItem struct {
	channelID int64
	event     string
}

var (
	channelEventMu      sync.Mutex
	channelEventCh      chan channelEventItem
	channelEventStarted bool
)

// StartChannelEventRecorder starts a background worker that writes per-channel
// ok/err counters to Redis via pipeline so RecordChannelSuccess does not block
// response streaming (headers_to_event_ms).
func StartChannelEventRecorder(ctx context.Context) {
	channelEventMu.Lock()
	if channelEventStarted {
		channelEventMu.Unlock()
		return
	}
	ch := make(chan channelEventItem, channelEventChanCap)
	channelEventCh = ch
	channelEventStarted = true
	channelEventMu.Unlock()

	go runChannelEventRecorder(ctx, ch)
	log.Printf("[channel-events] async recorder started")
}

func enqueueChannelEvent(ctx context.Context, channelID int64, event string) {
	if channelID <= 0 {
		return
	}
	if event == "err" {
		invalidateChannelHealthCache(channelID)
	}
	channelEventMu.Lock()
	ch := channelEventCh
	channelEventMu.Unlock()
	if ch == nil {
		writeChannelEventSync(ctx, channelID, event)
		return
	}
	select {
	case ch <- channelEventItem{channelID: channelID, event: event}:
	default:
	}
}

func runChannelEventRecorder(ctx context.Context, ch <-chan channelEventItem) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	type statKey struct {
		channelID int64
		event     string
	}
	counts := make(map[statKey]int64, 64)
	flush := func() {
		if len(counts) == 0 || cache.Client == nil {
			clear(counts)
			return
		}
		window := time.Now().Truncate(errRateWindow).Unix()
		qctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		pipe := cache.Client.Pipeline()
		for k, delta := range counts {
			redisKey := channelStatRedisKey(k.channelID, window, k.event)
			pipe.IncrBy(qctx, redisKey, delta)
			pipe.Expire(qctx, redisKey, errRateWindow*2)
		}
		clear(counts)
		_, _ = pipe.Exec(qctx)
	}

	for {
		select {
		case item := <-ch:
			counts[statKey{channelID: item.channelID, event: item.event}]++
			if len(counts) >= 128 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case item := <-ch:
					counts[statKey{channelID: item.channelID, event: item.event}]++
				default:
					flush()
					return
				}
			}
		}
	}
}

func writeChannelEventSync(ctx context.Context, channelID int64, event string) {
	if cache.Client == nil {
		return
	}
	window := time.Now().Truncate(errRateWindow).Unix()
	key := channelStatRedisKey(channelID, window, event)
	pipe := cache.Client.Pipeline()
	pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, errRateWindow*2)
	_, _ = pipe.Exec(ctx)
}
