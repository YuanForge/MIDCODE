package handler

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

const (
	refreshCookie   = "__Secure-mid-session"
	deviceCookie    = "__Secure-mid-device"
	accessLifetime  = 30 * time.Minute
	browserLifetime = 30 * 24 * time.Hour
)

// Only same-origin browser requests can mutate a browser session. Never use
// these cookies for API authentication. Model requests still need a bearer.
func browserRequest(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	origin := c.GetHeader("Origin")
	u, err := url.Parse(origin)
	site := c.GetHeader("Sec-Fetch-Site")
	local := err == nil && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
	if c.GetHeader("X-Midcode-Session") != "1" || (site != "" && site != "same-origin") ||
		(origin != "" && (err != nil || (!local && u.Scheme != "https") || !strings.EqualFold(u.Host, c.Request.Host))) {
		c.JSON(403, gin.H{"error": "请从本站重新登录"})
		return false
	}
	return true
}

func browserCookie(c *gin.Context, name, value string, seconds int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: name, Value: value, MaxAge: seconds, Path: "/api/auth/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

func sessionDigest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func randomValue() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (h *AuthHandler) deviceProof(id, version, deadline int64, agent string) string {
	mac := hmac.New(sha256.New, []byte(h.cfg.JWTSecret))
	mac.Write([]byte("trusted-browser:" + strconv.FormatInt(id, 10) + ":" + strconv.FormatInt(version, 10) + ":" + strconv.FormatInt(deadline, 10) + ":" + agent))
	return strconv.FormatInt(deadline, 10) + "." + hex.EncodeToString(mac.Sum(nil))
}

func (h *AuthHandler) trustedBrowser(c *gin.Context, id, version int64) bool {
	value, _ := c.Cookie(deviceCookie)
	ts, _, ok := strings.Cut(value, ".")
	deadline, err := strconv.ParseInt(ts, 10, 64)
	return ok && err == nil && deadline > time.Now().Unix() && hmac.Equal([]byte(value), []byte(h.deviceProof(id, version, deadline, c.Request.UserAgent())))
}

type browserSession struct {
	sid, secret, agent   string
	id, version          int64
	persistent, accepted bool
	expires              time.Time
	group                string
}

func (s *browserSession) issue(c *gin.Context, key string) {
	now := time.Now()
	expires := now.Add(accessLifetime)
	if expires.After(s.expires) {
		expires = s.expires
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"role": "user", "sub": s.id, "group": s.group, "sid": s.sid, "sv": s.version, "exp": expires.Unix(), "iat": now.Unix(),
	}).SignedString([]byte(key))
	if err != nil {
		sessionUnavailable(c)
		return
	}
	s.setCookie(c)
	c.JSON(200, gin.H{"token": token, "session_id": s.sid, "expires_in": max(1, int(expires.Sub(now).Seconds())), "user": gin.H{"id": s.id, "role": "user"}})
}

func (s *browserSession) setCookie(c *gin.Context) {
	age := 0
	if s.persistent && s.accepted {
		age = max(1, int(time.Until(s.expires).Seconds()))
	}
	browserCookie(c, refreshCookie, s.sid+"."+s.secret, age)
}

func sessionUnavailable(c *gin.Context) {
	c.JSON(503, gin.H{"error": "暂时无法验证登录状态，请稍后重试"})
}

func sessionExpired(c *gin.Context) {
	// A late response must not clear another tab's newly set cookie.
	c.JSON(401, gin.H{"error": "登录已过期，请重新登录"})
}

type agreement struct {
	Version string `json:"version"`
	Content string `json:"content"`
	URL     string `json:"url"`
}

func currentAgreement(c *gin.Context) (agreement, error) {
	var a agreement
	var revision string
	err := db.Engine.DB().QueryRowContext(c.Request.Context(), `SELECT
 COALESCE(MAX(value) FILTER (WHERE key='user_agreement_content'),''),
 COALESCE(MAX(value) FILTER (WHERE key='user_agreement_url'),''),
 COALESCE(MAX(value) FILTER (WHERE key='user_agreement_version'),'')
 FROM system_settings WHERE key IN ('user_agreement_url','user_agreement_content','user_agreement_version')`).Scan(&a.Content, &a.URL, &revision)
	a.Content = strings.TrimSpace(a.Content)
	a.URL = strings.TrimSpace(a.URL)
	if a.Content != "" || a.URL != "" {
		a.Version = sessionDigest(a.Content + "\x00" + a.URL + "\x00" + strings.TrimSpace(revision))
	}
	return a, err
}

