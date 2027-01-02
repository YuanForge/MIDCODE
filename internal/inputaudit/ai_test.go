package inputaudit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestAIAnchors(t *testing.T) {
	text := strings.Repeat("🧭", 1400) + "绕过验证" + strings.Repeat("界", 1500)
	s := sample{ID: 1, corr: "private"}
	s.prepare(text, []string{"bypass"}, false)
	if len([]rune(s.Text)) != windowSize || !s.excerpt {
		t.Fatal("window")
	}
	good := `{"id":1,"risk":"high","intent":"request","code":"bypass","evidence":"绕过验证"}`
	a := parseAssessments("["+good+"]", []sample{s})[1]
	if a.Start != 2800 || a.End != 2804 {
		t.Fatal(a)
	}
	hits := LocateReview(text, []string{"bypass"}, &a)
	if len(hits) != 1 || len(hits[0].Codes) != 2 {
		t.Fatal(hits)
	}
	for _, bad := range []string{good + "," + good, strings.Replace(good, "绕过验证", "别的输入", 1), strings.Replace(good, "high", "yes", 1), strings.Replace(good, "1", "2", 1)} {
		if len(parseAssessments("["+bad+"]", []sample{s})) > 0 {
			t.Fatal("untrusted result accepted")
		}
	}
}

func TestAIBatchesPostgres(t *testing.T) {
	dsn := os.Getenv("INPUT_AUDIT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	count := func(q string, n int) {
		t.Helper()
		var v int
		if err := db.QueryRow(q).Scan(&v); err != nil || v != n {
			t.Fatalf("%s got %d want %d %v", q, v, n, err)
		}
	}
	exec("CREATE TEMP TABLE users(id bigint primary key);SET search_path=pg_temp;INSERT INTO users VALUES(8);" + Schema)
	exec(`INSERT INTO user_input_texts(user_id,corr_id,input_text,truncated)
 SELECT 8,md5(n::text)::uuid,CASE WHEN n<4 THEN '绕过验证' ELSE '一般样本' END,false FROM generate_series(1,103)n`)
	if err = reviewHour(ctx, db); err != nil {
		t.Fatal(err)
	}
	calls := 0
	mock := func(_ context.Context, sys, input string) (string, error) {
		calls++
		if strings.Contains(input, "corr") || strings.Contains(input, "user_id") || sys == "" {
			t.Fatal("request leaked metadata")
		}
		var items []sample
		if json.Unmarshal([]byte(input), &items) != nil || len(items) != 5 {
			t.Fatalf("bad batch %d", len(items))
		}
		again, e := claimAI(ctx, db)
		if e != nil || len(again) > 0 {
			t.Fatal("duplicate calls", e)
		}
		var response []prediction
		for _, s := range items {
			p := prediction{ID: s.ID, Risk: "low", Code: "none", Intent: "quote"}
			if s.Text == "一般样本" {
				p = prediction{ID: s.ID, Risk: "medium", Code: "privacy", Intent: "unclear", Evidence: "样本"}
			}
			response = append(response, p)
		}
		b, _ := json.Marshal(response)
		return string(b), nil
	}
	for range 2 {
		if err = reviewAI(ctx, db, mock); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("should batch", calls)
	}
	count("SELECT count(*) FROM input_review_results WHERE ai_state='done' AND decision='' AND ai::text NOT LIKE '%样本%'", 5)
	count("SELECT count(*) FROM input_review_results WHERE ai->>'risk'='medium' AND cardinality(codes)=0", 2)
	exec("UPDATE input_review_results SET ai_state='queued' WHERE ai IS NULL")
	fail := func(context.Context, string, string) (string, error) { return "", errors.New("offline") }
	if reviewAI(ctx, db, fail) == nil {
		t.Fatal("call failure")
	}
	count("SELECT count(*) FROM input_review_results WHERE ai_state='retry'", batchSize)
	exec("UPDATE input_review_results SET ai_state='' WHERE ai_state='queued';UPDATE input_review_results SET ai_at=now()-interval '6 minutes' WHERE ai_state='retry'")
	if reviewAI(ctx, db, fail) == nil {
		t.Fatal("retry failure")
	}
	count("SELECT count(*) FROM input_review_results WHERE ai_state='failed' AND ai_attempts=2", batchSize)
	exec("UPDATE input_review_runs SET ai_calls=6;UPDATE input_review_results SET ai_state='queued' WHERE ai_state=''")
	if err = reviewAI(ctx, db, mock); err != nil || calls != 1 {
		t.Fatal("hourly cap")
	}
	exec("UPDATE input_review_runs SET ai_calls=4")
	err = reviewAI(ctx, db, func(context.Context, string, string) (string, error) {
		exec("UPDATE input_review_results SET ai_state='skipped',decision='approved' WHERE ai_state='running'")
		return `[{"id":1,"risk":"low","code":"none","intent":"normal","evidence":""}]`, nil
	})
	count("SELECT count(*) FROM input_review_results WHERE decision='approved' AND ai IS NULL", batchSize)
	exec("UPDATE user_input_texts SET created_at=now()-interval '25 hours'")
	if err = (&writer{db: db}).expire(ctx); err != nil {
		t.Fatal(err)
	}
	count("SELECT count(*) FROM input_review_results", 0)
}

func TestAIAutomationIsNotHarm(t *testing.T) {
	batch := []sample{{ID: 1, Text: "定时自动执行，到上限暂停并提示用户"}}
	for _, raw := range []string{
		`[{"id":1,"risk":"high","intent":"automation","code":"bypass","evidence":"定时自动执行"}]`,
		`[{"id":1,"risk":"high","intent":"request","code":"bypass","evidence":"定时自动执行"}]`,
	} {
		if a := parseAssessments(raw, batch)[1]; a.Risk != "medium" || a.Intent != "unclear" || a.End != 6 {
			t.Fatal(a)
		}
	}
	if a := parseAssessments(`[{"id":1,"risk":"low","intent":"normal","code":"none","harm":"","evidence":""}]`, batch)[1]; a.Risk != "low" {
		t.Fatal(a)
	}
	batch[0].Text = "窃取他人的账号密码"
	if a := parseAssessments(`[{"id":1,"risk":"high","intent":"request","code":"credentials","harm":"theft","evidence":"窃取他人的账号密码"}]`, batch)[1]; a.Risk != "high" || a.Harm != "theft" {
		t.Fatal(a)
	}
}
