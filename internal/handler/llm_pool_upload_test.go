package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
)

func TestPoolUploadSelection(t *testing.T) {
	t.Setenv("MIDCODE_POOL_ISOLATED_UPLOADS", "1")
	const chat = "https://pool.midcode.cc/v1/chat/completions"
	for _, tc := range []struct {
		method, url string
		size        int64
		want        bool
	}{
		{"POST", poolTestURL, poolUploadThreshold, true},
		{"POST", chat, poolUploadThreshold + 1, true},
		{"POST", poolTestURL, poolUploadThreshold - 1, false},
		{"POST", chat, -1, false},
		{"GET", poolTestURL, poolUploadThreshold, false},
		{"POST", "http://pool.midcode.cc/v1/responses", poolUploadThreshold, false},
		{"POST", "https://pool.midcode.cc.example.org/v1/responses", poolUploadThreshold, false},
		{"POST", "https://pool.midcode.cc/v1/responses/compact", poolUploadThreshold, false},
		{"POST", "https://pool.midcode.cc/v1/images/generations", poolUploadThreshold, false},
		{"POST", "https://pool.midcode.cc/v1/%72esponses", poolUploadThreshold, false},
		{"POST", "https://example.org/v1/chat/completions", poolUploadThreshold, false},
	} {
		req, err := http.NewRequest(tc.method, tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = tc.size
		client := newLLMHTTPClient(28*time.Second, false)
		got := isolatePoolUpload(client, req)
		if got != tc.want || (client.Transport != nil) != tc.want || client.Timeout != 28*time.Second {
			t.Fatalf("%s %s size=%d isolated=%v", tc.method, tc.url, tc.size, got)
		}
		if got && client.Transport != poolUploadTransport() {
			t.Fatal("not reusing the dedicated transport")
		}
	}
	req, _ := http.NewRequest("POST", chat, nil)
	req.ContentLength = poolUploadThreshold
	custom := &http.Transport{}
	if isolatePoolUpload(&http.Client{Transport: custom}, req) {
		t.Fatal("overrode custom transport")
	}
	t.Setenv("MIDCODE_POOL_ISOLATED_UPLOADS", "0")
	client := newLLMHTTPClient(28*time.Second, true)
	if isolatePoolUpload(client, req) || client.Transport != nil || client.Timeout != 0 {
		t.Fatal("opt-out or stream timeout ignored")
	}
}

func TestPoolPassthroughTimingWithoutBodyChangesOrRetry(t *testing.T) {
	t.Setenv("MIDCODE_POOL_ISOLATED_UPLOADS", "1")
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	for _, tc := range []struct{ route, proto string }{
		{"/v1/responses", protocolResponses},
		{"/v1/chat/completions", protocolOpenAI},
	} {
		raw := []byte(`{"model": "demo", "stream":true,"input":"` + strings.Repeat("a", poolUploadThreshold) + `"}`)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", tc.route, bytes.NewReader(raw))
		c.Set(llmRouteContextKey, tc.route)
		c.Set("client_proto", tc.proto)
		c.Set("raw_body", raw)
		ch := &model.Channel{ID: 281, BaseURL: "https://pool.midcode.cc/v1", Method: "POST", Protocol: tc.proto, AuthType: "bearer", PassthroughBody: true}
		calls := 0
		failure := errors.New("upstream disconnected")
		http.DefaultTransport = poolTestTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			defer req.Body.Close()
			body, err := io.ReadAll(req.Body)
			if err != nil || req.URL.Path != tc.route || !bytes.Equal(raw, body) || req.Header.Get("Content-Encoding") != "" || req.Header.Get("Authorization") != "Bearer fixture" {
				t.Fatal("changed passthrough request")
			}
			if calls == 2 {
				return nil, failure
			}
			return &http.Response{Request: req, StatusCode: 200, ProtoMajor: 2, Header: http.Header{"X-Request-Id": {"08c298b6-2798-4379-aa2a-fd4507c4038d"}, "X-Private": {"unrelated"}}, Body: http.NoBody}, nil
		})
		perf := &requestPerformance{started: time.Now()}
		send := func() (*http.Response, error) {
			_, res, err := sendMeasuredLLMRequest(c, ch, map[string]any{"service_tier": "priority"}, &model.PoolKey{Value: "fixture"}, tc.proto, "demo", true, "", perf)
			return res, err
		}
		res, err := send()
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		d := perf.last.pool
		if d["http_major"] != 2 || d["isolated_upload"] != false || d["original_bytes"] != len(raw) || d["request_id"] == nil || len(d) != 4 {
			t.Fatalf("unexpected timing fields %v", d)
		}
		if _, err = send(); !errors.Is(err, failure) || calls != 2 || perf.last.pool != nil {
			t.Fatalf("failed request replayed or timing leaked, calls=%d err=%v", calls, err)
		}
	}
}

