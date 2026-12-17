package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"fanapi/internal/captcha"
	"fanapi/internal/config"
	"fanapi/internal/db"
	"fanapi/internal/middleware"
	"fanapi/internal/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"xorm.io/xorm"
)

func TestSessionCookieAndOrigin(t *testing.T) {
	h := AuthHandler{cfg: &config.ServerConfig{JWTSecret: randomValue()}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "https://example.test/api/auth/refresh", nil)
	c.Request.Header.Set("Origin", "https://example.test")
	c.Request.Header.Set("X-Midcode-Session", "1")
	if !browserRequest(c) {
		t.Fatal("same origin rejected")
	}
	s := browserSession{persistent: true, accepted: true, id: 42, version: 1, expires: time.Now().Add(browserLifetime), sid: randomValue(), secret: randomValue()}
	h.rememberBrowser(c, &s)
	s.issue(c, h.cfg.JWTSecret)
	if len(w.Result().Cookies()) != 2 {
		t.Fatal("missing browser cookies")
	}
	for _, cookie := range w.Result().Cookies() {
		if !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/api/auth/" || cookie.SameSite != http.SameSiteStrictMode {
			t.Fatal("cookie attributes")
		}
		if cookie.Name == refreshCookie && (cookie.MaxAge < 2591995 || cookie.MaxAge > 2592000) {
			t.Fatal("wrong expiry")
		}
		c.Request.AddCookie(cookie)
	}
	if !h.trustedBrowser(c, 42, 1) || h.trustedBrowser(c, 43, 1) || h.trustedBrowser(c, 42, 2) {
		t.Fatal("device binding")
	}
	c.Request.Header.Set("User-Agent", "different browser")
	if h.trustedBrowser(c, 42, 1) {
		t.Fatal("unbound device")
	}
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "https://example.test/api/auth/refresh", nil)
	c.Request.Header.Set("X-Midcode-Session", "1")
	c.Request.Header.Set("Origin", "https://other.test")
	if browserRequest(c) {
		t.Fatal("cross-origin accepted")
	}
}

