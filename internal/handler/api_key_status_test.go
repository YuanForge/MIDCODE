package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/config"
	"fanapi/internal/db"
	"fanapi/internal/middleware"
	"fanapi/internal/model"
	"fanapi/internal/service"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"xorm.io/xorm"
)

func TestAPIKeyStatusRequiresSessionAndExplicitBoolean(t *testing.T) {
	for _, tc := range []struct {
		auth, id, body string
		want           int
	}{
		{"apikey", "1", `{"is_active":false}`, 403},
		{"", "1", `{"is_active":true}`, 403},
		{"jwt", "0", `{"is_active":true}`, 400},
		{"jwt", "-1", `{"is_active":false}`, 400},
		{"jwt", "a", `{"is_active":true}`, 400},
		{"jwt", "1", `{}`, 400},
		{"jwt", "1", `{"is_active":null}`, 400},
		{"jwt_with_key", "1", `{"is_active":"false"}`, 400},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("auth_type", tc.auth)
		c.Set("user_id", int64(9))
		c.Params = gin.Params{{Key: "id", Value: tc.id}}
		c.Request = httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(tc.body))
		new(AuthHandler).SetAPIKeyStatus(c)
		if w.Code != tc.want {
			t.Fatalf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestAPIKeyStatusLifecycle(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("FANAPI_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("FANAPI_TEST_DATABASE_URL is not set")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		var err error
		dsn, err = pq.ParseURL(dsn)
		must(err)
	}
	admin, err := xorm.NewEngine("postgres", dsn)
	must(err)
	defer admin.Close()
	schema := fmt.Sprintf("key_status_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE SCHEMA " + schema)
	must(err)
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	engine, err := xorm.NewEngine("postgres", dsn+" search_path="+schema)
	must(err)
	defer engine.Close()
	engine.SetSchema(schema)
	prevDB, prevCache := db.Engine, cache.Client
	db.Engine, cache.Client = engine, redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr(), MaxRetries: -1})
	defer func() {
		cache.Client.Close()
		service.InvalidateAPIKeyHotCache()
		db.Engine, cache.Client = prevDB, prevCache
	}()
	must(engine.Sync2(new(model.APIKey), new(model.User), new(model.APIKeyModelGroup), new(model.BillingTransaction), new(model.SystemSetting)))
	ctx := context.Background()
	cfg := &config.ServerConfig{APIKeySecret: "test-only"}
	h := &AuthHandler{cfg: cfg}
	raw, err := service.GenerateAPIKey(ctx, 9, "first", "stable", cfg.APIKeySecret)
	must(err)
	var key model.APIKey
	found, err := engine.Where("user_id=?", 9).Get(&key)
	must(err)
	if !found {
		t.Fatal("missing fixture key")
	}
	other, err := service.GenerateAPIKey(ctx, 9, "other", "stable", cfg.APIKeySecret)
	must(err)
	_, err = engine.Exec("UPDATE api_keys SET credit_limit=1000, expires_at=now()+interval '1 day' WHERE id=?", key.ID)
	must(err)
	_, err = engine.Insert(&model.BillingTransaction{UserID: 9, APIKeyID: key.ID, Type: "charge", Credits: 80, CorrID: "fixture"})
	must(err)
	r := gin.New()
	r.GET("/v1/models", middleware.Auth(cfg), middleware.APIKeyOnly(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	check := func(raw string, want int) {
		t.Helper()
		for _, header := range []string{"X-API-Key", "X-Goog-Api-Key", "Authorization"} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "/v1/models", nil)
			val := raw
			if header == "Authorization" {
				val = "Bearer " + raw
			}
			req.Header.Set(header, val)
			r.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("%s status %d want %d: %s", header, w.Code, want, w.Body)
			}
		}
	}
	set := func(userID int64, active bool, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("auth_type", "jwt")
		c.Set("user_id", userID)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(key.ID)}}
		c.Request = httptest.NewRequest("PATCH", "/", strings.NewReader(fmt.Sprintf(`{"is_active":%t}`, active)))
		h.SetAPIKeyStatus(c)
		if w.Code != status || strings.Contains(w.Body.String(), raw) || strings.Contains(w.Body.String(), key.KeyHash) {
			t.Fatalf("set active=%v returned status %d want %d or disclosed a credential", active, w.Code, status)
		}
	}
	check(raw, 204) // Warm the lookup cache.
	set(10, false, 404)
	check(raw, 204)
	set(9, false, 200)
	set(9, false, 200)
	check(raw, 401)
	check(other, 204)
	set(10, true, 404)
	check(raw, 401)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("user_id", int64(9))
	c.Request = httptest.NewRequest("GET", "/user/apikeys", nil)
	h.ListAPIKeys(c)
	var list struct {
		Keys []struct {
			model.APIKey
			Total int64 `json:"total_consumed"`
		} `json:"api_keys"`
	}
	if w.Code != 200 {
		t.Fatalf("list failed with %d", w.Code)
	}
	must(json.Unmarshal(w.Body.Bytes(), &list))
	if len(list.Keys) != 2 || list.Keys[1].ID != key.ID || list.Keys[1].IsActive || !list.Keys[1].PausedByUser || list.Keys[1].Total != 80 {
		t.Fatal("reloaded key state or spend changed unexpectedly")
	}

	_, err = engine.Insert(&model.APIKeyModelGroup{APIKeyID: key.ID, GroupID: 27, Priority: 1})
	must(err)
	snapshot := func() string {
		t.Helper()
		var result string
		must(engine.DB().QueryRowContext(ctx, `SELECT jsonb_build_array(
			to_jsonb(k)-'is_active'-'paused_by_user'-'last_used_at',
			(SELECT jsonb_agg(b) FROM api_key_model_groups b WHERE b.api_key_id=k.id),
			(SELECT jsonb_agg(t) FROM billing_transactions t WHERE t.api_key_id=k.id))::text
			FROM api_keys k WHERE id=$1`, key.ID).Scan(&result))
		return result
	}
	before := snapshot()
	set(9, true, 200)
	set(9, true, 200)
	check(raw, 204)
	set(9, false, 200)
	check(raw, 401)
	if before != snapshot() {
		t.Fatal("key, settings, bindings or billing history changed")
	}
	_, err = engine.Exec("UPDATE api_keys SET expires_at=now()-interval '1 day' WHERE id=?", key.ID)
	must(err)
	set(9, true, 409)
	check(raw, 401)
	_, err = engine.Exec("UPDATE api_keys SET expires_at=NULL WHERE id=?", key.ID)
	must(err)

	// Only an owner pause is reversible. A concurrent admin revoke wins in either order.
	done := make(chan error, 1)
	go func() { done <- service.RevokeAPIKey(ctx, key.ID) }()
	err = service.SetAPIKeyStatus(ctx, 9, key.ID, true)
	must(<-done)
	if err != nil && err != service.ErrAPIKeyNotFound {
		t.Fatal(err)
	}
	set(9, false, 404)
	set(9, true, 404)
	check(raw, 401)
	check(other, 204)
}
