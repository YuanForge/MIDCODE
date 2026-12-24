package handler

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestBotDateRangeAndMoney(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-16T16:00:00Z")
	start, yesterday, end := botDateRange(now)
	if start.Format(time.RFC3339) != "2026-11-10T00:00:00+08:00" || yesterday.Format("2006-01-02") != "2026-11-16" || end.Sub(start) != 7*24*time.Hour {
		t.Fatal(start, yesterday, end)
	}
	for n, want := range map[int64]string{0: "0.000000", 1: "0.000001", -1: "-0.000001", 1234567: "1.234567", -9223372036854775808: "-9223372036854.775808"} {
		if botCNY(n) != want {
			t.Fatal(n, botCNY(n))
		}
	}
}

func TestBotSpendPostgres(t *testing.T) {
	dsn := os.Getenv("FANAPI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	database, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := database.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("bot_spend_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	defer database.Exec("DROP SCHEMA " + schema + " CASCADE")
	exec("SET search_path TO " + schema)
	exec(`CREATE TABLE billing_transactions (
 id bigint PRIMARY KEY, user_id bigint, corr_id text, type text,
 credits bigint, cost bigint DEFAULT 0, created_at timestamp);
 INSERT INTO billing_transactions(id,user_id,corr_id,type,credits,created_at) VALUES
 (1,1,'old','hold',900,'2026-12-16 23:59:59'),
 (2,1,'old','refund',80,'2026-12-23'),
 (3,1,'start','charge',100,'2026-12-17'),
 (4,1,'cross','hold',200,'2026-12-22 23:59:59'),
 (5,1,'cross','settle',30,'2026-12-23'),
 (6,1,'open','hold',20,'2026-12-23'),
 (7,1,NULL,'refund',50,'2026-12-23 23:59:59.999999'),
 (8,1,'today','charge',120,'2026-12-24'),
 (9,1,'extra','recharge',999,'2026-12-23'),
 (10,2,'start','charge',500,'2026-12-23')`)
	start, yesterday, end := botDateRange(time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC))
	check := func(userID, wantWeek, wantDay int64) {
		t.Helper()
		week, day, err := botSpend(context.Background(), database, userID, start, yesterday, end)
		if err != nil || week != wantWeek || day != wantDay {
			t.Fatalf("user %d: got (%d, %d, %v), want (%d, %d)", userID, week, day, err, wantWeek, wantDay)
		}
	}
	check(1, 300, -30) // before rollup installation
	script, err := os.ReadFile("../../scripts/dashboard_credit_live.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(script))
	check(1, 300, -30)
	check(2, 500, 500)
	check(3, 0, 0)
	exec(`INSERT INTO billing_transactions(id,user_id,corr_id,type,credits,created_at)
 VALUES(11,1,'start','refund',40,'2026-12-25'),(12,1,'open','refund',10,'2026-12-24')`)
	check(1, 250, -40)
	exec("DELETE FROM dashboard_credit_initialized; ALTER TABLE dashboard_credit_base RENAME TO saved_base; CREATE TABLE dashboard_credit_base (LIKE saved_base)")
	check(1, 250, -40) // incomplete backfill must not return the delta alone
	exec("DROP TABLE dashboard_credit_base; ALTER TABLE saved_base RENAME TO dashboard_credit_base; INSERT INTO dashboard_credit_initialized VALUES(true); DROP TABLE billing_transactions")
	check(1, 250, -40) // ready path does not read the raw ledger
}

func TestBotRejectsOrdinaryKeysAndJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, key := range []string{"", "sk-ordinary", "eyJhbGciOiJIUzI1NiJ9.fake.jwt", "bot_short"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/v1/bot/users/3/financial-summary", nil)
		c.Request.Header.Set("Authorization", "Bearer "+key)
		BotUserFinancialSummary(c)
		if w.Code != 401 {
			t.Fatal(key, w.Code)
		}
	}
	for _, auth := range []string{"apikey", "jwt_with_key", ""} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("auth_type", auth)
		c.Set("user_id", int64(1))
		if botKeyAdmin(c) || w.Code != 403 {
			t.Fatal(auth)
		}
	}
}