func TestBrowserSessionPostgres(t *testing.T) {
	dsn := os.Getenv("FANAPI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set FANAPI_TEST_DATABASE_URL to an isolated Postgres URL")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected postgres URL")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, err := xorm.NewEngine("postgres", dsn)
	must(err)
	defer admin.Close()
	schema := fmt.Sprintf("websession_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE SCHEMA " + schema)
	must(err)
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	engine, err := xorm.NewEngine("postgres", u.String())
	must(err)
	defer engine.Close()
	engine.SetSchema(schema)
	old := db.Engine
	db.Engine = engine
	defer func() { db.Engine = old }()
	must(engine.Sync2(new(model.User), new(model.SystemSetting), new(model.APIKey)))
	must(db.EnsureWebSessions())
	must(db.EnsureWebSessions())
	password := randomValue()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	must(err)
	user := model.User{Username: "test-session", PasswordHash: string(hash), Role: "user", IsActive: true}
	_, err = engine.Insert(&user)
	must(err)
	_, err = engine.Insert(&model.SystemSetting{Key: "user_agreement_content", Value: "first version"})
	must(err)
	cfg := &config.ServerConfig{JWTSecret: randomValue(), JWTExpireHours: 24}
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()
	security, err := captcha.New(client, cfg.JWTSecret, "")
	must(err)
	h := AuthHandler{cfg: cfg, captcha: security}
	r := gin.New()
	r.POST("/auth/login", h.Login)
	r.POST("/auth/refresh", h.Refresh)
	r.POST("/auth/logout", h.Logout)
	r.POST("/user/logout-all", middleware.Auth(cfg), h.LogoutAll)
	r.POST("/user/password", middleware.Auth(cfg), h.ChangePassword)
	r.POST("/user/profile", middleware.Auth(cfg), h.GetProfile)
	type reply struct {
		Token     string
		SID       string `json:"session_id"`
		Agreement agreement
		Code      string
	}
	var device, refresh *http.Cookie
	call := func(path, body, token string, status int) reply {
		t.Helper()
		req := httptest.NewRequest("POST", "https://example.test/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://example.test")
		req.Header.Set("X-Midcode-Session", "1")
		if device != nil {
			req.AddCookie(device)
		}
		if refresh != nil {
			req.AddCookie(refresh)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out reply
		if w.Code != 204 {
			must(json.Unmarshal(w.Body.Bytes(), &out))
		}
		if w.Code != status {
			t.Fatalf("%s: got %d %s want %d", path, w.Code, out.Code, status)
		}
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == deviceCookie {
				device = cookie
			}
			if cookie.Name == refreshCookie {
				refresh = cookie
			}
		}
		return out
	}
	login := fmt.Sprintf(`{"username":"test-session","password":"%s","browser":true}`, password)
	if call("auth/login", login, "", 403).Code != "CAPTCHA_REQUIRED" {
		t.Fatal("unrecognized browser skipped challenge")
	}
	if call("auth/login", strings.Replace(login, "{", `{"captcha_token":"invalid",`, 1), "", 403).Code != "CAPTCHA_REQUIRED" {
		t.Fatal("invalid captcha accepted")
	}
	device = &http.Cookie{Name: deviceCookie, Value: h.deviceProof(user.ID, 0, time.Now().Unix()+3600, "")}
	pending := call("auth/login", login, "", 428)
	if pending.Token != "" || pending.Agreement.Version == "" || refresh == nil || refresh.MaxAge != 0 {
		t.Fatal("access before acceptance")
	}
	renew := func(sid, ver string, status int) reply {
		t.Helper()
		return call("auth/refresh", fmt.Sprintf(`{"session_id":"%s","accept_version":"%s"}`, sid, ver), "", status)
	}
	renew(pending.SID, "wrong", 428)
	session := renew(pending.SID, pending.Agreement.Version, 200)
	if refresh.MaxAge < 2591980 || refresh.MaxAge > 2592000 || session.Token == "" {
		t.Fatal("missing persistent session")
	}
	call("user/profile", "", session.Token, 200)
	// Simulate a later visit. Rotating the secret must not reset the 30-day clock.
	_, err = engine.Exec("UPDATE web_sessions SET expires_at=now()+interval '1 day' WHERE sid=?", session.SID)
	must(err)
	first := refresh
	session = renew(session.SID, "", 200)
	current := refresh
	if current.MaxAge < 86395 || current.MaxAge > 86400 {
		t.Fatal("refresh changed the session deadline")
	}
	if first.Value == current.Value {
		t.Fatal("no rotation")
	}
	refresh = first
	renew(session.SID, "", 409)
	refresh = current
	_, err = engine.Exec("UPDATE system_settings SET value='updated'")
	must(err)
	change := renew(session.SID, "", 428)
	if change.Agreement.Version == pending.Agreement.Version {
		t.Fatal("agreement not updated")
	}
	session = renew(session.SID, change.Agreement.Version, 200)
	call("auth/logout", "", "", 204)
	call("user/profile", "", session.Token, 401)
	refresh = nil
	session = call("auth/login", login, "", 200)
	other := refresh
	refresh = nil
	second := call("auth/login", login, "", 200)
	if refresh.MaxAge < 2591980 || refresh.MaxAge > 2592000 {
		t.Fatal("missing 30-day cookie for returning user")
	}
	call("user/logout-all", "", second.Token, 204)
	call("user/profile", "", session.Token, 401)
	refresh = other
	renew(session.SID, "", 401)
	refresh = nil
	device = &http.Cookie{Name: deviceCookie, Value: h.deviceProof(user.ID, 1, time.Now().Unix()+3600, "")}
	session = call("auth/login", login, "", 200)
	_, err = engine.Exec("UPDATE web_sessions SET expires_at=now()-interval '1 second'")
	must(err)
	renew(session.SID, "", 401)
	call("user/profile", "", session.Token, 401)
	session = call("auth/login", login, "", 200)
	call("user/password", `{"new_password":"test-changed-password"}`, session.Token, 200)
	renew(session.SID, "", 401)
	call("user/profile", "", session.Token, 401)
}
