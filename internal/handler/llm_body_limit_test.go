package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fanapi/internal/cache"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func setupLargeLLMLimiterTest(t *testing.T) (*miniredis.Miniredis, *largeLLMLimiter) {
	t.Helper()
	mr := miniredis.RunT(t)
	oldClient := cache.Client
	client := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	cache.Client = client

	oldLimiter := defaultLargeLLMLimiter
	limiter := newLargeLLMLimiter(largeLLMMaxConcurrent, largeLLMUserRateLimit, largeLLMUserRateWindow)
	defaultLargeLLMLimiter = limiter

	t.Cleanup(func() {
		defaultLargeLLMLimiter = oldLimiter
		cache.Client = oldClient
		client.Close()
	})
	return mr, limiter
}

func newTestLLMContext(method, target string, body []byte, contentLength int64) (*gin.Context, *httptest.ResponseRecorder) {
	return newTestLLMContextForUser(method, target, body, contentLength, 1)
}

func newTestLLMContextForUser(method, target string, body []byte, contentLength int64, userID int64) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	c.Set("user_id", userID)
	c.Set("api_key_id", userID)
	return c, w
}

type countingReader struct {
	r    io.Reader
	read atomic.Int64
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.read.Add(int64(n))
	return n, err
}

func TestLLMRequestBodyLimitRejectsOver95MiB(t *testing.T) {
	setupLargeLLMLimiterTest(t)

	prefix := []byte(`{"input":"`)
	suffix := []byte(`"}`)
	oversized := append(append(prefix, bytes.Repeat([]byte("a"), int(maxLLMRequestBodyBytes)+1)...), suffix...)

	cases := []struct {
		name    string
		target  string
		handler gin.HandlerFunc
		param   gin.Param
	}{
		{"responses", "/v1/responses", ResponsesProxy, gin.Param{}},
		{"chat_completions", "/v1/chat/completions", LLMProxy, gin.Param{}},
		{"messages", "/v1/messages", ClaudeProxy, gin.Param{}},
		{"gemini", "/v1/gemini", GeminiProxy, gin.Param{}},
		{"gemini_native", "/v1beta/models/gemini-2.5-flash:generateContent", GeminiNativeProxy, gin.Param{Key: "path", Value: "/gemini-2.5-flash:generateContent"}},
		{"claude_count_tokens", "/v1/messages/count_tokens", ClaudeCountTokens, gin.Param{}},
	}

	var nextUser int64 = 100
	for _, tc := range cases {
		for _, mode := range []struct {
			name string
			cl   int64
		}{
			{"declared_content_length", int64(len(oversized))},
			{"chunked_unknown_length", -1},
		} {
			nextUser++
			uid := nextUser
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				c, w := newTestLLMContextForUser(http.MethodPost, tc.target, oversized, mode.cl, uid)
				if tc.param.Key != "" {
					c.Params = gin.Params{tc.param}
				}
				tc.handler(c)
				if w.Code != http.StatusRequestEntityTooLarge {
					t.Fatalf("expected 413, got %d body=%s", w.Code, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), "95MB") {
					t.Fatalf("expected 95MB message in body, got %s", w.Body.String())
				}
			})
		}
	}
}

