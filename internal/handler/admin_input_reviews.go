package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fanapi/internal/db"
	"fanapi/internal/inputaudit"
	"fanapi/internal/middleware"
	"fanapi/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Lists contain metadata only. Fetching any retained text requires a separate,
// audited request and a new retention check.
const inputReviewListSQL = `WITH records AS MATERIALIZED (
 SELECT i.user_id,i.corr_id,i.part,i.created_at,i.truncated,r.slot,r.codes,r.ai_state,r.ai->>'risk' AS risk,r.ai->>'code' AS ai_code,
 CASE WHEN r.slot IS NULL THEN 'pending' WHEN r.decision<>'' THEN r.decision WHEN cardinality(r.codes)>0 OR r.ai->>'risk' IN ('medium','high') THEN 'flagged' ELSE 'clear' END AS status
 FROM recent_user_inputs i LEFT JOIN input_review_results r USING(corr_id,part)
 WHERE ($1::bigint=0 OR i.user_id=$1) AND ($2::bigint=0 OR r.slot=$2)
), filtered AS (
 SELECT * FROM records WHERE ($3::text='all' OR status=$3) AND ($4::text='' OR $4=ANY(codes) OR $4=ai_code)
), page AS (
 SELECT * FROM filtered ORDER BY CASE WHEN status='flagged' THEN CASE risk WHEN 'high' THEN 0 WHEN 'medium' THEN 1 WHEN 'low' THEN 3 ELSE 2 END ELSE 4 END,created_at DESC,corr_id,part LIMIT 25 OFFSET $5
), runs AS (
 SELECT h.slot,h.checked_at,h.failed,h.scanned,h.flagged AS matched,h.categories,h.ai_calls,h.ai_planned,
 coalesce(s.ai_done,0) ai_done,coalesce(s.ai_high,0) ai_high,coalesce(s.ai_medium,0) ai_medium,
 coalesce(s.ai_waiting,0) ai_waiting,coalesce(s.ai_failed,0) ai_failed,coalesce(s.ai_sampled,0) ai_sampled,
 coalesce(s.open_count,0) AS flagged,coalesce(s.open_users,0) AS flagged_users,
 coalesce(s.approved,0) approved,coalesce(s.violation,0) violation FROM input_review_runs h LEFT JOIN (
 SELECT r.slot,
 count(*) FILTER(WHERE r.ai_state='done') ai_done,
 count(*) FILTER(WHERE r.ai_state='done' AND cardinality(r.codes)=0) ai_sampled,
 count(*) FILTER(WHERE r.ai->>'risk'='high') ai_high,
 count(*) FILTER(WHERE r.ai->>'risk'='medium') ai_medium,
 count(*) FILTER(WHERE r.ai_state IN ('queued','running','retry')) ai_waiting,
 count(*) FILTER(WHERE r.ai_state='failed') ai_failed,
 count(*) FILTER(WHERE r.decision='' AND (cardinality(r.codes)>0 OR r.ai->>'risk' IN ('medium','high'))) open_count,
 count(DISTINCT i.user_id) FILTER(WHERE r.decision='' AND (cardinality(r.codes)>0 OR r.ai->>'risk' IN ('medium','high'))) open_users,
 count(*) FILTER(WHERE r.decision='approved') approved,count(*) FILTER(WHERE r.decision='violation') violation
 FROM input_review_results r JOIN recent_user_inputs i USING(corr_id,part)
 WHERE cardinality(r.codes)>0 OR r.ai_state<>'' GROUP BY r.slot) s ON s.slot=h.slot
 WHERE checked_at>statement_timestamp()-interval '24 hours' ORDER BY slot DESC LIMIT 24
)
SELECT json_build_object(
 'runs',coalesce((SELECT json_agg(runs ORDER BY slot DESC) FROM runs),'[]'),
 'total',(SELECT count(*) FROM filtered),
 'summary',(SELECT json_build_object('total',count(*),'pending',count(*) FILTER(WHERE status='pending'),
 'approved',count(*) FILTER(WHERE status='approved'),'violation',count(*) FILTER(WHERE status='violation'),
 'flagged',count(*) FILTER(WHERE status='flagged'),'users',count(DISTINCT user_id) FILTER(WHERE status='flagged')) FROM records),
 'items',coalesce((SELECT json_agg(q ORDER BY CASE WHEN status='flagged' THEN CASE risk WHEN 'high' THEN 0 WHEN 'medium' THEN 1 WHEN 'low' THEN 3 ELSE 2 END ELSE 4 END,created_at DESC,corr_id,part) FROM (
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
		(status != "all" && status != "flagged" && status != "pending" && status != "clear" && status != "approved" && status != "violation") {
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
	var codes pq.StringArray
	var decision, note, aiState string
	var rawAI []byte
	var reviewer, version int64
	var reviewed *time.Time
	err := db.Engine.DB().DB.QueryRowContext(ctx, `SELECT i.user_id,i.input_text,i.created_at+interval '24 hours',r.codes,coalesce(r.decision,''),coalesce(r.note,''),coalesce(r.reviewer,0),r.reviewed_at,coalesce(r.revision,0),coalesce(r.ai_state,''),r.ai
 FROM recent_user_inputs i LEFT JOIN input_review_results r USING(corr_id,part) WHERE i.corr_id=$1 AND i.part=$2`, id.String(), part).Scan(&uid, &text, &expires, &codes, &decision, &note, &reviewer, &reviewed, &version, &aiState, &rawAI)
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
	if !time.Now().Before(expires) {
		c.JSON(404, gin.H{"error": "记录已过期"})
		return
	}
	var ai *inputaudit.Assessment
	if len(rawAI) > 0 && json.Unmarshal(rawAI, &ai) != nil {
		ai = nil
	}
	c.JSON(200, gin.H{"text": text, "expires": expires, "ai_state": aiState, "ai": ai, "hits": inputaudit.LocateReview(text, codes, ai), "codes": []string(codes), "decision": decision, "note": note, "reviewer": reviewer, "reviewed_at": reviewed, "revision": version})
}

// A review is an annotation only. Never change user permissions or billing.
func AdminReviewDecision(c *gin.Context) {
	if !allowReview(c) {
		return
	}
	id, e := uuid.Parse(c.Param("corr"))
	part, e2 := strconv.ParseInt(c.Param("part"), 10, 32)
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
		Revision *int64 `json:"revision"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	if e != nil || e2 != nil || part < 0 || c.ShouldBindJSON(&req) != nil || req.Revision == nil || *req.Revision < 0 ||
		(req.Decision != "approved" && req.Decision != "violation" && req.Decision != "flagged") ||
		utf8.RuneCountInString(req.Note) > 300 || strings.ContainsRune(req.Note, 0) {
		c.JSON(400, gin.H{"error": "请检查复核结论和备注，备注最多 300 字"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	actor := getAdminID(c)
	// Fail closed if the audit insert fails. Do not copy the note or the original text into audit logs.
	var revision int64
	err := db.Engine.DB().DB.QueryRowContext(ctx, `WITH saved AS (
 UPDATE input_review_results r SET decision=CASE WHEN $3='flagged' THEN '' ELSE $3 END,
 ai_state=CASE WHEN r.ai_state IN ('running','queued','retry') THEN 'skipped' ELSE r.ai_state END,
 note=$4,reviewer=$5,reviewed_at=statement_timestamp(),revision=r.revision+1
 FROM recent_user_inputs i WHERE r.corr_id=$1 AND r.part=$2 AND (i.corr_id,i.part)=(r.corr_id,r.part)
 AND (cardinality(r.codes)>0 OR r.ai->>'risk' IN ('medium','high')) AND r.revision=$6 RETURNING i.user_id,r.corr_id,r.part,r.revision
 ), logged AS (
 INSERT INTO admin_audit_logs(admin_id,action,resource_type,resource_id,summary,detail,ip,created_at)
 SELECT $5,'review','input_review',user_id,'更新输入复核结论',jsonb_build_object('corr_id',corr_id,'part',part,'revision',revision),$7,now() FROM saved RETURNING id
 ) SELECT revision FROM saved,logged`, id.String(), part, req.Decision, strings.TrimSpace(req.Note), actor, *req.Revision, c.ClientIP()).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(409, gin.H{"error": "记录已更新、已过期或无需复核，请刷新列表"})
		return
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "复核未保存，请稍后重试"})
		return
	}
	c.JSON(200, gin.H{"revision": revision})
}
