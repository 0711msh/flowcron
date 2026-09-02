package middleware

import (
	"Flowcron/internal/auth"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/pkg/response"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const identityContextKey = "flowcron.identity"

type TokenVerifier interface {
	Verify(tokenString string) (*auth.Identity, error)
}

func RequireAuth(tokenVerifier TokenVerifier, logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		//鉴权后将信息填入context
		authorization := strings.TrimSpace(c.GetHeader("Authorization"))
		tokenString, err := extractBearerToken(authorization)
		if err != nil {
			if err != nil {
				response.Error(
					c,
					logger,
					apperror.Unauthorized(),
				)
				c.Abort()
				return
			}
		}
		identity, err := tokenVerifier.Verify(tokenString)
		if err != nil {
			// 不将 JWT 的具体错误返回给客户端。
			// 例如不能暴露签名校验等内部细节。
			logger.Debug(
				"JWT 验证失败",
				zap.Error(err),
				zap.String("path", c.Request.URL.Path),
			)
			response.Error(
				c,
				logger,
				apperror.Unauthorized(),
			)
			c.Abort()
			return
		}
		c.Set(identityContextKey, identity)
		c.Next()
	}
}

func GetIdentity(c *gin.Context) (*auth.Identity, bool) {
	value, exists := c.Get(identityContextKey)
	if !exists {
		return nil, false
	}
	identity, ok := value.(*auth.Identity)
	if !ok || identity == nil {
		return nil, false
	}
	return identity, true

}

func extractBearerToken(authorization string) (string, error) {
	if authorization == "" {
		return "", errors.New("Authorization Header 为空")
	}
	parts := strings.Fields(authorization)
	if len(parts) != 2 {
		return "", errors.New("Authorization Header 格式错误")
	}
	if !strings.EqualFold(parts[0], "Bearer") {
		return "", errors.New("认证类型不是 Bearer")
	}
	if parts[1] == "" {
		return "", errors.New("Bearer Token 为空")
	}
	return parts[1], nil
}
