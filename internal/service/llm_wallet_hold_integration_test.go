package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// Uses the isolated schema in TestDurableRefundPostgres, including the same
// refund jobs, rebate attribution, and unique constraints as normal holds.
func testLLMWalletHolds(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	old := cache.Client
	cache.Client = redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	defer func() { cache.Client.Close(); cache.Client = old }()
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(t *testing.T, q string, args ...any) {
		t.Helper()
		_, err := db.Engine.Exec(append([]any{q}, args...)...)
		must(t, err)
	}
	number := func(t *testing.T, q string, args ...any) int64 {
		t.Helper()
		var n int64
		must(t, db.Engine.DB().QueryRowContext(ctx, q, args...).Scan(&n))
		return n
	}
	must(t, db.Engine.Sync2(new(model.APIKey)))
	exec(t, "INSERT INTO system_settings (key, value) VALUES ('default_rebate_ratio','0.12') ON CONFLICT (key) DO UPDATE SET value = excluded.value")
	seed := func(t *testing.T, id int64) model.BillingTransaction {
		t.Helper()
		inviter := int64(7000)
		_, err := db.Engine.Insert(&model.User{ID: id, Username: fmt.Sprint("wallet-", id), PasswordHash: "test", Balance: 1000, IsActive: true, InviterID: &inviter})
		must(t, err)
		_, err = db.Engine.Insert(&model.APIKey{ID: id, UserID: id, Name: "wallet", KeyHash: fmt.Sprint("wallet-test-", id), IsActive: true})
		must(t, err)
		return model.BillingTransaction{UserID: id, APIKeyID: id, ChannelID: 20, PoolKeyID: 42, CorrID: fmt.Sprint("wallet-", id), Type: "hold", Credits: 25, Cost: 12, Metrics: model.JSON{"output_hold": 5, "input_hold": 20}}
	}
	const route = "wallet-test"
	requireHold := func(t *testing.T, tx model.BillingTransaction, want bool) {
		t.Helper()
		got, err := TryLLMWalletHold(ctx, tx, route)
		must(t, err)
		if got != want {
			t.Fatalf("user %d hold applied=%t want %t", tx.UserID, got, want)
		}
	}
	t.Run("ledger reward job and durable refund", func(t *testing.T) {
		tx := seed(t, 101)
		exec(t, "UPDATE users SET reward_balance=10 WHERE id=101")
		requireHold(t, tx, true)
		if number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=101 AND type='hold' AND api_key_id=101 AND balance_after=975 AND credits=25 AND cost=12 AND metrics->>'billing_dedupe_key' <> '' AND metrics->>'input_hold'='20'") != 1 ||
			number(t, "SELECT count(*) FROM invite_rebates WHERE user_id=101 AND inviter_id=7000 AND ratio=0.12 AND general_credits=25 AND reward_credits=10 AND eligible_credits=15 AND pending") != 1 ||
			number(t, "SELECT count(*) FROM billing_post_billing_jobs WHERE user_id=101 AND pool_key_id=42 AND credits=0 AND cost=12 AND rebate_done AND NOT vendor_done") != 1 {
			t.Fatal("ledger, reward attribution or vendor job mismatch")
		}
		for i := 0; i < 2; i++ {
			must(t, RefundTx(ctx, 101, 20, 101, 42, tx.CorrID, 25, 12, 0, model.JSON{}))
		}
		if number(t, "SELECT count(*) FROM users WHERE id=101 AND balance=1000 AND reward_balance=10") != 1 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=101 AND type='refund'") != 1 {
			t.Fatal("refund did not restore the original wallet exactly once")
		}
	})
	t.Run("limited keys and model credits take precedence even with leases", func(t *testing.T) {
		tx := seed(t, 102)
		_, err := db.Engine.Insert(&model.BillingQuotaLease{UserID: 102, ReservedCredits: 50, RemainingCredits: 50, Status: "active", ExpiresAt: time.Now().Add(time.Hour)})
		must(t, err)
		exec(t, "UPDATE api_keys SET credit_limit=10 WHERE id=102")
		requireHold(t, tx, false)
		exec(t, "UPDATE api_keys SET credit_limit=0 WHERE id=102")
		_, err = db.Engine.Insert(&model.UserModelCredit{UserID: 102, ModelName: route, Credits: 3})
		must(t, err)
		requireHold(t, tx, false)
		if number(t, "SELECT balance FROM users WHERE id=102") != 1000 || number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=102") != 0 {
			t.Fatal("fallback modified funds")
		}
		exec(t, "UPDATE user_model_credits SET credits=0 WHERE user_id=102")
		requireHold(t, tx, true)
		if number(t, "SELECT balance_after FROM billing_transactions WHERE user_id=102") != 1025 ||
			number(t, "SELECT remaining_credits FROM billing_quota_leases WHERE user_id=102") != 50 {
			t.Fatal("wallet did not preserve the larger lease")
		}
	})
	t.Run("active leases neither block nor fund a wallet hold", func(t *testing.T) {
		tx := seed(t, 615)
		tx.Credits = 40000
		exec(t, "UPDATE users SET balance=90000 WHERE id=615")
		for _, amount := range []int64{16000, 10169, 13831} {
			_, err := db.Engine.Insert(&model.BillingQuotaLease{UserID: 615, ReservedCredits: amount, RemainingCredits: amount, Status: "active", ExpiresAt: time.Now().Add(time.Hour)})
			must(t, err)
		}
		requireHold(t, tx, true) // multiple leases cover the exact amount
		if number(t, "SELECT balance_after FROM billing_transactions WHERE user_id=615") != 90000 {
			t.Fatal("active leases missing from ledger balance")
		}
		exec(t, "UPDATE billing_quota_leases SET expires_at=now()-interval '1 minute' WHERE user_id=615 AND remaining_credits=13831")
		tx.CorrID = "small-remainder"
		expires := number(t, "SELECT sum(extract(epoch from expires_at))::bigint FROM billing_quota_leases WHERE user_id=615")
		requireHold(t, tx, true)
		tx.CorrID = "combined-only"
		tx.Credits = 30000
		requireHold(t, tx, false) // wallet alone can no longer pay
		if number(t, "SELECT balance FROM users WHERE id=615") != 10000 ||
			number(t, "SELECT balance_after FROM billing_transactions WHERE user_id=615 AND corr_id='small-remainder'") != 36169 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=615") != 2 ||
			number(t, "SELECT sum(remaining_credits) FROM billing_quota_leases WHERE user_id=615") != 40000 ||
			number(t, "SELECT sum(extract(epoch from expires_at))::bigint FROM billing_quota_leases WHERE user_id=615") != expires {
			t.Fatal("wallet debit changed lease funds, expiry or ledger balance")
		}
	})
	t.Run("in-flight quota debit cannot divert wallet requests", func(t *testing.T) {
		tx := seed(t, 108)
		exec(t, "UPDATE users SET balance=2000000 WHERE id=108")
		// Pause the old path between the Redis debit and its ledger write.
		const reserved = 60000
		must(t, billing.Charge(ctx, tx.UserID, reserved))
		expires := number(t, "SELECT extract(epoch FROM expires_at)::bigint FROM billing_quota_leases WHERE user_id=108")
		start := make(chan struct{})
		done := make(chan error, 24)
		var spent int64
		for i := range cap(done) {
			req := tx
			req.CorrID = fmt.Sprintf("in-flight-%d", i)
			req.Credits = []int64{8084, 26245, 40000}[i%3]
			spent += req.Credits
			go func() {
				<-start
				ok, err := TryLLMWalletHold(ctx, req, route)
				if err == nil && !ok {
					err = fmt.Errorf("hold %d entered quota path", req.Credits)
				}
				done <- err
			}()
		}
		close(start)
		for range cap(done) {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if number(t, "SELECT remaining_credits FROM billing_quota_leases WHERE user_id=108") != reserved ||
			number(t, "SELECT extract(epoch FROM expires_at)::bigint FROM billing_quota_leases WHERE user_id=108") != expires ||
			cache.Client.Get(ctx, "billing:quota:108").Val() != "0" {
			t.Fatal("wallet requests interfered with pending quota")
		}
		must(t, WriteTx(ctx, tx.UserID, tx.ChannelID, tx.APIKeyID, tx.PoolKeyID, tx.CorrID, "hold", reserved, tx.Cost, 0, nil))
		if number(t, "SELECT remaining_credits FROM billing_quota_leases WHERE user_id=108") != 0 ||
			number(t, "SELECT balance FROM users WHERE id=108") != 2000000-reserved-spent ||
			number(t, "SELECT sum(credits) FROM billing_transactions WHERE user_id=108") != reserved+spent {
			t.Fatal("pending quota and wallet ledger did not reconcile")
		}
	})
	requireSingleSettle := func(t *testing.T, tx model.BillingTransaction, held int64) {
		t.Helper()
		start := make(chan struct{})
		done := make(chan error, 16)
		for range cap(done) {
			go func() {
				<-start
				ok, err := TryLLMWalletSettle(ctx, tx, route, held)
				if !ok && err == nil {
					err = errors.New("settlement fell back to quota")
				}
				done <- err
			}()
		}
		close(start)
		var accepted int
		for range cap(done) {
			if err := <-done; err == nil {
				accepted++
			} else if !errors.Is(err, ErrDuplicateBillingTransaction) {
				t.Error(err)
			}
		}
		if accepted != 1 {
			t.Fatalf("settlement applied %d times", accepted)
		}
	}
	t.Run("wallet settlement is atomic even on concurrent replay", func(t *testing.T) {
		tx := seed(t, 109)
		exec(t, "UPDATE users SET reward_balance=30 WHERE id=109")
		requireHold(t, tx, true)
		exec(t, "UPDATE users SET rebate_ratio=0.5 WHERE id=109")
		exec(t, "UPDATE invite_rebates SET pending=false,paid_credits=1 WHERE user_id=109")
		tx.Type, tx.Credits, tx.Cost = "settle", 20, 8
		tx.Metrics = model.JSON{"held": 25, "actual_cost": 45}
		requireSingleSettle(t, tx, 25)
		if number(t, "SELECT count(*) FROM users WHERE id=109 AND balance=955 AND reward_balance=0") != 1 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=109 AND type='settle' AND credits=20 AND cost=8 AND balance_after=955 AND metrics->>'atomic_wallet'='true'") != 1 ||
			number(t, "SELECT count(DISTINCT metrics->>'billing_dedupe_key') FROM billing_transactions WHERE user_id=109") != 2 ||
			number(t, "SELECT count(*) FROM billing_quota_leases WHERE user_id=109") != 0 ||
			number(t, "SELECT count(*) FROM invite_rebates WHERE user_id=109 AND ratio=0.12 AND general_credits=45 AND reward_credits=30 AND eligible_credits=15 AND paid_credits=1 AND pending") != 1 ||
			number(t, "SELECT sum(cost) FROM billing_post_billing_jobs WHERE user_id=109 AND rebate_done") != 20 {
			t.Fatal("settlement, reward attribution or vendor job mismatch")
		}
		for range 2 {
			must(t, RefundTx(ctx, 109, 20, 109, 42, tx.CorrID, 45, 20, 0, model.JSON{}))
		}
		if number(t, "SELECT count(*) FROM users WHERE id=109 AND balance=1000 AND reward_balance=30") != 1 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=109 AND type='refund'") != 1 {
			t.Fatal("full refund after settlement was not exact")
		}
	})
	t.Run("settlement rechecks eligibility and rolls back failures", func(t *testing.T) {
		tx := seed(t, 110)
		requireHold(t, tx, true)
		tx.Type, tx.Credits, tx.Cost = "settle", 15, 4
		check := func(held int64, wantErr bool) {
			t.Helper()
			if ok, err := TryLLMWalletSettle(ctx, tx, route, held); ok || (err != nil) != wantErr {
				t.Fatalf("settle applied=%t err=%v wantErr=%t", ok, err, wantErr)
			}
		}
		check(26, true)
		exec(t, "UPDATE api_keys SET credit_limit=100 WHERE id=110")
		check(25, false)
		exec(t, "UPDATE api_keys SET credit_limit=0 WHERE id=110")
		_, err := db.Engine.Insert(&model.UserModelCredit{UserID: 110, ModelName: route, Credits: 15})
		must(t, err)
		check(25, false)
		exec(t, "UPDATE user_model_credits SET credits=0 WHERE user_id=110")
		tx.Credits = 1000
		check(25, false)
		tx.Credits = 15
		exec(t, "ALTER TABLE billing_post_billing_jobs ADD CONSTRAINT fail_settle_job CHECK(user_id<>110 OR cost<>4)")
		defer exec(t, "ALTER TABLE billing_post_billing_jobs DROP CONSTRAINT fail_settle_job")
		check(25, true)
		if number(t, "SELECT balance FROM users WHERE id=110") != 975 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=110") != 1 ||
			number(t, "SELECT general_credits FROM invite_rebates WHERE user_id=110") != 25 {
			t.Fatal("rejected settlement modified accounting")
		}
		must(t, RefundTx(ctx, 110, 20, 110, 42, tx.CorrID, 25, 12, 0, model.JSON{}))
		tx.Cost = 0
		check(25, true) // previously refunded hold
		exec(t, "UPDATE api_keys SET credit_limit=100 WHERE id=110")
		check(25, true) // a changed key must not allow a second charge via quota
	})
	t.Run("last wallet credits cannot be settled twice or diverted to quota", func(t *testing.T) {
		tx := seed(t, 111)
		requireHold(t, tx, true)
		tx.Type, tx.Credits = "settle", 975
		requireSingleSettle(t, tx, 25)
		if number(t, "SELECT balance FROM users WHERE id=111") != 0 ||
			number(t, "SELECT sum(credits) FROM billing_transactions WHERE user_id=111") != 1000 {
			t.Fatal("last wallet credits did not reconcile")
		}
	})
	t.Run("64 concurrent requests cannot spend more than 1000 with a residual lease", func(t *testing.T) {
		tx := seed(t, 103)
		_, err := db.Engine.Insert(&model.BillingQuotaLease{UserID: 103, ReservedCredits: 1, RemainingCredits: 1, Status: "active", ExpiresAt: time.Now().Add(time.Hour)})
		must(t, err)
		exec(t, "UPDATE users SET reward_balance=255 WHERE id=103")
		start := make(chan struct{})
		type result struct {
			ok  bool
			err error
		}
		done := make(chan result, 64)
		for i := 0; i < 64; i++ {
			go func(r model.BillingTransaction) {
				r.CorrID = fmt.Sprintf("concurrent-%d", i)
				<-start
				ok, err := TryLLMWalletHold(ctx, r, route)
				done <- result{ok, err}
			}(tx)
		}
		close(start)
		accepted := 0
		for i := 0; i < 64; i++ {
			r := <-done
			if r.err != nil {
				t.Error(r.err)
			}
			if r.ok {
				accepted++
			}
		}
		if accepted != 40 || number(t, "SELECT balance FROM users WHERE id=103") != 0 ||
			number(t, "SELECT remaining_credits FROM billing_quota_leases WHERE user_id=103") != 1 ||
			number(t, "SELECT count(DISTINCT balance_after) FROM billing_transactions WHERE user_id=103") != 40 ||
			number(t, "SELECT sum(reward_credits) FROM invite_rebates WHERE user_id=103") != 255 ||
			number(t, "SELECT count(*) FROM billing_post_billing_jobs WHERE user_id=103") != 40 {
			t.Fatalf("inconsistent concurrent holds, accepted=%d", accepted)
		}
	})
	t.Run("duplicate cannot create a second hold", func(t *testing.T) {
		tx := seed(t, 104)
		requireHold(t, tx, true)
		if ok, err := TryLLMWalletHold(ctx, tx, route); ok || !errors.Is(err, ErrDuplicateBillingTransaction) {
			t.Fatalf("duplicate hold applied=%t err=%v", ok, err)
		}
		if number(t, "SELECT balance FROM users WHERE id=104") != 975 || number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=104") != 1 {
			t.Fatal("duplicate changed balance")
		}
	})
	t.Run("vendor insert failure rolls back both paths", func(t *testing.T) {
		tx := seed(t, 105)
		exec(t, "ALTER TABLE billing_post_billing_jobs ADD CONSTRAINT fail_wallet_job CHECK(user_id<>105)")
		defer exec(t, "ALTER TABLE billing_post_billing_jobs DROP CONSTRAINT fail_wallet_job")
		if ok, err := TryLLMWalletHold(ctx, tx, route); err == nil || ok {
			t.Fatal("failed vendor job accepted")
		}
		if number(t, "SELECT balance FROM users WHERE id=105") != 1000 || number(t, "SELECT count(*) FROM invite_rebates WHERE user_id=105") != 0 {
			t.Fatal("wallet not rolled back")
		}
		must(t, billing.Charge(ctx, 105, tx.Credits))
		if err := WriteTx(ctx, 105, 20, 105, 42, tx.CorrID, "hold", tx.Credits, tx.Cost, 0, tx.Metrics); err == nil {
			t.Fatal("legacy hold accepted")
		}
		bal, err := billing.GetBalance(ctx, 105)
		must(t, err)
		if bal != 1000 || number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=105") != 0 {
			t.Fatalf("legacy rollback balance=%d", bal)
		}
	})
	t.Run("switch channel after refund", func(t *testing.T) {
		tx := seed(t, 106)
		requireHold(t, tx, true)
		must(t, RefundTx(ctx, 106, 20, 106, 42, tx.CorrID, tx.Credits, tx.Cost, 0, model.JSON{"reason": "channel_retry"}))
		tx.CorrID += "-retry"
		tx.ChannelID++
		tx.PoolKeyID = 0
		requireHold(t, tx, true)
		if number(t, "SELECT balance FROM users WHERE id=106") != 975 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=106 AND type='hold'") != 2 ||
			number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=106 AND type='refund'") != 1 {
			t.Fatal("channel retry left an extra charge")
		}
	})
	t.Run("wallet and leases share the same funds during rollout", func(t *testing.T) {
		tx := seed(t, 107)
		start := make(chan struct{})
		results := make(chan error, 16)
		for i := range 16 {
			go func(r model.BillingTransaction) {
				<-start
				r.CorrID = fmt.Sprintf("mixed-%d", i)
				if i%2 == 0 {
					applied, err := TryLLMWalletHold(ctx, r, route)
					if err != nil || applied {
						results <- err
						return
					}
				}
				if err := billing.Charge(ctx, r.UserID, r.Credits); err != nil {
					results <- err
					return
				}
				results <- WriteTx(ctx, r.UserID, r.ChannelID, r.APIKeyID, r.PoolKeyID, r.CorrID, "hold", r.Credits, r.Cost, 0, nil)
			}(tx)
		}
		close(start)
		for range 16 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		balance, err := billing.GetBalance(ctx, tx.UserID)
		must(t, err)
		if balance != 600 || number(t, "SELECT sum(credits) FROM billing_transactions WHERE user_id=107") != 400 {
			t.Fatalf("mixed debit mismatch, balance=%d", balance)
		}
	})
}
