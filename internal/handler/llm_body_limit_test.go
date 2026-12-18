package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newTestLLMContext(method, target string, body []byte, contentLength int64) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	c.Set("user_id", int64(1))
	c.Set("api_key_id", int64(1))
	return c, w
}

func TestLLMRequestBodyLimitRejectsOver20MiB(t *testing.T) {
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
		{"responses_compact", "/v1/responses/compact", ResponsesCompactProxy, gin.Param{}},
		{"chat_completions", "/v1/chat/completions", LLMProxy, gin.Param{}},
		{"messages", "/v1/messages", ClaudeProxy, gin.Param{}},
		{"gemini", "/v1/gemini", GeminiProxy, gin.Param{}},
		{"gemini_native", "/v1beta/models/gemini-2.5-flash:generateContent", GeminiNativeProxy, gin.Param{Key: "path", Value: "/gemini-2.5-flash:generateContent"}},
		{"claude_count_tokens", "/v1/messages/count_tokens", ClaudeCountTokens, gin.Param{}},
	}

	for _, tc := range cases {
		for _, mode := range []struct {
			name string
			cl   int64
		}{
			{"declared_content_length", int64(len(oversized))},
			{"chunked_unknown_length", -1},
		} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				c, w := newTestLLMContext(http.MethodPost, tc.target, oversized, mode.cl)
				if tc.param.Key != "" {
					c.Params = gin.Params{tc.param}
				}
				tc.handler(c)
				if w.Code != http.StatusRequestEntityTooLarge {
					t.Fatalf("expected 413, got %d body=%s", w.Code, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), "20MB") {
					t.Fatalf("expected 20MB message in body, got %s", w.Body.String())
				}
			})
		}
	}
}

func TestLLMRequestBodyLimitAllowsExact20MiB(t *testing.T) {
	prefix := []byte(`{"input":"`)
	suffix := []byte(`"}`)
	pad := bytes.Repeat([]byte("x"), int(maxLLMRequestBodyBytes)-len(prefix)-len(suffix))
	exact := append(append(prefix, pad...), suffix...)
	if int64(len(exact)) != maxLLMRequestBodyBytes {
		t.Fatalf("bad exact payload len=%d", len(exact))
	}

	t.Run("responses_exact_20mib_not_413", func(t *testing.T) {
		c, w := newTestLLMContext(http.MethodPost, "/v1/responses", exact, int64(len(exact)))
		ResponsesProxy(c)
		// Missing model returns 400 after passing body limit and JSON decode.
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 after passing 20MiB limit, got %d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("gemini_native_exact_20mib_not_413_after_injection", func(t *testing.T) {
		c, w := newTestLLMContext(http.MethodPost, "/v1beta/models/:generateContent", exact, int64(len(exact)))
		c.Params = gin.Params{{Key: "path", Value: "/:generateContent"}}
		GeminiNativeProxy(c)
		// Empty model name returns 400 from llmProxy after GeminiNativeProxy passes 20MiB check.
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 after passing 20MiB limit, got %d body=%s", w.Code, w.Body.String())
		}
	})
}

func TestOpenAIImageRoutesExemptFromLLM20MiBLimit(t *testing.T) {
	prefix := []byte(`{"prompt":"`)
	suffix := []byte(`"}`)
	pad := bytes.Repeat([]byte("z"), int(maxLLMRequestBodyBytes)+1024-len(prefix)-len(suffix))
	large := append(append(prefix, pad...), suffix...)

	c, w := newTestLLMContext(http.MethodPost, "/v1/images/generations", large, int64(len(large)))
	CreateOpenAIImageGenerations(c)
	// Missing model returns 400, NOT 413.
	if w.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("image route should not be rejected by 20MiB LLM cap: body=%s", w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("expected JSON error, got %q (%v)", w.Body.String(), err)
	}
}
