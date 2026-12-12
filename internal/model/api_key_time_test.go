package model

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"xorm.io/xorm"
	"xorm.io/xorm/core"
)

func TestAPIKeyLastUsedAtUTC(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	engine, err := xorm.NewEngineWithDB("postgres", "dbname=test", core.FromDB(conn))
	if err != nil {
		t.Fatal(err)
	}
	local := time.FixedZone("CST", 8*3600)
	engine.SetTZDatabase(local)
	engine.SetTZLocation(local)
	// PostgreSQL returns zone-less columns with the same wall clock fields.
	wall := time.Date(2026, 12, 12, 5, 2, 39, 0, time.FixedZone("", 0))
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"last_used_at", "created_at"}).
		AddRow(wall, wall.Add(8*time.Hour)).AddRow(nil, wall))
	var keys []APIKey
	if err := engine.Cols("last_used_at", "created_at").Find(&keys); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0].LastUsedAt == nil || keys[1].LastUsedAt != nil {
		t.Fatal("expected one used and one unused key")
	}
	if !keys[0].LastUsedAt.Equal(wall) || !keys[0].CreatedAt.Equal(wall) {
		t.Fatalf("last used %v, created %v, want same instant", keys[0].LastUsedAt, keys[0].CreatedAt)
	}
	data, err := json.Marshal(keys[0].LastUsedAt)
	if err != nil || string(data) != `"2026-12-12T13:02:39+08:00"` {
		t.Fatalf("unexpected API timestamp %s, err %v", data, err)
	}
}
