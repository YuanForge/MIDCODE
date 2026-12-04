package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"fanapi/internal/billing"
	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
	"xorm.io/xorm"
)

func MarketList(scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		list := []model.MarketListing{}
		q := db.Engine.Context(c.Request.Context()).Desc("id")
		switch scope {
		case "mine":
			uid := c.GetInt64("user_id")
			q.Where("user_id = ? OR contractor = ?", uid, uid)
		case "review":
			q.Where("status IN ('pending','disputed','approved')")
		default:
			q.Where("status = 'approved'")
		}
		if err := q.Find(&list); err != nil {
			c.JSON(500, gin.H{"error": "读取市场失败"})
			return
		}
		if scope == "mine" {
			for i := range list {
				list[i].ParticipantRole = "owner"
				if list[i].Contractor == c.GetInt64("user_id") {
					list[i].ParticipantRole = "contractor"
				}
			}
		}
		c.JSON(200, list)
	}
}

// All edits, reviews and changes of escrow are committed together.
func MarketChange(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in model.MarketListing
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "无效的提交"})
			return
		}
		uid := c.GetInt64("user_id")
		sess := db.Engine.NewSession()
		defer sess.Close()
		if err := sess.Begin(); err != nil {
			c.JSON(500, gin.H{"error": "数据库不可用"})
			return
		}
		defer sess.Rollback()
		row := model.MarketListing{UserID: uid, Kind: in.Kind}
		var err error
		if in.ID != 0 {
			found, e := sess.SQL("SELECT * FROM market_listings WHERE id=? FOR UPDATE", in.ID).Get(&row)
			if e != nil || !found || row.Revision != in.Revision {
				c.JSON(409, gin.H{"error": "记录已更新，请刷新"})
				return
			}
		} else if action != "save" {
			c.Status(400)
			return
		}
		delta := int64(0)
		switch action {
		case "save":
			if row.UserID != uid || row.Kind != in.Kind || (in.Kind != "talent" && in.Kind != "project") || strings.TrimSpace(in.Title) == "" || len(in.Title) > 240 || strings.TrimSpace(in.Body) == "" || len(in.Contact) > 240 || row.Contractor != 0 {
				c.JSON(400, gin.H{"error": "记录不可编辑或内容不完整"})
				return
			}
			if in.Kind == "talent" {
				in.Budget = 0
				if row.ID == 0 {
					if _, err = sess.Exec("SELECT pg_advisory_xact_lock(20261201, ?)", uid); err == nil {
						var count int64
						count, err = sess.Where("user_id=? AND kind='talent'", uid).Count(&model.MarketListing{})
						if count > 0 {
							c.JSON(409, gin.H{"error": "已有简历，请编辑简历"})
							return
						}
					}
				}
			} else {
				if in.Budget <= 0 || in.Budget > 1000000000000000 {
					c.JSON(400, gin.H{"error": "项目预算无效"})
					return
				}
				delta = -in.Budget
				if row.Status == "approved" || row.Status == "pending" {
					delta += row.Budget
				}
			}
			row.Title, row.Body, row.Contact, row.Budget, row.Status, row.Reason = in.Title, in.Body, in.Contact, in.Budget, "pending", ""
		case "review":
			if row.Status != "pending" || (in.Status != "approved" && in.Status != "rejected") {
				c.Status(409)
				return
			}
			row.Status = in.Status
			if row.Status == "rejected" {
				row.Reason = strings.TrimSpace(in.Reason)
				if row.Reason == "" {
					c.JSON(400, gin.H{"error": "请填写退回原因"})
					return
				}
				delta = row.Budget
			}
		case "assign":
			if row.UserID != uid || row.Kind != "project" || row.Status != "approved" || in.Contractor == uid {
				c.Status(409)
				return
			}
			var talent model.MarketListing
			found, e := sess.Where("user_id=? AND kind='talent' AND status='approved'", in.Contractor).Get(&talent)
			if e != nil || !found {
				c.JSON(400, gin.H{"error": "请选择通过审核的人才"})
				return
			}
			row.Contractor, row.Status = in.Contractor, "assigned"
		case "request-refund", "dispute", "agree-refund":
			if row.Contractor == 0 || (uid != row.UserID && uid != row.Contractor) {
				c.Status(403)
				return
			}
			if action == "request-refund" {
				if row.Status != "assigned" || strings.TrimSpace(in.Reason) == "" {
					c.Status(409)
					return
				}
				row.Status = "refund_pending"
				row.RefundBy = uid
				row.Reason = strings.TrimSpace(in.Reason)
			} else if action == "dispute" {
				if (row.Status != "refund_pending" && row.Status != "assigned") || strings.TrimSpace(in.Reason) == "" {
					c.Status(409)
					return
				}
				row.Status = "disputed"
				row.Reason += "\n争议说明：" + strings.TrimSpace(in.Reason)
			} else {
				if row.Status != "refund_pending" || row.RefundBy == uid {
					c.Status(409)
					return
				}
				row.Status = "refunded"
				delta = row.Budget
			}
		case "rule-refund":
			if row.Status != "disputed" || strings.TrimSpace(in.Reason) == "" {
				c.Status(409)
				return
			}
			row.Status = "refunded"
			delta = row.Budget
			row.Reason += "\n裁定退款：" + strings.TrimSpace(in.Reason)
		case "complete", "rule-pay":
			if action == "rule-pay" {
				if row.Status != "disputed" || strings.TrimSpace(in.Reason) == "" {
					c.Status(409)
					return
				}
				row.Reason += "\n裁定结算：" + strings.TrimSpace(in.Reason)
			} else if row.UserID != uid || row.Status != "assigned" {
				c.Status(409)
				return
			}
			rows, e := sess.Exec("UPDATE users SET frozen_balance=frozen_balance+? WHERE id=? AND is_active", row.Budget, row.Contractor)
			if e != nil {
				err = e
			} else if n, _ := rows.RowsAffected(); n != 1 {
				err = errors.New("接单人账户不可用")
			}
			if err == nil {
				var balance int64
				balance, err = billing.SpendableBalanceTx(sess, row.Contractor)
				if err == nil {
					_, err = sess.Insert(&model.BillingTransaction{UserID: row.Contractor, CorrID: fmt.Sprintf("market:%d:settle", row.ID), Type: "market_income", Credits: row.Budget, BalanceAfter: balance, Metrics: model.JSON{"project_id": row.ID, "destination": "frozen_balance"}})
				}
			}
			row.Status = "completed"
		case "delist":
			if row.Status != "approved" || row.Contractor != 0 {
				c.Status(409)
				return
			}
			delta = row.Budget
			row.Status = "delisted"
		case "cancel":
			if row.UserID != uid || row.Kind != "project" || (row.Status != "approved" && row.Status != "pending") {
				c.Status(409)
				return
			}
			delta = row.Budget
			row.Status = "cancelled"
		}
		row.Revision++
		if err == nil {
			if row.ID == 0 {
				_, err = sess.Insert(&row)
			} else {
				_, err = sess.ID(row.ID).AllCols().Update(&row)
			}
		}
		if err == nil && delta != 0 {
			err = marketBudget(sess, &row, delta)
		}
		if err != nil {
			c.JSON(409, gin.H{"error": "操作未完成，请检查项目可用通用积分及记录状态"})
			return
		}
		if err = sess.Commit(); err != nil {
			c.JSON(500, gin.H{"error": "请刷新确认操作结果"})
			return
		}
		if delta != 0 && cache.Client != nil {
			billing.InvalidateBalanceCache(context.Background(), row.UserID)
		}
		c.JSON(200, row)
	}
}