func hasAccepted(c *gin.Context, id int64, version string) (bool, error) {
	if version == "" {
		return true, nil
	}
	var ok bool
	err := db.Engine.DB().QueryRowContext(c.Request.Context(), "SELECT EXISTS(SELECT 1 FROM user_agreements WHERE user_id=$1 AND version=$2)", id, version).Scan(&ok)
	return ok, err
}

func cookieParts(c *gin.Context) (string, string) {
	cookie, _ := c.Cookie(refreshCookie)
	sid, secret, ok := strings.Cut(cookie, ".")
	if !ok || len(sid) != 64 || len(secret) != 64 {
		return "", ""
	}
	return sid, sessionDigest(secret)
}

func removeBrowserSession(c *gin.Context) error {
	sid, digest := cookieParts(c)
	if sid == "" {
		return nil
	}
	_, err := db.Engine.DB().ExecContext(c.Request.Context(), "DELETE FROM web_sessions WHERE sid=$1 AND (refresh_hash=$2 OR previous_hash=$2)", sid, digest)
	return err
}

func (h *AuthHandler) startSession(c *gin.Context, user *model.User) {
	a, err := currentAgreement(c)
	if err != nil {
		sessionUnavailable(c)
		return
	}
	accepted, err := hasAccepted(c, user.ID, a.Version)
	if err != nil || removeBrowserSession(c) != nil {
		sessionUnavailable(c)
		return
	}
	s := browserSession{sid: randomValue(), secret: randomValue(), id: user.ID, version: user.SessionVersion,
		group: user.Group, persistent: true, agent: sessionDigest(c.Request.UserAgent()), accepted: accepted,
		expires: time.Now().Add(browserLifetime)}
	// Pending sessions have no access token and cannot be used without confirmation.
	if !accepted {
		s.expires = time.Now().Add(15 * time.Minute)
	}
	ctx := c.Request.Context()
	_, err = db.Engine.DB().ExecContext(ctx, `INSERT INTO web_sessions
 (sid,user_id,version,refresh_hash,persistent,agent,accepted,expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		s.sid, s.id, s.version, sessionDigest(s.secret), s.persistent, s.agent, accepted, s.expires)
	if err != nil {
		sessionUnavailable(c)
		return
	}
	if s.sid[0] == '0' {
		_, _ = db.Engine.DB().ExecContext(ctx, "DELETE FROM web_sessions WHERE sid IN (SELECT sid FROM web_sessions WHERE expires_at<=now() LIMIT 200)")
	}
	if !accepted {
		s.setCookie(c)
		requireAgreement(c, s.sid, a)
		return
	}
	h.rememberBrowser(c, &s)
	s.issue(c, h.cfg.JWTSecret)
}

func (h *AuthHandler) rememberBrowser(c *gin.Context, s *browserSession) {
	if s.persistent {
		const age = 30 * 24 * 3600
		browserCookie(c, deviceCookie, h.deviceProof(s.id, s.version, time.Now().Unix()+age, c.Request.UserAgent()), age)
	}
}

func requireAgreement(c *gin.Context, sid string, a agreement) {
	c.JSON(428, gin.H{"code": "AGREEMENT_REQUIRED", "agreement": a, "session_id": sid, "error": "请阅读并确认用户协议"})
}

func (h *AuthHandler) Refresh(c *gin.Context) {
	if !browserRequest(c) {
		return
	}
	var req struct {
		SID     string `json:"session_id" binding:"required,len=64"`
		Version string `json:"accept_version"`
	}
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(400, gin.H{"error": "登录参数无效"})
		return
	}
	sid, digest := cookieParts(c)
	if sid == "" || sid != req.SID {
		sessionExpired(c)
		return
	}
	ctx := c.Request.Context()
	s := browserSession{sid: sid, secret: randomValue()}
	var current, previous string
	var recent bool
	err := db.Engine.DB().QueryRowContext(ctx, `SELECT s.user_id,s.version,s.persistent,s.agent,s.expires_at,s.accepted,
 s.refresh_hash,s.previous_hash,s.last_used>now()-interval '15 seconds',u."group"
 FROM web_sessions s JOIN users u ON u.id=s.user_id AND u.session_version=s.version
 WHERE s.sid=$1 AND s.expires_at>now() AND u.role='user' AND u.is_active`, sid).
		Scan(&s.id, &s.version, &s.persistent, &s.agent, &s.expires, &s.accepted, &current, &previous, &recent, &s.group)
	if errors.Is(err, sql.ErrNoRows) {
		sessionExpired(c)
		return
	}
	if err != nil {
		sessionUnavailable(c)
		return
	}
	if digest != current || s.agent != sessionDigest(c.Request.UserAgent()) {
		if digest == previous && recent && s.agent == sessionDigest(c.Request.UserAgent()) {
			c.JSON(409, gin.H{"code": "SESSION_ROTATED"})
			return
		}
		if digest == current || digest == previous {
			_ = removeBrowserSession(c)
		}
		sessionExpired(c)
		return
	}
	a, err := currentAgreement(c)
	if err != nil {
		sessionUnavailable(c)
		return
	}
	accepted, err := hasAccepted(c, s.id, a.Version)
	if err != nil {
		sessionUnavailable(c)
		return
	}
	if !accepted && req.Version != a.Version {
		requireAgreement(c, sid, a)
		return
	}
	// Compare-and-swap prevents two tabs from both rotating the same credential.
	tx, err := db.Engine.DB().BeginTx(ctx, nil)
	if err != nil {
		sessionUnavailable(c)
		return
	}
	defer tx.Rollback()
	// Only initial agreement acceptance can set a new deadline. Respect the
	// original lifetime of pending, non-persistent sessions from older clients.
	lifetime := browserLifetime
	if !s.persistent {
		lifetime = 24 * time.Hour
	}
	err = tx.QueryRowContext(ctx, `UPDATE web_sessions SET previous_hash=refresh_hash,refresh_hash=$3,
 last_used=now(),accepted=true,expires_at=CASE WHEN accepted THEN expires_at ELSE created_at+$4*interval '1 second' END
 WHERE sid=$1 AND refresh_hash=$2 AND expires_at>now() RETURNING expires_at`,
		sid, digest, sessionDigest(s.secret), int(lifetime.Seconds())).Scan(&s.expires)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(409, gin.H{"code": "SESSION_ROTATED"})
		return
	}
	if err != nil {
		sessionUnavailable(c)
		return
	}
	if !accepted {
		if _, err = tx.ExecContext(ctx, "INSERT INTO user_agreements(user_id,version) VALUES($1,$2) ON CONFLICT DO NOTHING", s.id, a.Version); err != nil {
			sessionUnavailable(c)
			return
		}
	}
	if tx.Commit() != nil {
		sessionUnavailable(c)
		return
	}
	if !s.accepted {
		h.rememberBrowser(c, &s)
	}
	s.accepted = true
	s.issue(c, h.cfg.JWTSecret)
}

func (h *AuthHandler) Logout(c *gin.Context) {
	if !browserRequest(c) {
		return
	}
	if removeBrowserSession(c) != nil {
		sessionUnavailable(c)
		return
	}
	browserCookie(c, refreshCookie, "", -1)
	c.Status(204)
}

func (h *AuthHandler) LogoutAll(c *gin.Context) {
	if c.GetString("auth_type") != "jwt" || c.GetString("role") != "user" {
		c.AbortWithStatus(403)
		return
	}
	if !browserRequest(c) {
		return
	}
	_, err := db.Engine.DB().ExecContext(c.Request.Context(), "UPDATE users SET session_version=session_version+1 WHERE id=$1", c.GetInt64("user_id"))
	if err != nil {
		sessionUnavailable(c)
		return
	}
	browserCookie(c, refreshCookie, "", -1)
	browserCookie(c, deviceCookie, "", -1)
	c.Status(204)
}
