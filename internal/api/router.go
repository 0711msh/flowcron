package api

import (
	"Flowcron/internal/api/handler"
	"Flowcron/internal/api/middleware"
	"Flowcron/internal/ratelimit"
	"context"

	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type DatabasePinger interface {
	PingContext(ctx context.Context) error
}

func NewRouter(logger *zap.Logger, dbPinger DatabasePinger, authHandler *handler.AuthHandler, authMiddleware gin.HandlerFunc, taskHandler *handler.TaskHandler, workerHandler *handler.WorkerHandler, workflowHandler *handler.WorkflowHandler, ratelimiter *ratelimit.Limiter) *gin.Engine {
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
		authGroup.Use(middleware.Ratelimit(ratelimiter, "auth", nil, logger))
		{
			authGroup.POST("/register", authHandler.Register)
			authGroup.POST("/login", authHandler.Login)
		}
		internalV1 := router.Group("/internal/v1")
		if workerHandler != nil {
			internalV1.POST("/workers/register", workerHandler.Register)
			internalV1.POST(
				"/workers/heartbeat",
				workerHandler.Heartbeat,
			)
			internalV1.POST("/workers/acquire", workerHandler.Acquire)
			//worker结束上报字段 成功和失败都用这个 只不过请求结构不同
			internalV1.POST(
				"/workers/attempts/:id/report",
				workerHandler.Report,
			)
			internalV1.POST(
				"/workers/attempts/:id/heartbeat",
				workerHandler.RenewAttempt,
			)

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
				taskGroup.GET("", taskHandler.List)
				taskGroup.GET("/:id", taskHandler.Get)
				taskGroup.DELETE("/:id", taskHandler.Delete)
				taskGroup.POST("/:id/enable", taskHandler.Enable)
				taskGroup.POST("/:id/disable", taskHandler.Disable)
				taskGroup.POST("/:id/run", taskHandler.Run)
			}
			instanceGroup := apiV1.Group("/task-instances")
			instanceGroup.Use(authMiddleware)
			{
				instanceGroup.GET("", taskHandler.ListInstances)
				instanceGroup.GET("/:id", taskHandler.GetInstance)
				instanceGroup.POST("/:id/cancel", taskHandler.CancelInstance)
				instanceGroup.GET(
					"/:id/attempts",
					taskHandler.ListInstanceAttempts,
				)
			}
			workflowGroup := apiV1.Group("/workflows")
			workflowGroup.Use(authMiddleware)
			{
				workflowGroup.POST("", workflowHandler.CreateDefinition)
				workflowGroup.GET("", workflowHandler.ListDefinitions)
				workflowGroup.GET("/:workflow_id", workflowHandler.GetDefinition)
				workflowGroup.DELETE("/:workflow_id", workflowHandler.DeleteDefinition)
				workflowGroup.POST("/:workflow_id/versions", workflowHandler.CreateVersion)
				workflowGroup.GET("/:workflow_id/versions", workflowHandler.ListVersions)
				workflowGroup.GET("/:workflow_id/versions/:version_id", workflowHandler.GetVersionGraph)
				workflowGroup.DELETE("/:workflow_id/versions/:version_id", workflowHandler.DeleteVersion)
				workflowGroup.POST("/:workflow_id/versions/:version_id/publish", workflowHandler.PublishVersion)
				workflowGroup.POST("/:workflow_id/versions/:version_id/run", workflowHandler.RunVersion)
				workflowGroup.PUT("/:workflow_id/versions/:version_id/draft", workflowHandler.SaveDraftVersion)

			}
		}
	}

	return router
}
