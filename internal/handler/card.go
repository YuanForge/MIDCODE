package handler

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/model"
	"fanapi/internal/service"

	"github.com/gin-gonic/gin"
)

// POST /admin/cards/generate
// Body: { "count": 10, "credits": 10000000, "note": "批次A", "vendor_id": 5 }
func GenerateCards(c *gin.Context) {
	var req struct {
		Count    int    `json:"count" binding:"required,min=1,max=500"`
		Credits  int64  `json:"credits" binding:"required,min=1"`
		Note     string `json:"note"`
		VendorID *int64 `json:"vendor_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	adminID := c.GetInt64("user_id")

	// 生成批次 ID
	batchIDBytes := make([]byte, 8)
	if _, err := rand.Read(batchIDBytes); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成批次ID失败"})
		return
	}
	batchID := fmt.Sprintf("BATCH-%s", strings.ToUpper(hex.EncodeToString(batchIDBytes)))

	cards := make([]*model.Card, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		code, err := genCode()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "生成卡密失败"})
			return
		}
		cards = append(cards, &model.Card{
			Code:      code,
			Credits:   req.Credits,
			Status:    "unused",
			Note:      req.Note,
			BatchID:   batchID,
			VendorID:  req.VendorID,
			CreatedBy: adminID,
		})
	}

	sess := db.Engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "事务开启失败"})
		return
	}

	// 创建批次记录
	batch := &model.CardBatch{
		BatchID:   batchID,
		Note:      req.Note,
		Credits:   req.Credits,
		Count:     req.Count,
		CreatedBy: adminID,
	}
	if _, err := sess.Insert(batch); err != nil {
		_ = sess.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建批次失败，请稍后重试"})
		return
	}

	// 获取生成的批次 ID，关联到所有卡密
	for i := range cards {
		cards[i].CardBatchID = batch.ID
	}

	if _, err := sess.Insert(&cards); err != nil {
		_ = sess.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成卡密失败，请稍后重试"})
		return
	}
	if err := sess.Commit(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "提交失败，请稍后重试"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"cards": cards, "count": len(cards), "batch_id": batchID})
}

// Keep sensitive search text out of URLs and access logs.
func SearchCards(c *gin.Context) {
	var req struct {
		Code string `json:"code" binding:"max=128"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "卡密搜索条件无效"})
		return
	}
	listCards(c, strings.ToUpper(strings.TrimSpace(req.Code)))
}

func ListCards(c *gin.Context) {
	listCards(c, "")
}

func listCards(c *gin.Context, code string) {
	column := c.DefaultQuery("time_field", "created_at")
	if column != "created_at" && column != "used_at" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "时间类型无效"})
		return
	}
	start, startErr := parseDateTime(c.Query("start_at"), false)
	end, endErr := parseDateTime(c.Query("end_at"), true)
	if startErr != nil || endErr != nil || (!end.IsZero() && start.After(end)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "时间范围无效，请检查开始和结束时间"})
		return
	}
	status := c.Query("status") // "", "unused", "used"
	usedBy := strings.TrimSpace(c.Query("used_by"))
	var userID int64
	if usedBy != "" {
		var err error
		userID, err = strconv.ParseInt(usedBy, 10, 64)
		if err != nil || userID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "兑换用户 ID 必须为正整数"})
			return
		}
	}
	email := strings.TrimSpace(c.Query("used_email"))
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 20
	}

	sess := db.Engine.NewSession().OrderBy("id DESC")
	defer sess.Close()
	if code != "" {
		sess.Where("strpos(upper(code), ?) > 0", code)
	}
	// Both card timestamps are stored without time zone. Bind wall times in
	// the same location XORM uses when writing the rows.
	loc := db.Engine.GetTZDatabase()
	if !start.IsZero() {
		sess.Where(column+" >= ?", start.In(loc))
	}
	if !end.IsZero() {
		// The date/time picker displays whole seconds, including the final second.
		sess.Where(column+" < ?", end.Truncate(time.Second).Add(time.Second).In(loc))
	}
	if status != "" {
		sess.Where("status = ?", status)
	}
	if userID > 0 {
		sess.Where("used_by = ?", userID)
	}
	if email != "" {
		sess.Where("used_by IN (SELECT id FROM users WHERE LOWER(email) = LOWER(?))", email)
	}

	var cards []model.Card
	total, err := sess.Limit(size, (page-1)*size).FindAndCount(&cards)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询失败，请稍后重试"})
		return
	}
	userIDs := make([]int64, 0, len(cards))
	for _, card := range cards {
		if card.UsedBy > 0 {
			userIDs = append(userIDs, card.UsedBy)
		}
	}
	users := make(map[int64]model.User)
	if len(userIDs) > 0 {
		var found []model.User
		if err := db.Engine.In("id", userIDs).Cols("id", "username", "email").Find(&found); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询兑换用户失败，请稍后重试"})
			return
		}
		for _, user := range found {
			users[user.ID] = user
		}
	}
	type cardWithUser struct {
		model.Card
		UsedUsername string  `json:"used_username"`
		UsedEmail    *string `json:"used_email"`
	}
	result := make([]cardWithUser, 0, len(cards))
	for _, card := range cards {
		item := cardWithUser{Card: card}
		if card.UsedBy > 0 {
			user := users[card.UsedBy]
			item.UsedUsername, item.UsedEmail = user.Username, user.Email
		}
		result = append(result, item)
	}
	c.JSON(http.StatusOK, gin.H{"cards": result, "total": total})
}

