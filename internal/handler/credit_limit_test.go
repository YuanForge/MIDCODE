package handler

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fanapi/internal/cache"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func setupCreditLimiter(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr := miniredis.RunT(t)
	old := cache.Client
	client := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	cache.Client = client
	t.Cleanup(func() { cache.Client = old; client.Close() })
	return mr
}

func creditRequest(handler gin.HandlerFunc, uid int64, ip int) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("auth_type", "jwt")
	c.Set("user_id", uid)
	c.Request = httptest.NewRequest("POST", "/", strings.NewReader("{"))
	c.Request.RemoteAddr = fmt.Sprintf("192.0.2.%d:80", ip)
	handler(c)
	return w
}

func TestCreditAttemptRollingWindow(t *testing.T) {
	mr := setupCreditLimiter(t)
	start := time.Unix(1700000000, 0)
	transfer := new(AuthHandler).TransferCredits
	check := func(h gin.HandlerFunc, uid int64, ip, status int, retry string) {
		t.Helper()
		w := creditRequest(h, uid, ip)
		if w.Code != status || w.Header().Get("Retry-After") != retry {
			t.Fatalf("got %d %v %s", w.Code, w.Header(), w.Body)
		}
	}
	for i := 0; i < 5; i++ {
		mr.SetTime(start.Add(time.Duration(i) * time.Second))
		check(transfer, 1, i, 400, "")
		check(RedeemCard, 1, i, 400, "")
	}
	check(transfer, 1, 9, 429, "56")
	check(RedeemCard, 1, 9, 429, "56")
	check(transfer, 2, 9, 400, "")
	mr.SetTime(start.Add(60 * time.Second))
	check(transfer, 1, 1, 400, "")
	check(transfer, 1, 1, 429, "1")
	mr.Close()
	check(RedeemCard, 1, 1, 503, "")
}

func TestCreditAttemptConcurrent(t *testing.T) {
	mr := setupCreditLimiter(t)
	mr.SetTime(time.Unix(1700000000, 0))
	results := make(chan int, 24)
	for i := 0; i < cap(results); i++ {
		go func(ip int) { results <- creditRequest(RedeemCard, 1, ip).Code }(i)
	}
	counts := map[int]int{}
	for i := 0; i < cap(results); i++ {
		counts[<-results]++
	}
	if counts[400] != 5 || counts[429] != 19 {
		t.Fatal(counts)
	}
}
