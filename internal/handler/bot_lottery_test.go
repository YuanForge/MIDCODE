package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"fanapi/internal/db"
	"fanapi/internal/model"

	"github.com/gin-gonic/gin"
)

func TestBotLotterySplit(t *testing.T) {
	for _, p := range []struct {
		sum int64
		n   int
	}{{1, 1}, {20, 20}, {21, 20}, {10000, 5}, {10000, 20}, {10000000, 1000}} {
		for i := 0; i < 10; i++ {
			amounts, err := splitLotteryCents(p.sum, p.n)
			if err != nil || len(amounts) != p.n {
				t.Fatal(amounts, err)
			}
			var total int64
			for _, a := range amounts {
				if a < 1 {
					t.Fatal(a)
				}
				total += a
			}
			if total != p.sum {
				t.Fatal(total)
			}
		}
	}
	if _, err := splitLotteryCents(19, 20); err == nil {
		t.Fatal("insufficient pot accepted")
	}
}

func TestBotLotteryLuckyLedger(t *testing.T) {
	e := newLLMLedgerTestDB(t)
	t.Setenv("LOTTERY_GIFT_BOT_KEY_ID", "20")
	exec := func(q string) {
		t.Helper()
		if _, err := e.DB().DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE cards(id bigint PRIMARY KEY);CREATE TABLE user_qq_bindings(user_id bigint,qq text,verified_at timestamptz)`)
	if err := db.EnsureBotKeyTable(); err != nil {
		t.Fatal(err)
	}
	for i := 3; i <= 23; i++ {
		user := model.User{ID: int64(i), Username: fmt.Sprint("lottery", i), PasswordHash: "test", IsActive: true, Role: "user"}
		if i == 3 {
			user.Role = "admin"
			user.Balance = 500000000
		}
		if _, err := e.Insert(&user); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bot_lottery_admins VALUES(3,'90001');
 INSERT INTO bot_api_keys(id,name,key_hash,created_by,lottery) VALUES(20,'key','hash',3,true);
 INSERT INTO user_qq_bindings SELECT i,(10000+i)::text,now() FROM generate_series(4,23) i`)
	call := func(c lotteryCommand, want int) gin.H {
		t.Helper()
		c.Group = "20001"
		data, code, err := runLottery(context.Background(), c, 20)
		if err != nil || code != want {
			t.Fatal(c, data, code, err)
		}
		return data
	}
	for _, n := range []int{5, 20} {
		c := lotteryCommand{Action: "create", QQ: "90001", Event: fmt.Sprint("draw", n), Prizes: n, Target: 20, PotCents: 10001, DrawRule: lotteryFewestWins}
		id := call(c, 200)["lottery_id"].(int64)
		changed := c
		changed.PotCents++
		call(changed, 409)
		var draw gin.H
		for i := 4; i <= 23; i++ {
			draw = call(lotteryCommand{Action: "join", QQ: fmt.Sprint(10000 + i), ID: id}, 200)
		}
		amounts := draw["awards_cents"].(map[string]int64)
		if len(amounts) != n || !maps.Equal(amounts, call(c, 200)["awards_cents"].(map[string]int64)) {
			t.Fatal("redraw", draw)
		}
		for qq, cents := range amounts {
			claim := lotteryCommand{Action: "claim", QQ: qq, ID: id, ExpectedUser: 99}
			call(claim, 409)
			claim.ExpectedUser = 0
			for i := 0; i < 2; i++ {
				if got := call(claim, 200)["credits"]; got != cents*10000 {
					t.Fatal(got, cents)
				}
			}
		}
	}
	var count int
	var sum int64
	if err := e.DB().DB.QueryRow("SELECT count(*),sum(credits) FROM billing_transactions WHERE type='transfer_in'").Scan(&count, &sum); err != nil || count != 25 || sum != 200020000 {
		t.Fatal(err, count, sum)
	}
}

