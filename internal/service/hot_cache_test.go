package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/redis/go-redis/v9"
	"xorm.io/xorm"
	"xorm.io/xorm/core"
)

func setupHotCacheSQLMock(t *testing.T) sqlmock.Sqlmock {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := xorm.NewEngineWithDB("postgres", "host=localhost dbname=hot_cache_test sslmode=disable", core.FromDB(sqlDB))
	if err != nil {
		t.Fatal(err)
	}
	prevEngine := db.Engine
	db.Engine = engine
	resetHotPathCaches()
	t.Cleanup(func() {
		resetHotPathCaches()
		db.Engine = prevEngine
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		_ = engine.Close()
	})
	return mock
}

type channelHealthRedisHook struct {
	mgetCalls     int
	pipelineCalls int
	okVal         string
	errVal        string
}

func (h *channelHealthRedisHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *channelHealthRedisHook) ProcessHook(_ redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "mget":
			h.mgetCalls++
			c := cmd.(*redis.SliceCmd)
			vals := make([]interface{}, 2)
			if h.okVal != "" {
				vals[0] = h.okVal
			}
			if h.errVal != "" {
				vals[1] = h.errVal
			}
			c.SetVal(vals)
			return nil
		default:
			return fmt.Errorf("unexpected single redis command: %v", cmd.Args())
		}
	}
}

func (h *channelHealthRedisHook) ProcessPipelineHook(_ redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(_ context.Context, cmds []redis.Cmder) error {
		h.pipelineCalls++
		for _, cmd := range cmds {
			switch c := cmd.(type) {
			case *redis.IntCmd:
				c.SetVal(1)
			case *redis.BoolCmd:
				c.SetVal(true)
			}
		}
		return nil
	}
}

func TestLookupAPIKeyHotCacheAndInvalidation(t *testing.T) {
	mock := setupHotCacheSQLMock(t)
	ctx := context.Background()

	rawKey := "sk-hot-cache-test-key"
	sum := sha256.Sum256([]byte(rawKey))
	keyHash := hex.EncodeToString(sum[:])
	future := time.Now().Add(time.Hour).UTC()

	expectSelect := func(name string, exp interface{}, expiresInSec interface{}) {
		rows := sqlmock.NewRows([]string{"id", "user_id", "key_hash", "name", "key_type", "credit_limit", "expires_at", "is_active", "expires_in_seconds"}).
			AddRow(int64(77), int64(9), keyHash, name, "low_price", int64(0), exp, true, expiresInSec)
		mock.ExpectQuery(`SELECT api_keys\.\*,`).WithArgs(keyHash).WillReturnRows(rows)
	}

	expectSelect("first", future, 3600.0)
	got1, err := LookupAPIKey(ctx, rawKey)
	if err != nil {
		t.Fatalf("first LookupAPIKey error: %v", err)
	}
	if got1.ID != 77 || got1.Name != "first" {
		t.Fatalf("unexpected key: %+v", got1)
	}

	// Mutating caller copy must not pollute cached entry.
	got1.Name = "mutated"
	got1.IsActive = false

	// Second call hits in-process cache (no DB expectation).
	got2, err := LookupAPIKey(ctx, rawKey)
	if err != nil {
		t.Fatalf("cached LookupAPIKey error: %v", err)
	}
	if got2.Name != "first" || !got2.IsActive {
		t.Fatalf("cache was mutated by caller: %+v", got2)
	}

	// Explicit invalidation forces DB re-read.
	InvalidateAPIKeyHotCache(keyHash)
	expectSelect("refreshed", nil, nil)
	got3, err := LookupAPIKey(ctx, rawKey)
	if err != nil {
		t.Fatalf("post-invalidation LookupAPIKey error: %v", err)
	}
	if got3.Name != "refreshed" {
		t.Fatalf("expected refreshed name, got %q", got3.Name)
	}

	// Key nearing expiration clamps cache TTL to remaining seconds so expiry is respected
	// without depending on xorm timezone conversion.
	InvalidateAPIKeyHotCache(keyHash)
	expectSelect("soon-expiring", future, 0.03)
	if _, err := LookupAPIKey(ctx, rawKey); err != nil {
		t.Fatalf("soon-expiring LookupAPIKey error: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	mock.ExpectQuery(`SELECT api_keys\.\*,`).WithArgs(keyHash).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "key_hash", "name", "key_type", "credit_limit", "expires_at", "is_active", "expires_in_seconds"}))
	if _, err := LookupAPIKey(ctx, rawKey); err == nil {
		t.Fatal("expected expired key to miss cache and be rejected by DB")
	}
}

func TestLookupAPIKeyCreditLimitStillCheckedLive(t *testing.T) {
	mock := setupHotCacheSQLMock(t)
	ctx := context.Background()

	rawKey := "sk-credit-limit-key"
	sum := sha256.Sum256([]byte(rawKey))
	keyHash := hex.EncodeToString(sum[:])

	// Prime cache with a credit-limited key so LookupAPIKey skips api_keys SELECT,
	// but MUST still query key_spend_ready / billing_transactions live.
	apiKeyHotCache.set(keyHash, model.APIKey{
		ID:          88,
		UserID:      12,
		KeyHash:     keyHash,
		CreditLimit: 100,
		IsActive:    true,
	}, time.Minute)

	// checkKeySpend computes live spend against billing_transactions.
	mock.ExpectQuery(`SELECT greatest\(0, coalesce\(sum\(amount\),0\)\) \+ \$1 <= \$2`).
		WithArgs(int64(1), int64(100), int64(12), int64(88), int64(12), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"allowed"}).AddRow(false))

	if _, err := LookupAPIKey(ctx, rawKey); !errors.Is(err, ErrKeyCreditLimit) {
		t.Fatalf("expected ErrKeyCreditLimit on live spend check, got %v", err)
	}
}

