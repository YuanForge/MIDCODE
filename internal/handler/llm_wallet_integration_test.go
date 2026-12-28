package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fanapi/internal/model"
	"fanapi/internal/service"
	"github.com/gin-gonic/gin"
)

// Both token pricing modes must finish while another connection owns the
// charge and quota locks, even with an active lease larger than the hold.
func TestLLMWalletProxyLedger(t *testing.T) {
	engine := newLLMLedgerTestDB(t)
	t.Setenv("MIDCODE_ATOMIC_LLM_HOLD", "1")
	const uid = int64(615)
	for _, row := range []any{
		&model.User{ID: uid, Username: "test-wallet", PasswordHash: "test", Balance: 10000, IsActive: true},
		&model.APIKey{ID: uid, UserID: uid, Name: "key", KeyHash: "test", IsActive: true},
		&model.BillingQuotaLease{UserID: uid, ReservedCredits: 26169, RemainingCredits: 26169, Status: "active", ExpiresAt: time.Now().Add(time.Hour)},
	} {
		if _, err := engine.Insert(row); err != nil {
			t.Fatal(err)
		}
	}
	lockCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	blocker, err := engine.DB().DB.BeginTx(lockCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(lockCtx, `SELECT pg_advisory_xact_lock(user_id::bigint),
		pg_advisory_xact_lock(20260618, user_id::int)
		FROM billing_quota_leases WHERE user_id=$1 FOR UPDATE`, uid); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"fixture","choices":[{"message":{"role":"assistant","content":"test"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":80,"total_tokens":100}}`)
	}))
	defer upstream.Close()
	ch := &model.Channel{ID: 281, Name: "test-wallet", Model: "actual", Type: "llm", Protocol: "openai",
		BaseURL: upstream.URL + "/v1", Method: "POST", IsActive: true, BillingType: "token", TimeoutMs: 5000}
	for i, fromResponse := range []bool{false, true} {
		ch.BillingConfig = model.JSON{"input_from_response": fromResponse,
			"input_price_per_1m_tokens": 1000000, "output_price_per_1m_tokens": 1000000}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		req := map[string]any{"model": "route", "input_tokens": 20, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
		now := time.Now()
		perf := &requestPerformance{started: now, readDone: now}
		llmProxyWithChannel(c, ch, req, uid, uid, "", nil, nil, perf)
		if w.Code != 200 || !perf.atomicHold || c.GetInt64("model_credit_general_charged") != 100 {
			t.Fatalf("input_from_response=%t status=%d atomic=%t charged=%d body=%s", fromResponse, w.Code, perf.atomicHold, c.GetInt64("model_credit_general_charged"), w.Body.String())
		}
		var debits, amount, balance, lease int64
		if err := engine.DB().QueryRow(`SELECT count(DISTINCT type),sum(credits),
			(SELECT balance FROM users WHERE id=$1),
			(SELECT remaining_credits FROM billing_quota_leases WHERE user_id=$1)
			FROM billing_transactions WHERE user_id=$1 AND corr_id=$2 AND type IN ('hold','settle')
			AND metrics->>'atomic_wallet'='true'`, uid, w.Header().Get("X-Corr-Id")).Scan(&debits, &amount, &balance, &lease); err != nil {
			t.Fatal(err)
		}
		if debits != 2 || amount != 100 || balance != 10000-int64(i+1)*100 || lease != 26169 {
			t.Fatalf("debits=%d amount=%d balance=%d lease=%d", debits, amount, balance, lease)
		}
	}
	if lockCtx.Err() != nil {
		t.Fatal("wallet debit waited for the charge or lease lock")
	}
}

func TestLLMWalletFixedPriceImages(t *testing.T) {
	engine := newLLMLedgerTestDB(t)
	t.Setenv("MIDCODE_ATOMIC_LLM_HOLD", "1")
	const uid = int64(311)
	for _, row := range []any{
		&model.User{ID: uid, Username: "fixed-price", PasswordHash: "test", Balance: 50000, IsActive: true},
		&model.APIKey{ID: uid, UserID: uid, Name: "image-key", KeyHash: "image-test", IsActive: true},
		&model.BillingQuotaLease{UserID: uid, ReservedCredits: 26169, RemainingCredits: 26169, Status: "active", ExpiresAt: time.Now().Add(time.Hour)},
	} {
		if _, err := engine.Insert(row); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	blocker, err := engine.DB().DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1::bigint)", uid); err != nil {
		t.Fatal(err)
	}
	const route = "/v1/images/generations"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Prompt string }
		if r.URL.Path != route || json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid image request")
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Prompt == "empty" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"b64_json":"YWJj"},{"b64_json":"ZGVm"}]}`)
	}))
	defer upstream.Close()
	ch := &model.Channel{ID: 272, Name: "fixed-image", Model: "actual", Type: "llm", Protocol: "openai",
		BaseURL: upstream.URL + "/v1", Method: "POST", IsActive: true, TimeoutMs: 5000, BillingType: "count",
		BillingConfig: model.JSON{"price_per_call": 7650, "cost_per_call": 2000}}
	for _, prompt := range []string{"success", "empty"} {
		body := fmt.Sprintf(`{"model":"route","prompt":%q,"n":3}`, prompt)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", route, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(llmRouteContextKey, route)
		c.Set("raw_body", []byte(body))
		req, err := decodeLLMRequest(c, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		perf := &requestPerformance{started: now, readDone: now}
		llmProxyWithChannel(c, ch, req, uid, uid, "", nil, nil, perf)
		wantStatus, wantRefunds := 200, 0
		if prompt == "empty" {
			wantStatus, wantRefunds = 502, 1
		}
		// Three requested and two returned images cost one call. An empty
		// response must reverse that call, including its upstream cost.
		var holds, refunds, extra int
		var balance, remaining int64
		err = engine.DB().QueryRow(`SELECT
			count(*) FILTER (WHERE type='hold' AND credits=7650 AND cost=2000 AND metrics->>'atomic_wallet'='true'),
			count(*) FILTER (WHERE type='refund' AND credits=7650 AND cost=2000),
			count(*) FILTER (WHERE type='settle'),
			(SELECT balance FROM users WHERE id=$1),
			(SELECT remaining_credits FROM billing_quota_leases WHERE user_id=$1)
			FROM billing_transactions WHERE user_id=$1 AND corr_id=$2`, uid, w.Header().Get("X-Corr-Id")).Scan(&holds, &refunds, &extra, &balance, &remaining)
		if err != nil {
			t.Fatal(err)
		}
		if ctx.Err() != nil || w.Code != wantStatus || !perf.atomicHold || holds != 1 || refunds != wantRefunds || extra != 0 || balance != 42350 || remaining != 26169 {
			t.Fatalf("%s status=%d hold=%d refund=%d extra=%d wallet=%d remaining=%d", prompt, w.Code, holds, refunds, extra, balance, remaining)
		}
	}
}

func TestLLMWalletSettlementFallback(t *testing.T) {
	engine := newLLMLedgerTestDB(t)
	const uid, held = int64(616), int64(25)
	for _, row := range []any{
		&model.User{ID: uid, Username: "test-fallback", PasswordHash: "test", Balance: 500, IsActive: true},
		&model.APIKey{ID: uid, UserID: uid, Name: "key", KeyHash: "test", IsActive: true},
		&model.BillingQuotaLease{UserID: uid, ReservedCredits: 30, RemainingCredits: 30, Status: "active", ExpiresAt: time.Now().Add(time.Hour)},
	} {
		if _, err := engine.Insert(row); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	tx := model.BillingTransaction{UserID: uid, APIKeyID: uid, ChannelID: 281, CorrID: "fallback", Type: "hold", Credits: held}
	if ok, err := service.TryLLMWalletHold(ctx, tx, "route"); err != nil || !ok {
		t.Fatalf("hold applied=%t err=%v", ok, err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(llmWalletHoldKey, true)
	c.Set("model_credit_routing_key", "route")
	c.Set("model_credit_general_charged", held)
	tx.Type, tx.Credits, tx.Metrics = "settle", 15, model.JSON{"held": held, "actual_cost": 40}
	if err := settleLLMTokenDelta(ctx, c, tx, held+1); err == nil {
		t.Fatal("a mismatched wallet hold was allowed to charge via quota")
	}
	// New model credits arrive while the upstream is streaming. They must
	// be used before general funds, and the supplement must remain idempotent.
	if _, err := engine.Insert(&model.UserModelCredit{UserID: uid, ModelName: "route", Credits: 10}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := settleLLMTokenDelta(ctx, c, tx, held); err != nil {
			t.Fatal(err)
		}
	}
	var correct bool
	if err := engine.DB().QueryRow(`SELECT
		(SELECT balance FROM users WHERE id=$1)=475 AND
		(SELECT credits FROM user_model_credits WHERE user_id=$1)=0 AND
		(SELECT remaining_credits FROM billing_quota_leases WHERE user_id=$1)=25 AND
		(SELECT count(*) FROM billing_transactions WHERE user_id=$1 AND type='settle'
		 AND credits=15 AND model_credit_charged=10 AND metrics->>'atomic_wallet' IS NULL)=1`, uid).Scan(&correct); err != nil {
		t.Fatal(err)
	}
	if !correct || c.GetInt64("model_credit_charged") != 10 || c.GetInt64("model_credit_general_charged") != 30 {
		t.Fatal("supplement did not use exactly 10 model credits and 5 leased credits")
	}
}
