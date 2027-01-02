package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"fanapi/internal/cache"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	largeLLMRequestThresholdBytes = int64(32 << 20)
	largeLLMUserRateLimit         = 3
	largeLLMUserRateWindow        = time.Minute
	largeLLMMaxConcurrent         = 4
	largeLLMConcurrencyRetrySec   = 5
)

// Redis server time keeps the rolling window consistent across API nodes.
// Only accepted requests are recorded so client retries during cooldown do not
// extend the lockout.
var largeLLMRateScript = redis.NewScript(`
local stamp = redis.call('TIME')
local now = stamp[1] * 1000000 + stamp[2]
local window = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
if redis.call('ZCARD', KEYS[1]) >= limit then
    local first = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
    if #first < 2 then
        return 1
    end
    local retry = math.ceil((tonumber(first[2]) + window - now) / 1000000)
    if retry < 1 then
        retry = 1
    end
    return retry
end
redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('EXPIRE', KEYS[1], math.ceil(window / 1000000) + 1)
return 0
`)

type largeLLMBodyLimitError struct {
	RetryAfter int
	Message    string
	Reason     string
}

func (e *largeLLMBodyLimitError) Error() string { return e.Message }

func asLargeLLMBodyLimitError(err error) (*largeLLMBodyLimitError, bool) {
	var limitErr *largeLLMBodyLimitError
	if errors.As(err, &limitErr) {
		return limitErr, true
	}
	return nil, false
}

type largeLLMLimiter struct {
	sem        chan struct{}
	rateLimit  int
	rateWindow time.Duration
	nowFunc    func() time.Time

	mu        sync.Mutex
	local     map[string][]time.Time
	lastSweep time.Time
}

func newLargeLLMLimiter(maxConcurrent, rateLimit int, rateWindow time.Duration) *largeLLMLimiter {
	return &largeLLMLimiter{
		sem:        make(chan struct{}, maxConcurrent),
		rateLimit:  rateLimit,
		rateWindow: rateWindow,
		nowFunc:    time.Now,
		local:      make(map[string][]time.Time),
	}
}

var defaultLargeLLMLimiter = newLargeLLMLimiter(largeLLMMaxConcurrent, largeLLMUserRateLimit, largeLLMUserRateWindow)

func largeLLMSubjectKey(c *gin.Context) string {
	if raw, ok := c.Get("user_id"); ok {
		if uid, ok := raw.(int64); ok && uid > 0 {
			return "u:" + strconv.FormatInt(uid, 10)
		}
	}
	if raw, ok := c.Get("api_key_id"); ok {
		if kid, ok := raw.(int64); ok && kid > 0 {
			return "k:" + strconv.FormatInt(kid, 10)
		}
	}
	return "ip:" + c.ClientIP()
}

func largeLLMRouteName(c *gin.Context) string {
	if route := matchedLLMRoute(c); route != "" {
		return route
	}
	if full := c.FullPath(); full != "" {
		return full
	}
	if c.Request != nil && c.Request.URL != nil {
		return c.Request.URL.Path
	}
	return ""
}

func (l *largeLLMLimiter) acquire(c *gin.Context) (func(), *largeLLMBodyLimitError) {
	// Acquire the per-node concurrency slot before consuming per-user quota so
	// concurrency rejections never burn a user's rolling rate budget.
	select {
	case l.sem <- struct{}{}:
	default:
		log.Printf("[llm-large-body] rejected reason=concurrency subject=%s route=%s content_length=%d",
			largeLLMSubjectKey(c), largeLLMRouteName(c), c.Request.ContentLength)
		return nil, &largeLLMBodyLimitError{
			RetryAfter: largeLLMConcurrencyRetrySec,
			Message:    "当前超大请求并发已满，请稍后重试",
			Reason:     "concurrency",
		}
	}

	var once sync.Once
	release := func() {
		once.Do(func() { <-l.sem })
	}

	retrySec := l.allowUserRate(c)
	if retrySec > 0 {
		release()
		log.Printf("[llm-large-body] rejected reason=rate_limit subject=%s route=%s content_length=%d retry_after=%d",
			largeLLMSubjectKey(c), largeLLMRouteName(c), c.Request.ContentLength, retrySec)
		return nil, &largeLLMBodyLimitError{
			RetryAfter: int(retrySec),
			Message:    fmt.Sprintf("超过 32MB 的大请求每分钟最多 %d 次，请在 %d 秒后重试", l.rateLimit, retrySec),
			Reason:     "rate_limit",
		}
	}

	log.Printf("[llm-large-body] accepted subject=%s route=%s content_length=%d in_flight=%d",
		largeLLMSubjectKey(c), largeLLMRouteName(c), c.Request.ContentLength, len(l.sem))
	return release, nil
}

