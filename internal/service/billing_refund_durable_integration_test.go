package service

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"xorm.io/xorm"
)

type refundTimeoutHook struct {
	commands []string
	timeout  bool
}

func (h *refundTimeoutHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *refundTimeoutHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *refundTimeoutHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.commands = append(h.commands, cmd.Name())
		err := next(ctx, cmd)
		if e, ok := err.(net.Error); ok && e.Timeout() {
			h.timeout = true
		}
		return err
	}
}

func TestDurableRefundPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("FANAPI_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("FANAPI_TEST_DATABASE_URL is not set")
	}
	admin, err := xorm.NewEngine("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("refund_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA "` + schema + `"`); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(`DROP SCHEMA "` + schema + `" CASCADE`)
	testDSN, err := postgresDSNWithSearchPath(dsn, schema)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := xorm.NewEngine("postgres", testDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { engine.Close() }()
	engine.SetSchema(schema)
	oldDB, oldRedis := db.Engine, cache.Client
	db.Engine = engine
	// Refund success must not depend on a reachable Redis endpoint.
	cache.Client = redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: time.Millisecond, ReadTimeout: time.Millisecond, WriteTimeout: time.Millisecond})
	defer func() { cache.Client.Close(); db.Engine, cache.Client = oldDB, oldRedis }()
	if err := engine.Sync2(new(model.User), new(model.UserModelCredit), new(model.BillingTransaction), new(model.BillingRefundJob), new(model.BillingQuotaLease), new(model.InviteRebate), new(model.SystemSetting), new(model.BillingPostBillingJob), new(model.BalanceSyncJob), new(model.LLMLog), new(model.Task)); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...interface{}) {
		t.Helper()
		if _, err := engine.Exec(append([]interface{}{sql}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE UNIQUE INDEX refund_job_dedupe ON billing_refund_jobs(dedupe_key) WHERE dedupe_key<>''`)
	exec(`CREATE UNIQUE INDEX refund_ledger_dedupe ON billing_transactions((metrics->>'refund_dedupe_key')) WHERE type='refund'`)
	seed := func(id, credits, mc int64, corr string) {
		t.Helper()
		if _, err := engine.Insert(&model.User{ID: id, Username: fmt.Sprint("refund-user-", id), PasswordHash: "test", Balance: 1000, IsActive: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Insert(&model.BillingTransaction{UserID: id, CorrID: corr, Type: "hold", Credits: credits, ModelCreditCharged: mc, Metrics: model.JSON{}}); err != nil {
			t.Fatal(err)
		}
		if mc > 0 {
			if _, err := engine.Insert(&model.UserModelCredit{UserID: id, ModelName: "test-model", Credits: 10}); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(id, balance, modelBalance, refunds int64) {
		t.Helper()
		var u model.User
		if ok, err := engine.ID(id).Get(&u); err != nil || !ok {
			t.Fatalf("user: %v", err)
		}
		if u.Balance != balance {
			t.Fatalf("user %d balance %d want %d", id, u.Balance, balance)
		}
		rows, err := engine.QueryString("SELECT COALESCE(SUM(credits),0) AS n FROM user_model_credits WHERE user_id=$1", id)
		if err != nil {
			t.Fatal(err)
		}
		if rows[0]["n"] != fmt.Sprint(modelBalance) {
			t.Fatalf("model balance %v want %d", rows, modelBalance)
		}
		n, err := engine.Where("user_id=? AND type='refund'", id).Count(new(model.BillingTransaction))
		if err != nil || n != refunds {
			t.Fatalf("refund count %d want %d err=%v", n, refunds, err)
		}
	}
	ctx := context.Background()
	t.Run("redis unavailable and concurrent duplicate refund", func(t *testing.T) {
		seed(1, 1000, 200, "concurrent")
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- RefundTx(ctx, 1, 0, 0, 0, "concurrent", 700, 0, 200, model.JSON{"routing_key": "test-model", "refund_dedupe_key": "same"})
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		check(1, 1500, 210, 1)
		// Crash after money commits but before the worker acknowledges completion.
		exec("UPDATE billing_refund_jobs SET status='running_db',updated_at=NOW()-INTERVAL '11 minutes' WHERE user_id=1")
		if _, err := ProcessBillingRefundJobs(ctx, 100); err != nil {
			t.Fatal(err)
		}
		check(1, 1500, 210, 1)
	})
	t.Run("transaction failure then restart recovery", func(t *testing.T) {
		seed(2, 1000, 200, "restart")
		exec(`CREATE FUNCTION reject_refund() RETURNS trigger AS $$ BEGIN IF NEW.type='refund' AND NEW.user_id=2 THEN RAISE EXCEPTION 'injected write timeout'; END IF; RETURN NEW; END; $$ LANGUAGE plpgsql`)
		exec(`CREATE TRIGGER refund_failure BEFORE INSERT ON billing_transactions FOR EACH ROW EXECUTE FUNCTION reject_refund()`)
		if err := RefundTx(ctx, 2, 0, 0, 0, "restart", 700, 0, 200, model.JSON{"routing_key": "test-model", "refund_dedupe_key": "restart"}); err != nil {
			t.Fatal(err)
		}
		check(2, 1000, 10, 0)
		var job model.BillingRefundJob
		if _, err := engine.Where("user_id=2").Get(&job); err != nil {
			t.Fatal(err)
		}
		if job.Status != "pending_db" || !strings.Contains(job.LastError, "injected write timeout") {
			t.Fatalf("intent not retryable: %+v", job)
		}
		// Old binaries cannot see the new protocol's pending state.
		if n, _ := engine.Where("user_id=2 AND status='pending'").Count(new(model.BillingRefundJob)); n != 0 {
			t.Fatal("legacy worker can claim new intent")
		}
		exec(`DROP TRIGGER refund_failure ON billing_transactions`)
		exec("UPDATE billing_refund_jobs SET next_run_at=NOW() WHERE user_id=2")
		engine.Close()
		engine, err = xorm.NewEngine("postgres", testDSN)
		if err != nil {
			t.Fatal(err)
		}
		engine.SetSchema(schema)
		db.Engine = engine
		if _, err := ProcessBillingRefundJobs(ctx, 100); err != nil {
			t.Fatal(err)
		}
		check(2, 1500, 210, 1)
	})
	t.Run("legacy preapplied refund job", func(t *testing.T) {
		seed(3, 1000, 200, "legacy")
		// Model credits were already returned before this legacy intent was queued.
		exec("UPDATE user_model_credits SET credits=210 WHERE user_id=3")
		job := &model.BillingRefundJob{UserID: 3, CorrID: "legacy", Credits: 700, ModelCreditRefunded: 200, Status: "pending", NextRunAt: time.Now(), DedupeKey: "legacy", Metrics: model.JSON{"refund_dedupe_key": "legacy", "skip_redis_sync": true}}
		if _, err := engine.Insert(job); err != nil {
			t.Fatal(err)
		}
		if _, err := ProcessBillingRefundJobs(ctx, 100); err != nil {
			t.Fatal(err)
		}
		check(3, 1000, 210, 1)
		var lease model.BillingQuotaLease
		if ok, err := engine.Where("user_id=3").Get(&lease); err != nil || !ok || lease.RemainingCredits != 500 {
			t.Fatalf("legacy lease %+v err=%v", lease, err)
		}
	})
	t.Run("recovery snapshot guard and overrefund", func(t *testing.T) {
		seed(4, 1000, 0, "guard")
		if err := RefundTx(ctx, 4, 0, 0, 0, "guard", 300, 0, 0, model.JSON{"refund_dedupe_key": "guard", "recovery_expected_net": float64(900)}); err != nil {
			t.Fatal(err)
		}
		check(4, 1000, 0, 0)
		var job model.BillingRefundJob
		if _, err := engine.Where("user_id=4").Get(&job); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(job.LastError, "net changed") {
			t.Fatalf("snapshot mismatch accepted: %+v", job)
		}
		if err := RefundTx(ctx, 4, 0, 0, 0, "guard", 1001, 0, 0, model.JSON{"refund_dedupe_key": "over"}); err != nil {
			t.Fatal(err)
		}
		check(4, 1000, 0, 0)
		if err := RefundTx(ctx, 4, 0, 0, 0, "guard", -1, 0, 0, nil); err == nil {
			t.Fatal("negative refund accepted")
		}
	})
	t.Run("partial refund replay ignores mutable metrics", func(t *testing.T) {
		seed(6, 1000, 0, "partial")
		for i := 0; i < 2; i++ {
			metrics := model.JSON{"actual_cost": 900, "reason": fmt.Sprint("settlement-attempt-", i), "usage": model.JSON{"detail": i}}
			if err := RefundTx(ctx, 6, 20, 30, 40, "partial", 100, 10, 0, metrics); err != nil {
				t.Fatal(err)
			}
		}
		check(6, 1100, 0, 1)
		for _, conflict := range []struct{ amount, cost, channel int64 }{{101, 10, 20}, {100, 11, 20}, {100, 10, 21}} {
			if err := RefundTx(ctx, 6, conflict.channel, 30, 40, "partial", conflict.amount, conflict.cost, 0, model.JSON{"actual_cost": 900}); err == nil {
				t.Fatal("conflicting replay accepted")
			}
		}
		check(6, 1100, 0, 1)
	})
	t.Run("redis reply timeout cannot lose or replay refund", func(t *testing.T) {
		seed(7, 1000, 0, "timeout")
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(2 * time.Second))
					io.Copy(io.Discard, conn)
				}()
			}
		}()
		old := cache.Client
		cache.Client = redis.NewClient(&redis.Options{Addr: listener.Addr().String(), MaxRetries: -1, ReadTimeout: 20 * time.Millisecond, WriteTimeout: 20 * time.Millisecond})
		defer func() { cache.Client.Close(); cache.Client = old }()
		hook := &refundTimeoutHook{}
		cache.Client.AddHook(hook)
		if err := RefundTx(ctx, 7, 0, 0, 0, "timeout", 100, 0, 0, model.JSON{"actual_cost": 900}); err != nil {
			t.Fatal(err)
		}
		check(7, 1100, 0, 1)
		if !hook.timeout {
			t.Fatal("fault did not produce a socket timeout")
		}
		for _, cmd := range hook.commands {
			if cmd != "del" {
				t.Fatalf("refund unexpectedly used Redis money command %s", cmd)
			}
		}
		if err := RefundTx(ctx, 7, 0, 0, 0, "timeout", 100, 0, 0, model.JSON{"actual_cost": 900, "usage": "changed"}); err != nil {
			t.Fatal(err)
		}
		check(7, 1100, 0, 1)
	})
	t.Run("concurrent charges spend exactly the available balance", func(t *testing.T) {
		addr := os.Getenv("FANAPI_TEST_REDIS_ADDR")
		if addr == "" {
			addr = miniredis.RunT(t).Addr()
		}
		old := cache.Client
		cache.Client = redis.NewClient(&redis.Options{Addr: addr})
		defer func() { cache.Client.Close(); cache.Client = old }()
		seed(79, 0, 0, "contention")
		keys := []string{"billing:quota:79", "billing:quota_version:79", "user:balance:79"}
		defer cache.Client.Del(ctx, keys...)
		start := make(chan struct{})
		results := make(chan error, 64)
		for i := 0; i < 64; i++ {
			go func() { <-start; results <- billing.Charge(ctx, 79, 25) }()
		}
		close(start)
		accepted := 0
		for i := 0; i < 64; i++ {
			err := <-results
			if err == nil {
				accepted++
			} else if err.Error() != "余额不足" {
				t.Fatal(err)
			}
		}
		if accepted != 40 {
			t.Fatalf("accepted %d charges against 1000 credits, want 40", accepted)
		}
		balance, err := billing.GetBalance(ctx, 79)
		if err != nil || balance != 0 {
			t.Fatalf("remaining balance = %d, err = %v", balance, err)
		}
	})
	t.Run("bad hot quota does not persist a 500 loop", func(t *testing.T) {
		addr := os.Getenv("FANAPI_TEST_REDIS_ADDR")
		if addr == "" {
			addr = miniredis.RunT(t).Addr()
		}
		old := cache.Client
		cache.Client = redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1})
		defer func() { cache.Client.Close(); cache.Client = old }()
		seed(5, 0, 0, "empty")
		keys := []string{"billing:quota:5", "billing:quota_version:5", "user:balance:5"}
		defer cache.Client.Del(ctx, keys...)
		cache.Client.Set(ctx, keys[0], int64(49062), time.Minute)
		cache.Client.Set(ctx, keys[1], "2", time.Minute)
		// Multiple pre-charges can be in flight when the first DB mirror fails.
		// Every failure must discard the bad bucket instead of replenishing it.
		for i := 0; i < 8; i++ {
			if err := billing.Charge(ctx, 5, 100); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs <- WriteTx(ctx, 5, 0, 0, 0, fmt.Sprint("bad-", i), "hold", 100, 0, 0, nil)
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err == nil {
				t.Fatal("unbacked hold accepted")
			}
		}
		if n, _ := cache.Client.Exists(ctx, keys[0], keys[1]).Result(); n != 0 {
			t.Fatal("corrupt quota survived")
		}
		if err := billing.Charge(ctx, 5, 100); err != nil {
			t.Fatal(err)
		}
		if err := WriteTx(ctx, 5, 0, 0, 0, "good", "hold", 100, 0, 0, nil); err != nil {
			t.Fatal(err)
		}
		var u model.User
		engine.ID(5).Get(&u)
		if u.Balance != 900 {
			t.Fatalf("real reserve %d want 900", u.Balance)
		}
	})
	t.Run("LLM wallet holds", testLLMWalletHolds)
	t.Run("batched durable refund worker and fairness", func(t *testing.T) {
		testBatchedDurableRefundWorker(t, engine)
	})
}

