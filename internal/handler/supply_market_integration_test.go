package handler

import (
	"bytes"
	"encoding/json"
	"fanapi/internal/config"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"testing"
)

func TestMarketEscrowPostgres(t *testing.T) {
	if os.Getenv("FANAPI_MARKET_TEST_LOCAL") != "1" {
		t.Skip("requires disposable localhost PostgreSQL database market_test")
	}
	prev := db.Engine
	if err := db.Init(&config.DBConfig{Host: "127.0.0.1", Port: 55483, User: "postgres", Password: "disposable", DBName: "market_test", SSLMode: "disable"}, true); err != nil {
		t.Fatal(err)
	}
	defer func() { db.Engine.Close(); db.Engine = prev }()
	owner := model.User{Username: "owner", Balance: 9000, MarketPrincipal: 5000, IsActive: true}
	worker := model.User{Username: "worker", IsActive: true}
	for _, u := range []*model.User{&owner, &worker} {
		if _, err := db.Engine.Insert(u); err != nil {
			t.Fatal(err)
		}
	}
	request := func(uid int64, action string, row model.MarketListing, status int) model.MarketListing {
		data, _ := json.Marshal(row)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", bytes.NewReader(data))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("user_id", uid)
		MarketChange(action)(c)
		c.Writer.WriteHeaderNow()
		if w.Code != status {
			t.Fatalf("%s got %d %s", action, w.Code, w.Body.String())
		}
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &row); err != nil {
				t.Fatal(err)
			}
		}
		return row
	}
	project := model.MarketListing{Kind: "project", Title: "test", Body: "scope", Budget: 5100}
	request(owner.ID, "save", project, 409)
	project.Budget = 3000
	project = request(owner.ID, "save", project, 200)
	project.Status = "rejected"
	project.Reason = "revise"
	project = request(1, "review", project, 200)
	var current model.User
	if _, err := db.Engine.ID(owner.ID).Get(&current); err != nil || current.MarketPrincipal != 5000 || current.Balance != 9000 {
		t.Fatalf("release failed %d %d: %v", current.MarketPrincipal, current.Balance, err)
	}
	project = request(owner.ID, "save", project, 200)
	project.Status = "approved"
	project = request(1, "review", project, 200)
	talent := request(worker.ID, "save", model.MarketListing{Kind: "talent", Title: "artist", Body: "work"}, 200)
	talent.Status = "approved"
	request(1, "review", talent, 200)
	project.Contractor = worker.ID
	project = request(owner.ID, "assign", project, 200)
	for _, outcome := range []string{"agree-refund", "rule-refund", "rule-pay"} {
		p := model.MarketListing{Kind: "project", Title: "case", Body: "scope", Budget: 500}
		p = request(owner.ID, "save", p, 200)
		altered := p
		altered.Budget--
		request(owner.ID, "save", altered, 409)
		p.Status = "approved"
		p = request(1, "review", p, 200)
		p.Contractor = worker.ID
		p = request(owner.ID, "assign", p, 200)
		p.Reason = "cancel"
		p = request(owner.ID, "request-refund", p, 200)
		request(owner.ID, "agree-refund", p, 409)
		request(owner.ID, "complete", p, 409)
		if outcome == "agree-refund" {
			request(worker.ID, outcome, p, 200)
			request(worker.ID, outcome, p, 409)
		} else {
			p = request(worker.ID, "dispute", p, 200)
			request(1, outcome, p, 200)
			request(1, outcome, p, 409)
		}
	}
	request(owner.ID, "complete", project, 200)
	request(owner.ID, "complete", project, 409)
	var paid model.User
	if _, err := db.Engine.ID(worker.ID).Get(&paid); err != nil || paid.FrozenBalance != 3500 {
		t.Fatalf("settlement %d: %v", paid.FrozenBalance, err)
	}
}
