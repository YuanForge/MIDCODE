package handler

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanapi/internal/model"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
)

// Roll out only to explicitly enabled channel IDs and the verified pool endpoint.
// An alternate key URL must never opt a different provider into compression.
func poolTransportEnabled(ch *model.Channel, req *http.Request, protocol string) bool {
	if ch.ID <= 0 || protocol != protocolResponses || ch.PassthroughBody || ch.RequestScript != "" ||
		(ch.AuthType != "" && ch.AuthType != "bearer") || req.Method != http.MethodPost ||
		req.URL.Scheme != "https" || req.URL.Host != "pool.midcode.cc" || req.URL.User != nil ||
		req.URL.EscapedPath() != "/v1/responses" || req.URL.RawQuery != "" {
		return false
	}
	ids := os.Getenv("MIDCODE_POOL_ZSTD_CHANNELS")
	if ids == "" {
		return false
	}
	id := strconv.FormatInt(ch.ID, 10)
	for _, v := range strings.Split(ids, ",") {
		if strings.TrimSpace(v) == id {
			return true
		}
	}
	return false
}

const (
	poolCompressMin = 256 << 10
	poolCompressMax = 16 << 20
	poolEncoders    = 2
)

var poolEncoderSlots = make(chan struct{}, poolEncoders)
var poolEncoder = sync.OnceValues(func() (*zstd.Encoder, error) {
	return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest),
		zstd.WithEncoderConcurrency(poolEncoders), zstd.WithLowerEncoderMem(true),
		zstd.WithAllLitEntropyCompression(true))
})

// Keep the original request intact for a single explicit media-type rejection.
// Under load skip compression instead of queueing requests for CPU or memory.
func compressPoolRequest(req *http.Request, body []byte) *http.Request {
	if len(body) < poolCompressMin || len(body) > poolCompressMax || req.Context().Err() != nil {
		return req
	}
	mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return req
	}
	for _, key := range []string{"Content-Encoding", "Content-Length", "Content-MD5", "Content-Digest", "Digest", "Signature", "Content-Range"} {
		if len(req.Header.Values(key)) != 0 {
			return req
		}
	}
	select {
	case poolEncoderSlots <- struct{}{}:
		defer func() { <-poolEncoderSlots }()
	default:
		return req
	}
	encoder, err := poolEncoder()
	if err != nil {
		return req
	}
	compressed := encoder.EncodeAll(body, make([]byte, 0, encoder.MaxEncodedSize(len(body))))
	if len(compressed) > len(body)*9/10 {
		return req
	}
	wire := req.Clone(req.Context())
	wire.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(compressed)), nil
	}
	wire.Body, _ = wire.GetBody()
	wire.ContentLength = int64(len(compressed))
	wire.Header.Set("Content-Encoding", "zstd")
	return wire
}

func sendPoolRequest(client *http.Client, req *http.Request, body []byte, payload map[string]any, perf *requestPerformance) (*http.Request, *http.Response, error) {
	start := time.Now()
	sent := compressPoolRequest(req, body)
	elapsed := time.Since(start)
	resp, err := perf.do(client, sent, int(sent.ContentLength))
	// Other errors (including timeouts) can occur after generation starts.
	// Never duplicate them to try a different encoding.
	fallback := sent != req && err == nil && resp.StatusCode == http.StatusUnsupportedMediaType &&
		resp.Request != nil && resp.Request.URL.String() == req.URL.String() && req.Context().Err() == nil
	if fallback {
		resp.Body.Close()
		sent = req
		resp, err = perf.do(client, sent, len(body))
	}
	if perf != nil && err == nil {
		detail := map[string]any{"original_bytes": len(body)}
		if sent != req || fallback {
			detail["compress_ms"] = float64(elapsed.Microseconds()) / 1000
			if fallback {
				detail["fallback_415"] = true
			} else {
				detail["encoding"] = "zstd"
			}
		}
		if tier, ok := payload["service_tier"].(string); ok {
			switch tier {
			case "priority", "default", "auto", "flex":
				detail["sent_tier"] = tier
			}
		}
		addPoolResponseTiming(detail, resp.Header)
		perf.last.pool = detail
	}
	return sent, resp, err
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