func testBatchedDurableRefundWorker(t *testing.T, engine *xorm.Engine) {
	ctx := context.Background()
	exec := func(sql string, args ...interface{}) {
		t.Helper()
		if _, err := engine.Exec(append([]interface{}{sql}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	queryInt := func(sql string, args ...interface{}) int64 {
		t.Helper()
		var n int64
		if err := engine.DB().QueryRowContext(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("batch drains valid jobs while isolating poison and over-refund rows", func(t *testing.T) {
		const uid int64 = 7901
		if _, err := engine.Insert(&model.User{ID: uid, Username: "batch-u79", PasswordHash: "test", Balance: 5000, RewardBalance: 100, IsActive: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Insert(&model.BillingQuotaLease{UserID: uid, ReservedCredits: 250, RemainingCredits: 250, Status: "active", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-time.Minute)
		var expectedRefund int64
		for i := 0; i < 20; i++ {
			corr := fmt.Sprintf("batch-ok-%d", i)
			hold := int64(1000 + i*10)
			ref := int64(800 + i*5)
			expectedRefund += ref
			if _, err := engine.Insert(&model.BillingTransaction{
				UserID: uid, ChannelID: 281, APIKeyID: 128, PoolKeyID: 235, CorrID: corr, Type: "hold", Credits: hold, Cost: hold / 2, Metrics: model.JSON{},
			}); err != nil {
				t.Fatal(err)
			}
			// Give first 5 requests invite_rebates with 300 reward_credits each.
			if i < 5 {
				if _, err := engine.Insert(&model.InviteRebate{
					UserID: uid, CorrID: corr, InviterID: 99, Ratio: 0.1,
					GeneralCredits: hold, RewardCredits: 300, EligibleCredits: hold - 300, Pending: true,
				}); err != nil {
					t.Fatal(err)
				}
			}
			key := fmt.Sprintf("batch-dedupe-%d", i)
			if _, err := engine.Insert(&model.BillingRefundJob{
				UserID: uid, ChannelID: 281, APIKeyID: 128, PoolKeyID: 235, CorrID: corr,
				Credits: ref, Cost: ref / 2, Status: "pending_db", NextRunAt: past, DedupeKey: key,
				Metrics: model.JSON{"refund_mode": durableRefundMode, "refund_dedupe_key": key, "routing_key": "gpt-6.3-astra"},
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Add a poison over-refund job (like #82112) and a recovery mismatch job for the SAME user.
		if _, err := engine.Insert(&model.BillingRefundJob{
			UserID: uid, ChannelID: 281, CorrID: "poison-over", Credits: 500, Status: "pending_db", NextRunAt: past, DedupeKey: "poison-over-key",
			Metrics: model.JSON{"refund_mode": durableRefundMode, "refund_dedupe_key": "poison-over-key"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Insert(&model.BillingTransaction{
			UserID: uid, CorrID: "same-corr-multi", Type: "hold", Credits: 500, Metrics: model.JSON{},
		}); err != nil {
			t.Fatal(err)
		}
		// Two refunds for the same corr_id in the same batch: first 400 succeeds, second 200 exceeds remaining 100.
		if _, err := engine.Insert(&model.BillingRefundJob{
			UserID: uid, CorrID: "same-corr-multi", Credits: 400, Status: "pending_db", NextRunAt: past, DedupeKey: "same-corr-1",
			Metrics: model.JSON{"refund_mode": durableRefundMode, "refund_dedupe_key": "same-corr-1"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Insert(&model.BillingRefundJob{
			UserID: uid, CorrID: "same-corr-multi", Credits: 200, Status: "pending_db", NextRunAt: past, DedupeKey: "same-corr-2",
			Metrics: model.JSON{"refund_mode": durableRefundMode, "refund_dedupe_key": "same-corr-2"},
		}); err != nil {
			t.Fatal(err)
		}
		expectedRefund += 400

		n, err := ProcessBillingRefundJobs(ctx, 100)
		if err != nil {
			t.Fatalf("ProcessBillingRefundJobs err=%v", err)
		}
		if n < 23 {
			t.Fatalf("processed=%d want >=23", n)
		}
		if got := queryInt("SELECT balance FROM users WHERE id=$1", uid); got != 5000+expectedRefund {
			t.Fatalf("balance=%d want %d", got, 5000+expectedRefund)
		}
		if got := queryInt("SELECT count(*) FROM billing_transactions WHERE user_id=$1 AND type='refund'", uid); got != 21 {
			t.Fatalf("refund tx count=%d want 21", got)
		}
		if got := queryInt("SELECT count(*) FROM billing_refund_jobs WHERE user_id=$1 AND status='done'", uid); got != 21 {
			t.Fatalf("done jobs=%d want 21", got)
		}
		if got := queryInt("SELECT count(*) FROM billing_refund_jobs WHERE user_id=$1 AND status='pending_db' AND attempts=1 AND last_error LIKE '%exceeds remaining charge%'", uid); got != 2 {
			t.Fatalf("isolated poison jobs=%d want 2", got)
		}
		// Verify balance_after ends at final balance + active lease (250).
		if got := queryInt("SELECT max(balance_after) FROM billing_transactions WHERE user_id=$1 AND type='refund'", uid); got != 5000+expectedRefund+250 {
			t.Fatalf("max balance_after=%d want %d", got, 5000+expectedRefund+250)
		}
		// Verify reward_balance return on first 5 tracked requests:
		// For i=0..4: hold=1000+10i, paid=hold-300=700+10i, ref=800+5i -> rewardReturn = ref - paid = 100 - 5i -> sum = 100+95+90+85+80 = 450.
		if got := queryInt("SELECT reward_balance FROM users WHERE id=$1", uid); got != 100+450 {
			t.Fatalf("reward_balance=%d want %d", got, 100+450)
		}
	})

	t.Run("fair claiming prevents heavy user from starving small user", func(t *testing.T) {
		const heavyUID, lightUID int64 = 7902, 7903
		for _, uid := range []int64{heavyUID, lightUID} {
			if _, err := engine.Insert(&model.User{ID: uid, Username: fmt.Sprintf("fair-%d", uid), PasswordHash: "test", Balance: 1000, IsActive: true}); err != nil {
				t.Fatal(err)
			}
		}
		past := time.Now().Add(-2 * time.Minute)
		for i := 0; i < 80; i++ {
			corr := fmt.Sprintf("heavy-%d", i)
			if _, err := engine.Insert(&model.BillingTransaction{UserID: heavyUID, CorrID: corr, Type: "hold", Credits: 100, Metrics: model.JSON{}}); err != nil {
				t.Fatal(err)
			}
			key := fmt.Sprintf("heavy-k-%d", i)
			if _, err := engine.Insert(&model.BillingRefundJob{
				UserID: heavyUID, CorrID: corr, Credits: 50, Status: "pending_db", NextRunAt: past, DedupeKey: key,
				Metrics: model.JSON{"refund_mode": durableRefundMode, "refund_dedupe_key": key},
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Light user's jobs have HIGHER IDs (inserted after heavy user's 80 jobs).
		for i := 0; i < 5; i++ {
			corr := fmt.Sprintf("light-%d", i)
			if _, err := engine.Insert(&model.BillingTransaction{UserID: lightUID, CorrID: corr, Type: "hold", Credits: 100, Metrics: model.JSON{}}); err != nil {
				t.Fatal(err)
			}
			key := fmt.Sprintf("light-k-%d", i)
			if _, err := engine.Insert(&model.BillingRefundJob{
				UserID: lightUID, CorrID: corr, Credits: 50, Status: "pending_db", NextRunAt: past, DedupeKey: key,
				Metrics: model.JSON{"refund_mode": durableRefundMode, "refund_dedupe_key": key},
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Clear any prior test users' pending jobs so the limit=30 fairness budget applies solely to heavyUID and lightUID.
		exec("DELETE FROM billing_refund_jobs WHERE status <> 'done' AND user_id NOT IN ($1, $2)", heavyUID, lightUID)
		// A single limit=30 pass must still finish ALL 5 light user jobs instead of getting blocked by heavy user's 80 older IDs.
		n, err := ProcessBillingRefundJobs(ctx, 30)
		if err != nil {
			t.Fatalf("ProcessBillingRefundJobs err=%v", err)
		}
		if n != 30 {
			t.Fatalf("processed=%d want 30", n)
		}
		if got := queryInt("SELECT balance FROM users WHERE id=$1", lightUID); got != 1000+5*50 {
			t.Fatalf("light user balance=%d want %d (starved by heavy user)", got, 1000+5*50)
		}
		if got := queryInt("SELECT count(*) FROM billing_refund_jobs WHERE user_id=$1 AND status='done'", heavyUID); got != 25 {
			t.Fatalf("heavy user done=%d want 25", got)
		}
		// Drain the rest.
		if _, err := ProcessBillingRefundJobs(ctx, 100); err != nil {
			t.Fatal(err)
		}
		if got := queryInt("SELECT balance FROM users WHERE id=$1", heavyUID); got != 1000+80*50 {
			t.Fatalf("heavy user final balance=%d want %d", got, 1000+80*50)
		}
	})

	t.Run("concurrent RefundTx burst for same user settles accurately without deadlock", func(t *testing.T) {
		const uid int64 = 7904
		if _, err := engine.Insert(&model.User{ID: uid, Username: "burst-79", PasswordHash: "test", Balance: 10000, IsActive: true}); err != nil {
			t.Fatal(err)
		}
		const totalReqs = 32
		for i := 0; i < totalReqs; i++ {
			corr := fmt.Sprintf("burst-corr-%d", i)
			if _, err := engine.Insert(&model.BillingTransaction{UserID: uid, ChannelID: 281, APIKeyID: 128, PoolKeyID: 235, CorrID: corr, Type: "hold", Credits: 500, Cost: 200, Metrics: model.JSON{}}); err != nil {
				t.Fatal(err)
			}
		}
		start := make(chan struct{})
		errs := make(chan error, totalReqs)
		for i := 0; i < totalReqs; i++ {
			go func(idx int) {
				<-start
				errs <- RefundTx(ctx, uid, 281, 128, 235, fmt.Sprintf("burst-corr-%d", idx), 450, 180, 0, model.JSON{"actual_cost": 50})
			}(i)
		}
		close(start)
		for i := 0; i < totalReqs; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("RefundTx burst error: %v", err)
			}
		}
		// Drain any deferred pending_db jobs from the burst.
		exec("UPDATE billing_refund_jobs SET next_run_at = NOW() - INTERVAL '1 second' WHERE user_id = $1 AND status = 'pending_db'", uid)
		if _, err := ProcessBillingRefundJobs(ctx, 100); err != nil {
			t.Fatal(err)
		}
		if got := queryInt("SELECT balance FROM users WHERE id=$1", uid); got != 10000+totalReqs*450 {
			t.Fatalf("burst final balance=%d want %d", got, 10000+totalReqs*450)
		}
		if got := queryInt("SELECT count(*) FROM billing_transactions WHERE user_id=$1 AND type='refund'", uid); got != totalReqs {
			t.Fatalf("burst refund tx count=%d want %d", got, totalReqs)
		}
		if got := queryInt("SELECT count(*) FROM billing_refund_jobs WHERE user_id=$1 AND status<>'done'", uid); got != 0 {
			t.Fatalf("burst open jobs=%d want 0", got)
		}
	})
}