func TestLookupAuthUserCacheAndInvalidation(t *testing.T) {
	mock := setupHotCacheSQLMock(t)
	ctx := context.Background()

	mock.ExpectQuery(`SELECT .* FROM "users" WHERE .*`).WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"group", "is_active"}).AddRow("vip1", true))

	meta1, err := LookupAuthUser(ctx, 42)
	if err != nil || !meta1.Found || !meta1.IsActive || meta1.Group != "vip1" {
		t.Fatalf("unexpected meta1: %+v err=%v", meta1, err)
	}

	// Second call hits cache (0 DB queries).
	meta2, err := LookupAuthUser(ctx, 42)
	if err != nil || meta2 != meta1 {
		t.Fatalf("unexpected cached meta2: %+v err=%v", meta2, err)
	}

	// Invalidation reflects immediate freeze.
	InvalidateAuthUserCache(42)
	mock.ExpectQuery(`SELECT .* FROM "users" WHERE .*`).WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"group", "is_active"}).AddRow("vip1", false))

	meta3, err := LookupAuthUser(ctx, 42)
	if err != nil || !meta3.Found || meta3.IsActive {
		t.Fatalf("expected frozen user after invalidation, got %+v err=%v", meta3, err)
	}
}

func TestLowPriceKeysDisabledCacheAndInvalidation(t *testing.T) {
	mock := setupHotCacheSQLMock(t)

	mock.ExpectQuery(`SELECT .* FROM "system_settings" WHERE .*`).WithArgs("show_low_price_key").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("false"))

	if !LowPriceKeysDisabled() {
		t.Fatal("expected LowPriceKeysDisabled() == true")
	}
	// Cached hit: 0 DB queries.
	if !LowPriceKeysDisabled() {
		t.Fatal("expected cached LowPriceKeysDisabled() == true")
	}

	InvalidateSystemSettingCache()
	mock.ExpectQuery(`SELECT .* FROM "system_settings" WHERE .*`).WithArgs("show_low_price_key").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("true"))

	if LowPriceKeysDisabled() {
		t.Fatal("expected LowPriceKeysDisabled() == false after invalidation")
	}
}

