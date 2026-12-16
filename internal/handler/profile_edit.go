package handler

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"net/http"
	"regexp"
	"strings"

	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

var profileName = regexp.MustCompile(`^[\p{L}\p{N}_.-]{3,32}$`)

// Only persist a small, re-encoded JPEG. Empty resets to initials.
func profileAvatar(value string) (string, bool) {
	if value == "" {
		return "", true
	}
	const prefix = "data:image/jpeg;base64,"
	raw, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return "", false
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != cfg.Height || cfg.Width > 256 || cfg.Width < 1 {
		return "", false
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return "", false
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}) != nil {
		return "", false
	}
	return prefix + base64.StdEncoding.EncodeToString(out.Bytes()), true
}

func (h *AuthHandler) UpdateProfile(c *gin.Context) {
	if auth := c.GetString("auth_type"); auth != "jwt" && auth != "jwt_with_key" {
		c.JSON(403, gin.H{"error": "请登录后修改资料"})
		return
	}
	var req struct {
		Username *string `json:"username"`
		Avatar   *string `json:"avatar"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 192<<10)
	if c.ShouldBindJSON(&req) != nil || (req.Username == nil && req.Avatar == nil) {
		c.JSON(400, gin.H{"error": "请提供有效的用户名或头像"})
		return
	}
	changes := map[string]interface{}{}
	if req.Username != nil {
		name := strings.TrimSpace(*req.Username)
		if !profileName.MatchString(name) {
			c.JSON(400, gin.H{"error": "用户名需为 3–32 位字母、汉字、数字、点、下划线或短横线"})
			return
		}
		changes["username"] = name
	}
	if req.Avatar != nil {
		value, ok := profileAvatar(*req.Avatar)
		if !ok {
			c.JSON(400, gin.H{"error": "头像无效，请重新选择图片"})
			return
		}
		changes["avatar"] = value
	}
	n, err := db.Engine.Table(new(model.User)).ID(c.MustGet("user_id").(int64)).Update(changes)
	var conflict *pq.Error
	if errors.As(err, &conflict) && conflict.Code == "23505" {
		c.JSON(409, gin.H{"error": "该用户名已被使用"})
		return
	}
	if err != nil || n != 1 {
		c.JSON(500, gin.H{"error": "保存资料失败，请稍后重试"})
		return
	}
	c.JSON(200, gin.H{"success": true})
}
