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

// Legacy automation-only predictions lack a harm assessment. Keep their
// evidence and original audit data, but present them as uncertain everywhere.
const legacyAutomation = `r.ai->>'risk'='high' AND r.ai->>'intent'='automation'`
const inputRisk = `CASE WHEN ` + legacyAutomation + ` THEN 'medium' ELSE r.ai->>'risk' END`
const inputNeedsReview = `r.ai_state='done' AND ((r.ai->>'risk'='medium' AND r.ai->>'intent'='unclear') OR (` + legacyAutomation + `))`

// High risk stays separate from the queue. An administrator can override it.
const inputCanDecide = `(` + inputNeedsReview + `) OR (r.ai_state='done' AND r.ai->>'risk'='high' AND r.ai->>'intent'='request')`

const inputReviewStatus = `CASE
 WHEN r.slot IS NULL THEN 'pending'
 WHEN r.decision='violation' THEN 'violation'
 WHEN r.ai_state='done' AND r.ai->>'risk'='low' THEN 'hidden'
 WHEN r.decision='approved' THEN 'approved'
 WHEN ` + inputNeedsReview + ` THEN 'flagged'
 WHEN r.ai_state='done' AND r.ai->>'risk'='high' THEN 'high'
 WHEN r.ai_state='failed' THEN 'failed'
 WHEN cardinality(r.codes)>0 OR r.ai_state<>'' THEN 'pending'
 ELSE 'clear' END`

const reviewOrder = `CASE status WHEN 'flagged' THEN 0 WHEN 'high' THEN 1 ELSE 2 END,created_at DESC,corr_id,part`

// Lists contain metadata only. Select the original input separately after
// checking that the record is still visible and within its retention period.
const inputReviewListSQL = `WITH classified AS MATERIALIZED (
 SELECT i.user_id,i.corr_id,i.part,i.created_at,i.truncated,r.slot,r.codes,r.ai_state,` + inputRisk + ` AS risk,r.ai->>'code' AS ai_code,
 ` + inputReviewStatus + ` AS status
 FROM recent_user_inputs i LEFT JOIN input_review_results r USING(corr_id,part)
), records AS (
 SELECT * FROM classified WHERE status<>'hidden'
 AND ($1::bigint=0 OR user_id=$1) AND ($2::bigint=0 OR slot=$2)
 AND ($4::text='' OR $4=ANY(codes) OR $4=ai_code)
), filtered AS (
 SELECT * FROM records WHERE $3::text='all' OR status=$3
), page AS (
 SELECT * FROM filtered ORDER BY ` + reviewOrder + ` LIMIT 25 OFFSET $5
), runs AS (
 SELECT h.slot,h.checked_at,h.failed,h.scanned,h.flagged AS matched,h.categories,h.ai_calls,h.ai_planned,
 coalesce(s.ai_done,0) ai_done,coalesce(s.ai_high,0) ai_high,coalesce(s.ai_medium,0) ai_medium,
 coalesce(s.ai_waiting,0) ai_waiting,coalesce(s.ai_failed,0) ai_failed,coalesce(s.ai_sampled,0) ai_sampled,
 coalesce(s.open_count,0) AS flagged,coalesce(s.open_users,0) AS flagged_users,
 coalesce(s.approved,0) approved,coalesce(s.violation,0) violation FROM input_review_runs h LEFT JOIN (
 SELECT slot,
 count(*) FILTER(WHERE ai_state='done') ai_done,
 count(*) FILTER(WHERE ai_state='done' AND cardinality(codes)=0) ai_sampled,
 count(*) FILTER(WHERE risk='high') ai_high,
 count(*) FILTER(WHERE risk='medium') ai_medium,
 count(*) FILTER(WHERE ai_state IN ('queued','running','retry')) ai_waiting,
 count(*) FILTER(WHERE ai_state='failed') ai_failed,
 count(*) FILTER(WHERE status='flagged') open_count,
 count(DISTINCT user_id) FILTER(WHERE status='flagged') open_users,
 count(*) FILTER(WHERE status='approved') approved,count(*) FILTER(WHERE status='violation') violation
 FROM classified WHERE slot IS NOT NULL GROUP BY slot) s ON s.slot=h.slot
 WHERE checked_at>statement_timestamp()-interval '24 hours' ORDER BY slot DESC LIMIT 24
)
SELECT json_build_object(
 'runs',coalesce((SELECT json_agg(runs ORDER BY slot DESC) FROM runs),'[]'),
 'total',(SELECT count(*) FROM filtered),
 'summary',(SELECT json_build_object('total',count(*),
 'high',count(*) FILTER(WHERE status='high'),'failed',count(*) FILTER(WHERE status='failed'),'clear',count(*) FILTER(WHERE status='clear'),'pending',count(*) FILTER(WHERE status='pending'),
 'approved',count(*) FILTER(WHERE status='approved'),'violation',count(*) FILTER(WHERE status='violation'),
 'flagged',count(*) FILTER(WHERE status='flagged'),'users',count(DISTINCT user_id) FILTER(WHERE status='flagged')) FROM records),
 'items',coalesce((SELECT json_agg(q ORDER BY ` + reviewOrder + `) FROM (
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
		(status != "all" && status != "flagged" && status != "pending" && status != "clear" && status != "approved" && status != "violation" && status != "high" && status != "failed") {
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
	var canDecide bool
	var reviewer, version int64
	var reviewed *time.Time
	err := db.Engine.DB().DB.QueryRowContext(ctx, `SELECT i.user_id,i.input_text,i.created_at+interval '24 hours',r.codes,coalesce(r.decision,''),coalesce(r.note,''),coalesce(r.reviewer,0),r.reviewed_at,coalesce(r.revision,0),coalesce(r.ai_state,''),CASE WHEN `+legacyAutomation+` THEN r.ai || '{"risk":"medium","intent":"unclear"}'::jsonb ELSE r.ai END,
 coalesce((`+inputCanDecide+`),false)
 FROM recent_user_inputs i LEFT JOIN input_review_results r USING(corr_id,part) WHERE i.corr_id=$1 AND i.part=$2 AND (`+inputReviewStatus+`)<>'hidden'`, id.String(), part).Scan(&uid, &text, &expires, &codes, &decision, &note, &reviewer, &reviewed, &version, &aiState, &rawAI, &canDecide)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(404, gin.H{"error": "记录已隐藏、不存在或已超过 24 小时"})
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
	c.JSON(200, gin.H{"text": text, "expires": expires, "ai_state": aiState, "can_decide": canDecide, "ai": ai, "hits": inputaudit.LocateReview(text, codes, ai), "codes": []string(codes), "decision": decision, "note": note, "reviewer": reviewer, "reviewed_at": reviewed, "revision": version})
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
 note=$4,reviewer=$5,reviewed_at=statement_timestamp(),revision=r.revision+1
 FROM recent_user_inputs i WHERE r.corr_id=$1 AND r.part=$2 AND (i.corr_id,i.part)=(r.corr_id,r.part)
 AND (`+inputCanDecide+`) AND r.revision=$6 RETURNING i.user_id,r.corr_id,r.part,r.revision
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
