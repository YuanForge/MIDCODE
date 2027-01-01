package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/inputaudit"
	"github.com/gin-gonic/gin"
	"xorm.io/xorm"
)

func TestInputReviewAccess(t *testing.T) {
	for _, id := range []int64{0, 2, 99} {
		for _, fn := range []gin.HandlerFunc{AdminInputReviews, AdminInputDetail, AdminReviewDecision} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("user_id", id)
			c.Set("role", "admin")
			fn(c)
			if w.Code != 403 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatal(w.Code)
			}
		}
	}
}

func TestInputReviewAPIWithPostgres(t *testing.T) {
	dsn := os.Getenv("INPUT_AUDIT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	engine, err := xorm.NewEngine("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	old := db.Engine
	db.Engine = engine
	defer func() { db.Engine = old; engine.Close() }()
	conn := engine.DB().DB
	conn.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, e := conn.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	exec("CREATE TEMP TABLE users(id bigint primary key,username text);SET search_path=pg_temp;INSERT INTO users VALUES(8,'example');" + inputaudit.Schema)
	exec(`CREATE TEMP TABLE admin_audit_logs(id bigserial primary key,admin_id bigint,admin_email text,action text,resource_type text,resource_id bigint,summary text,detail jsonb,ip text,ua text,created_at timestamp);
 INSERT INTO user_input_texts(user_id,corr_id,input_text,truncated) VALUES(8,md5('demo')::uuid,'private sample 绕过验证',false)`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inputaudit.Start(ctx, conn)
	for n := 0; n < 100; n++ {
		var done bool
		if e := conn.QueryRow("select exists(select from input_review_runs where not failed)").Scan(&done); e != nil {
			t.Fatal(e)
		}
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	call := func(query string, detail bool, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("user_id", int64(1))
		c.Set("role", "admin")
		c.Request = httptest.NewRequest("GET", "/admin/input-reviews"+query, nil)
		if detail {
			c.Params = gin.Params{{Key: "corr", Value: "fe01ce2a7fbac8fafaed7c982a04e229"}, {Key: "part", Value: "0"}}
			AdminInputDetail(c)
		} else {
			AdminInputReviews(c)
		}
		if w.Code != code {
			t.Fatalf("code %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("?user_id=bad", false, 400)
	body := call("?user_id=8&status=flagged&category=bypass", false, 200)
	var response struct {
		Total       int
		Runs, Items []json.RawMessage
	}
	if json.Unmarshal([]byte(body), &response) != nil || response.Total != 1 || len(response.Items) != 1 || len(response.Runs) != 1 || strings.Contains(body, "private sample") {
		t.Fatal(body)
	}
	if !strings.Contains(call("", true, 200), "private sample") {
		t.Fatal("missing detail")
	}
	var n int
	if err := conn.QueryRow("SELECT count(*) FROM admin_audit_logs WHERE admin_id=1 AND resource_id=8 AND detail::text NOT LIKE '%private sample%'").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	save := func(payload string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("user_id", int64(1))
		c.Set("role", "admin")
		c.Params = gin.Params{{Key: "corr", Value: "fe01ce2a7fbac8fafaed7c982a04e229"}, {Key: "part", Value: "0"}}
		c.Request = httptest.NewRequest("PUT", "/admin/input-reviews", strings.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		AdminReviewDecision(c)
		if w.Code != want {
			t.Fatalf("decision status %d want %d: %s", w.Code, want, w.Body.String())
		}
	}
	if !strings.Contains(call("", true, 200), `"start":15`) {
		t.Fatal("missing match")
	}
	save(`{"decision":"invalid","revision":0}`, 400)
	save(`{"decision":"approved","revision":0,"note":"synthetic note"}`, 200)
	save(`{"decision":"violation","revision":0}`, 409)
	if !strings.Contains(call("", true, 200), "synthetic note") {
		t.Fatal("missing saved note")
	}
	if err := conn.QueryRow("SELECT count(*) FROM admin_audit_logs WHERE detail::text LIKE '%synthetic note%'").Scan(&n); err != nil || n != 0 {
		t.Fatal("leaked note")
	}
	if err := json.Unmarshal([]byte(call("?status=approved", false, 200)), &response); err != nil || response.Total != 1 {
		t.Fatal("approved filter")
	}
	if err := json.Unmarshal([]byte(call("?status=flagged", false, 200)), &response); err != nil || response.Total != 0 {
		t.Fatal("still pending")
	}
	save(`{"decision":"violation","revision":1}`, 200)
	save(`{"decision":"flagged","revision":2}`, 200)
	exec("UPDATE user_input_texts SET created_at=now()-interval '25 hours'")
	save(`{"decision":"violation","revision":3}`, 409)
	exec("UPDATE user_input_texts SET created_at=now()")
	exec("DROP TABLE admin_audit_logs")
	save(`{"decision":"approved","revision":3}`, 500)
	if err := conn.QueryRow("SELECT revision FROM input_review_results").Scan(&n); err != nil || n != 3 {
		t.Fatal("failed audit must roll back")
	}
	call("", true, 500)
	exec("UPDATE user_input_texts SET created_at=now()-interval '25 hours'")
	call("", true, 404)
}
