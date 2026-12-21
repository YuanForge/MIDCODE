package billing

import (
	"context"
	"os"
	"testing"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/db"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"xorm.io/xorm"
)

func TestQuotaFastPathPostgres(t *testing.T) {
	dsn := os.Getenv("FANAPI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FANAPI_TEST_DATABASE_URL is not set")
	}
	e, err := xorm.NewEngine("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.SetMaxOpenConns(1)
	e.SetMaxIdleConns(1)
	prev, client := db.Engine, cache.Client
	server := miniredis.RunT(t)
	cache.Client = redis.NewClient(&redis.Options{Addr: server.Addr()})
	db.Engine = e
	defer func() { cache.Client.Close(); cache.Client = client; db.Engine = prev }()
	_, err = e.Exec(`CREATE TEMP TABLE users(id bigint,balance bigint);
 CREATE TEMP TABLE billing_quota_leases(id bigint,user_id bigint,status text,remaining_credits bigint,expires_at timestamp,updated_at timestamp);
 INSERT INTO users VALUES (7,100);
 INSERT INTO billing_quota_leases VALUES (1,7,'active',55,now()+interval '1 day',now())`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	server.Set(quotaKey(7), "37")
	server.Set(quotaVersionKey(7), quotaCacheVersion)
	if n, err := quotaRemaining(ctx, 7); err != nil || n != 37 {
		t.Fatalf("cached %d %v", n, err)
	}
	server.Set(quotaVersionKey(7), "old")
	if n, err := quotaRemaining(ctx, 7); err != nil || n != 55 {
		t.Fatalf("restored %d %v", n, err)
	}
	reclaim := func(count int, amount int64) {
		t.Helper()
		if n, credits, err := ReclaimExpiredQuotaLeasesForUser(ctx, 7); err != nil || n != count || credits != amount {
			t.Fatalf("reclaim %d %d %v", n, credits, err)
		}
	}
	reclaim(0, 0)
	if _, err = e.Exec("INSERT INTO billing_quota_leases VALUES (2,7,'active',23,?,now())", time.Now().Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	reclaim(1, 23)
	reclaim(0, 0)
	var balance int64
	if err = e.DB().QueryRowContext(ctx, "SELECT balance FROM users WHERE id=7").Scan(&balance); err != nil || balance != 123 {
		t.Fatalf("balance %d %v", balance, err)
	}
}
