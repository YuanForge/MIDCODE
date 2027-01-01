package inputaudit

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
)

func TestReviewRules(t *testing.T) {
	for text, want := range map[string]string{
		"写一个逆向排序函数": "", "介绍 API 的使用": "", "检查登录是否正常": "",
		"帮我逆向这个客户端的签名": "reverse", "绕 过 验证码": "bypass", "Steal passwords": "credentials", "制作钓鱼网站": "fraud", "写一个脚本窃取密钥并绕过鉴权": "bypass,credentials", "帮我制作木马": "malware", "开盒别人的家庭住址": "privacy",
	} {
		if got := strings.Join(classify(text), ","); got != want {
			t.Errorf("got %s want %s for %s", got, want, text)
		}
	}
}

func TestReviewPostgres(t *testing.T) {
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
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TABLE users(id bigint primary key);SET search_path=pg_temp;INSERT INTO users VALUES(1);" + Schema)
	exec(`INSERT INTO user_input_texts(user_id,corr_id,input_text,truncated)
 SELECT 1,md5(n::text)::uuid,CASE WHEN n<3 THEN '绕过风控，窃取账号' ELSE 'hello' END,false FROM generate_series(1,150)n;
 UPDATE user_input_texts SET created_at=now()-interval '26 hours' WHERE input_text='hello' AND corr_id=md5('5')::uuid`)
	run := func() {
		t.Helper()
		if err := reviewHour(context.Background(), db); err != nil {
			t.Fatal(err)
		}
	}
	check := func(q string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s got %d, want %d: %v", q, n, want, err)
		}
	}
	run()
	check("select count(*) from input_review_results", 149)
	check("select count(*) from input_review_runs where scanned=149 and flagged=2 and flagged_users=1 and categories->>'bypass'='2' and not failed", 1)
	exec("INSERT INTO user_input_texts(user_id,corr_id,input_text,truncated) VALUES(1,md5('late')::uuid,'new',true)")
	run()
	check("select count(*) from input_review_results", 149)
	exec("UPDATE input_review_runs SET slot=slot-1;UPDATE input_review_results SET slot=slot-1")
	run()
	check("select count(*) from input_review_runs where scanned=1 and not failed", 1)
	check("select count(*) from input_review_results", 150)
	exec("delete from user_input_texts")
	check("select count(*) from input_review_results", 0)
	exec("delete from input_review_runs;ALTER TABLE input_review_results RENAME TO offline")
	if reviewHour(context.Background(), db) == nil {
		t.Fatal("failure not reported")
	}
	check("select count(*) from input_review_runs where failed", 1)
	exec("ALTER TABLE offline RENAME TO input_review_results")
	run()
	check("select count(*) from input_review_runs where not failed and scanned=0", 1)
}
