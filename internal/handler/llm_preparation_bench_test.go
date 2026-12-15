package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"fanapi/internal/billing"
	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
)

// Exercise local request processing only. No upstream or production credentials.
func BenchmarkReadLargeLLMBody(b *testing.B) {
	for _, size := range []int{4373048, 7670640, 10451829} {
		body := bytes.Repeat([]byte("x"), size)
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(size))
			for i := 0; i < b.N; i++ {
				got, err := readLLMBody(bytes.NewReader(body), int64(size))
				if err != nil || len(got) != size {
					b.Fatal("incomplete large body")
				}
			}
		})
	}
}

func BenchmarkNativeResponsesPreparation(b *testing.B) {
	for _, count := range []int{150, 600, 1200} {
		input := make([]any, count)
		for i := range input {
			input[i] = map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": strings.Repeat("abc/12345678ABCDEFGH", 194)}}}
		}
		body, err := json.Marshal(map[string]any{"model": "model", "input": input, "service_tier": "priority", "stream": true})
		if err != nil {
			b.Fatal(err)
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		c.Set(llmRouteContextKey, "/v1/responses")
		ch := &model.Channel{Protocol: protocolResponses, BaseURL: "https://example.invalid/v1/", Model: "model", BillingType: "token", BillingConfig: model.JSON{"fast_ratio": float64(2), "input_price_per_1m_tokens": int64(3000000), "output_price_per_1m_tokens": int64(5000000), "context_input_limit": int64(500000), "gpt_context_pricing": true}}
		b.Run(fmt.Sprintf("%dB", len(body)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				raw, err := readLLMBody(bytes.NewReader(body), int64(len(body)))
				if err != nil {
					b.Fatal(err)
				}
				req, err := decodeLLMRequest(c, raw)
				if err != nil {
					b.Fatal(err)
				}
				omitAmbientBrowserOutputs(req)
				attempt, err := prepareLLMUpstreamAttempt(c, ch, nil, req, protocolResponses, "model", true, "")
				if err != nil {
					b.Fatal(err)
				}
				tier := billing.RequestedTier(req)
				if _, _, err = billing.CalcForUserWithTier(ch, req, "", tier); err != nil {
					b.Fatal(err)
				}
				billing.CalcUpstreamCostWithTier(ch, req, tier)
				out, err := json.Marshal(attempt.Request)
				if err != nil || len(out) != len(body) {
					b.Fatal("incorrect forwarded body")
				}
			}
		})
	}
}