func (l *largeLLMLimiter) allowUserRate(c *gin.Context) int64 {
	subject := largeLLMSubjectKey(c)
	if cache.Client != nil {
		key := "midcode:llm-large-body-limit:" + subject
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		retry, err := largeLLMRateScript.Run(
			ctx,
			cache.Client,
			[]string{key},
			uuid.NewString(),
			l.rateWindow.Microseconds(),
			l.rateLimit,
		).Int64()
		if err == nil {
			return retry
		}
		log.Printf("[llm-large-body] redis rate check failed, using local fallback: subject=%s err=%v", subject, err)
	}
	return l.allowUserRateLocal(subject)
}

func (l *largeLLMLimiter) allowUserRateLocal(subject string) int64 {
	now := l.nowFunc()
	cutoff := now.Add(-l.rateWindow)

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.lastSweep.IsZero() || now.Sub(l.lastSweep) > l.rateWindow {
		for k, stamps := range l.local {
			kept := stamps[:0]
			for _, ts := range stamps {
				if ts.After(cutoff) {
					kept = append(kept, ts)
				}
			}
			if len(kept) == 0 {
				delete(l.local, k)
			} else {
				l.local[k] = kept
			}
		}
		l.lastSweep = now
	}

	stamps := l.local[subject]
	kept := stamps[:0]
	for _, ts := range stamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.rateLimit {
		l.local[subject] = kept
		wait := kept[0].Add(l.rateWindow).Sub(now)
		retrySec := int64((wait + time.Second - 1) / time.Second)
		if retrySec < 1 {
			retrySec = 1
		}
		return retrySec
	}
	l.local[subject] = append(kept, now)
	return 0
}

type largeLLMBodyGuardReader struct {
	r         io.Reader
	threshold int64
	seen      int64
	checked   bool
	onCross   func() error
}

func (g *largeLLMBodyGuardReader) Read(p []byte) (int, error) {
	if !g.checked {
		// Cap the read window to cross threshold by at most 1 byte so a single
		// large io.ReadAll buffer cannot pull tens of MiB before the rate guard runs.
		remainingToTrigger := g.threshold - g.seen + 1
		if remainingToTrigger > 0 && int64(len(p)) > remainingToTrigger {
			p = p[:remainingToTrigger]
		}
	}
	n, err := g.r.Read(p)
	if err != nil && isMaxBytesError(err) {
		return n, err
	}
	if n > 0 {
		g.seen += int64(n)
		if !g.checked && g.seen > g.threshold {
			g.checked = true
			if checkErr := g.onCross(); checkErr != nil {
				return n, checkErr
			}
		}
	}
	return n, err
}

// prepareLLMBodyReader enforces the hard 95 MiB LLM request body ceiling and
// applies the >32 MiB per-user frequency + per-node concurrency guard before
// reading declared large bodies or mid-stream as chunked bodies cross 32 MiB.
func prepareLLMBodyReader(c *gin.Context, bodyLimit int64) (io.Reader, func(), int, *largeLLMBodyLimitError) {
	noop := func() {}
	if bodyLimit <= 0 {
		if c.Request.Body == nil {
			return http.NoBody, noop, 0, nil
		}
		return c.Request.Body, noop, 0, nil
	}
	if c.Request.ContentLength > bodyLimit {
		return nil, noop, http.StatusRequestEntityTooLarge, nil
	}

	var release func()
	cleanup := func() {
		if release != nil {
			release()
		}
	}

	if c.Request.ContentLength > largeLLMRequestThresholdBytes {
		rel, limitErr := defaultLargeLLMLimiter.acquire(c)
		if limitErr != nil {
			return nil, noop, http.StatusTooManyRequests, limitErr
		}
		release = rel
	}

	if c.Request.Body == nil {
		return http.NoBody, cleanup, 0, nil
	}

	var reader io.Reader = http.MaxBytesReader(c.Writer, c.Request.Body, bodyLimit)
	if release == nil && bodyLimit > largeLLMRequestThresholdBytes {
		reader = &largeLLMBodyGuardReader{
			r:         reader,
			threshold: largeLLMRequestThresholdBytes,
			onCross: func() error {
				rel, limitErr := defaultLargeLLMLimiter.acquire(c)
				if limitErr != nil {
					return limitErr
				}
				release = rel
				return nil
			},
		}
	}
	return reader, cleanup, 0, nil
}

func writeLargeLLMBodyLimitError(c *gin.Context, limitErr *largeLLMBodyLimitError) {
	retryAfter := limitErr.RetryAfter
	if retryAfter < 1 {
		retryAfter = 1
	}
	c.Header("Retry-After", strconv.Itoa(retryAfter))
	c.JSON(http.StatusTooManyRequests, gin.H{"error": limitErr.Message})
}