// DELETE /admin/cards/:id  — 删除未使用的卡密
func DeleteCard(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	var card model.Card
	if found, _ := db.Engine.ID(id).Get(&card); !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if card.Status != "unused" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能删除未使用的卡密"})
		return
	}
	if _, err := db.Engine.ID(id).Delete(new(model.Card)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除失败，请稍后重试"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "卡密已删除"})
}

// POST /user/cards/redeem
// Body: { "code": "FANAPI-XXXXXXXXXXXXXXXX" }
func RedeemCard(c *gin.Context) {
	if !allowCreditAttempt(c, "redeem") {
		return
	}
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	code := strings.TrimSpace(strings.ToUpper(req.Code))
	userID := c.GetInt64("user_id")

	// 使用数据库乐观锁：先查再 CAS 更新
	var card model.Card
	if found, _ := db.Engine.Where("code = ?", code).Get(&card); !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "卡密不存在"})
		return
	}
	if card.Status != "unused" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "卡密已被使用"})
		return
	}

	now := time.Now()
	updated, err := db.Engine.Where("id = ? AND status = 'unused'", card.ID).
		Cols("status", "used_by", "used_at").
		Update(&model.Card{Status: "used", UsedBy: userID, UsedAt: &now})
	if err != nil || updated == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "兑换失败，请重试"})
		return
	}

	// 写充值流水并加余额
	corrID := fmt.Sprintf("card-%d-%d", card.ID, userID)
	metrics := model.JSON{
		"source":             "card",
		"card_id":            card.ID,
		"billing_dedupe_key": corrID,
	}
	if err := service.WriteTx(c.Request.Context(), userID, 0, 0, 0, corrID, "recharge", card.Credits, 0, 0, metrics); err != nil {
		if errors.Is(err, service.ErrDuplicateBillingTransaction) {
			c.JSON(http.StatusOK, gin.H{
				"credits": card.Credits,
				"message": fmt.Sprintf("鍏戞崲鎴愬姛锛屽凡鍏呭€?楼%.4f", float64(card.Credits)/1e6),
			})
			return
		}
		// 回滚卡密状态，让用户可以重试
		db.Engine.Where("id = ? AND status = 'used' AND used_by = ?", card.ID, userID).
			Cols("status", "used_by", "used_at").
			Update(&model.Card{Status: "unused"})
		c.JSON(http.StatusInternalServerError, gin.H{"error": "充值失败，卡密已自动恢复，请重试"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"credits": card.Credits,
		"message": fmt.Sprintf("兑换成功，已充值 ¥%.4f", float64(card.Credits)/1e6),
	})
}

// GET /user/cards/redeem-history?page=1&size=20
// 查询当前用户的兑换记录
func GetRedeemHistory(c *gin.Context) {
	userID := c.GetInt64("user_id")
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 20
	}

	var records []model.Card
	total, err := db.Engine.
		Where("used_by = ? AND status = 'used'", userID).
		OrderBy("used_at DESC").
		Limit(size, (page-1)*size).
		FindAndCount(&records)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"records": records, "total": total})
}

// genCode 生成随机卡密，格式：FANAPI-XXXXXXXXXXXXXXXX（16位大写hex）
func genCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "FANAPI-" + strings.ToUpper(hex.EncodeToString(b)), nil
}
