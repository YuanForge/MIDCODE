package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fanapi/internal/db"

	"github.com/gin-gonic/gin"
)

func TestPublicSettingKeysExposeBranding(t *testing.T) {
	for _, key := range []string{"site_name", "logo_url", "seo_title", "seo_description", "theme_color"} {
		if !publicSettingKeys[key] {
			t.Fatalf("public setting key %q is not exposed", key)
		}
	}
}

func TestPublicSettingKeysExposeCardPurchaseURL(t *testing.T) {
	if !publicSettingKeys["card_purchase_url"] {
		t.Fatal("card_purchase_url must be exposed so users can buy card codes when payment channels fail")
	}
}

func TestGetPublicSettingsReturnsServiceUnavailableWhenDBMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prev := db.Engine
	db.Engine = nil
	t.Cleanup(func() { db.Engine = prev })

	r := gin.New()
	r.GET("/public/settings", GetPublicSettings)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/public/settings", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when DB is unavailable, got %d (%s)", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["code"] != "SERVICE_UNAVAILABLE" {
		t.Fatalf("expected SERVICE_UNAVAILABLE code, got %q", body["code"])
	}
	if !strings.Contains(body["error"], "767281836") {
		t.Fatalf("expected QQ group 767281836 in error message, got %q", body["error"])
	}
}
