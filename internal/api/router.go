package api

import (
	"Flowcron/internal/api/handler"
	"Flowcron/internal/api/middleware"
	"context"

	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type DatabasePinger interface {
	PingContext(ctx context.Context) error
}

func NewRouter(logger *zap.Logger, dbPinger DatabasePinger, authHandler *handler.AuthHandler, authMiddleware gin.HandlerFunc, taskHandler *handler.TaskHandler) *gin.Engine {
	router := gin.New()
	router.Use(middleware.RequestLogger(logger))
	router.Use(gin.Logger())
	router.Use(gin.Recovery())

	router.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"code":    0,
			"message": "success",
			"data": gin.H{
				"service": "flowcron-server",
				"status":  "UP",
			},
		})
	})
	router.GET("/ready", func(c *gin.Context) {
		if dbPinger == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"code":    10001,
				"message": "database is not configured",
			})
			return
		}
		pingCtx, cancel := context.WithTimeout(
			c.Request.Context(),
			2*time.Second,
		)
		defer cancel()
		if err := dbPinger.PingContext(pingCtx); err != nil {
			logger.Error(
				"数据库就绪检查失败",
				zap.Error(err),
			)
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"code":    10002,
				"message": "database is unavailable",
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"code":    0,
			"message": "success",
			"data": gin.H{
				"service":  "flowcron-server",
				"database": "UP",
				"status":   "READY",
			},
		})

	})

	apiV1 := router.Group("/api/v1")
	if authHandler != nil {
		//公开接口
		authGroup := apiV1.Group("/auth")
		{
			authGroup.POST("/register", authHandler.Register)
			authGroup.POST("/login", authHandler.Login)
		}
		//保护接口 需要jwt
		if authMiddleware != nil {
			userGroup := apiV1.Group("/users")
			userGroup.Use(authMiddleware) //这里使用鉴权中间件
			{
				userGroup.GET("/me", authHandler.Me)
			}
			taskGroup := apiV1.Group("/tasks")
			taskGroup.Use(authMiddleware)
			{
				taskGroup.POST("", taskHandler.Create)
				taskGroup.POST("", taskHandler.Create)
				taskGroup.GET("", taskHandler.List)
				taskGroup.GET("/:id", taskHandler.Get)
				taskGroup.POST("/:id/enable", taskHandler.Enable)
				taskGroup.POST("/:id/disable", taskHandler.Disable)
			}
		}
	}

	return router
}