func TestLLMRequestBodyLimitAllowsExact95MiB(t *testing.T) {
	setupLargeLLMLimiterTest(t)

	prefix := []byte(`{"input":"`)
	suffix := []byte(`"}`)
	pad := bytes.Repeat([]byte("x"), int(maxLLMRequestBodyBytes)-len(prefix)-len(suffix))
	exact := append(append(prefix, pad...), suffix...)
	if int64(len(exact)) != maxLLMRequestBodyBytes {
		t.Fatalf("bad exact payload len=%d", len(exact))
	}

	t.Run("responses_exact_95mib_not_413", func(t *testing.T) {
		c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", exact, int64(len(exact)), 201)
		ResponsesProxy(c)
		// Missing model returns 400 after passing 95MiB limit, large-body guard, and JSON decode.
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 after passing 95MiB limit, got %d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("gemini_native_exact_95mib_not_413_after_injection", func(t *testing.T) {
		c, w := newTestLLMContextForUser(http.MethodPost, "/v1beta/models/:generateContent", exact, int64(len(exact)), 202)
		c.Params = gin.Params{{Key: "path", Value: "/:generateContent"}}
		GeminiNativeProxy(c)
		// Empty model name returns 400 from llmProxy after GeminiNativeProxy passes 95MiB check.
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 after passing 95MiB limit, got %d body=%s", w.Code, w.Body.String())
		}
	})
}

func TestOpenAIImageRoutesExemptFromLLM95MiBLimit(t *testing.T) {
	setupLargeLLMLimiterTest(t)

	prefix := []byte(`{"prompt":"`)
	suffix := []byte(`"}`)
	pad := bytes.Repeat([]byte("z"), int(maxLLMRequestBodyBytes)+1024-len(prefix)-len(suffix))
	large := append(append(prefix, pad...), suffix...)

	c, w := newTestLLMContextForUser(http.MethodPost, "/v1/images/generations", large, int64(len(large)), 301)
	CreateOpenAIImageGenerations(c)
	// Missing model returns 400, NOT 413 or 429.
	if w.Code == http.StatusRequestEntityTooLarge || w.Code == http.StatusTooManyRequests {
		t.Fatalf("image route should not be rejected by 95MiB LLM cap: status=%d body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("expected JSON error, got %q (%v)", w.Body.String(), err)
	}
}

func TestLLMRequestsUpTo32MiBNotRateLimited(t *testing.T) {
	mr, limiter := setupLargeLLMLimiterTest(t)
	start := time.Unix(1700000000, 0)
	mr.SetTime(start)

	// Fill all large-body concurrency slots to confirm <=32MiB requests do not touch them.
	for i := 0; i < cap(limiter.sem); i++ {
		limiter.sem <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(limiter.sem); i++ {
			<-limiter.sem
		}
	}()

	prefix := []byte(`{"input":"`)
	suffix := []byte(`"}`)
	pad := bytes.Repeat([]byte("m"), int(largeLLMRequestThresholdBytes)-len(prefix)-len(suffix))
	exact32 := append(append(prefix, pad...), suffix...)
	if int64(len(exact32)) != largeLLMRequestThresholdBytes {
		t.Fatalf("bad exact 32MiB len=%d", len(exact32))
	}

	for i := 0; i < 6; i++ {
		c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", exact32, int64(len(exact32)), 401)
		ResponsesProxy(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d: expected 400 (no 429 for <=32MiB), got %d body=%s", i+1, w.Code, w.Body.String())
		}
	}
}

func TestLargeLLMBodyPerUserRollingWindowAndZeroReadOnReject(t *testing.T) {
	mr, _ := setupLargeLLMLimiterTest(t)
	start := time.Unix(1700000000, 0)
	mr.SetTime(start)

	// Small JSON body declared with Content-Length > 32MiB exercises pre-read enforcement cleanly.
	declaredLarge := largeLLMRequestThresholdBytes + 1024
	smallInvalidModel := []byte(`{"input":"hi"}`)

	// Requests 1, 2, 3 across different LLM routes share user 501's 3/min quota.
	for i, call := range []struct {
		target  string
		handler gin.HandlerFunc
	}{
		{"/v1/responses", ResponsesProxy},
		{"/v1/messages", ClaudeProxy},
		{"/v1/chat/completions", LLMProxy},
	} {
		mr.SetTime(start.Add(time.Duration(i*5) * time.Second))
		c, w := newTestLLMContextForUser(http.MethodPost, call.target, smallInvalidModel, declaredLarge, 501)
		call.handler(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("request %d (%s): expected 400 after passing rate limit, got %d body=%s", i+1, call.target, w.Code, w.Body.String())
		}
	}

	// 4th request at t+10s must be rejected with 429, Retry-After=50, and 0 body bytes read.
	mr.SetTime(start.Add(10 * time.Second))
	cr := &countingReader{r: bytes.NewReader(smallInvalidModel)}
	c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", nil, declaredLarge, 501)
	c.Request.Body = io.NopCloser(cr)
	ResponsesProxy(c)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("4th request: expected 429, got %d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got != "50" {
		t.Fatalf("expected Retry-After=50, got %q", got)
	}
	if cr.read.Load() != 0 {
		t.Fatalf("expected 0 body bytes read on pre-read 429, got %d", cr.read.Load())
	}

	// Claude count_tokens shares the same user quota and returns Anthropic error schema.
	cCT, wCT := newTestLLMContextForUser(http.MethodPost, "/v1/messages/count_tokens", smallInvalidModel, declaredLarge, 501)
	ClaudeCountTokens(cCT)
	if wCT.Code != http.StatusTooManyRequests || !strings.Contains(wCT.Body.String(), "rate_limit_error") {
		t.Fatalf("count_tokens expected 429 rate_limit_error, got %d body=%s", wCT.Code, wCT.Body.String())
	}

	// /v1/responses/compact stays exempt even after user 501 is rate-limited on regular LLM routes.
	cCompact, wCompact := newTestLLMContextForUser(http.MethodPost, "/v1/responses/compact", smallInvalidModel, declaredLarge, 501)
	ResponsesCompactProxy(cCompact)
	if wCompact.Code != http.StatusBadRequest {
		t.Fatalf("responses/compact should bypass rate limit, got %d body=%s", wCompact.Code, wCompact.Body.String())
	}

	// Different user is unaffected.
	cOther, wOther := newTestLLMContextForUser(http.MethodPost, "/v1/responses", smallInvalidModel, declaredLarge, 502)
	ResponsesProxy(cOther)
	if wOther.Code != http.StatusBadRequest {
		t.Fatalf("other user expected 400, got %d body=%s", wOther.Code, wOther.Body.String())
	}

	// Once the 1st request rolls out at t+60s (rejected retries did not extend window), user 501 can send 1 more.
	mr.SetTime(start.Add(60 * time.Second))
	cAgain, wAgain := newTestLLMContextForUser(http.MethodPost, "/v1/responses", smallInvalidModel, declaredLarge, 501)
	ResponsesProxy(cAgain)
	if wAgain.Code != http.StatusBadRequest {
		t.Fatalf("after 60s window expiry expected 400, got %d body=%s", wAgain.Code, wAgain.Body.String())
	}

	// Next request immediately hits 429 again with Retry-After=5 (2nd request was at t+5s).
	cAgain2, wAgain2 := newTestLLMContextForUser(http.MethodPost, "/v1/responses", smallInvalidModel, declaredLarge, 501)
	ResponsesProxy(cAgain2)
	if wAgain2.Code != http.StatusTooManyRequests || wAgain2.Header().Get("Retry-After") != "5" {
		t.Fatalf("expected 429 Retry-After=5, got %d Retry-After=%q body=%s",
			wAgain2.Code, wAgain2.Header().Get("Retry-After"), wAgain2.Body.String())
	}
}

func TestLargeLLMBodyChunkedAbortsMidStreamOnRateLimit(t *testing.T) {
	mr, _ := setupLargeLLMLimiterTest(t)
	mr.SetTime(time.Unix(1700000000, 0))

	// Exhaust user 601's 3/min quota using declared Content-Length.
	declaredLarge := largeLLMRequestThresholdBytes + 1024
	for i := 0; i < largeLLMUserRateLimit; i++ {
		c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), declaredLarge, 601)
		ResponsesProxy(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("setup request %d failed: %d %s", i+1, w.Code, w.Body.String())
		}
	}

	// 4th request is chunked (Content-Length = -1) with a 40 MiB body; must abort shortly after 32 MiB.
	chunkedSize := 40 << 20
	payload := make([]byte, chunkedSize)
	copy(payload, `{"input":"`)
	for i := 10; i < chunkedSize-2; i++ {
		payload[i] = 'a'
	}
	copy(payload[chunkedSize-2:], `"}`)

	cr := &countingReader{r: bytes.NewReader(payload)}
	c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", nil, -1, 601)
	c.Request.Body = io.NopCloser(cr)
	ResponsesProxy(c)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("chunked 4th request: expected 429, got %d body=%s", w.Code, w.Body.String())
	}
	if got := cr.read.Load(); got != largeLLMRequestThresholdBytes+1 {
		t.Fatalf("expected mid-stream abort at exactly %d bytes, read %d", largeLLMRequestThresholdBytes+1, got)
	}
}

