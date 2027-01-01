package handler

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/inputaudit"
	"fanapi/internal/middleware"
	"fanapi/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Lists contain metadata only. Fetching any retained text requires a separate,
// audited request and a new retention check.
const inputReviewListSQL = `WITH records AS MATERIALIZED (
 SELECT i.user_id,i.corr_id,i.part,i.created_at,i.truncated,r.slot,r.codes,
 CASE WHEN r.slot IS NULL THEN 'pending' WHEN cardinality(r.codes)>0 THEN 'flagged' ELSE 'clear' END AS status
 FROM recent_user_inputs i LEFT JOIN input_review_results r USING(corr_id,part)
 WHERE ($1::bigint=0 OR i.user_id=$1) AND ($2::bigint=0 OR r.slot=$2)
), filtered AS (
 SELECT * FROM records WHERE ($3::text='all' OR status=$3) AND ($4::text='' OR $4=ANY(codes))
), page AS (
 SELECT * FROM filtered ORDER BY created_at DESC,corr_id,part LIMIT 25 OFFSET $5
), runs AS (
 SELECT slot,checked_at,failed,scanned,flagged,flagged_users,categories FROM input_review_runs
 WHERE checked_at>statement_timestamp()-interval '24 hours' ORDER BY slot DESC LIMIT 24
)
SELECT json_build_object(
 'runs',coalesce((SELECT json_agg(runs ORDER BY slot DESC) FROM runs),'[]'),
 'total',(SELECT count(*) FROM filtered),
 'summary',(SELECT json_build_object('total',count(*),'pending',count(*) FILTER(WHERE status='pending'),
 'flagged',count(*) FILTER(WHERE status='flagged'),'users',count(DISTINCT user_id) FILTER(WHERE status='flagged')) FROM records),
 'items',coalesce((SELECT json_agg(q ORDER BY created_at DESC,corr_id,part) FROM (
 SELECT p.*,u.username FROM page p JOIN users u ON u.id=p.user_id) q),'[]'),
 'next',to_timestamp((floor(extract(epoch from now())/3600)+1)*3600)
)`

func allowReview(c *gin.Context) bool {
	c.Header("Cache-Control", "private, no-store")
	if !middleware.IsRootAdmin(getAdminID(c)) || c.GetString("role") != "admin" {
		c.AbortWithStatusJSON(403, gin.H{"error": "仅主管理员可查看输入审查"})
		return false
	}
	if !inputaudit.Enabled() {
		c.AbortWithStatusJSON(503, gin.H{"error": "当前节点未启用输入审查"})
		return false
	}
	return true
}

func AdminInputReviews(c *gin.Context) {
	if !allowReview(c) {
		return
	}
	uid, e1 := strconv.ParseInt(c.DefaultQuery("user_id", "0"), 10, 64)
	slot, e2 := strconv.ParseInt(c.DefaultQuery("slot", "0"), 10, 64)
	page, e3 := strconv.Atoi(c.DefaultQuery("page", "1"))
	status := c.DefaultQuery("status", "all")
	category := c.Query("category")
	if e1 != nil || e2 != nil || e3 != nil || uid < 0 || slot < 0 || page < 1 || page > 100000 || len(category) > 32 ||
		(status != "all" && status != "flagged" && status != "pending" && status != "clear") {
		c.JSON(400, gin.H{"error": "请检查用户 ID、检测批次和筛选条件"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	var result []byte
	if err := db.Engine.DB().DB.QueryRowContext(ctx, inputReviewListSQL, uid, slot, status, category, (page-1)*25).Scan(&result); err != nil {
		c.JSON(500, gin.H{"error": "读取检测报告失败，请稍后重试"})
		return
	}
	c.Data(200, "application/json; charset=utf-8", result)
}

func AdminInputDetail(c *gin.Context) {
	if !allowReview(c) {
		return
	}
	id, e := uuid.Parse(c.Param("corr"))
	part, e2 := strconv.ParseInt(c.Param("part"), 10, 32)
	if e != nil || e2 != nil || part < 0 {
		c.JSON(400, gin.H{"error": "记录标识无效"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	var text string
	var uid int64
	var expires time.Time
	err := db.Engine.DB().DB.QueryRowContext(ctx, `SELECT user_id,input_text,created_at+interval '24 hours' FROM recent_user_inputs WHERE corr_id=$1 AND part=$2`, id.String(), part).Scan(&uid, &text, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(404, gin.H{"error": "记录不存在或已超过 24 小时"})
		return
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "读取输入失败"})
		return
	}
	audit := model.AdminAuditLog{AdminID: getAdminID(c), Action: "read", ResourceType: "input_review", ResourceID: uid,
		Summary: "查看用户输入", Detail: model.JSON{"corr_id": id.String(), "part": part}, IP: c.ClientIP(), CreatedAt: time.Now()}
	if _, err = db.Engine.Context(ctx).Insert(&audit); err != nil {
		c.JSON(500, gin.H{"error": "无法登记访问审计，未返回输入内容"})
		return
	}
	c.JSON(200, gin.H{"text": text, "expires": expires})
}
