package handler

import (
	"Flowcron/internal/api/middleware"
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/pkg/response"
	"Flowcron/internal/service"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type TaskHandler struct {
	service *service.TaskService
	logger  *zap.Logger
}

func NewTaskHandler(service *service.TaskService, logger *zap.Logger) *TaskHandler {
	return &TaskHandler{service: service, logger: logger}
}

type createTaskRequest struct {
	Name                 string             `json:"name"`
	Description          string             `json:"description"`
	TaskType             model.TaskType     `json:"task_type"`
	ScheduleType         model.ScheduleType `json:"schedule_type"`
	CronExpr             string             `json:"cron_expr"`
	ExecuteTime          *time.Time         `json:"execute_time"`
	Payload              json.RawMessage    `json:"payload"`
	TimeoutSeconds       int                `json:"timeout_seconds"`
	MaxRetry             int                `json:"max_retry"`
	RetryIntervalSeconds int                `json:"retry_interval_seconds"`
}

func (h *TaskHandler) Create(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	var request createTaskRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}
	task, err := h.service.Create(c.Request.Context(), service.CreateTaskInput{
		UserID: identity.UserID, Name: request.Name,
		Description: request.Description, TaskType: request.TaskType,
		ScheduleType: request.ScheduleType, CronExpr: request.CronExpr,
		ExecuteTime: request.ExecuteTime, Payload: request.Payload,
		TimeoutSeconds: request.TimeoutSeconds, MaxRetry: request.MaxRetry,
		RetryIntervalSeconds: request.RetryIntervalSeconds,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusCreated, task)

}

func (h *TaskHandler) List(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	page, err := parseOptionalPositiveInt(c.Query("page"), 1)
	if err != nil {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("page 必须是正整数"),
		)
		return
	}
	pageSize, err := parseOptionalPositiveInt(
		c.Query("page_size"),
		20,
	)
	if err != nil {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("page_size 必须是正整数"),
		)
		return
	}
	result, err := h.service.List(c.Request.Context(), service.ListTaskInput{
		UserID:   identity.UserID,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, result)
}

func (h *TaskHandler) Get(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	taskID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || taskID == 0 {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("任务 ID 不正确"),
		)
		return
	}
	task, err := h.service.GET(c.Request.Context(), taskID, identity.UserID)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, task)
}

func (h *TaskHandler) Delete(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	taskID, err := parseTaskID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	if err := h.service.Delete(c.Request.Context(), identity.UserID, taskID); err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, gin.H{"deleted": true})
}

func (h *TaskHandler) Enable(c *gin.Context) {
	taskID, err := parseTaskID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	task, err := h.service.Enable(c.Request.Context(), identity.UserID, taskID)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, task)
}

func (h *TaskHandler) Disable(c *gin.Context) {
	taskID, err := parseTaskID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	task, err := h.service.Disable(c.Request.Context(), identity.UserID, taskID)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, task)
}

func parseOptionalPositiveInt(
	value string,
	defaultValue int,
) (int, error) {
	if value == "" {
		return defaultValue, nil
	}
	result, err := strconv.Atoi(value)
	if err != nil || result <= 0 {
		return 0, strconv.ErrSyntax
	}
	return result, nil
}

func parseTaskID(c *gin.Context) (uint64, error) {
	taskID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || taskID == 0 {
		return 0, apperror.InvalidParams("任务 ID 不正确")
	}
	return taskID, nil
}

func (h *TaskHandler) Run(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	taskID, err := parseTaskID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	instance, err := h.service.Run(
		c.Request.Context(),
		service.RunTaskInput{
			UserID: identity.UserID,
			TaskID: taskID,
		},
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}

	response.Success(c, http.StatusCreated, instance)
}

func (h *TaskHandler) ListInstances(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	page, err := parseOptionalPositiveInt(c.Query("page"), 1)
	if err != nil {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("page 必须是正整数"),
		)
		return
	}

	pageSize, err := parseOptionalPositiveInt(
		c.Query("page_size"),
		20,
	)
	if err != nil {
		response.Error(
			c,
			h.logger,
			apperror.InvalidParams("page_size 必须是正整数"),
		)
		return
	}
	output, err := h.service.ListInstance(c.Request.Context(), &service.ListTaskInstancesInput{
		UserID:   identity.UserID,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, 200, output)

}

func parseInstanceID(c *gin.Context) (uint64, error) {
	instanceID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || instanceID == 0 {
		return 0, apperror.InvalidParams(
			"任务实例 ID 不正确",
		)
	}
	return instanceID, nil
}
func (h *TaskHandler) GetInstance(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	instanceID, err := parseInstanceID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	output, err := h.service.GetInstance(c.Request.Context(), identity.UserID, instanceID)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, 200, output)
}

func (h *TaskHandler) CancelInstance(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	instanceID, err := parseInstanceID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	output, err := h.service.CancelInstance(c.Request.Context(), identity.UserID, instanceID)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, 200, output)

}

func (h *TaskHandler) ListInstanceAttempts(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}

	instanceID, err := parseInstanceID(c)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}

	attempts, err := h.service.ListInstanceAttempts(
		c.Request.Context(),
		identity.UserID,
		instanceID,
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}

	response.Success(c, http.StatusOK, attempts)
}
