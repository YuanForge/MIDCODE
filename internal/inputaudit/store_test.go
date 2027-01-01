package inputaudit

import (
	"context"
	"database/sql"
	_ "github.com/lib/pq"
	"os"
	"testing"
	"time"
)

func TestAuditPostgres(t *testing.T) {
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
	// Confine all objects, including the view, to this session.
	if _, err = db.Exec("CREATE TEMP TABLE users(id bigint primary key); SET search_path=pg_temp; INSERT INTO users VALUES (7),(9);" + Schema + Schema); err != nil {
		t.Fatal(err)
	}
	w := writer{db: db}
	now := time.Now()
	row := entry{7, "52269e22-07dd-4203-83ce-555555555555", 0, now, Text{"hello password=test", true}}
	for _, part := range []int{0, 0, 1, 2} {
		row.part = part
		if part == 2 {
			row.at = now.Add(-25 * time.Hour)
		}
		if err = w.save(row); err != nil {
			t.Fatal(err)
		}
	}
	check := func(q string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatalf("count=%d want=%d err=%v", n, want, err)
		}
	}
	check("SELECT count(*) FROM user_input_texts", 3)
	check("SELECT count(*) FROM recent_user_inputs", 2)
	check("SELECT count(*) FROM recent_user_inputs WHERE user_id=7 AND truncated AND input_text='hello [redacted]' AND corr_id='52269e22-07dd-4203-83ce-555555555555'", 2)
	if err = w.expire(context.Background()); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM user_input_texts", 2)
	if _, err = db.Exec("DELETE FROM users WHERE id=7"); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM user_input_texts", 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	Start(ctx, db)
	Submit(0, row.corr, 0, Text{Value: "ignored"})
	Submit(9, row.corr, 0, Text{})
	Submit(9, row.corr, 0, Text{Value: "from queue"})
	for i := 0; i < 100; i++ {
		var seen bool
		if err = db.QueryRow("SELECT EXISTS(SELECT FROM recent_user_inputs WHERE user_id=9 AND input_text='from queue')").Scan(&seen); err != nil {
			t.Fatal(err)
		}
		if seen {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	check("SELECT count(*) FROM recent_user_inputs", 1)
}