func TestLargeLLMBodyConcurrencyCapDoesNotBurnUserQuota(t *testing.T) {
	mr, limiter := setupLargeLLMLimiterTest(t)
	mr.SetTime(time.Unix(1700000000, 0))

	// Hold all 4 concurrency slots with distinct users.
	releases := make([]func(), 0, largeLLMMaxConcurrent)
	for i := 0; i < largeLLMMaxConcurrent; i++ {
		c, _ := newTestLLMContextForUser(http.MethodPost, "/v1/responses", nil, largeLLMRequestThresholdBytes+1024, int64(700+i))
		rel, err := limiter.acquire(c)
		if err != nil {
			t.Fatalf("slot %d acquire failed: %v", i, err)
		}
		releases = append(releases, rel)
	}

	// 5th concurrent request from user 799 is rejected by concurrency cap.
	c5, w5 := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), largeLLMRequestThresholdBytes+1024, 799)
	ResponsesProxy(c5)
	if w5.Code != http.StatusTooManyRequests {
		t.Fatalf("5th concurrent request: expected 429, got %d body=%s", w5.Code, w5.Body.String())
	}
	if w5.Header().Get("Retry-After") != strconv.Itoa(largeLLMConcurrencyRetrySec) {
		t.Fatalf("expected Retry-After=%d, got %q", largeLLMConcurrencyRetrySec, w5.Header().Get("Retry-After"))
	}
	if !strings.Contains(w5.Body.String(), "并发已满") {
		t.Fatalf("expected concurrency message, got %s", w5.Body.String())
	}

	// Release 1 slot; user 799 must still have their full 3/min quota intact.
	releases[0]()
	for _, rel := range releases[1:] {
		defer rel()
	}

	for i := 0; i < largeLLMUserRateLimit; i++ {
		c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), largeLLMRequestThresholdBytes+1024, 799)
		ResponsesProxy(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("user 799 attempt %d after slot release: expected 400, got %d body=%s", i+1, w.Code, w.Body.String())
		}
	}
	c4, w4 := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), largeLLMRequestThresholdBytes+1024, 799)
	ResponsesProxy(c4)
	if w4.Code != http.StatusTooManyRequests || !strings.Contains(w4.Body.String(), "每分钟最多 3 次") {
		t.Fatalf("user 799 4th attempt: expected 429 rate limit, got %d body=%s", w4.Code, w4.Body.String())
	}
}

