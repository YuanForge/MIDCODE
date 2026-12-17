package handler

import (
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const ingressKey = "midcode.ingress"

type ingressTiming struct {
	arrived     time.Time
	edge, nginx string
}

// Capture before authentication. Strip private hop headers even on requests
// that do not enter the LLM handler (including upstream passthrough routes).
func CaptureIngressTiming(c *gin.Context) {
	in := ingressTiming{arrived: time.Now()}
	h := c.Request.Header
	host, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
	if net.ParseIP(host).IsLoopback() {
		in.edge = h.Get("X-Midcode-Caddy-Time")
		in.nginx = h.Get("X-Midcode-Nginx-Time")
	}
	h.Del("X-Midcode-Caddy-Time")
	h.Del("X-Midcode-Nginx-Time")
	c.Set(ingressKey, in)
}

// Observe the existing stream without buffering it or changing Read boundaries.
type ingressReader struct {
	io.Reader
	first   time.Time
	maxWait time.Duration
}

func (r *ingressReader) Read(b []byte) (int, error) {
	start := time.Now()
	n, err := r.Reader.Read(b)
	end := time.Now()
	if n > 0 && r.first.IsZero() {
		r.first = end
	}
	r.maxWait = max(r.maxWait, end.Sub(start))
	return n, err
}

// Each hop supplies its dispatch timestamp and elapsed time. Caddy uses
// milliseconds, Nginx seconds. All three processes share the host clock.
func proxyTiming(value string, scale float64) (sent, elapsed float64, ok bool) {
	fields := strings.Fields(value)
	if len(fields) != 2 {
		return 0, 0, false
	}
	s, err1 := strconv.ParseFloat(fields[0], 64)
	e, err2 := strconv.ParseFloat(fields[1], 64)
	sent, elapsed = s*scale, e*scale
	return sent, elapsed, err1 == nil && err2 == nil && sent > 0 && sent < 1e14 && elapsed >= 0 && elapsed < 3600000
}

func ingressStages(c *gin.Context, p *requestPerformance, body *ingressReader) map[string]float64 {
	stages := make(map[string]float64)
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	if !body.first.IsZero() {
		stages["body_first_ms"] = ms(body.first.Sub(p.started))
		stages["body_rest_ms"] = ms(p.readDone.Sub(body.first))
		stages["max_read_ms"] = ms(body.maxWait)
	}
	v, _ := c.Get(ingressKey)
	in, ok := v.(ingressTiming)
	if !ok {
		return stages
	}
	stages["go_before_read_ms"] = ms(p.started.Sub(in.arrived))
	nginx, processing, ok := proxyTiming(in.nginx, 1000)
	goStart := float64(in.arrived.UnixMicro()) / 1000
	// Nginx uses a cached millisecond clock. Allow small timestamp
	// quantization errors, but omit inconsistent or stale measurements.
	if !ok || goStart-nginx < -2 || goStart-nginx > 3600000 {
		return stages
	}
	stages["nginx_ms"] = math.Round(processing)
	stages["nginx_to_go_ms"] = max(0, math.Round((goStart-nginx)*1000)/1000)
	edge, before, ok := proxyTiming(in.edge, 1)
	gap := nginx - processing - edge
	if ok && gap >= -2 && gap <= 3600000 {
		stages["caddy_ms"] = math.Round(before*1000) / 1000
		stages["caddy_to_nginx_ms"] = max(0, math.Round(gap))
	}
	return stages
}
