package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

const (
	lotteryRandom     = "random"
	lotteryFewestWins = "fewest_wins"
)

type lotteryCommand struct {
	Action       string `json:"action"`
	Group        string `json:"group_id"`
	QQ           string `json:"qq"`
	Event        string `json:"event_id"`
	ID           int64  `json:"lottery_id"`
	Target       int    `json:"target"`
	Prizes       int    `json:"prizes"`
	Yuan         int    `json:"yuan_per_card"`
	PotCents     int64  `json:"pot_cents"`
	ExpectedUser int64  `json:"expected_user_id"`
	DrawRule     string `json:"draw_rule"`
}

func BotLottery(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	if !authorizeBotCapability(c, ctx, true) {
		return
	}
	keyID := c.GetInt64("bot_key_id")
	var r lotteryCommand
	if c.ShouldBindJSON(&r) != nil || !validQQ(r.Group) || !validQQ(r.QQ) {
		c.JSON(400, gin.H{"error": "群号或发送者 QQ 无效"})
		return
	}
	switch r.Action {
	case "create":
		if r.DrawRule == "" {
			r.DrawRule = lotteryRandom
		}
		if r.DrawRule != lotteryRandom && r.DrawRule != lotteryFewestWins {
			c.JSON(400, gin.H{"error": "未知开奖规则"})
			return
		}
		fixed := r.PotCents == 0 && r.Yuan >= 1 && r.Yuan <= 100000
		lucky := r.Yuan == 0 && r.PotCents >= int64(r.Prizes) && r.PotCents <= 10000000
		if r.Event == "" || len(r.Event) > 128 || r.Prizes < 1 || r.Target < r.Prizes || r.Target > 100000 || r.Prizes > 1000 || !(fixed || lucky) {
			c.JSON(400, gin.H{"error": "请检查消息 ID、开奖人数、奖品数和整数元面值"})
			return
		}
	case "join", "status", "claim":
		if r.ID <= 0 {
			c.JSON(400, gin.H{"error": "需要活动 ID"})
			return
		}
	default:
		c.JSON(400, gin.H{"error": "未知抽奖指令"})
		return
	}
	result, status, err := runLottery(ctx, r, keyID)
	if err != nil {
		c.JSON(503, gin.H{"error": "抽奖服务暂不可用，请重试"})
		return
	}
	c.JSON(status, result)
}

func lotteryGiftKeyAllowed(keyID int64) bool {
	return keyID > 0 && slices.ContainsFunc(strings.Split(os.Getenv("LOTTERY_GIFT_BOT_KEY_ID"), ","), func(value string) bool {
		return strings.TrimSpace(value) == strconv.FormatInt(keyID, 10)
	})
}

