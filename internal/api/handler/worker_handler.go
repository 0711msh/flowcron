package handler

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/pkg/response"
	"Flowcron/internal/service"
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

//注册Worker的service接口=========================================

type WorkerRegistrationService interface {
	Register(
		ctx context.Context,
		input *service.RegisterWorkerInput,
	) (*model.Worker, error)
	Heartbeat(
		ctx context.Context,
		workerID string,
	) (*model.Worker, error)
	Acquire(
		ctx context.Context,
		input *service.AcquireTaskInput,
	) (*service.AcquireTaskOutput, error)

	ReportSuccess(ctx context.Context, input *service.ReportSuccessInput) error
	ReportFailure(
		ctx context.Context,
		input *service.ReportFailureInput,
	) error
	ReportCanceled(
		ctx context.Context,
		input *service.ReportCanceledInput,
	) error
	//更新租约
	RenewAttempt(
		ctx context.Context,
		input *service.RenewAttemptInput,
	) (*model.TaskAttempt, bool, error)
}

// handler结构与构造=================================================
type WorkerHandler struct {
	service WorkerRegistrationService
	logger  *zap.Logger
}

func NewWorkerHandler(
	service WorkerRegistrationService,
	logger *zap.Logger,
) *WorkerHandler {
	return &WorkerHandler{
		service: service,
		logger:  logger,
	}
}

// 请求结构====================================================
type RegisterWorkerRequest struct {
	WorkerID           string            `json:"worker_id"`
	Hostname           string            `json:"hostname"`
	IP                 string            `json:"ip"`
	Labels             map[string]string `json:"labels"`
	SupportedTaskTypes []model.TaskType  `json:"supported_task_types"`
	MaxConcurrency     int               `json:"max_concurrency"`
	Version            string            `json:"version"`
}

type HeartbeatWorkerRequest struct {
	WorkerID string `json:"worker_id"`
}

type AcquireWorkerRequest struct {
	WorkerID string `json:"worker_id"`
}

type ReportSuccessRequest struct {
	WorkerID   string          `json:"worker_id"`
	InstanceID uint64          `json:"instance_id"`
	LeaseToken string          `json:"lease_token"`
	Summary    string          `json:"summary"`
	Result     json.RawMessage `json:"result"`
}

type ReportRequest struct {
	// report统一请求
	WorkerID     string                  `json:"worker_id"`
	InstanceID   uint64                  `json:"instance_id"`
	LeaseToken   string                  `json:"lease_token"`
	Status       model.TaskAttemptStatus `json:"status"`
	Summary      string                  `json:"summary"`
	Result       json.RawMessage         `json:"result"`
	ErrorCode    string                  `json:"error_code"`
	ErrorMessage string                  `json:"error_message"`
}

type RenewAttemptRequest struct {
	//租约更新请求
	WorkerID   string `json:"worker_id"`
	InstanceID uint64 `json:"instance_id"`
	LeaseToken string `json:"lease_token"`
}

// Handler方法======================================================
func (h *WorkerHandler) Register(c *gin.Context) {
	var request RegisterWorkerRequest

	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("请求json格式不正确"))
		return
	}
	worker, err := h.service.Register(
		c.Request.Context(),
		&service.RegisterWorkerInput{
			WorkerID:           request.WorkerID,
			Hostname:           request.Hostname,
			IP:                 request.IP,
			Labels:             request.Labels,
			SupportedTaskTypes: request.SupportedTaskTypes,
			MaxConcurrency:     request.MaxConcurrency,
			Version:            request.Version,
		},
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, worker)

}

func (h *WorkerHandler) Heartbeat(c *gin.Context) {
	var request HeartbeatWorkerRequest

	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("请求 JSON 格式不正确"),
		)
		return
	}

	worker, err := h.service.Heartbeat(
		c.Request.Context(),
		request.WorkerID,
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}

	response.Success(c, http.StatusOK, worker)
}

