package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
)

const poolTestURL = "https://pool.midcode.cc/v1/responses"

type poolTestTransport func(*http.Request) (*http.Response, error)

func (f poolTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNativePoolPlainStream(t *testing.T) {
	t.Setenv("MIDCODE_POOL_ZSTD_CHANNELS", "281")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(llmRouteContextKey, "/v1/responses")
	ch := &model.Channel{ID: 281, BaseURL: "https://pool.midcode.cc/v1", Method: "POST", Protocol: protocolResponses, AuthType: "bearer"}
	payload := map[string]any{"stream": true, "model": "demo", "input": strings.Repeat("hello world ", 35000), "service_tier": "priority"}
	raw, _ := json.Marshal(payload)
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	const sse = "data: {\"type\":\"response.created\"}\n\ndata: [DONE]\n\n"
	http.DefaultTransport = poolTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != poolTestURL || req.Header.Get("Content-Encoding") != "" || req.Header.Get("Accept") != "text/event-stream" {
			t.Fatal("wrong upstream or stream headers", req.URL)
		}
		body, e := io.ReadAll(req.Body)
		if req.ContentLength != int64(len(raw)) {
			t.Fatal("wire length differs from original")
		}
		req.Body.Close()
		if e != nil || !bytes.Equal(body, raw) {
			t.Fatal("native body changed")
		}
		return &http.Response{StatusCode: 200, Request: req, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	p := requestPerformance{started: time.Now(), readDone: time.Now()}
	h, resp, e := sendMeasuredLLMRequest(c, ch, payload, &model.PoolKey{Value: "demo"}, protocolResponses, "demo", true, "", &p)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil || string(b) != sse || h["Content-Encoding"] != "" {
		t.Fatal("stream changed")
	}
	if p.stages(time.Now())["pool"] == nil {
		t.Fatal("pool timing missing")
	}
}

func TestPoolTimingStoresOnlyValidatedFields(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, poolTestURL, nil)
	headers := http.Header{"X-Request-Id": {"08c298b6-2798-4379-aa2a-fd4507c4038d"}, "Server-Timing": {"cfCacheStatus;desc=other", "cfEdge;dur=7,cfOrigin;dur=8500"}}
	var p requestPerformance
	p.recordPoolTiming(req, &http.Response{Header: headers}, map[string]any{"service_tier": "priority"}, 300000, true)
	d := p.last.pool
	if d["sent_tier"] != "priority" || d["original_bytes"] != 300000 || d["origin_ms"] != uint64(8500) || d["edge_ms"] != uint64(7) || d["request_id"] != headers.Get("X-Request-Id") || d["isolated_upload"] != true || len(d) != 6 {
		t.Fatal(d)
	}
	detail := map[string]any{}
	addPoolResponseTiming(detail, http.Header{"X-Request-Id": {"not-a-valid-id"}, "Server-Timing": {"cfOrigin;dur=oops,internal;dur=3,cfEdge;dur=-1"}})
	if len(detail) != 0 {
		t.Fatal("unvalidated response data")
	}
}
func TestChargeSubstagesRemainInsideHold(t *testing.T) {
	t0 := time.Now()
	p := requestPerformance{started: t0, readDone: t0, holdStarted: t0, holdCharged: t0.Add(12 * time.Second), holdWritten: t0.Add(13 * time.Second), firstAttempt: t0.Add(14 * time.Second)}
	p.chargeTiming.LocalQueue = 9 * time.Second
	p.chargeTiming.Begin = 17 * time.Millisecond
	p.chargeTiming.Lock = 850 * time.Millisecond
	p.chargeTiming.Debit = 102500 * time.Microsecond
	s := p.stages(t0.Add(15 * time.Second))
	d := s["prepare_detail"].(map[string]float64)
	if d["charge_ms"] != 12000 || d["charge_queue_ms"] != 9000 || d["charge_begin_ms"] != 17 || d["charge_lock_ms"] != 850 || d["charge_debit_ms"] != 102.5 || s["prepare_ms"] != 14000.0 {
		t.Fatal(s)
	}
}