func TestVIPDiscountBpsForGroupCacheAndInvalidation(t *testing.T) {
	mock := setupHotCacheSQLMock(t)

	// DB error should not be cached.
	mock.ExpectQuery(`SELECT .* FROM "vip_groups" WHERE .*`).WithArgs("gold").
		WillReturnError(errors.New("transient db error"))
	if got := VIPDiscountBpsForGroup("gold"); got != 10000 {
		t.Fatalf("expected fallback 10000 on db error, got %d", got)
	}

	// Subsequent call retries DB and caches 8500.
	mock.ExpectQuery(`SELECT .* FROM "vip_groups" WHERE .*`).WithArgs("gold").
		WillReturnRows(sqlmock.NewRows([]string{"discount_bps"}).AddRow(int64(8500)))
	if got := VIPDiscountBpsForGroup("gold"); got != 8500 {
		t.Fatalf("expected 8500, got %d", got)
	}
	// Cached hit: 0 DB queries.
	if got := VIPDiscountBpsForGroup("gold"); got != 8500 {
		t.Fatalf("expected cached 8500, got %d", got)
	}

	InvalidateVIPDiscountCache()
	mock.ExpectQuery(`SELECT .* FROM "vip_groups" WHERE .*`).WithArgs("gold").
		WillReturnRows(sqlmock.NewRows([]string{"discount_bps"}).AddRow(int64(9000)))
	if got := VIPDiscountBpsForGroup("gold"); got != 9000 {
		t.Fatalf("expected 9000 after invalidation, got %d", got)
	}
}

func TestSelectModelGroupRoutesHotCacheCloneAndRetryBypass(t *testing.T) {
	mock := setupHotCacheSQLMock(t)
	ctx := context.Background()

	routeRows := func(channelID int64) *sqlmock.Rows {
		return sqlmock.NewRows([]string{
			"route_group_id", "route_priority", "route_binding_id", "route_model_provider_id",
			"id", "name", "model", "protocol", "model_provider_id", "is_active", "headers", "billing_config",
		}).AddRow(
			int64(10), 1, int64(100), int64(5),
			channelID, "ch-a", "gpt-5.4", "responses", int64(5), true,
			`{"X-Orig":"1"}`, `{"input_price":100}`,
		)
	}

	mock.ExpectQuery(`SELECT .* FROM "api_key_model_groups"`).
		WithArgs(int64(501), "gpt-5.4").
		WillReturnRows(routeRows(301))

	routes1, err := SelectModelGroupRoutes(ctx, 501, "gpt-5.4", "")
	if err != nil || len(routes1) != 1 || routes1[0].Channel.ID != 301 {
		t.Fatalf("unexpected routes1: %+v err=%v", routes1, err)
	}
	// Mutating caller-returned maps must not corrupt cached routes.
	routes1[0].Channel.Headers["X-Orig"] = "mutated"
	routes1[0].Channel.BillingConfig["input_price"] = 999

	// Second call hits cache (0 DB queries).
	routes2, err := SelectModelGroupRoutes(ctx, 501, "gpt-5.4", "")
	if err != nil || len(routes2) != 1 {
		t.Fatalf("unexpected cached routes2: %+v err=%v", routes2, err)
	}
	if routes2[0].Channel.Headers["X-Orig"] != "1" {
		t.Fatalf("cached headers mutated: %+v", routes2[0].Channel.Headers)
	}

	// Retry call with excludedIDs bypasses cache and hits DB directly.
	mock.ExpectQuery(`SELECT .* FROM "api_key_model_groups"`).
		WithArgs(int64(501), "gpt-5.4", int64(301)).
		WillReturnRows(routeRows(302))
	routesRetry, err := SelectModelGroupRoutes(ctx, 501, "gpt-5.4", "", 301)
	if err != nil || len(routesRetry) != 1 || routesRetry[0].Channel.ID != 302 {
		t.Fatalf("unexpected retry routes: %+v err=%v", routesRetry, err)
	}

	// Targeted invalidation clears key 501.
	InvalidateModelGroupRouteCache(501)
	mock.ExpectQuery(`SELECT .* FROM "api_key_model_groups"`).
		WithArgs(int64(501), "gpt-5.4").
		WillReturnRows(routeRows(303))
	routes3, err := SelectModelGroupRoutes(ctx, 501, "gpt-5.4", "")
	if err != nil || len(routes3) != 1 || routes3[0].Channel.ID != 303 {
		t.Fatalf("unexpected post-invalidation routes3: %+v err=%v", routes3, err)
	}
}

