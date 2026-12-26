package handler

import (
	"errors"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"fanapi/internal/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// POST /user/apikeys  (requires auth)
func (h *AuthHandler) CreateAPIKey(c *gin.Context) {
	var req struct {
		Name     string             `json:"name" binding:"required,max=64"`
		Limits   *service.KeyLimits `json:"limits"`
		GroupIDs []int64            `json:"group_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	userID := c.MustGet("user_id").(int64)
	rawKey, err := service.CreateAPIKeyWithGroups(c.Request.Context(), userID, req.Name, req.GroupIDs, h.cfg.APIKeySecret, req.Limits)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"key": rawKey, "note": "store this key safely, it will not be shown again"})
}

// GET /user/apikeys
func (h *AuthHandler) ListAPIKeys(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)
	if c.Query("view") == "dashboard" {
		type summary struct {
			ID                int64  `xorm:"'id'" json:"id"`
			Name              string `json:"name"`
			IsActive          bool   `json:"is_active"`
			KeyPrefix         string `json:"key_prefix"`
			NeedsGroupBinding bool   `json:"needs_group_binding"`
		}
		keys := []summary{}
		err := db.Engine.Context(c.Request.Context()).SQL(`SELECT k.id,k.name,k.is_active,left(k.key_hash,12) AS key_prefix,
 NOT EXISTS (SELECT 1 FROM api_key_model_groups b JOIN model_groups g ON g.id=b.group_id AND g.is_active
 JOIN model_providers p ON p.id=g.model_provider_id WHERE b.api_key_id=k.id) AS needs_group_binding
 FROM api_keys k WHERE k.user_id=? ORDER BY k.id DESC`, userID).Find(&keys)
		if err != nil {
			c.JSON(500, gin.H{"error": "密钥读取失败"})
			return
		}
		c.JSON(200, gin.H{"api_keys": keys})
		return
	}
	if c.Query("view") == "options" {
		var options []struct {
			ID   int64  `xorm:"'id'" json:"id"`
			Name string `json:"name"`
		}
		err := db.Engine.Context(c.Request.Context()).Table("api_keys").Where("user_id=?", userID).Cols("id", "name").Desc("id").Find(&options)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"api_keys": options})
		return
	}
	var keys []model.APIKey
	if err := db.Engine.Where("user_id = ?", userID).
		Cols("id", "name", "key_hash", "raw_key_enc", "credit_limit", "expires_at", "key_type", "is_active", "paused_by_user", "last_used_at", "created_at").
		Desc("id").
		Find(&keys); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	spendStats, err := loadAPIKeySpendStats(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	type apiKeyItem struct {
		service.KeyLimits
		ID            int64       `json:"id"`
		Name          string      `json:"name"`
		KeyType       string      `json:"key_type"`
		KeyPrefix     string      `json:"key_prefix"`
		RawKey        string      `json:"raw_key"`
		Viewable      bool        `json:"viewable"`
		IsActive      bool        `json:"is_active"`
		PausedByUser  bool        `json:"paused_by_user"`
		TotalConsumed int64       `json:"total_consumed"`
		TodayConsumed int64       `json:"today_consumed"`
		ModelGroups   interface{} `json:"model_groups"`
		NeedsBinding  bool        `json:"needs_group_binding"`
		LastUsedAt    interface{} `json:"last_used_at"`
		CreatedAt     interface{} `json:"created_at"`
	}

	bindings, err := service.ListUserKeyGroups(c.Request.Context(), userID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	items := make([]apiKeyItem, 0, len(keys))
	for _, k := range keys {
		rawKey := ""
		viewable := false
		if k.RawKeyEnc != "" {
			if decrypted, err := service.DecryptAPIKey(k.RawKeyEnc, h.cfg.APIKeySecret); err == nil {
				rawKey = decrypted
				viewable = true
			}
		}
		prefix := ""
		if len(k.KeyHash) >= 12 {
			prefix = k.KeyHash[:12]
		} else {
			prefix = k.KeyHash
		}
		keyType := k.KeyType
		if keyType == "" {
			keyType = "low_price"
		}
		stats := spendStats[k.ID]
		groups := bindings[k.ID]
		if groups == nil {
			groups = []service.APIKeyModelGroupView{}
		}
		items = append(items, apiKeyItem{
			KeyLimits:     service.KeyLimits{CreditLimit: k.CreditLimit, ExpiresAt: k.ExpiresAt},
			ID:            k.ID,
			Name:          k.Name,
			KeyType:       keyType,
			KeyPrefix:     prefix,
			RawKey:        rawKey,
			Viewable:      viewable,
			IsActive:      k.IsActive,
			PausedByUser:  k.PausedByUser,
			TotalConsumed: stats.TotalConsumed,
			TodayConsumed: stats.TodayConsumed,
			ModelGroups:   groups,
			NeedsBinding:  len(groups) == 0,
			LastUsedAt:    k.LastUsedAt,
			CreatedAt:     k.CreatedAt,
		})
	}

	c.JSON(http.StatusOK, gin.H{"api_keys": items})
}

// GET /user/model-groups
func (h *AuthHandler) ListAvailableModelGroups(c *gin.Context) {
	groups, err := service.ListAvailableAPIKeyModelGroups(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

// GET /user/apikeys/:id/model-groups
func (h *AuthHandler) ListAPIKeyModelGroups(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)
	keyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || keyID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "API Key ID invalid"})
		return
	}
	groups, err := service.ListAPIKeyModelGroups(c.Request.Context(), userID, keyID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

// PUT /user/apikeys/:id/model-groups
func (h *AuthHandler) ReplaceAPIKeyModelGroups(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)
	keyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || keyID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "API Key ID invalid"})
		return
	}
	var req struct {
		Limits   *service.KeyLimits `json:"limits"`
		GroupIDs []int64            `json:"group_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := service.ReplaceAPIKeyModelGroups(c.Request.Context(), userID, keyID, req.GroupIDs, req.Limits); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	groups, err := service.ListAPIKeyModelGroups(c.Request.Context(), userID, keyID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

// PATCH /user/apikeys/:id/status
func (h *AuthHandler) SetAPIKeyStatus(c *gin.Context) {
	if auth := c.GetString("auth_type"); auth != "jwt" && auth != "jwt_with_key" {
		c.JSON(http.StatusForbidden, gin.H{"error": "请登录后管理 API 密钥"})
		return
	}
	keyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || keyID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "密钥 ID 格式错误"})
		return
	}
	var req struct {
		IsActive *bool `json:"is_active" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "is_active 必须是布尔值"})
		return
	}
	if err := service.SetAPIKeyStatus(c.Request.Context(), c.GetInt64("user_id"), keyID, *req.IsActive); err != nil {
		switch {
		case errors.Is(err, service.ErrAPIKeyNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "密钥不存在或已被吊销，请刷新后重试"})
		case errors.Is(err, service.ErrAPIKeyExpired):
			c.JSON(http.StatusConflict, gin.H{"error": "密钥已过期，请先修改到期时间"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "密钥状态更新失败，请稍后重试"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": keyID, "is_active": *req.IsActive, "paused_by_user": !*req.IsActive})
}

// PATCH /user/apikeys/:id
func (h *AuthHandler) RenameAPIKey(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)
	keyID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || keyID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ID 格式错误"})
		return
	}
	var req struct {
		Name string `json:"name" binding:"required,max=64"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := service.RenameAPIKey(c.Request.Context(), userID, keyID, req.Name); err != nil {
		if errors.Is(err, service.ErrAPIKeyNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "API Key 不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "API Key 名称已更新"})
}

type apiKeySpendStats struct {
	TotalConsumed int64
	TodayConsumed int64
}

func loadAPIKeySpendStats(userID int64) (map[int64]apiKeySpendStats, error) {
	todayStart, todayEnd := shanghaiDayRange(time.Now())
	rows, err := db.Engine.QueryString(`WITH legacy AS (
 SELECT b.created_at::date AS day,-b.credits::numeric AS amount,
 (SELECT max(t.api_key_id) FROM billing_transactions t WHERE t.user_id=b.user_id
 AND t.corr_id=b.corr_id AND t.corr_id<>'' AND t.api_key_id>0 AND t.type IN (`+consumptionTransactionTypes+`)) AS api_key_id
 FROM billing_transactions b WHERE b.user_id=? AND b.type='refund' AND (b.api_key_id IS NULL OR b.api_key_id<=0) AND b.corr_id<>''
 ), amounts AS (
 SELECT api_key_id,day,credits AS amount FROM key_spend_base WHERE user_id=?
 UNION ALL SELECT api_key_id,day,credits FROM key_spend_changes WHERE user_id=?
 UNION ALL SELECT api_key_id,day,amount FROM legacy WHERE api_key_id>0
 ) SELECT api_key_id,sum(amount) AS total_consumed
 FROM amounts WHERE EXISTS(SELECT 1 FROM key_spend_ready) GROUP BY api_key_id
 UNION ALL SELECT -1,0 WHERE NOT EXISTS(SELECT 1 FROM key_spend_ready)`, userID, userID, userID)
	if err != nil || (len(rows) == 1 && rows[0]["api_key_id"] == "-1") {
		rows, err = rawAPIKeySpend(userID)
	}
	if err != nil {
		return nil, err
	}
	stats := make(map[int64]apiKeySpendStats, len(rows))
	for _, row := range rows {
		keyID := parseInt64Field(row, "api_key_id")
		if keyID <= 0 {
			continue
		}
		total := parseInt64Field(row, "total_consumed")

		if total < 0 {
			total = 0
		}

		stats[keyID] = apiKeySpendStats{TotalConsumed: total}
	}
	daily, err := db.Engine.QueryString(requestDayKeySpendSQL, userID, todayStart, todayEnd, userID, todayStart, todayStart)
	if err != nil {
		return nil, err
	}
	for _, row := range daily {
		keyID := parseInt64Field(row, "api_key_id")
		if keyID <= 0 {
			continue
		}
		v := stats[keyID]
		v.TodayConsumed = max(int64(0), parseInt64Field(row, "today_consumed"))
		stats[keyID] = v
	}
	return stats, nil
}

// Attribute each request to the first charge day, including later refunds.
const requestDayKeySpendSQL = `WITH today AS MATERIALIZED (
 SELECT corr_id, api_key_id, type, credits, created_at
 FROM billing_transactions
 WHERE user_id=? AND created_at>=? AND created_at<? AND type IN ('charge','hold','settle','refund')
), history AS (
 SELECT * FROM today UNION ALL
 SELECT b.corr_id,b.api_key_id,b.type,b.credits,b.created_at
 FROM (SELECT DISTINCT corr_id FROM today WHERE corr_id<>'') r
 JOIN billing_transactions b ON b.user_id=? AND b.corr_id=r.corr_id AND b.corr_id<>''
 WHERE b.created_at<? AND b.type IN ('charge','hold','settle','refund')
), requests AS (
 SELECT corr_id, COALESCE(MIN(created_at) FILTER (WHERE type<>'refund'),MIN(created_at)) AS usage_at,
        MAX(api_key_id) FILTER (WHERE type<>'refund' AND api_key_id>0) AS request_key
 FROM history WHERE corr_id<>'' GROUP BY corr_id
)
SELECT CASE WHEN h.api_key_id>0 THEN h.api_key_id WHEN h.type='refund' THEN r.request_key END AS api_key_id,
       SUM(CASE WHEN h.type='refund' THEN -h.credits ELSE h.credits END) AS today_consumed
FROM history h LEFT JOIN requests r ON r.corr_id=h.corr_id
WHERE COALESCE(r.usage_at,h.created_at)>=?
GROUP BY 1`

func rawAPIKeySpend(userID int64) ([]map[string]string, error) {
	return db.Engine.QueryString(`
		WITH corr_keys AS (
			SELECT corr_id, MAX(api_key_id) AS api_key_id
			FROM billing_transactions
			WHERE user_id = ? AND api_key_id > 0 AND corr_id <> ''
				AND type IN (`+consumptionTransactionTypes+`)
            AND corr_id IN (SELECT corr_id FROM billing_transactions WHERE user_id = ? AND (api_key_id IS NULL OR api_key_id <= 0) AND type = 'refund' AND corr_id <> '')
			GROUP BY corr_id
		), attributed AS (
			SELECT CASE
				WHEN bt.api_key_id > 0 THEN bt.api_key_id
				WHEN bt.type = 'refund' THEN COALESCE(ck.api_key_id, 0)
				ELSE 0
			END AS stats_api_key_id, bt.type, bt.credits, bt.created_at
			FROM billing_transactions bt
			LEFT JOIN corr_keys ck ON ck.corr_id = bt.corr_id
			WHERE bt.user_id = ?
		)
		SELECT stats_api_key_id AS api_key_id,
			COALESCE(SUM(CASE
				WHEN type IN (`+consumptionTransactionTypes+`) THEN credits
				WHEN type = 'refund' THEN -credits
				ELSE 0 END), 0) AS total_consumed
		FROM attributed
		WHERE stats_api_key_id > 0
		GROUP BY stats_api_key_id`, userID, userID, userID)
}

func parseInt64Field(row map[string]string, key string) int64 {
	v, _ := strconv.ParseInt(row[key], 10, 64)
	return v
}

// DELETE /user/apikeys/:id
func (h *AuthHandler) DeleteAPIKey(c *gin.Context) {
	userID := c.MustGet("user_id").(int64)
	keyID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || keyID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ID 格式错误"})
		return
	}
	err = service.DeleteAPIKey(c.Request.Context(), userID, keyID)
	if err != nil {
		if errors.Is(err, service.ErrAPIKeyNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "API Key 不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "API Key 已删除"})
}
