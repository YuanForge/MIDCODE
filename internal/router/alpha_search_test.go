package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAlphaSearchRequiresAPIKeyOnBothPaths(t *testing.T) {
	router := gin.New()
	authed := router.Group("/")
	authed.Use(func(c *gin.Context) {
		c.Set("user_id", int64(3))
		c.Set("api_key_id", int64(5))
		c.Set("auth_type", c.GetHeader("X-Test-Auth"))
	})
	registerV1Routes(authed, Dependencies{})
	for _, path := range []string{"/alpha/search", "/v1/alpha/search"} {
		for auth, want := range map[string]int{"jwt": 401, "apikey": 400} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
			req.Header.Set("X-Test-Auth", auth)
			router.ServeHTTP(w, req)
			if w.Code != want {
				t.Errorf("%s %s: got %d want %d", path, auth, w.Code, want)
			}
		}
	}
}