func marketBudget(sess *xorm.Session, row *model.MarketListing, delta int64) error {
	if _, err := sess.Exec("SELECT pg_advisory_xact_lock(20260617, ?)", row.UserID); err != nil {
		return err
	}
	var user model.User
	found, err := sess.SQL("SELECT id,balance,reward_balance,is_active FROM users WHERE id=? FOR UPDATE", row.UserID).Get(&user)
	if err != nil {
		return err
	}
	if !found || (delta < 0 && (!user.IsActive || user.Balance < -delta)) {
		return errors.New("项目可用通用积分不足")
	}
	rewardDelta := min(row.HeldReward, delta)
	if delta < 0 {
		rewardDelta = -min(-delta, max(user.RewardBalance, 0))
	}
	row.HeldReward -= rewardDelta
	if _, err = sess.ID(row.ID).Cols("held_reward").Update(row); err != nil {
		return err
	}
	result, err := sess.Exec("UPDATE users SET balance=balance+?,reward_balance=reward_balance+? WHERE id=?", delta, rewardDelta, row.UserID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errors.New("项目可用通用积分不足")
	}
	balance, err := billing.SpendableBalanceTx(sess, row.UserID)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("market:%d:%d", row.ID, row.Revision)
	kind := "market_hold"
	if delta > 0 {
		kind = "market_release"
	}
	if _, err = sess.Insert(&model.BillingTransaction{UserID: row.UserID, CorrID: key, Type: kind, Credits: max(delta, -delta), BalanceAfter: balance}); err != nil {
		return err
	}
	_, err = sess.Insert(&model.BalanceSyncJob{UserID: row.UserID, Delta: delta, Reason: kind, CorrID: key, Status: "pending"})
	return err
}
