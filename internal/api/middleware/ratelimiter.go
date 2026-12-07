package middleware

import (
	"Flowcron/internal/ratelimit"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func Ratelimit(
	limiter *ratelimit.Limiter,
	key string,
	expiretime *time.Duration,
	logger *zap.Logger,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		if expiretime == nil {
			// 默认 1 分钟
			defaultExpireTime := time.Minute
			expiretime = &defaultExpireTime
		}
		allowed, err := limiter.Limitrate(
			c.Request.Context(),
			key,
			expiretime,
		)

		if err != nil {
			// 当前按故障放行处理：Redis 有问题时，不阻塞核心请求。
			if logger != nil {
				logger.Warn(
					"Redis 限流判断失败，暂时放行请求",
					zap.String("key", key),
					zap.Error(err),
				)
			}
			c.Next()
			return
		}

		if !allowed {
			if expiretime != nil && *expiretime > 0 {
				retryAfter := int(math.Ceil(expiretime.Seconds()))
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}

			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"code":    http.StatusTooManyRequests,
				"message": "请求过于频繁，请稍后重试",
			})
			return
		}

		c.Next()
	}
}
