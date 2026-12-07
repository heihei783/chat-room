package middleware

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

// slidingWindowScript 使用 Redis Lua 脚本原子执行滑动窗口限流（毫秒时间戳）
var slidingWindowScript = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
local member = ARGV[4]

redis.call("ZREMRANGEBYSCORE", key, 0, now - window)
local count = redis.call("ZCARD", key)
if count >= limit then
	return 0
end
redis.call("ZADD", key, now, member)
redis.call("PEXPIRE", key, window)
return 1
`)

// RateLimit 基于 Redis ZSet 滑动窗口的分布式限流中间件
// 若 Redis 不可用则 Fail-Open 放行并记录告警，保证主业务可用性
func RateLimit(rdb *redis.Client, prefix string, limit int, window time.Duration, keyFn func(*gin.Context) string) gin.HandlerFunc {
	if limit <= 0 || window <= 0 {
		return func(c *gin.Context) { c.Next() }
	}
	if keyFn == nil {
		keyFn = func(c *gin.Context) string { return c.ClientIP() }
	}

	return func(c *gin.Context) {
		if rdb == nil {
			c.Next()
			return
		}

		id := keyFn(c)
		key := fmt.Sprintf("ratelimit:%s:%s", prefix, id)
		nowMs := time.Now().UnixMilli()
		windowMs := window.Milliseconds()
		member := fmt.Sprintf("%d-%s", nowMs, generateRequestID())

		allowed, err := slidingWindowScript.Run(c.Request.Context(), rdb, []string{key}, nowMs, windowMs, limit, member).Int()
		if err != nil {
			slog.Warn("限流检查失败，已降级放行", "key", key, "err", err)
			c.Next()
			return
		}

		if allowed == 0 {
			retryAfter := int(window.Seconds())
			if retryAfter < 1 {
				retryAfter = 1
			}
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"success": false,
				"message": "请求过于频繁，请稍后再试",
			})
			return
		}

		c.Next()
	}
}
