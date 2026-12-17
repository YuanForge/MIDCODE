package handler

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestIngressTiming(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	base := time.Unix(1700000000, 0)
	c.Set(ingressKey, ingressTiming{arrived: base.Add(30 * time.Millisecond), edge: "1700000000003 2.5", nginx: "1700000000.025 0.015"})
	p := requestPerformance{started: base.Add(40 * time.Millisecond), readDone: base.Add(1040 * time.Millisecond)}
	body := ingressReader{first: base.Add(45 * time.Millisecond), maxWait: 994 * time.Millisecond}
	p.ingress = ingressStages(c, &p, &body)
	want := map[string]float64{"caddy_ms": 2.5, "caddy_to_nginx_ms": 7, "nginx_ms": 15, "nginx_to_go_ms": 5, "go_before_read_ms": 10, "body_first_ms": 5, "body_rest_ms": 995, "max_read_ms": 994}
	for k, v := range want {
		if got, ok := p.ingress[k]; !ok || got != v {
			t.Errorf("%s got %v want %v", k, got, v)
		}
	}
	s := p.stages(p.readDone)
	if s["read_ms"] != 1000.0 || s["ingress"] == nil {
		t.Fatalf("timing changed: %#v", s)
	}
}

func TestIngressPrivateHeaders(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:8001", "192.0.2.1:8002"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		c.Request.RemoteAddr = addr
		h := c.Request.Header
		h.Set("X-Midcode-Caddy-Time", "123 1")
		h.Set("X-Midcode-Nginx-Time", "0.1 0")
		CaptureIngressTiming(c)
		in := c.MustGet(ingressKey).(ingressTiming)
		if (in.nginx != "") != strings.HasPrefix(addr, "127.") || len(h) != 0 {
			t.Fatal("private headers", addr, h)
		}
	}
	for _, s := range []string{"", "abc 1", "NaN 0", "1 +Inf", "1 -1", "1 1 extra"} {
		if _, _, ok := proxyTiming(s, 1); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestIngressReaderPreservesBody(t *testing.T) {
	for _, size := range []int{0, 6857, 65536, 5 << 20} {
		data := strings.Repeat("x", size)
		r := ingressReader{Reader: strings.NewReader(data)}
		got, err := readLLMBody(&r, int64(size))
		if err != nil || string(got) != data || r.first.IsZero() != (size == 0) {
			t.Fatal("read", size, err)
		}
		if _, err = r.Read(make([]byte, 1)); err != io.EOF {
			t.Fatal("EOF", err)
		}
	}
}
