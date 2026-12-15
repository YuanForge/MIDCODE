package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
)

func TestRequestPerformanceStagesAndRates(t *testing.T) {
	start := time.Now()
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	p := requestPerformance{started: start, readDone: at(100), requestBytes: 9000, firstAttempt: at(200), attempts: 2,
		last:  upstreamTiming{started: at(400), connected: at(420), written: at(520), headers: at(7000), reused: true, bodyBytes: 8000},
		first: at(8000), firstText: at(8500)}
	u := map[string]any{"completion_tokens": 100}
	p.addUsage(u, at(10000))
	expected := map[string]any{"request_bytes": 9000, "upstream_bytes": 8000, "attempts": 2, "reused": true, "read_ms": 100.0, "prepare_ms": 100.0, "retry_ms": 200.0, "connection_ms": 20.0, "write_ms": 100.0, "wait_headers_ms": 6480.0, "headers_to_event_ms": 1000.0, "stream_ms": 2000.0}
	if !reflect.DeepEqual(u["performance_stages"], expected) || u["performance_tps"] != 10.0 || u["performance_stream_tps"] != 50.0 || u["performance_ttft_ms"] != 8000.0 || u["performance_first_text_ms"] != 8500.0 {
		t.Fatalf("timing mismatch: %#v", u)
	}
	for _, tc := range []struct {
		name      string
		first     time.Time
		estimated bool
	}{
		{"non-streaming", time.Time{}, false}, {"buffered", at(9900), false}, {"estimated", at(2000), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := requestPerformance{started: start, first: tc.first}
			u := map[string]any{"completion_tokens": 200, "estimated": tc.estimated}
			p.addUsage(u, at(10000))
			if u["performance_stream_tps"] != nil || u["performance_first_text_ms"] != nil || tc.estimated && u["performance_tps"] != nil {
				t.Fatal(u)
			}
		})
	}
}

func TestFirstTextExcludesMetadataAndTools(t *testing.T) {
	for _, tc := range []struct{ name, proto, metadata, text string }{
		{"responses", protocolResponses, `data: {"type":"response.function_call_arguments.delta","delta":"args"}`, `data: {"type":"response.output_text.delta","delta":"hello"}`},
		{"chat", protocolOpenAI, `data: {"choices":[{"delta":{"role":"assistant","reasoning_content":"hidden"}}]}`, `data: {"choices":[{"delta":{"content":"hello"}}]}`},
		{"claude", protocolClaude, `data: {"delta":{"thinking":"reasoning"}}`, `data: {"delta":{"type":"text_delta","text":"hello"}}`},
		{"gemini", protocolGemini, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"reasoning"}]}}]}`, `data: {"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &requestPerformance{started: time.Now()}
			s := usageState{performance: p, protocol: tc.proto}
			s.processLine(": heartbeat")
			s.processLine("data: [DONE]")
			if !p.first.IsZero() {
				t.Fatal("heartbeat counted as data")
			}
			s.processLine("event: content_block_delta")
			s.processLine(tc.metadata)
			if p.first.IsZero() || !p.firstText.IsZero() {
				t.Fatal("metadata must not start the text clock")
			}
			s.processLine(tc.text)
			first := p.firstText
			s.processLine(tc.text)
			if first.Before(p.first) || first != p.firstText {
				t.Fatal("wrong first text")
			}
		})
	}
}

func TestNativeResponsesTimingAndForwarding(t *testing.T) {
	input := strings.Repeat("hello 世界 ", 20000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req["input"] != input || req["service_tier"] != "priority" || req["speed"] != nil {
			t.Error("payload changed or priority missing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {}\n\n")
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(llmRouteContextKey, "/v1/responses")
	ch := &model.Channel{Protocol: protocolResponses, BaseURL: server.URL + "/v1/", BillingConfig: model.JSON{"fast_ratio": 2.0}}
	source := map[string]any{"model": "gpt-test", "input": input, "speed": "fast", "stream": true}
	p := &requestPerformance{started: time.Now(), readDone: time.Now()}
	for i := 1; i <= 2; i++ {
		attempt, err := prepareLLMUpstreamAttempt(c, ch, nil, source, protocolResponses, "gpt-test", true, "")
		if err != nil {
			t.Fatal(err)
		}
		if source["speed"] != "fast" || source["service_tier"] != nil {
			t.Fatal("mutated original request")
		}
		_, resp, err := sendMeasuredLLMRequest(c, ch, attempt.Request, nil, attempt.Protocol, "gpt-test", true, "", p)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		s := p.stages(time.Now())
		if s["attempts"] != i || s["write_ms"] == nil || s["wait_headers_ms"] == nil || s["connection_ms"] == nil || s["response_ms"] == nil || s["stream_ms"] != nil || s["upstream_bytes"].(int) < len(input) {
			t.Fatalf("missing phase: %v", s)
		}
	}
}

func TestReadLLMBodyUsesLengthOnlyAsHint(t *testing.T) {
	body := bytes.Repeat([]byte("abcdef"), 30000)
	for _, hint := range []int64{-1, 0, 1, 32768, int64(len(body)), int64(len(body) + 100), 1 << 45} {
		got, err := readLLMBody(bytes.NewReader(body), hint)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("size %d: %d bytes, %v", hint, len(got), err)
		}
	}
	r := http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(body)), 65536)
	if _, err := readLLMBody(r, int64(len(body))); err == nil {
		t.Fatal("request limit ignored")
	}
}
