package handler

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestBotLeaderboardDay(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-16T16:01:00Z")
	for _, tc := range []struct{ input, want string }{
		{"", "2026-11-17"}, {"2026-11-16", "2026-11-16"}, {"2024-02-29", "2024-02-29"},
	} {
		start, end, err := botLeaderboardDay(tc.input, now)
		if err != nil || start.Format("2006-01-02") != tc.want || end.Sub(start) != 24*time.Hour || start.Format("15:04:05Z07:00") != "00:00:00+08:00" {
			t.Fatalf("%q: %v %v %v", tc.input, start, end, err)
		}
	}
	for _, raw := range []string{"2026-11-18", "2026-02-29", "2026-1-01", "2026-11-17T00:00:00Z", " 2026-11-17", "0000-01-01", "garbage"} {
		if _, _, err := botLeaderboardDay(raw, now); err == nil {
			t.Fatalf("accepted invalid date %q", raw)
		}
	}
}

func TestBotLeaderboardPeriod(t *testing.T) {
	for _, tc := range []struct{ instant, period, start, end string }{
		{"2026-12-31T15:59:59Z", "7d", "2026-12-24", "2026-12-31"},
		{"2026-12-31T16:00:00Z", "7d", "2026-12-25", "2027-01-01"},
		{"2026-12-31T16:00:00Z", "yesterday", "2026-12-31", "2027-01-01"},
		{"2024-02-29T16:00:00Z", "yesterday", "2024-02-29", "2024-03-01"},
	} {
		now, _ := time.Parse(time.RFC3339, tc.instant)
		start, end, err := botLeaderboardPeriod("", tc.period, now)
		if err != nil || start.Format(time.DateOnly) != tc.start || end.Format(time.DateOnly) != tc.end || end.After(now) {
			t.Fatal(tc, start, end, err)
		}
	}
}

func TestBotLeaderboardPostgres(t *testing.T) {
	e := newHandlerPostgresSchema(t)
	key := "bot_" + strings.Repeat("a", 64)
	_, err := e.DB().DB.Exec(`
		CREATE TABLE users(id bigint PRIMARY KEY, username text, role text, is_active bool);
		CREATE TABLE bot_api_keys(id bigint, key_hash text, created_by bigint, is_active bool, lottery bool);
		CREATE TABLE user_qq_bindings(user_id bigint, qq text, verified_at timestamptz, verified_group_id text);
		CREATE TABLE dashboard_credit_daily(user_id bigint, day date, credits bigint);
		INSERT INTO users SELECT i,'user'||i,'admin',true FROM generate_series(1,80) i;
		INSERT INTO user_qq_bindings VALUES(1,'12345',now(),'767281836');
		-- User 1 is eleventh every day but first over the entire week.
		INSERT INTO dashboard_credit_daily
		SELECT 1,(now() AT TIME ZONE 'Asia/Shanghai')::date-i,2000000 FROM generate_series(1,7) i;
		INSERT INTO dashboard_credit_daily
		SELECT 2+(i-1)*10+j,(now() AT TIME ZONE 'Asia/Shanghai')::date-i,3000000
		FROM generate_series(1,7) i, generate_series(0,9) j;
		INSERT INTO dashboard_credit_daily SELECT 72,(now() AT TIME ZONE 'Asia/Shanghai')::date-i,n
		FROM (VALUES(0,90000000),(1,2500000),(2,-3000000),(8,99000000)) v(i,n);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.DB().DB.Exec("INSERT INTO bot_api_keys VALUES(1,$1,1,true,false)", botKeyHash(key)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query       string
		code, count int
		first       int64
		amount      string
		partial     bool
	}{
		{"", 200, 1, 72, "90.000000", true},
		{"?period=yesterday", 200, 10, 2, "3.000000", false},
		{"?period=7d", 200, 10, 1, "14.000000", false},
		{"?date=2001-01-01", 200, 0, 0, "", false},
		{"?period=7d&date=2001-01-01", 400, 0, 0, "", false},
		{"?period=8d", 400, 0, 0, "", false},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/v1/bot/leaderboard/daily"+tc.query, nil)
		c.Request.Header.Set("Authorization", "Bearer "+key)
		BotDailyLeaderboard(c)
		if w.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.query, w.Code, w.Body.String())
		}
		if tc.code != 200 {
			continue
		}
		var result struct {
			Items   []botLeaderboardEntry
			Partial bool `json:"is_partial"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Items) != tc.count || result.Partial != tc.partial {
			t.Fatal(tc, err, w.Body.String())
		}
		if tc.count > 0 && (result.Items[0].UserID != tc.first || result.Items[0].ConsumedCNY != tc.amount) {
			t.Fatal(tc, result.Items)
		}
		if tc.query == "?period=7d" && (result.Items[0].QQ == nil || result.Items[1].UserID != 2) {
			t.Fatal(result.Items)
		}
	}
}

func TestBotLeaderboardRejectsOrdinaryCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, header := range []string{"Authorization", "X-API-Key"} {
		for _, key := range []string{"", "sk-ordinary", "eyJhbGciOiJIUzI1NiJ9.fake.jwt", "bot_short"} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/v1/bot/leaderboard/daily", nil)
			if header == "Authorization" {
				c.Request.Header.Set(header, "Bearer "+key)
			} else {
				c.Request.Header.Set(header, key)
			}
			BotDailyLeaderboard(c)
			if w.Code != 401 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(header, key, w.Code)
			}
		}
	}
}