func TestGetOrAssignPoolKeyHotCacheAndInvalidation(t *testing.T) {
	mock := setupPoolRuntimeTest(t, "203")
	ctx := context.Background()

	expectRuntimePool(mock, true)
	expectRuntimeSticky(mock, 203, true)

	key1, err := GetOrAssignPoolKey(ctx, 121, 132)
	if err != nil || key1.ID != 203 {
		t.Fatalf("first GetOrAssignPoolKey key=%v err=%v", key1, err)
	}
	key1.Value = "mutated-secret"

	// Second call hits in-process cache (0 DB, 0 Redis).
	key2, err := GetOrAssignPoolKey(ctx, 121, 132)
	if err != nil || key2.ID != 203 || key2.Value == "mutated-secret" {
		t.Fatalf("cached GetOrAssignPoolKey key=%v err=%v", key2, err)
	}

	// Pool-level invalidation clears entry and forces DB + Redis reload.
	InvalidatePoolKeyCache(121)
	expectRuntimePool(mock, true)
	expectRuntimeSticky(mock, 203, true)
	key3, err := GetOrAssignPoolKey(ctx, 121, 132)
	if err != nil || key3.ID != 203 {
		t.Fatalf("post-invalidation GetOrAssignPoolKey key=%v err=%v", key3, err)
	}
}

func TestChannelHealthHotCacheMGetAndErrorEviction(t *testing.T) {
	prevClient := cache.Client
	hook := &channelHealthRedisHook{okVal: "20", errVal: "1"}
	client := redis.NewClient(&redis.Options{Addr: "unused:6379"})
	client.AddHook(hook)
	cache.Client = client
	resetHotPathCaches()
	t.Cleanup(func() {
		resetHotPathCaches()
		cache.Client = prevClient
		_ = client.Close()
	})

	ctx := context.Background()
	if isChannelUnhealthy(ctx, 55) {
		t.Fatal("expected healthy channel on 1/21 errors")
	}
	if hook.mgetCalls != 1 {
		t.Fatalf("expected 1 MGet call, got %d", hook.mgetCalls)
	}

	// Second call hits 3s cache: 0 Redis calls.
	if isChannelUnhealthy(ctx, 55) {
		t.Fatal("expected cached healthy channel")
	}
	if hook.mgetCalls != 1 {
		t.Fatalf("expected cached hit with still 1 MGet call, got %d", hook.mgetCalls)
	}

	// Recording an error immediately evicts channel health cache and pipelines write.
	hook.okVal = "2"
	hook.errVal = "8"
	RecordChannelError(ctx, 55)
	if hook.pipelineCalls != 1 {
		t.Fatalf("expected sync pipeline call when worker not started, got %d", hook.pipelineCalls)
	}

	if !isChannelUnhealthy(ctx, 55) {
		t.Fatal("expected unhealthy channel after error eviction and 8/10 errors")
	}
	if hook.mgetCalls != 2 {
		t.Fatalf("expected 2nd MGet after error eviction, got %d", hook.mgetCalls)
	}
}

func TestAPIKeyLastUsedUpdaterBatchFlushesOnCancel(t *testing.T) {
	mock := setupHotCacheSQLMock(t)
	mock.ExpectExec(`UPDATE api_keys SET last_used_at = \(CURRENT_TIMESTAMP AT TIME ZONE 'UTC'\) WHERE id = ANY\(\$1\)`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan int64, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runAPIKeyLastUsedUpdater(ctx, ch)
	}()

	ch <- 101
	ch <- 101 // duplicate coalesced
	ch <- 102
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("updater did not exit on context cancel")
	}
}