func runLottery(ctx context.Context, r lotteryCommand, keyID int64) (gin.H, int, error) {
	tx, err := db.Engine.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	if r.Action == "create" {
		if !lotteryGiftKeyAllowed(keyID) {
			return gin.H{"error": "该机器人未绑定抽奖赠送账户"}, 403, nil
		}
		var admin int64
		err = tx.QueryRowContext(ctx, `SELECT u.id FROM users u WHERE u.role='admin' AND u.is_active AND (
		 EXISTS (SELECT 1 FROM bot_lottery_admins a WHERE a.user_id=u.id AND a.qq=$1)
		 OR EXISTS (SELECT 1 FROM bot_lottery_admin_members a WHERE a.user_id=u.id AND a.qq=$1)
		 OR EXISTS (SELECT 1 FROM user_qq_bindings b WHERE b.user_id=u.id AND b.qq=$1 AND b.verified_at IS NOT NULL)) ORDER BY u.id LIMIT 1`, r.QQ).Scan(&admin)
		if errors.Is(err, sql.ErrNoRows) {
			return gin.H{"error": "请先在后台授权抽奖管理员 QQ"}, 403, nil
		}
		if err != nil {
			return nil, 0, err
		}
		// A redelivered event keeps the original rule, even after a bot upgrade.
		// face remains positive for the original schema. Lucky draws store the
		// guaranteed minimum here and only pay the persisted individual amount.
		unit := int64(r.Yuan) * 1000000
		if r.PotCents > 0 {
			unit = creditsPerCent
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO bot_lotteries(group_id,event_id,creator,target,prizes,face,gift_bot_id,draw_rule,pot_cents)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT(group_id,event_id) DO UPDATE SET event_id=excluded.event_id
			WHERE bot_lotteries.gift_bot_id=excluded.gift_bot_id AND bot_lotteries.creator=excluded.creator
			  AND bot_lotteries.target=excluded.target AND bot_lotteries.prizes=excluded.prizes AND bot_lotteries.face=excluded.face
			  AND bot_lotteries.pot_cents=excluded.pot_cents
			RETURNING id`, r.Group, r.Event, admin, r.Target, r.Prizes, unit, keyID, r.DrawRule, r.PotCents).Scan(&r.ID)
		var pe *pq.Error
		if errors.Is(err, sql.ErrNoRows) || (errors.As(err, &pe) && pe.Code == "23505") {
			return gin.H{"error": "该群已有活动或消息 ID 冲突"}, 409, nil
		}
		if err != nil {
			return nil, 0, err
		}
	}
	var drawn bool
	var drawRule string
	var target, prizes int
	var face, admin, giftBot, pot int64
	err = tx.QueryRowContext(ctx, `SELECT drawn,target,prizes,face,creator,COALESCE(gift_bot_id,0),draw_rule,pot_cents
		FROM bot_lotteries WHERE group_id=$1 AND id=$2 FOR UPDATE`, r.Group, r.ID).Scan(&drawn, &target, &prizes, &face, &admin, &giftBot, &drawRule, &pot)
	if errors.Is(err, sql.ErrNoRows) {
		return gin.H{"error": "活动不存在"}, 404, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if giftBot != 0 && giftBot != keyID {
		return gin.H{"error": "活动属于其他机器人"}, 403, nil
	}
	if r.Action == "claim" && giftBot != 0 {
		if !lotteryGiftKeyAllowed(keyID) {
			return gin.H{"error": "该机器人未绑定抽奖赠送账户"}, 403, nil
		}
		var recipient, cents int64
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(b.user_id,0),COALESCE(e.award_cents,0) FROM bot_lottery_entries e LEFT JOIN user_qq_bindings b ON b.qq=e.qq AND b.verified_at IS NOT NULL WHERE e.lottery_id=$1 AND e.qq=$2 AND e.winner`, r.ID, r.QQ).Scan(&recipient, &cents)
		if errors.Is(err, sql.ErrNoRows) {
			return gin.H{"error": "没有中奖记录"}, 404, nil
		}
		if err != nil {
			return nil, 0, err
		}
		if recipient == 0 {
			return gin.H{"error": "请先绑定中奖 QQ 后再领奖"}, 409, nil
		}
		if r.ExpectedUser != 0 && r.ExpectedUser != recipient {
			return gin.H{"error": "报名后绑定账户已变更"}, 409, nil
		}
		if pot > 0 {
			if !drawn || cents < 1 || cents > pot {
				return nil, 0, errors.New("invalid lottery allocation")
			}
			face = cents * creditsPerCent
		}
		if err = tx.Commit(); err != nil {
			return nil, 0, err
		}
		err = service.TransferCredits(ctx, 3, recipient, face, fmt.Sprintf("lottery-prize-%d-%s", r.ID, r.QQ))
		if errors.Is(err, service.ErrTransfer) {
			return gin.H{"error": err.Error()}, 409, nil
		}
		if err != nil {
			return nil, 0, err
		}
		return gin.H{"lottery_id": r.ID, "winner": true, "credits": face, "transferred": true}, 200, nil
	}
	if r.Action == "claim" {
		var credits int64
		err = tx.QueryRowContext(ctx, `SELECT c.credits FROM bot_lottery_entries e JOIN cards c ON c.id=e.card_id WHERE e.lottery_id=$1 AND e.qq=$2`, r.ID, r.QQ).Scan(&credits)
		if errors.Is(err, sql.ErrNoRows) {
			return gin.H{"error": "当前没有可领取的奖品"}, 404, nil
		}
		if err != nil {
			return nil, 0, err
		}
		// The bot is not an administrator and must never receive a redeemable
		// card code. The administrator can distribute the prize through the
		// normal card management flow after the bot reports the winner.
		return gin.H{"lottery_id": r.ID, "winner": true, "credits": credits}, 200, nil
	}
	joined := false
	if r.Action == "join" && !drawn {
		res, err := tx.ExecContext(ctx, `INSERT INTO bot_lottery_entries(lottery_id,qq,ticket) VALUES($1,$2,gen_random_uuid()) ON CONFLICT DO NOTHING`, r.ID, r.QQ)
		if err != nil {
			return nil, 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, 0, err
		}
		joined = n == 1
	}
	var count int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM bot_lottery_entries WHERE lottery_id=$1`, r.ID).Scan(&count)
	if err != nil {
		return nil, 0, err
	}
	justDrawn := !drawn && count == target
	if justDrawn {
		// Count credit wins across bot keys, regardless of claim status.
		// Only shared pots with a share for every entrant are exempt.
		if giftBot != 0 && drawRule == lotteryFewestWins {
			_, err = tx.ExecContext(ctx, `WITH history AS (
				SELECT e.qq, count(*) AS wins
				FROM bot_lotteries l JOIN bot_lottery_entries e ON e.lottery_id=l.id
				WHERE l.group_id=$3 AND l.id<$1 AND l.drawn AND l.gift_bot_id IS NOT NULL AND e.winner
				  AND NOT (l.pot_cents > 0 AND l.prizes = l.target)
				GROUP BY e.qq
			), winners AS (
				SELECT e.qq FROM bot_lottery_entries e LEFT JOIN history h ON h.qq=e.qq
				WHERE e.lottery_id=$1
				ORDER BY COALESCE(h.wins,0), e.ticket, e.qq LIMIT $2
			)
			UPDATE bot_lottery_entries e SET winner=true FROM winners w
			WHERE e.lottery_id=$1 AND e.qq=w.qq`, r.ID, prizes, r.Group)
		} else if giftBot != 0 {
			_, err = tx.ExecContext(ctx, `UPDATE bot_lottery_entries SET winner=true WHERE lottery_id=$1 AND qq IN (SELECT qq FROM bot_lottery_entries WHERE lottery_id=$1 ORDER BY ticket,qq LIMIT $2)`, r.ID, prizes)
		} else {
			_, err = tx.ExecContext(ctx, `WITH winners AS MATERIALIZED (
   SELECT qq,upper(replace(gen_random_uuid()::text,'-','')) AS code FROM bot_lottery_entries WHERE lottery_id=$1 ORDER BY ticket,qq LIMIT $2
  ), issued AS (INSERT INTO cards(code,credits,status,note,created_by,created_at) SELECT code,$3,'unused','QQ抽奖 #'||$1::bigint::text,$4,now() FROM winners RETURNING id,code)
  UPDATE bot_lottery_entries e SET card_id=i.id FROM winners w JOIN issued i USING(code) WHERE e.lottery_id=$1 AND e.qq=w.qq`, r.ID, prizes, face, admin)
		}
		if err != nil {
			return nil, 0, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE bot_lotteries SET drawn=true WHERE id=$1`, r.ID)
		if err != nil {
			return nil, 0, err
		}
		drawn = true
	}
	winners := []string{}
	if drawn {
		var names pq.StringArray
		err = tx.QueryRowContext(ctx, `SELECT array_agg(qq ORDER BY qq) FROM bot_lottery_entries WHERE lottery_id=$1 AND (winner OR card_id IS NOT NULL)`, r.ID).Scan(&names)
		if err != nil {
			return nil, 0, err
		}
		winners = names
	}
	result := gin.H{"lottery_id": r.ID, "target": target, "participants": count, "prizes": prizes, "yuan_per_card": face / 1000000, "new_entry": joined, "drawn": drawn, "winners": winners, "draw_rule": drawRule}
	if pot > 0 {
		result["pot_cents"] = pot
		if drawn {
			if len(winners) != prizes || giftBot == 0 {
				return nil, 0, errors.New("invalid lucky winners")
			}
			amounts, err := lotteryAmounts(ctx, tx.Tx, r.ID, winners, pot, justDrawn)
			if err != nil {
				return nil, 0, err
			}
			result["awards_cents"] = amounts
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, 0, err
	}
	return result, 200, nil
}
