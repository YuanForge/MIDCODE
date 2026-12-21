package handler

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"fanapi/internal/service"

	"github.com/gin-gonic/gin"
)

// GetInviteInfo 返回当前用户的邀请码、已邀请人数、冻结积分余额。
//
// @Summary      查询邀请信息
// @Description  返回邀请码、邀请人数及冻结积分（待解冻返佣）
// @Tags         邀请
// @Security     BearerAuth
// @Success      200  {object}  object{invite_code=string,invite_count=int,frozen_balance=int,inviter_id=int,can_bind=bool,binding_deadline=string}
// @Router       /user/invite [get]
func GetInviteInfo(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)

	var user model.User
	if found, err := db.Engine.ID(userID).Cols("invite_code", "frozen_balance", "inviter_id", "created_at").Get(&user); err != nil || !found {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取用户信息失败"})
		return
	}

	// 兼容旧账号：若邀请码为空则自动生成并持久化
	if user.InviteCode == "" {
		code := generateInviteCode()
		if n, err := db.Engine.Exec(
			"UPDATE users SET invite_code = $1 WHERE id = $2 AND (invite_code IS NULL OR invite_code = '')",
			code, userID,
		); err == nil {
			if rows, _ := n.RowsAffected(); rows > 0 {
				user.InviteCode = code
			}
		}
		// 若并发导致 UPDATE 未命中（其他实例已写入），重新读一次
		if user.InviteCode == "" {
			db.Engine.ID(userID).Cols("invite_code").Get(&user) //nolint:errcheck
		}
	}

	count, _ := db.Engine.Where("inviter_id = ?", userID).Count(&model.User{})
	deadline := service.InviteBindingDeadline(user.CreatedAt)

	c.JSON(http.StatusOK, gin.H{
		"invite_code":      user.InviteCode,
		"invite_count":     count,
		"frozen_balance":   user.FrozenBalance,
		"inviter_id":       user.InviterID,
		"can_bind":         service.CanBindInvite(user.CreatedAt, user.InviterID, time.Now()),
		"binding_deadline": deadline,
	})
}

// BindInviteCode 允许注册七天内且尚未绑定上级的用户补填邀请码。
//
// @Summary      绑定上级邀请码
// @Description  注册七天内补填邀请码；每个用户只能绑定一次，且不能形成邀请循环。
// @Tags         邀请
// @Security     BearerAuth
// @Param        body  body      object{invite_code=string}  true  "邀请码"
// @Success      200   {object}  object{inviter_id=int,message=string}
// @Failure      400   {object}  object  "绑定失败"
// @Router       /user/invite/bind [post]
func BindInviteCode(c *gin.Context) {
	var req struct {
		InviteCode string `json:"invite_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入邀请码"})
		return
	}

	userID := c.MustGet("user_id").(int64)
	inviterID, err := service.BindInviteCode(c.Request.Context(), userID, req.InviteCode)
	if err != nil {
		status := http.StatusBadRequest
		message := err.Error()
		known := []error{
			service.ErrInviteCodeRequired,
			service.ErrInviteCodeInvalid,
			service.ErrInviteAlreadyBound,
			service.ErrInviteBindingExpired,
			service.ErrInviteSelf,
			service.ErrInviteCycle,
			service.ErrInviteChainInvalid,
		}
		isKnown := false
		for _, candidate := range known {
			if errors.Is(err, candidate) {
				isKnown = true
				break
			}
		}
		if !isKnown {
			status = http.StatusInternalServerError
			message = "绑定邀请码失败，请稍后重试"
		}
		c.JSON(status, gin.H{"error": message})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "邀请码绑定成功", "inviter_id": inviterID})
}

// ConvertFrozenBalance 将冻结积分转为可用积分。
//
// @Summary      解冻积分
// @Description  将指定数量的冻结返佣积分转换为可用余额
// @Tags         邀请
// @Security     BearerAuth
// @Param        body  body      object{amount=int}  true  "解冻数量（单位：积分，0 表示全部）"
// @Success      200   {object}  object{converted=int,available_balance=int}
// @Router       /user/invite/convert [post]
func ConvertFrozenBalance(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)

	var req struct {
		Amount int64 `json:"amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var user model.User
	if found, err := db.Engine.ID(userID).Cols("frozen_balance").Get(&user); err != nil || !found {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取用户信息失败"})
		return
	}

	toConvert := req.Amount
	if toConvert <= 0 || toConvert > user.FrozenBalance {
		toConvert = user.FrozenBalance
	}
	if toConvert <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无可用冻结积分"})
		return
	}

	// 原子操作：减少 frozen_balance，增加可用余额。Redis 只作为缓存，失败不影响账务。
	n, err := db.Engine.Exec(
		"UPDATE users SET frozen_balance = frozen_balance - $1, balance = balance + $1, reward_balance = reward_balance + $1 WHERE id = $2 AND frozen_balance >= $1",
		toConvert, userID,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解冻失败，请稍后重试"})
		return
	}
	affected, _ := n.RowsAffected()
	if affected == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "冻结积分不足"})
		return
	}

	billing.InvalidateBalanceCache(c.Request.Context(), userID)

	newBalance, _ := billing.GetBalance(c.Request.Context(), userID)
	c.JSON(http.StatusOK, gin.H{
		"converted":         toConvert,
		"available_balance": newBalance,
	})
}

// generateInviteCode 生成 16 位十六进制邀请码（本包内使用）。
func generateInviteCode() string {
	b := make([]byte, 8)
	rand.Read(b) //nolint:errcheck
	return hex.EncodeToString(b)
}

// Include holds for in-flight requests, as the original ledger sum did.
// dashboard_credit_daily subtracts these and would change the invitation totals.
const inviteeListSQL = `WITH invitees AS MATERIALIZED (
 SELECT id,username,created_at FROM users WHERE inviter_id=$1 ORDER BY created_at DESC LIMIT 200
), spent AS (
 SELECT d.user_id,sum(d.credits)/1000000.0 AS total_spend
 FROM (SELECT user_id,credits FROM dashboard_credit_base
       UNION ALL SELECT user_id,credits FROM dashboard_credit_changes) d
 JOIN invitees i ON i.id=d.user_id GROUP BY d.user_id
), paid AS (
 SELECT p.user_id,sum(p.amount) AS total_recharge FROM payment_orders p
 JOIN invitees i ON i.id=p.user_id WHERE p.status='paid' GROUP BY p.user_id
)
SELECT i.id,i.username,coalesce(p.total_recharge,0) AS total_recharge,
 coalesce(s.total_spend,0) AS total_spend,i.created_at
FROM invitees i LEFT JOIN paid p ON p.user_id=i.id LEFT JOIN spent s ON s.user_id=i.id
ORDER BY i.created_at DESC`

// GetInviteeList 返回当前用户邀请的用户列表，包含用户名、累计充值额、累计消费额。
// GET /user/invite/list
func GetInviteeList(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)

	type inviteeRow struct {
		ID            int64     `json:"id" xorm:"id"`
		Username      string    `json:"username" xorm:"username"`
		TotalRecharge float64   `json:"total_recharge" xorm:"total_recharge"`
		TotalSpend    float64   `json:"total_spend" xorm:"total_spend"`
		CreatedAt     time.Time `json:"created_at" xorm:"created_at"`
	}

	var rows []inviteeRow
	err := db.Engine.Context(c.Request.Context()).SQL(inviteeListSQL, userID).Find(&rows)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询失败"})
		return
	}
	if rows == nil {
		rows = []inviteeRow{}
	}
	c.JSON(http.StatusOK, gin.H{"invitees": rows})
}
