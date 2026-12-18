package handler

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"fanapi/internal/cache"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Redis time keeps the rolling window consistent across API nodes. Each accepted
// attempt gets a unique member, even for simultaneous requests or identical bodies.
var creditAttempt = redis.NewScript(`
local stamp = redis.call('TIME')
local now = stamp[1] * 1000000 + stamp[2]
local window = 60000000
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
if redis.call('ZCARD', KEYS[1]) >= 5 then
    local first = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
    return math.ceil((first[2] + window - now) / 1000000)
end
redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('EXPIRE', KEYS[1], 61)
return 0
`)

func allowCreditAttempt(c *gin.Context, action string) bool {
	uid := c.MustGet("user_id").(int64)
	key := "midcode:credit-limit:" + action + ":" + strconv.FormatInt(uid, 10)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	retry, err := creditAttempt.Run(ctx, cache.Client, []string{key}, uuid.NewString()).Int64()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "暂时无法校验操作频率，请稍后再试"})
		return false
	}
	if retry > 0 {
		seconds := strconv.FormatInt(retry, 10)
		c.Header("Retry-After", seconds)
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "每分钟最多 5 次，请在 " + seconds + " 秒后重试"})
		return false
	}
	return true
}