// worker领取任务
func (h *WorkerHandler) Acquire(c *gin.Context) {
	var request AcquireWorkerRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger,
			apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}

	output, err := h.service.Acquire(
		c.Request.Context(),
		&service.AcquireTaskInput{WorkerID: request.WorkerID},
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, output)
}

// worker上报任务完成
func (h *WorkerHandler) ReportSuccess(c *gin.Context) {
	attemptID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || attemptID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("attemptID格式不正确"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512*1024)
	var request ReportSuccessRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}
	err = h.service.ReportSuccess(c.Request.Context(), &service.ReportSuccessInput{
		WorkerID: request.WorkerID, InstanceID: request.InstanceID,
		AttemptID: attemptID, LeaseToken: request.LeaseToken,
		Summary: request.Summary, Result: request.Result,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, gin.H{"accepted": true})

}

// 统一的report
func (h *WorkerHandler) Report(c *gin.Context) {
	attemptID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || attemptID == 0 {
		response.Error(c, h.logger,
			apperror.InvalidParams("Attempt ID 无效"))
		return
	}

	c.Request.Body = http.MaxBytesReader(
		c.Writer, c.Request.Body, 512*1024,
	)

	var request ReportRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger,
			apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}

	var serviceErr error

	switch request.Status {
	case model.TaskAttemptStatusSuccess:
		serviceErr = h.service.ReportSuccess(
			c.Request.Context(),
			&service.ReportSuccessInput{
				WorkerID:   request.WorkerID,
				InstanceID: request.InstanceID,
				AttemptID:  attemptID,
				LeaseToken: request.LeaseToken,
				Summary:    request.Summary,
				Result:     request.Result,
			},
		)

	case model.TaskAttemptStatusFailed,
		model.TaskAttemptStatusTimeout:
		serviceErr = h.service.ReportFailure(
			c.Request.Context(),
			&service.ReportFailureInput{
				WorkerID:     request.WorkerID,
				InstanceID:   request.InstanceID,
				AttemptID:    attemptID,
				LeaseToken:   request.LeaseToken,
				Status:       request.Status,
				ErrorCode:    request.ErrorCode,
				ErrorMessage: request.ErrorMessage,
			},
		)
	case model.TaskAttemptStatusCanceled:
		serviceErr = h.service.ReportCanceled(
			c.Request.Context(),
			&service.ReportCanceledInput{
				WorkerID:   request.WorkerID,
				InstanceID: request.InstanceID,
				AttemptID:  attemptID,
				LeaseToken: request.LeaseToken,
				Status:     request.Status,
			},
		)

	default:
		response.Error(c, h.logger,
			apperror.InvalidParams(
				"status 必须是 SUCCESS、FAILED、TIMEOUT 或 CANCELED",
			))
		return
	}

	if serviceErr != nil {
		response.Error(c, h.logger, serviceErr)
		return
	}

	response.Success(
		c, http.StatusOK, gin.H{"accepted": true},
	)
}

func (h *WorkerHandler) RenewAttempt(c *gin.Context) {
	attemptID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || attemptID == 0 {
		response.Error(c, h.logger,
			apperror.InvalidParams("Attempt ID 必须是大于 0 的整数"))
		return
	}

	var request RenewAttemptRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger,
			apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}

	attempt, iscanceled, err := h.service.RenewAttempt(
		c.Request.Context(),
		&service.RenewAttemptInput{
			WorkerID:   request.WorkerID,
			InstanceID: request.InstanceID,
			AttemptID:  attemptID,
			LeaseToken: request.LeaseToken,
		},
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}

	response.Success(c, http.StatusOK, gin.H{
		"attempt_id":       attempt.ID,
		"heartbeat_at":     attempt.HeartbeatAt,
		"lease_expire_at":  attempt.LeaseExpireAt,
		"cancel_requested": iscanceled,
	})
}
