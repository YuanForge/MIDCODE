package handler

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const poolUploadThreshold = 256 << 10

func isPoolGeneration(req *http.Request) bool {
	if req.Method != http.MethodPost || req.URL.Scheme != "https" || req.URL.Host != "pool.midcode.cc" {
		return false
	}
	switch req.URL.EscapedPath() {
	case "/v1/responses", "/v1/chat/completions":
		return true
	}
	return false
}

// Large simultaneous uploads sharing one HTTP/2 connection also share its
// congestion and flow-control windows. HTTP/1.1 keeps each active upload on a
// separate socket and still allows reuse after a response is fully consumed.
func newPoolUploadTransport(base *http.Transport) *http.Transport {
	tr := base.Clone()
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	tr.ForceAttemptHTTP2 = false
	// Clone can inherit h2 ALPN from an already initialized default transport.
	if tr.TLSClientConfig != nil {
		tr.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 45 * time.Second
	return tr
}

var poolBaseTransport, _ = http.DefaultTransport.(*http.Transport)
var poolUploadTransport = sync.OnceValue(func() *http.Transport {
	return newPoolUploadTransport(poolBaseTransport)
})

func isolatePoolUpload(client *http.Client, req *http.Request) bool {
	if req.ContentLength < poolUploadThreshold || !isPoolGeneration(req) ||
		client.Transport != nil || poolBaseTransport == nil || http.DefaultTransport != poolBaseTransport ||
		os.Getenv("MIDCODE_POOL_ISOLATED_UPLOADS") == "0" {
		return false
	}
	// This client belongs to one attempt. Never change the global transport
	// or replay a POST when a connection fails.
	client.Transport = poolUploadTransport()
	return true
}

// Observe completed request headers without changing the outgoing body or its encoding.
func (p *requestPerformance) recordPoolTiming(req *http.Request, resp *http.Response, payload map[string]any, size int, isolated bool) {
	if !isPoolGeneration(req) {
		return
	}
	detail := map[string]any{"original_bytes": size, "isolated_upload": isolated}
	if resp.ProtoMajor == 1 || resp.ProtoMajor == 2 {
		detail["http_major"] = resp.ProtoMajor
	}
	if tier, ok := payload["service_tier"].(string); ok {
		switch tier {
		case "priority", "default", "auto", "flex":
			detail["sent_tier"] = tier
		}
	}
	addPoolResponseTiming(detail, resp.Header)
	p.last.pool = detail
}

// Store only bounded metadata. The pool's access log uses X-Request-ID.
func addPoolResponseTiming(detail map[string]any, headers http.Header) {
	if raw := headers.Get("X-Request-Id"); len(raw) == 36 {
		if id, err := uuid.Parse(raw); err == nil && id != uuid.Nil {
			detail["request_id"] = id.String()
		}
	}
	for _, line := range headers.Values("Server-Timing") {
		for _, part := range strings.Split(line, ",") {
			name, dur, ok := strings.Cut(strings.TrimSpace(part), ";dur=")
			if !ok || (name != "cfEdge" && name != "cfOrigin") {
				continue
			}
			if ms, err := strconv.ParseUint(dur, 10, 32); err == nil {
				if name == "cfEdge" {
					detail["edge_ms"] = ms
				} else {
					detail["origin_ms"] = ms
				}
			}
		}
	}
}
