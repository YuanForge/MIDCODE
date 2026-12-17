package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

const snapshotRead = `SELECT model,total,success,latency,ttft,tps,nt,ns,recent FROM model_health_snapshot WHERE computed_at >= now\(\) - interval '15 minutes' AND model = ANY\(\$1::text\[\]\)`

func TestModelAvailabilitySnapshotOnly(t *testing.T) {
	mock := preferenceTestDB(t)
	columns := []string{"model", "total", "success", "latency", "ttft", "tps", "nt", "ns", "recent"}
	// Missing and expired rows must finish without issuing any log query.
	mock.ExpectQuery(snapshotRead).WithArgs(`{"demo"}`).WillReturnRows(sqlmock.NewRows(columns))
	body, err := loadModelAvailability(context.Background(), []string{"demo"})
	if err != nil || string(body) != `{"models":[]}` {
		t.Fatalf("empty snapshot: %s %v", body, err)
	}
	missing := errors.New("no snapshot table")
	mock.ExpectQuery(snapshotRead).WithArgs(`{"demo"}`).WillReturnError(missing)
	if _, err := loadModelAvailability(context.Background(), []string{"demo"}); !errors.Is(err, missing) {
		t.Fatalf("missing table: %v", err)
	}
}

func TestModelAvailabilityChecksAccessBeforeCache(t *testing.T) {
	mock := preferenceTestDB(t)
	const visible = `SELECT DISTINCT gm.routing_model .*FROM api_key_model_groups a WHERE a.api_key_id=\$1 AND a.group_id=gm.group_id`
	request := func(id int64, url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", url, nil)
		c.Set("api_key_id", id)
		GetModelAvailability(c)
		return w
	}
	const name = "availability-test-model"
	t.Cleanup(func() {
		availabilityCache.mu.Lock()
		delete(availabilityCache.entries, `["availability-test-model"]`)
		availabilityCache.mu.Unlock()
	})
	mock.ExpectQuery(visible).WithArgs(0).WillReturnRows(sqlmock.NewRows([]string{"routing_model"}).AddRow(name))
	mock.ExpectQuery(snapshotRead).WithArgs(`{"availability-test-model"}`).WillReturnRows(
		sqlmock.NewRows([]string{"model", "total", "success", "latency", "ttft", "tps", "nt", "ns", "recent"}).
			AddRow(name, 4, 3, 120, nil, 33.5, 0, 2, `[{"status":"ok","latency_ms":120,"created_at":"2026-12-17T01:00:00Z"}]`))
	w := request(0, "/")
	var result struct{ Models []modelAvailabilitySummary }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Models) != 1 ||
		result.Models[0].Availability != 75 || len(result.Models[0].Recent) != 1 {
		t.Fatalf("unexpected snapshot %d %s", w.Code, w.Body)
	}
	mock.ExpectQuery(visible).WithArgs(42).WillReturnRows(sqlmock.NewRows([]string{"routing_model"}).AddRow(name))
	if cached := request(42, "/?model="+name); cached.Code != 200 || cached.Body.String() != w.Body.String() {
		t.Fatalf("cache hit: %d %s", cached.Code, cached.Body)
	}
	mock.ExpectQuery(visible).WithArgs(42).WillReturnRows(sqlmock.NewRows([]string{"routing_model"}))
	if revoked := request(42, "/?model="+name); revoked.Code != 404 {
		t.Fatalf("revoked access: %d %s", revoked.Code, revoked.Body)
	}
}

func TestAggregateModelAvailabilityExcludesPendingAndKeepsRecent60(t *testing.T) {
	base := time.Date(2026, 7, 22, 10, 0, 0, 0, time.UTC)
	logs := make([]modelAvailabilityLog, 0, 63)
	for i := 0; i < 61; i++ {
		logs = append(logs, modelAvailabilityLog{
			Model:     "gpt",
			Status:    "ok",
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
			UpdatedAt: base.Add(time.Duration(i)*time.Minute + 2*time.Second),
		})
	}
	logs = append(logs,
		modelAvailabilityLog{Model: "gpt", Status: "error", CreatedAt: base.Add(61 * time.Minute), UpdatedAt: base.Add(61*time.Minute + 4*time.Second)},
		modelAvailabilityLog{Model: "gpt", Status: "pending", CreatedAt: base.Add(62 * time.Minute), UpdatedAt: base.Add(62 * time.Minute)},
	)

	got := aggregateModelAvailability(logs, map[string]struct{}{"gpt": {}})
	item := got["gpt"]
	if item.Total != 62 || item.Success != 61 {
		t.Fatalf("counts = %d/%d, want 62/61", item.Total, item.Success)
	}
	if item.P50LatencyMS != 2000 {
		t.Fatalf("p50 latency = %v, want 2000", item.P50LatencyMS)
	}
	if len(item.Recent) != 60 || item.Recent[0].CreatedAt != base.Add(2*time.Minute) || item.Recent[59].CreatedAt != base.Add(61*time.Minute) {
		t.Fatalf("recent window = %d, %v..%v", len(item.Recent), item.Recent[0].CreatedAt, item.Recent[59].CreatedAt)
	}
}

func TestAggregateModelAvailabilityDoesNotExposeUnknownModels(t *testing.T) {
	got := aggregateModelAvailability([]modelAvailabilityLog{{Model: "hidden", Status: "ok"}}, map[string]struct{}{"visible": {}})
	if len(got) != 0 {
		t.Fatalf("unknown models leaked: %#v", got)
	}
}
