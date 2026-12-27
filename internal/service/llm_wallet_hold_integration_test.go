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
	t.Run("limited keys model credits and existing leases are preserved", func(t *testing.T) {
		tx := seed(t, 102)
		exec(t, "UPDATE api_keys SET credit_limit=10 WHERE id=102")
		requireHold(t, tx, false)
		exec(t, "UPDATE api_keys SET credit_limit=0 WHERE id=102")
		_, err := db.Engine.Insert(&model.UserModelCredit{UserID: 102, ModelName: route, Credits: 3})
		must(t, err)
		requireHold(t, tx, false)
		exec(t, "UPDATE user_model_credits SET credits=0 WHERE user_id=102")
		_, err = db.Engine.Insert(&model.BillingQuotaLease{UserID: 102, ReservedCredits: 50, RemainingCredits: 50, Status: "active", ExpiresAt: time.Now().Add(time.Hour)})
		must(t, err)
		requireHold(t, tx, false)
		if number(t, "SELECT balance FROM users WHERE id=102") != 1000 || number(t, "SELECT count(*) FROM billing_transactions WHERE user_id=102") != 0 {
			t.Fatal("fallback modified funds")
		}
	})
	t.Run("small lease neither blocks nor funds a wallet hold", func(t *testing.T) {
		tx := seed(t, 615)
		tx.Credits = 40000
		exec(t, "UPDATE users SET balance=50000 WHERE id=615")
		for _, amount := range []int64{16000, 10169, 13831} {
			_, err := db.Engine.Insert(&model.BillingQuotaLease{UserID: 615, ReservedCredits: amount, RemainingCredits: amount, Status: "active", ExpiresAt: time.Now().Add(time.Hour)})
			must(t, err)
		}
		requireHold(t, tx, false) // multiple leases cover the exact amount
		exec(t, "UPDATE billing_quota_leases SET expires_at=now()-interval '1 minute' WHERE user_id=615 AND remaining_credits=13831")
		expires := number(t, "SELECT sum(extract(epoch from expires_at))::bigint FROM billing_quota_leases WHERE user_id=615")
		requireHold(t, tx, true)
		tx.CorrID = "combined-only"
		tx.Credits = 30000
		requireHold(t, tx, false) // wallet alone can no longer pay
		if number(t, "SELECT balance FROM users WHERE id=615") != 10000 ||
			number(t, "SELECT balance_after FROM billing_transactions WHERE user_id=615") != 36169 ||
			number(t, "SELECT sum(remaining_credits) FROM billing_quota_leases WHERE user_id=615") != 40000 ||
			number(t, "SELECT sum(extract(epoch from expires_at))::bigint FROM billing_quota_leases WHERE user_id=615") != expires {
			t.Fatal("wallet debit changed lease funds, expiry or ledger balance")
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
