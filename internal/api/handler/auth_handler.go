package handler

import (
	"Flowcron/internal/api/middleware"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/pkg/response"
	"Flowcron/internal/service"
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type UserAuthService interface {
	Register(
		ctx context.Context,
		input service.RegisterInput,
	) (*service.RegisterOutput, error)

	Login(ctx context.Context, input service.LoginInput) (*service.LoginOutput, error)

	GetProFile(ctx context.Context, userID uint64) (*service.UserProfile, error)
}

type AuthHandler struct {
	userService UserAuthService
	logger      *zap.Logger
}

func NewAuthHandler(
	userService UserAuthService,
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

type LoginRequest struct {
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

func (h *AuthHandler) Login(c *gin.Context) {
	var request LoginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("请求格式不正确"))
		return
	}
	result, error := h.userService.Login(c, service.LoginInput{Username: request.Username, Password: request.Password})
	if error != nil {
		response.Error(c, h.logger, error)
		return
	}
	response.Success(c, http.StatusOK, result)
}

func (h *AuthHandler) Me(c *gin.Context) {
	identity, exists := middleware.GetIdentity(c)
	if !exists {
		response.Error(
			c,
			h.logger,
			apperror.Unauthorized(),
		)
		return
	}
	result, err := h.userService.GetProFile(c.Request.Context(), identity.UserID)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(
		c,
		http.StatusOK,
		result,
	)
}
