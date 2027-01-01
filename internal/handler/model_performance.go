package handler

import (
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/inputaudit"
)

// requestPerformance measures each request, including one turn of a reused websocket.
type requestPerformance struct {
	// Shared across channel retries. Cleared after the first logged attempt.
	pendingInput                          inputaudit.Text
	started, first, firstText             time.Time
	readDone, firstAttempt                time.Time
	holdStarted, holdCharged, holdWritten time.Time
	chargeTiming                          billing.ChargeTiming
	atomicHold                            bool
	ingress                               map[string]float64
	requestBytes                          int
	attempts                              int
	last                                  upstreamTiming
}

type upstreamTiming struct {
	started, connected, written, headers time.Time
	reused                               bool
	bodyBytes                            int
	pool                                 map[string]any
}

// Each Do has independent trace callbacks. A transport can invoke them on
// different goroutines, even after Do returns. Only copy a snapshot to p.
func (p *requestPerformance) do(client *http.Client, req *http.Request, bodyBytes int) (*http.Response, error) {
	if p == nil {
		return client.Do(req)
	}
	var mu sync.Mutex
	var connections int
	timing := upstreamTiming{bodyBytes: bodyBytes}
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			mu.Lock()
			defer mu.Unlock()
			connections++
			timing.connected, timing.reused = time.Now(), info.Reused
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				mu.Lock()
				timing.written = time.Now()
				mu.Unlock()
			}
		},
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	timing.started = time.Now()
	if p.attempts == 0 {
		p.firstAttempt = timing.started
	}
	p.attempts++
	resp, err := client.Do(req)
	headers := time.Now()
	mu.Lock()
	p.last = timing
	// Redirects and transparent retries can mix connections. Keep their
	// total round trip but do not attribute it to a single write.
	if connections != 1 {
		p.last.connected, p.last.written = time.Time{}, time.Time{}
	}
	mu.Unlock()
	if err == nil {
		p.last.headers = headers
	}
	return resp, err
}

func (p *requestPerformance) observe() {
	if p.first.IsZero() {
		p.first = time.Now()
	}
}

func (p *requestPerformance) observeText(text string) {
	if p != nil && text != "" && p.firstText.IsZero() {
		p.firstText = time.Now()
	}
}

// Stages are sequential. Time spent on earlier attempts (including backoff,
// re-routing and preparing the next request) is kept out of upstream wait.
func (p *requestPerformance) stages(end time.Time) map[string]any {
	t := p.last
	s := map[string]any{"attempts": p.attempts, "upstream_bytes": t.bodyBytes}
	if len(p.ingress) > 0 {
		s["ingress"] = p.ingress
	}
	if t.pool != nil {
		s["pool"] = t.pool
	}
	add := func(key string, start, finish time.Time) {
		if !start.IsZero() && !finish.Before(start) && !finish.After(end) {
			s[key] = float64(finish.Sub(start).Microseconds()) / 1000
		}
	}
	prepared := p.started
	if !p.readDone.IsZero() {
		add("read_ms", p.started, p.readDone)
		s["request_bytes"] = p.requestBytes
		prepared = p.readDone
	}
	add("prepare_ms", prepared, p.firstAttempt)
	// The hold is inside prepare_ms, never an additional step in the total.
	if !p.holdStarted.IsZero() && !p.holdStarted.Before(prepared) &&
		!p.holdCharged.Before(p.holdStarted) && !p.holdWritten.Before(p.holdCharged) &&
		!p.holdWritten.After(p.firstAttempt) && !p.firstAttempt.After(end) {
		detail := map[string]float64{
			"charge_ms": float64(p.holdCharged.Sub(p.holdStarted).Microseconds()) / 1000,
			"ledger_ms": float64(p.holdWritten.Sub(p.holdCharged).Microseconds()) / 1000,
		}
		if p.atomicHold {
			// The wallet change and ledger insert are the same statement.
			detail["atomic_hold_ms"] = detail["charge_ms"]
		}
		// Subsets of charge_ms. The remainder includes model credit and releasing the lock.
		if ct := p.chargeTiming; ct.Debit > 0 {
			detail["charge_queue_ms"] = float64(ct.LocalQueue.Microseconds()) / 1000
			detail["charge_begin_ms"] = float64(ct.Begin.Microseconds()) / 1000
			detail["charge_lock_ms"] = float64(ct.Lock.Microseconds()) / 1000
			detail["charge_debit_ms"] = float64(ct.Debit.Microseconds()) / 1000
		}
		s["prepare_detail"] = detail
	}
	if p.attempts > 1 {
		add("retry_ms", p.firstAttempt, t.started)
	}
	if !t.connected.Before(t.started) && !t.written.Before(t.connected) && !t.headers.Before(t.written) {
		s["reused"] = t.reused
		add("connection_ms", t.started, t.connected)
		add("write_ms", t.connected, t.written)
		add("wait_headers_ms", t.written, t.headers)
	} else {
		add("round_trip_ms", t.started, t.headers)
	}
	if p.first.IsZero() {
		add("response_ms", t.headers, end)
	} else {
		add("headers_to_event_ms", t.headers, p.first)
		add("stream_ms", p.first, end)
	}
	return s
}

func (p *requestPerformance) addUsage(usage map[string]interface{}, end time.Time) {
	if usage == nil || !end.After(p.started) {
		return
	}
	elapsed := end.Sub(p.started)
	usage["performance_duration_ms"] = elapsed.Milliseconds()
	if !p.last.headers.IsZero() {
		usage["performance_stages"] = p.stages(end)
	}
	if !p.first.IsZero() {
		usage["performance_ttft_ms"] = float64(p.first.Sub(p.started)) / float64(time.Millisecond)
	}
	if !p.firstText.IsZero() && !p.firstText.Before(p.started) && !p.firstText.After(end) {
		usage["performance_first_text_ms"] = float64(p.firstText.Sub(p.started)) / float64(time.Millisecond)
	}
	if estimated, _ := usage["estimated"].(bool); estimated {
		return
	}
	// End-to-end throughput also covers buffered and non-streaming responses.
	if tokens, ok := numberToFloat64(usage["completion_tokens"]); ok && tokens > 0 {
		usage["performance_tps"] = tokens / elapsed.Seconds()
		// This is an estimate from the first data event, which may be metadata.
		// A brief buffered burst does not give a useful rate.
		if span := end.Sub(p.first); !p.first.Before(p.started) && span >= 500*time.Millisecond {
			usage["performance_stream_tps"] = tokens / span.Seconds()
		}
	}
}
