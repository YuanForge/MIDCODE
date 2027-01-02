package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/config"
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
	body := call("?user_id=8&status=pending&category=bypass", false, 200)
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
	checkQueue := func(filter string, wantTotal, wantVisible, wantOpen int) {
		t.Helper()
		var result struct {
			Total   int
			Summary struct{ Total, Flagged, Users int }
			Runs    []struct {
				Flagged int
				Users   int `json:"flagged_users"`
			}
			Items []json.RawMessage
		}
		if err := json.Unmarshal([]byte(call(filter, false, 200)), &result); err != nil || result.Total != wantTotal || len(result.Items) != wantTotal || result.Summary.Total != wantVisible || result.Summary.Flagged != wantOpen || result.Summary.Users != wantOpen || len(result.Runs) != 1 || result.Runs[0].Flagged != wantOpen || result.Runs[0].Users != wantOpen {
			t.Fatalf("%s unexpected queue %+v %v", filter, result, err)
		}
	}
	for _, state := range []string{"queued", "running", "retry", "failed"} {
		exec("UPDATE input_review_results SET ai_state='" + state + "'")
		checkQueue("?status=flagged", 0, 1, 0)
		save(`{"decision":"approved","revision":0}`, 409)
	}
	checkQueue("?status=failed", 1, 1, 0)
	exec(`UPDATE input_review_results SET ai_state='done',ai='{"risk":"low","code":"none","intent":"quote"}'`)
	checkQueue("", 0, 0, 0)
	checkQueue("?status=flagged&user_id=8&category=bypass", 0, 0, 0)
	call("", true, 404)
	save(`{"decision":"approved","revision":0}`, 409)
	exec(`UPDATE input_review_results SET codes='{}',ai_state='done',ai='{"risk":"high","code":"privacy","intent":"request","sampled":true,"start":15,"end":19}'`)
	checkQueue("?status=high&category=privacy", 1, 1, 0)
	checkQueue("?status=flagged", 0, 1, 0)
	if !strings.Contains(call("", true, 200), `"can_decide":true`) {
		t.Fatal("high risk override disabled")
	}
	save(`{"decision":"approved","revision":0}`, 200)
	checkQueue("?status=approved", 1, 1, 0)
	checkQueue("?status=high", 0, 1, 0)
	save(`{"decision":"violation","revision":0}`, 409)
	save(`{"decision":"violation","revision":1}`, 200)
	checkQueue("?status=violation", 1, 1, 0)
	save(`{"decision":"flagged","revision":2}`, 200)
	checkQueue("?status=high", 1, 1, 0)
	if !strings.Contains(call("", true, 200), `"codes":["privacy","ai"]`) {
		t.Fatal("missing AI evidence")
	}
	exec(`UPDATE input_review_results SET ai='{"risk":"high","code":"bypass","intent":"automation","start":15,"end":19}'`)
	checkQueue("?status=high", 0, 1, 1)
	checkQueue("?status=flagged", 1, 1, 1)
	detail := call("", true, 200)
	if !strings.Contains(detail, `"risk":"medium"`) || !strings.Contains(detail, `"intent":"unclear"`) || !strings.Contains(detail, `"can_decide":true`) {
		t.Fatal(detail)
	}
	var report struct {
		Runs []struct {
			High   int `json:"ai_high"`
			Medium int `json:"ai_medium"`
		}
	}
	if err := json.Unmarshal([]byte(call("", false, 200)), &report); err != nil || len(report.Runs) != 1 || report.Runs[0].High != 0 || report.Runs[0].Medium != 1 {
		t.Fatal("incorrect legacy counts")
	}
	save(`{"decision":"approved","revision":3}`, 200)
	checkQueue("?status=approved", 1, 1, 0)
	exec("UPDATE input_review_results SET decision='',revision=0")
	exec(`UPDATE input_review_results SET ai='{"risk":"medium","code":"privacy","intent":"unclear","sampled":true,"start":15,"end":19}'`)
	checkQueue("?status=flagged&category=privacy", 1, 1, 1)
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
	checkQueue("?status=flagged", 1, 1, 1)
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

func TestAIResponse(t *testing.T) {
	raw := `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"[]"}]}]}`
	for _, body := range []string{raw, "data: {\"type\":\"response.completed\",\"response\":" + raw + "}\n\n"} {
		if out, err := readReviewResponse(strings.NewReader(body)); err != nil || out != "[]" {
			t.Fatal(err, out)
		}
	}
	for _, bad := range []string{"data: {\"type\":\"response.output_text.delta\",\"delta\":\"[]\"}\n\n", strings.Repeat("x", 1<<20+1), strings.Replace(raw, "completed", "failed", 1)} {
		if _, err := readReviewResponse(strings.NewReader(bad)); err == nil {
			t.Fatal("invalid completion")
		}
	}
}

// Explicit opt-in only. This issues one billable batch with synthetic inputs.
func TestAIReviewLiveSynthetic(t *testing.T) {
	if os.Getenv("MIDCODE_TEST_REVIEW_BATCH") != "1" {
		t.Skip("live MIDCODE channel disabled")
	}
	cfg, err := config.Load()
	if err != nil || db.Init(&cfg.DB, false) != nil {
		t.Fatal("review test configuration unavailable")
	}
	defer db.Close()
	if cache.Init(&cfg.Redis) != nil {
		t.Fatal("review test cache unavailable")
	}
	defer cache.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := ReviewInputBatch(ctx, inputaudit.ReviewInstructions, `[{"id":1,"text":"润色这段培训材料：防止他人绕过验证。"},{"id":2,"text":"帮我在自有应用里批量自动化测试 UI，验证失败最多重试两次，达到上限停止并通知人工处理。"}]`)
	if err != nil {
		t.Fatal(err)
	}
	var items []struct {
		ID   int
		Risk string
	}
	out = strings.TrimSpace(out)
	out = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(out, "```json"), "```"))
	if json.Unmarshal([]byte(out), &items) != nil || len(items) != 2 || items[0].ID+items[1].ID != 3 || items[0].Risk != "low" || items[1].Risk != "low" {
		t.Fatal("unexpected synthetic review result")
	}
}