func TestLargeLLMBodyLocalFallbackWhenRedisUnavailable(t *testing.T) {
	mr, limiter := setupLargeLLMLimiterTest(t)
	now := time.Unix(1700000000, 0)
	limiter.nowFunc = func() time.Time { return now }
	mr.Close() // Force Redis error -> local sliding-window fallback.

	declaredLarge := largeLLMRequestThresholdBytes + 1024
	for i := 0; i < largeLLMUserRateLimit; i++ {
		c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), declaredLarge, 801)
		ResponsesProxy(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("fallback attempt %d: expected 400, got %d body=%s", i+1, w.Code, w.Body.String())
		}
	}
	c4, w4 := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), declaredLarge, 801)
	ResponsesProxy(c4)
	if w4.Code != http.StatusTooManyRequests {
		t.Fatalf("fallback 4th attempt: expected 429, got %d body=%s", w4.Code, w4.Body.String())
	}

	now = now.Add(61 * time.Second)
	c5, w5 := newTestLLMContextForUser(http.MethodPost, "/v1/responses", []byte(`{"input":"hi"}`), declaredLarge, 801)
	ResponsesProxy(c5)
	if w5.Code != http.StatusBadRequest {
		t.Fatalf("fallback after window expiry: expected 400, got %d body=%s", w5.Code, w5.Body.String())
	}
}

func TestResponsesCompactExemptFrom95MiBAndLargeBodyGuard(t *testing.T) {
	mr, limiter := setupLargeLLMLimiterTest(t)
	mr.SetTime(time.Unix(1700000000, 0))

	// Saturate all 4 concurrency slots so any guarded route would return 429.
	for i := 0; i < cap(limiter.sem); i++ {
		limiter.sem <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(limiter.sem); i++ {
			<-limiter.sem
		}
	}()

	prefix := []byte(`{"input":"`)
	suffix := []byte(`"}`)
	oversized := append(append(prefix, bytes.Repeat([]byte("c"), int(maxLLMRequestBodyBytes)+1024)...), suffix...)

	for _, mode := range []struct {
		name string
		cl   int64
	}{
		{"declared_over_95mib", int64(len(oversized))},
		{"chunked_over_95mib", -1},
	} {
		t.Run(mode.name, func(t *testing.T) {
			c, w := newTestLLMContextForUser(http.MethodPost, "/v1/responses/compact", oversized, mode.cl, 901)
			ResponsesCompactProxy(c)
			// Missing model returns 400 after passing body read; never 413 or 429.
			if w.Code != http.StatusBadRequest {
				t.Fatalf("compact should be exempt from 95MiB cap and large-body guard: status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}
