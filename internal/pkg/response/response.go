package response

import (
	"Flowcron/internal/pkg/apperror"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type Body struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func Success(c *gin.Context, httpStatus int, data any) {
	c.JSON(httpStatus, Body{
		Code:    0,
		Message: "success",
		Data:    data,
	})
}

func Error(c *gin.Context, logger *zap.Logger, err error) {
	var appErr *apperror.AppError
	if errors.As(err, &appErr) {
		if appErr.HTTPStatus >= http.StatusInternalServerError {
			logger.Error(
				"请求处理失败",
				zap.Error(err),
				zap.String("method", c.Request.Method),
				zap.String("path", c.Request.URL.Path),
			)
		}
		c.JSON(appErr.HTTPStatus, Body{
			Code:    appErr.Code,
			Message: appErr.Message,
		})
		return
	}
	logger.Error(
		"发生未处理错误",
		zap.Error(err),
		zap.String("method", c.Request.Method),
		zap.String("path", c.Request.URL.Path),
	)
	c.JSON(http.StatusInternalServerError, Body{
		Code:    apperror.CodeInternalError,
		Message: "服务内部错误",
	})
}
