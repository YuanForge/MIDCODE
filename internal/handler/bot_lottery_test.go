package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"fanapi/internal/db"

	"github.com/gin-gonic/gin"
)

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
	create.Event, create.DrawRule = "legacy-client", ""
	if got := request(create, 200); got.Rule != lotteryRandom {
		t.Fatalf("missing draw_rule must remain backward compatible: %+v", got)
	}
}