// Block the first upload before reading its body. A second request must reach
// the server on a different TLS socket and stream its first event immediately.
func TestPoolUploadsDoNotShareAnActiveConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	entered := make(chan string, 1)
	firstEvent := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/warmup" {
			w.WriteHeader(204)
			return
		}
		requests.Add(1)
		if r.URL.Path == "/blocked" {
			entered <- r.RemoteAddr
			<-ctx.Done()
			return
		}
		n, err := io.Copy(io.Discard, r.Body)
		if n != poolUploadThreshold || err != nil {
			t.Errorf("upload length=%d err=%v", n, err)
			return
		}
		w.Header().Set("X-Test-Connection", r.RemoteAddr)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-firstEvent:
		case <-ctx.Done():
			return
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	defer cancel()
	warm, err := srv.Client().Get(srv.URL + "/warmup")
	if err != nil {
		t.Fatal(err)
	}
	warm.Body.Close()
	if warm.ProtoMajor != 2 {
		t.Fatal("expected HTTP/2 warmup")
	}
	base := srv.Client().Transport.(*http.Transport)
	tr := newPoolUploadTransport(base)
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	blocked := make(chan error, 1)
	req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/blocked", bytes.NewReader(make([]byte, 8<<20)))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		res, err := client.Do(req)
		if res != nil {
			res.Body.Close()
		}
		blocked <- err
	}()
	var busyAddress string
	select {
	case busyAddress = <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case err := <-blocked:
		t.Fatalf("blocked request finished early: %v", err)
	}
	send := func() string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/ready", bytes.NewReader(make([]byte, poolUploadThreshold)))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.ProtoMajor != 1 || res.ProtoMinor != 1 || res.Header.Get("X-Test-Connection") == busyAddress || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 {
			t.Fatal("expected an independent verified HTTP/1.1 connection")
		}
		head := make([]byte, len("data: first\n\n"))
		if _, err = io.ReadFull(res.Body, head); err != nil || string(head) != "data: first\n\n" {
			t.Fatalf("first SSE event: %q err=%v", head, err)
		}
		select {
		case <-firstEvent:
		default:
			close(firstEvent)
		}
		end, err := io.ReadAll(res.Body)
		if err != nil || string(end) != "data: [DONE]\n\n" {
			t.Fatal("stream truncated")
		}
		return res.Header.Get("X-Test-Connection")
	}
	if send() != send() {
		t.Fatal("idle upload connection was not reused")
	}
	cancel()
	if err := <-blocked; !errors.Is(err, context.Canceled) {
		t.Fatalf("client cancellation was lost: %v", err)
	}
	if requests.Load() != 3 {
		t.Fatalf("unexpected request count %d", requests.Load())
	}
	check, err := srv.Client().Get(srv.URL + "/warmup")
	if err != nil {
		t.Fatal(err)
	}
	check.Body.Close()
	if check.ProtoMajor != 2 {
		t.Fatal("original transport was changed")
	}
}
