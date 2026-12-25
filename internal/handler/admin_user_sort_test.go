package handler

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"fanapi/internal/db"

	"github.com/gin-gonic/gin"
	"xorm.io/xorm"
)

func TestAdminUserOrder(t *testing.T) {
	for _, tc := range []struct{ field, direction, want string }{
		{"", "", "u.id DESC"},
		{"balance", "asc", "effective_balance ASC, u.id DESC"},
		{"created_at", "desc", "u.created_at DESC, u.id DESC"},
		{"balance", "asc, username", "effective_balance DESC, u.id DESC"},
		{"username", "asc", "u.id DESC"},
	} {
		if got := adminUserOrder(tc.field, tc.direction); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestListUsersSortPostgres(t *testing.T) {
	dsn := os.Getenv("FANAPI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	engine, err := xorm.NewEngine("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	engine.SetMaxOpenConns(1)
	previous := db.Engine
	db.Engine = engine
	defer func() { db.Engine = previous }()
	_, err = engine.Exec(`
CREATE TEMP TABLE users (id bigint PRIMARY KEY, username text, email text, role text, "group" text,
 vip_recharge_baseline bigint, balance bigint, is_active boolean, frozen_reason text,
 rebate_ratio numeric, created_at timestamp, inviter_id bigint);
CREATE TEMP TABLE billing_quota_leases (user_id bigint, remaining_credits bigint, status text, expires_at timestamp);
CREATE TEMP TABLE billing_transactions (user_id bigint, type text, credits bigint);
CREATE TEMP TABLE key_spend_ready (ready boolean);
INSERT INTO users (id,balance,created_at) VALUES
 (1,0,'2026-01-02'), (2,2000000,'2026-01-03'), (3,2000000,'2026-01-01'), (4,0,'2026-01-02');
INSERT INTO billing_quota_leases VALUES
 (1,3000000,'active',now()+interval '1 day'), (4,4000000,'active',now()-interval '1 day');`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		want  []int
		total int
	}{
		{"sort_by=balance&sort_order=desc&size=2", []int{1, 3}, 4},
		{"sort_by=balance&sort_order=desc&size=2&page=2", []int{2, 4}, 4},
		{"sort_by=balance&sort_order=asc&balance_min=1", []int{3, 2, 1}, 3},
		{"sort_by=created_at&sort_order=asc", []int{3, 4, 1, 2}, 4},
		{"sort_by=created_at&sort_order=desc", []int{2, 4, 1, 3}, 4},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/admin/users?"+tc.query, nil)
		ListUsers(c)
		var got struct {
			Users []struct{ ID int }
			Total int
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", tc.query, w.Code, w.Body.String())
		}
		var ids []int
		for _, user := range got.Users {
			ids = append(ids, user.ID)
		}
		if !slices.Equal(ids, tc.want) || got.Total != tc.total {
			t.Errorf("%+v: got %v, total %d", tc, ids, got.Total)
		}
	}
}