func TestBotLotteryDrawRulesPostgres(t *testing.T) {
	engine := newHandlerPostgresSchema(t)
	t.Setenv("LOTTERY_GIFT_BOT_KEY_ID", "20")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := engine.DB().DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE users(id bigint PRIMARY KEY, role text, is_active boolean);
		  CREATE TABLE cards(id bigint PRIMARY KEY);
		  CREATE TABLE user_qq_bindings(user_id bigint, qq text, verified_at timestamptz);
		  INSERT INTO users VALUES (1,'admin',true)`)
	if err := db.EnsureBotKeyTable(); err != nil {
		t.Fatal(err)
	}
	key := "bot_" + strings.Repeat("a", 64)
	exec(`INSERT INTO bot_api_keys(id,name,key_hash,created_by,lottery) VALUES
		(10,'previous','old',1,true),(20,'current',$1,1,true)`, botKeyHash(key))
	// Reproduce an upgrade with completed credit draws, another group, a card
	// draw and one open lottery. No claims or financial data are required.
	exec(`ALTER TABLE bot_lotteries DROP COLUMN draw_rule;
		INSERT INTO bot_lottery_admins VALUES (1,'90001');
		INSERT INTO bot_lotteries(group_id,event_id,creator,target,prizes,face,gift_bot_id,drawn) VALUES
		('20001','first',1,3,2,1000000,10,true),
		('20001','second',1,2,2,2000000,20,true),
		('20002','other',1,1,1,2000000,20,true),
		('20001','card',1,1,1,2000000,NULL,true),
		('20001','open',1,2,1,2000000,20,false);
		INSERT INTO cards VALUES (1);
		INSERT INTO bot_lottery_entries(lottery_id,qq,ticket,winner,card_id) VALUES
		(1,'10001',gen_random_uuid(),true,NULL),(1,'10003',gen_random_uuid(),true,NULL),
		(1,'10004',gen_random_uuid(),false,NULL),
		(2,'10001',gen_random_uuid(),true,NULL),(2,'10002',gen_random_uuid(),true,NULL),
		(3,'10004',gen_random_uuid(),true,NULL),(4,'10005',gen_random_uuid(),false,1),
		(5,'10001','00000000-0000-0000-0000-000000000001',false,NULL),
		(5,'10006','00000000-0000-0000-0000-000000000002',false,NULL)`)
	if err := db.EnsureBotKeyTable(); err != nil {
		t.Fatal(err)
	}

	type result struct {
		ID           int64    `json:"lottery_id"`
		Rule         string   `json:"draw_rule"`
		Participants int      `json:"participants"`
		Drawn        bool     `json:"drawn"`
		Joined       bool     `json:"new_entry"`
		Winners      []string `json:"winners"`
	}
	request := func(cmd lotteryCommand, want int) result {
		t.Helper()
		cmd.Group = "20001"
		body, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/bot/lotteries", bytes.NewReader(body))
		c.Request.Header.Set("Authorization", "Bearer "+key)
		BotLottery(c)
		if w.Code != want {
			t.Fatalf("%s %s: status %d, body %s", cmd.Action, cmd.Event, w.Code, w.Body.String())
		}
		var got result
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	create := lotteryCommand{Action: "create", QQ: "90001", Event: "open", Target: 2, Prizes: 1, Yuan: 2, DrawRule: lotteryFewestWins}
	bad := create
	bad.PotCents = 100
	request(bad, 400)
	bad.Yuan = 0
	bad.Prizes = 2
	bad.PotCents = 1
	request(bad, 400)
	old := request(create, 200)
	if old.ID != 5 || old.Rule != lotteryRandom || !old.Drawn || !slices.Equal(old.Winners, []string{"10001"}) {
		t.Fatalf("existing activity must retain random ticket order: %+v", old)
	}

	create.Event, create.Target, create.Prizes = "next", 5, 3
	create.DrawRule = "unknown"
	request(create, 400)
	create.DrawRule = lotteryFewestWins
	next := request(create, 200)
	create.DrawRule = ""
	if replay := request(create, 200); replay.ID != next.ID || replay.Rule != lotteryFewestWins || replay.Drawn {
		t.Fatalf("redelivery changed activity: %+v", replay)
	}

	// Ascending ticket order is 1,3,2,4. Wins are 3,1,1,0 respectively.
	// The last entrant has only a card prize. Both zero-win entrants must
	// win, then 3 must beat 2 by ticket. The old bot key still counts.
	for i, qq := range []string{"10001", "10003", "10002", "10004"} {
		join := lotteryCommand{Action: "join", ID: next.ID, QQ: qq, DrawRule: lotteryRandom}
		if got := request(join, 200); !got.Joined || got.Drawn || got.Participants != i+1 {
			t.Fatalf("join: %+v", got)
		}
		exec(`UPDATE bot_lottery_entries SET ticket=$1 WHERE lottery_id=$2 AND qq=$3`,
			fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1), next.ID, qq)
		if got := request(join, 200); got.Joined || got.Participants != i+1 {
			t.Fatalf("duplicate join: %+v", got)
		}
	}
	last := lotteryCommand{Action: "join", ID: next.ID, QQ: "10005", DrawRule: lotteryRandom}
	for _, cmd := range []lotteryCommand{last, last, {Action: "status", ID: next.ID, QQ: "10006"}} {
		got := request(cmd, 200)
		if !got.Drawn || got.Participants != 5 || got.Rule != lotteryFewestWins ||
			!slices.Equal(got.Winners, []string{"10003", "10004", "10005"}) {
			t.Fatalf("unexpected draw: %+v", got)
		}
	}
	// A stable roster of ten new participants reaches everyone in four
	// three-prize draws, independent of the random order within a tier.
	create.DrawRule, create.Target = lotteryFewestWins, 10
	wins := make(map[string]int)
	for round := 1; round <= 4; round++ {
		create.Event = fmt.Sprintf("rotation-%d", round)
		draw := request(create, 200)
		for i := 0; i < create.Target; i++ {
			draw = request(lotteryCommand{Action: "join", ID: draw.ID, QQ: fmt.Sprint(30000 + i)}, 200)
		}
		if !draw.Drawn || len(draw.Winners) != create.Prizes {
			t.Fatalf("round %d: %+v", round, draw)
		}
		for _, qq := range draw.Winners {
			wins[qq]++
		}
		if len(wins) != min(round*create.Prizes, create.Target) {
			t.Fatalf("round %d: unexpected win counts %v", round, wins)
		}
	}
	// 40001 won a full lucky draw, 40002 a partial lucky draw, 40003
	// a fixed draw with no losers, and 40004 has never won. Give the
	// counted wins better tickets, so excluding either would fail the test.
	exec(`WITH past AS (
		INSERT INTO bot_lotteries(group_id,event_id,creator,target,prizes,face,gift_bot_id,drawn,pot_cents)
		VALUES ('20001','all-lucky',1,1,1,10000,10,true,100),
		       ('20001','partial-lucky',1,2,1,10000,20,true,100),
		       ('20001','all-fixed',1,1,1,1000000,20,true,0)
		RETURNING id,event_id,pot_cents
	)
	INSERT INTO bot_lottery_entries(lottery_id,qq,ticket,winner,award_cents)
	SELECT id,CASE event_id WHEN 'all-lucky' THEN '40001' WHEN 'partial-lucky' THEN '40002' ELSE '40003' END,
	       gen_random_uuid(),true,NULLIF(pot_cents,0) FROM past`)
	for _, pot := range []int64{0, 500} {
		create.Event, create.Target, create.Prizes = fmt.Sprint("priority-", pot), 4, 2
		create.PotCents, create.Yuan = pot, 2
		if pot > 0 {
			create.Yuan = 0
		}
		draw := request(create, 200)
		for i, qq := range []string{"40002", "40003", "40001", "40004"} {
			exec(`INSERT INTO bot_lottery_entries(lottery_id,qq,ticket) VALUES ($1,$2,$3)`, draw.ID, qq, fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1))
		}
		got := request(lotteryCommand{Action: "status", ID: draw.ID, QQ: "40001"}, 200)
		want := []string{"40001", "40004"}
		// After the fixed draw, all four have one counted win. The two
		// earlier tickets now win the ordinary lucky draw.
		if pot > 0 {
			want = []string{"40002", "40003"}
		}
		if !slices.Equal(got.Winners, want) {
			t.Fatalf("pot %d: got %v want %v", pot, got.Winners, want)
		}
	}
	create.Event, create.DrawRule = "legacy-client", ""
	if got := request(create, 200); got.Rule != lotteryRandom {
		t.Fatalf("missing draw_rule must remain backward compatible: %+v", got)
	}
}
