package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

const poolTestURL = "https://pool.midcode.cc/v1/responses"

func newPoolTestRequest(t testing.TB, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, poolTestURL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return req
}

func TestPoolCompressionOptIn(t *testing.T) {
	req := newPoolTestRequest(t, nil)
	ch := model.Channel{ID: 281, AuthType: "bearer"}
	for _, ids := range []string{"", "1281", "28", "*", "2810", "281,282", " 5, 281 "} {
		t.Setenv("MIDCODE_POOL_ZSTD_CHANNELS", ids)
		want := ids == "281,282" || ids == " 5, 281 "
		if poolTransportEnabled(&ch, req, protocolResponses) != want {
			t.Fatal(ids)
		}
	}
	for _, url := range []string{"http://pool.midcode.cc/v1/responses", poolTestURL + "/compact", poolTestURL + "?sig=demo", "https://pool.midcode.cc.example.com/v1/responses", "https://example.net/v1/responses"} {
		r, _ := http.NewRequest(http.MethodPost, url, nil)
		if poolTransportEnabled(&ch, r, protocolResponses) {
			t.Fatal(url)
		}
	}
	for _, c := range []model.Channel{{ID: 281, AuthType: "sigv4"}, {ID: 281, PassthroughBody: true}, {ID: 281, RequestScript: "custom"}} {
		if poolTransportEnabled(&c, req, protocolResponses) {
			t.Fatalf("unsafe channel enabled: %d", c.ID)
		}
	}
	if poolTransportEnabled(&ch, req, protocolOpenAI) {
		t.Fatal("wrong protocol")
	}
}

func TestPoolCompressionSkips(t *testing.T) {
	data := bytes.Repeat([]byte("x"), poolCompressMin)
	random := make([]byte, len(data))
	rand.New(rand.NewSource(42)).Read(random)
	for _, b := range [][]byte{data[:len(data)-1], make([]byte, poolCompressMax+1), random} {
		r := newPoolTestRequest(t, b)
		if compressPoolRequest(r, b) != r {
			t.Fatal("should skip", len(b))
		}
	}
	for _, h := range []string{"Content-Encoding", "Content-Length", "Content-MD5", "Signature", "Content-Digest", "Content-Range", "Content-Type"} {
		r := newPoolTestRequest(t, data)
		r.Header.Set(h, "original")
		if compressPoolRequest(r, data) != r {
			t.Fatal(h)
		}
	}
	r := newPoolTestRequest(t, data)
	for range poolEncoders {
		poolEncoderSlots <- struct{}{}
	}
	defer func() {
		for range poolEncoders {
			<-poolEncoderSlots
		}
	}()
	if compressPoolRequest(r, data) != r {
		t.Fatal("encoder overload should not queue")
	}
}

type poolTestTransport func(*http.Request) (*http.Response, error)

func (f poolTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPoolWireBodyAndFallback(t *testing.T) {
	decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	data := map[string]any{"model": "gpt-6.3-astra", "stream": true, "service_tier": "priority", "input": strings.Repeat("长上下文 <data> 1234", 45000)}
	raw, _ := json.Marshal(data)
	for _, status := range []int{200, 415, 400, 429, 502, 0} {
		req := newPoolTestRequest(t, raw)
		req.Header.Set("Authorization", "Bearer demo")
		calls := 0
		cl := &http.Client{Transport: poolTestTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			body, e := io.ReadAll(r.Body)
			r.Body.Close()
			if e != nil || int64(len(body)) != r.ContentLength || r.Header.Get("Authorization") != "Bearer demo" {
				t.Fatal("bad length or auth")
			}
			replay, e := r.GetBody()
			if e != nil {
				t.Fatal(e)
			}
			b, _ := io.ReadAll(replay)
			replay.Close()
			if !bytes.Equal(body, b) {
				t.Fatal("replayed body differs")
			}
			code := status
			if calls == 1 {
				if r.Header.Get("Content-Encoding") != "zstd" {
					t.Fatal("missing encoding")
				}
				body, e = decoder.DecodeAll(body, nil)
			} else {
				if status != 415 || r.Header.Get("Content-Encoding") != "" {
					t.Fatal("unexpected replay")
				}
				code = 200
			}
			if e != nil || !bytes.Equal(body, raw) {
				t.Fatal("body is not identical")
			}
			if code == 0 {
				return nil, errors.New("timeout")
			}
			return &http.Response{Request: r, StatusCode: code, Header: http.Header{"X-Request-Id": {"08c298b6-2798-4379-aa2a-fd4507c4038d"}, "Server-Timing": {"cfCacheStatus;desc=other", "cfEdge;dur=7,cfOrigin;dur=8500"}}, Body: io.NopCloser(strings.NewReader("data: {}\n\n"))}, nil
		})}
		p := requestPerformance{started: time.Now(), readDone: time.Now()}
		sent, res, err := sendPoolRequest(cl, req, raw, data, &p)
		if req.Header.Get("Content-Encoding") != "" || req.ContentLength != int64(len(raw)) {
			t.Fatal("source request mutated")
		}
		if status == 0 {
			if err == nil || calls != 1 {
				t.Fatal("ambiguous transport failure retried")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		d := p.last.pool
		if d["sent_tier"] != "priority" || d["original_bytes"] != len(raw) || d["origin_ms"] != uint64(8500) || d["edge_ms"] != uint64(7) || d["request_id"] == nil {
			t.Fatal(d)
		}
		if status == 415 {
			if calls != 2 || sent != req || d["fallback_415"] != true || p.last.bodyBytes != len(raw) || res.StatusCode != 200 || p.attempts != 2 {
				t.Fatal("bad 415 handling", d)
			}
		} else if calls != 1 || d["encoding"] != "zstd" || sent == req || p.last.bodyBytes >= len(raw) || res.StatusCode != status {
			t.Fatal("bad compression", status, d)
		}
	}
	detail := map[string]any{}
	addPoolResponseTiming(detail, http.Header{"X-Request-Id": {"not-a-valid-id"}, "Server-Timing": {"cfOrigin;dur=oops,internal;dur=3,cfEdge;dur=-1"}})
	if len(detail) != 0 {
		t.Fatal("unvalidated response data")
	}
}

func TestNativePoolCompressionStream(t *testing.T) {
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
		if req.URL.String() != poolTestURL || req.Header.Get("Content-Encoding") != "zstd" || req.Header.Get("Accept") != "text/event-stream" {
			t.Fatal("wrong upstream or stream headers", req.URL)
		}
		dec, e := zstd.NewReader(req.Body)
		if e != nil {
			t.Fatal(e)
		}
		body, e := io.ReadAll(dec)
		dec.Close()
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
	if e != nil || string(b) != sse || h["Content-Encoding"] != "zstd" {
		t.Fatal("stream changed")
	}
	if p.stages(time.Now())["pool"] == nil {
		t.Fatal("pool timing missing")
	}
}

func BenchmarkPoolZstd(b *testing.B) {
	data := make([]byte, 9_000_000)
	rnd := rand.New(rand.NewSource(123))
	for i := range data {
		data[i] = "abcdefghijklmnopqrstuvwxyz0123456789"[rnd.Intn(36)]
	}
	r := newPoolTestRequest(b, data)
	s := compressPoolRequest(r, data)
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	b.ReportMetric(float64(s.ContentLength)/float64(len(data))*100, "wire%")
	for i := 0; i < b.N; i++ {
		if compressPoolRequest(r, data) == r {
			b.Fatal("skipped")
		}
	}
}
