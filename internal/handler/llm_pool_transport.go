package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Observe completed request headers without changing the outgoing body or its encoding.
func (p *requestPerformance) recordPoolTiming(req *http.Request, resp *http.Response, payload map[string]any, size int) {
	if req.Method != http.MethodPost || req.URL.Scheme != "https" ||
		req.URL.Host != "pool.midcode.cc" || req.URL.EscapedPath() != "/v1/responses" {
		return
	}
	detail := map[string]any{"original_bytes": size}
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
