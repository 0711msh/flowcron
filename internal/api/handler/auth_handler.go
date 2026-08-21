package handler

import (
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/pkg/response"
	"Flowcron/internal/service"
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type UserRegisterService interface {
	Register(
		ctx context.Context,
		input service.RegisterInput,
	) (*service.RegisterOutput, error)
}

type AuthHandler struct {
	userService UserRegisterService
	logger      *zap.Logger
}

func NewAuthHandler(
	userService UserRegisterService,
	logger *zap.Logger,
) *AuthHandler {
	return &AuthHandler{
		userService: userService,
		logger:      logger,
	}
}

type RegisterRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *AuthHandler) Register(c *gin.Context) {
	var request RegisterRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("请求 JSON 格式不正确"),
		)
		return
	}
	result, err := h.userService.Register(
		c.Request.Context(),
		service.RegisterInput{
			Username: request.Username,
			Password: request.Password,
		},
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(
		c,
		http.StatusCreated,
		result,
	)
}
