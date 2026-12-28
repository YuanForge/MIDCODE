package handler

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"xorm.io/xorm"
)

// Use a private schema and independent Redis so the real route, hold, refund,
// key limit and journal are exercised together without touching a user wallet.
func newLLMLedgerTestDB(t *testing.T) *xorm.Engine {
	t.Helper()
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
	admin, err := xorm.NewEngine("postgres", dsn)
	must(err)
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("llm_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE SCHEMA " + schema)
	must(err)
	t.Cleanup(func() { admin.Exec("DROP SCHEMA " + schema + " CASCADE") })
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		must(err)
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schema
	}
	engine, err := xorm.NewEngine("postgres", dsn)
	must(err)
	t.Cleanup(func() { engine.Close() })
	engine.SetSchema(schema)
	oldEngine, oldCache, oldTransport := db.Engine, cache.Client, http.DefaultTransport
	db.Engine = engine
	cache.Client = redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr(), MaxRetries: -1})
	t.Cleanup(func() {
		cache.Client.Close()
		db.Engine, cache.Client, http.DefaultTransport = oldEngine, oldCache, oldTransport
	})
	must(engine.Sync2(new(model.User), new(model.UserModelCredit), new(model.BillingTransaction), new(model.BillingRefundJob),
		new(model.BillingQuotaLease), new(model.InviteRebate), new(model.SystemSetting), new(model.BillingPostBillingJob),
		new(model.BalanceSyncJob), new(model.LLMLog), new(model.Task), new(model.APIKey), new(model.APIKeyModelGroup),
		new(model.ModelGroup), new(model.ModelGroupModel), new(model.ModelProvider), new(model.Channel), new(model.KeyPool), new(model.PoolKey)))
	for _, q := range []string{`CREATE UNIQUE INDEX refund_job_dedupe ON billing_refund_jobs(dedupe_key) WHERE dedupe_key<>''`,
		`CREATE UNIQUE INDEX refund_ledger_dedupe ON billing_transactions((metrics->>'refund_dedupe_key')) WHERE type='refund'`} {
		_, err = engine.Exec(q)
		must(err)
	}
	return engine
}

func TestAlphaSearchLedger(t *testing.T) {
	engine := newLLMLedgerTestDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var calls, rotations atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != alphaSearchRoute || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer fixture") {
			t.Error("wrong target or authentication")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("feature") {
		case "rotate", "exhaust":
			if r.URL.Query().Get("feature") == "exhaust" || rotations.Add(1) == 1 {
				w.WriteHeader(429)
				io.WriteString(w, `{"error":{"message":"try another"}}`)
				return
			}
			io.WriteString(w, `{"output":"after rotation"}`)
		case "error":
			io.WriteString(w, `{"error":{"message":"search failed"}}`)
		case "empty":
			io.WriteString(w, `{}`)
		case "invalid":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"bad request"}}`)
		default:
			io.WriteString(w, `{"output":"done","encrypted_output":"opaque"}`)
		}
	}))
	defer srv.Close()
	http.DefaultTransport = srv.Client().Transport
	t.Setenv("ALPHA_SEARCH_ORIGIN", srv.URL)
	id := time.Now().UnixNano()%1_000_000_000 + 1000
	for _, row := range []any{
		&model.User{ID: id, Username: "alpha-test", PasswordHash: "test", Balance: 1_000_000, IsActive: true},
		&model.APIKey{ID: id, UserID: id, Name: "alpha", KeyHash: "test-search", IsActive: true},
		&model.ModelProvider{ID: id, Code: "alpha", Name: "Alpha", IsActive: true},
		&model.ModelGroup{ID: id, Code: "alpha", ModelProviderID: id, IsActive: true},
		&model.APIKeyModelGroup{APIKeyID: id, GroupID: id, Priority: 1},
		&model.ModelGroupModel{GroupID: id, RoutingModel: "route", ChannelID: id},
		&model.KeyPool{ID: id, Name: "search", IsActive: true},
		&model.PoolKey{ID: id, PoolID: id, Value: "fixture", IsActive: true, Priority: 1},
		&model.PoolKey{ID: id + 1, PoolID: id, Value: "fixture-2", IsActive: true, Priority: 2},
		&model.Channel{ID: id, Name: "search", Model: "actual", ModelProviderID: id, Type: "llm", Protocol: "responses", BaseURL: srv.URL + "/v1", Method: "POST",
			KeyPoolID: id, IsActive: true, BillingType: "token", BillingConfig: model.JSON{"alpha_search_cost_per_call": 3000, "pricing_groups": map[string]any{"VIP": map[string]any{"price_per_call": 1}}}},
	} {
		_, err := engine.Insert(row)
		must(err)
	}
	for _, feature := range []string{"standalone", "error", "empty", "invalid", "rotate", "exhaust", "success"} {
		before, err := billing.GetBalance(t.Context(), id)
		must(err)
		count := calls.Load()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("user_id", id)
		c.Set("api_key_id", id)
		c.Set("user_group", "VIP")
		c.Request = httptest.NewRequest("POST", "/alpha/search?feature="+feature, strings.NewReader(`{"model":"route","n":4,"commands":{"search_query":[{"q":"one"},{"q":"two"}]},"max_output_tokens":500000}`))
		AlphaSearchProxy(c)
		success := feature == "standalone" || feature == "success" || feature == "rotate"
		wantCalls := int64(1)
		if feature == "rotate" || feature == "exhaust" {
			wantCalls = 2
		}
		if calls.Load() != count+wantCalls || (w.Code == 200) != success {
			t.Fatalf("%s calls=%d status=%d %s", feature, calls.Load()-count, w.Code, w.Body.String())
		}
		after, err := billing.GetBalance(t.Context(), id)
		must(err)
		var net, cost int64
		must(engine.DB().QueryRow(`SELECT COALESCE(sum(CASE WHEN type='refund' THEN -credits ELSE credits END),0),COALESCE(sum(CASE WHEN type='refund' THEN -cost ELSE cost END),0) FROM billing_transactions WHERE corr_id=$1`, w.Header().Get("X-Corr-Id")).Scan(&net, &cost))
		want, wantCost := int64(0), int64(0)
		if success {
			want, wantCost = 10000, 3000
		}
		if success {
			var searchCalls int
			must(engine.DB().QueryRow(`SELECT (usage->>'web_search_calls')::int FROM llm_logs WHERE status='ok' AND corr_id=$1`, w.Header().Get("X-Corr-Id")).Scan(&searchCalls))
			if searchCalls != 1 {
				t.Fatalf("recorded %d search calls", searchCalls)
			}
		}
		if net != want || before-after != want || cost != wantCost {
			t.Fatalf("%s balance change=%d net=%d cost=%d", feature, before-after, net, cost)
		}
	}
	// A different key with no model group must never reach the pool.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("user_id", id)
	c.Set("api_key_id", id+99)
	c.Request = httptest.NewRequest("POST", alphaSearchRoute, strings.NewReader(`{"model":"route"}`))
	before := calls.Load()
	AlphaSearchProxy(c)
	if w.Code != 403 || calls.Load() != before {
		t.Fatalf("unbound key: %d", w.Code)
	}
}
