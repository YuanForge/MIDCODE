package handler

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fanapi/internal/db"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"xorm.io/xorm"
	"xorm.io/xorm/core"
)

func TestCardSearchFilters(t *testing.T) {
	r := gin.New()
	r.POST("/cards", SearchCards)
	request := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/cards?"+query, strings.NewReader(`{"code":" ab%_ "}`)))
		return w
	}
	for _, bad := range []string{"time_field=code", "start_at=no", "end_at=no", "start_at=2026-10-02&end_at=2026-10-01"} {
		if request(bad).Code != 400 {
			t.Fatal(bad)
		}
	}
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := xorm.NewEngineWithDB("postgres", "host=localhost dbname=unit_test sslmode=disable", core.FromDB(sqlDB))
	if err != nil {
		t.Fatal(err)
	}
	old := db.Engine
	db.Engine = engine
	defer func() { db.Engine = old; engine.Close() }()
	loc := time.FixedZone("UTC+8", 8*60*60)
	engine.SetTZDatabase(loc)
	start := time.Date(2026, 10, 1, 8, 0, 0, 0, loc)
	for _, field := range []string{"created_at", "used_at"} {
		where := "strpos.*upper.*code.*" + field + " >=.*" + field + " <.*status ="
		mock.ExpectQuery("SELECT .*"+where+".*LIMIT 50 OFFSET 50").
			WithArgs("AB%_", start, start.Add(time.Second), "used").
			WillReturnRows(sqlmock.NewRows([]string{"id", "code"}).AddRow(1, "AB%_"))
		mock.ExpectQuery("(?i)SELECT count.*"+where).
			WithArgs("AB%_", start, start.Add(time.Second), "used").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(51))
		w := request("page=2&size=50&status=used&start_at=2026-10-01T00:00:00Z&end_at=2026-10-01T00:00:00Z&time_field=" + field)
		if err := mock.ExpectationsWereMet(); err != nil || w.Code != 200 || !strings.Contains(w.Body.String(), `"total":51`) {
			t.Fatalf("%s: %s %v", field, w.Body, err)
		}
	}
}

func TestListCardsRejectsInvalidRedeemerBeforeDatabaseAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, value := range []string{"0", "-1", "abc", "1.5", "9223372036854775808"} {
		t.Run(value, func(t *testing.T) {
			r := gin.New()
			r.GET("/cards", ListCards)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/cards?used_by="+value, nil))
			if w.Code != 400 {
				t.Fatalf("invalid redeemer must return 400, got %d", w.Code)
			}
		})
	}
}
