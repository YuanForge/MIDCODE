package handler

import (
	"net/http"
	"strings"

	"fanapi/internal/db"
	"fanapi/internal/model"
	"fanapi/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// publicSettingKeys lists keys that are safe to expose to all visitors.
var publicSettingKeys = map[string]bool{
	"site_name":                    true,
	"seo_title":                    true,
	"seo_description":              true,
	"logo_url":                     true,
	"theme_color":                  true,
	"header_html":                  true,
	"footer_html":                  true,
	"tutorial_markdown":            true,
	"epay_enabled":                 true,
	"pay_apply_enabled":            true,
	"shouqianba_enabled":           true,
	"notice_title":                 true,
	"notice_content":               true,
	"contact_info":                 true,
	"qrcode_url":                   true,
	"card_purchase_url":            true,
	"recharge_plans":               true,
	"recharge_allow_custom":        true,
	"qq_group_url":                 true,
	"wechat_cs_url":                true,
	"default_rebate_ratio":         true,
	"default_vendor_commission":    true,
	"wechat_pay_enabled":           true,
	"alipay_enabled":               true,
	"show_low_price_key":           true,
	"user_agreement_url":           true,
	"user_agreement_content":       true,
	"creation_inspiration_gallery": true,
}

var sensitiveSettingKeywords = []string{
	"secret",
	"password",
	"token",
	"private",
	"merchant",
	"app_id",
	"app_secret",
	"pro_key",
	"public_key",
	"api_key",
	"webhook",
}

// GetSettings returns all settings (admin only).
func GetSettings(c *gin.Context) {
	var settings []model.SystemSetting
	if err := db.Engine.Find(&settings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取配置失败，请稍后重试"})
		return
	}
	result := make(map[string]string, len(settings))
	for _, s := range settings {
		result[s.Key] = maskSettingValue(s.Key, s.Value)
	}
	c.JSON(http.StatusOK, gin.H{"settings": result})
}

// UpdateSettings upserts one or more settings (admin only).
func UpdateSettings(c *gin.Context) {
	var updates map[string]string
	if err := c.ShouldBindJSON(&updates); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	for key := range updates {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), service.USDCNYExchangeRateSettingKey) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "汇率配置由系统自动维护，不允许手工修改"})
			return
		}
	}
	for key, value := range updates {
		existing := &model.SystemSetting{}
		found, err := db.Engine.Where("key = ?", key).Get(existing)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存配置失败，请稍后重试"})
			return
		}
		if found {
			existing.Value = value
			if _, err := db.Engine.Where("key = ?", key).Cols("value").Update(existing); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "保存配置失败，请稍后重试"})
				return
			}
		} else {
			if _, err := db.Engine.Insert(&model.SystemSetting{Key: key, Value: value}); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "保存配置失败，请稍后重试"})
				return
			}
		}
	}
	service.InvalidateSystemSettingCache()
	c.JSON(http.StatusOK, gin.H{"message": "设置已更新"})
}

// GetPublicSettings returns only the public-facing settings (no admin required).
func GetPublicSettings(c *gin.Context) {
	if db.Engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "系统维护中，服务暂时不可用，请加入 QQ 群 767281836 获取最新通知",
			"code":  "SERVICE_UNAVAILABLE",
		})
		return
	}
	var settings []model.SystemSetting
	if err := db.Engine.Find(&settings); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "系统维护中，服务暂时不可用，请加入 QQ 群 767281836 获取最新通知",
			"code":  "SERVICE_UNAVAILABLE",
		})
		return
	}
	result := make(map[string]string)
	for _, s := range settings {
		if publicSettingKeys[s.Key] {
			result[s.Key] = s.Value
		}
	}
	c.JSON(http.StatusOK, gin.H{"settings": result})
}

func maskSettingValue(key, value string) string {
	if value == "" || !isSensitiveSettingKey(key) {
		return value
	}
	if len(value) <= 8 {
		return "********"
	}
	return value[:4] + "********" + value[len(value)-4:]
}

func isSensitiveSettingKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	for _, keyword := range sensitiveSettingKeywords {
		if strings.Contains(normalized, keyword) {
			return true
		}
	}
	return false
}

// AdminVerifyPassword verifies the current admin's password for sensitive operations.
func AdminVerifyPassword(c *gin.Context) {
	userID, _ := c.Get("user_id")
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Password == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入密码"})
		return
	}
	var user model.User
	found, err := db.Engine.ID(userID).Cols("password_hash").Get(&user)
	if err != nil || !found {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户不存在"})
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "密码错误"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
