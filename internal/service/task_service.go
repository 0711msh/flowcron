package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	defaultTaskPageSize = 20
	maxTaskPageSize     = 100
)

type ListTaskInput struct {
	UserID   uint64
	Page     int
	PageSize int
}

type RunTaskInput struct {
	UserID uint64
	TaskID uint64
}

type ListTasksOutput struct {
	Items    []*model.TaskDefinition `json:"items"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
	Total    int64                   `json:"total"`
}

type ListTaskInstancesInput struct {
	UserID   uint64
	Page     int
	PageSize int
}

type ListTaskInstancesOutput struct {
	Items    []*model.TaskInstance `json:"items"`
	Page     int                   `json:"page"`
	PageSize int                   `json:"page_size"`
	Total    int64                 `json:"total"`
}

type TaskRepository interface {
	Create(ctx context.Context, task *model.TaskDefinition) error
	Delete(ctx context.Context, userID uint64, taskID uint64) (bool, error)
	FindByIDAndUserID(ctx context.Context, taskID uint64, userID uint64) (*model.TaskDefinition, error)
	FindByUserID(ctx context.Context, userID uint64, offset int, limit int) ([]*model.TaskDefinition, int64, error)
	UpdateStatus(ctx context.Context, userID uint64, taskID uint64, expectedStatus model.TaskDefinitionStatus, targetStatus model.TaskDefinitionStatus, nextRunTime *time.Time) (updated bool, err error)
}

func (s *TaskService) Delete(ctx context.Context, userID uint64, taskID uint64) error {
	if userID == 0 {
		return apperror.Unauthorized()
	}
	if taskID == 0 {
		return apperror.InvalidParams("任务 ID 不正确")
	}

	task, err := s.repository.FindByIDAndUserID(ctx, taskID, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperror.TaskNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询待删除任务失败: %w", err))
	}
	if task.Status != model.TaskDefinitionStatusDisabled {
		return apperror.TaskStateConflict("请先停用任务，再删除任务定义")
	}

	deleted, err := s.repository.Delete(ctx, userID, taskID)
	if err != nil {
		return apperror.Internal(fmt.Errorf("删除任务定义失败: %w", err))
	}
	if !deleted {
		return apperror.TaskStateConflict("任务状态已经发生变化，请刷新后重试")
	}
	return nil
}

type TaskInstanceRepository interface {
	Create(ctx context.Context, instance *model.TaskInstance) error
	CancelPending(ctx context.Context, instanceID uint64, userID uint64, finishedAt time.Time) (bool, error)
	FindByUserID(ctx context.Context, userID uint64, offset int, limit int) ([]*model.TaskInstance, int64, error)
	FindByIDAndUserID(ctx context.Context, instanceID uint64, userID uint64) (*model.TaskInstance, error)
	CancelRunning(ctx context.Context, instanceID uint64, userID uint64, now time.Time) (bool, error)
}

type TaskAttemptRepository interface {
	FindByInstanceID(
		ctx context.Context,
		instanceID uint64,
	) ([]*model.TaskAttempt, error)
}

type TaskService struct {
	repository         TaskRepository
	instanceRepository TaskInstanceRepository
	attemptRepository  TaskAttemptRepository
	cronParser         cron.Parser
}

func NewTaskService(
	repository TaskRepository,
	instanceRepository TaskInstanceRepository,
	attemptRepository TaskAttemptRepository,
) *TaskService {
	return &TaskService{
		repository:         repository,
		instanceRepository: instanceRepository,
		attemptRepository:  attemptRepository,
		cronParser: cron.NewParser(
			cron.Minute | cron.Hour | cron.Dom |
				cron.Month | cron.Dow,
		),
	}
}

type CreateTaskInput struct {
	UserID               uint64
	Name                 string
	Description          string
	TaskType             model.TaskType
	ScheduleType         model.ScheduleType
	CronExpr             string
	ExecuteTime          *time.Time
	Payload              json.RawMessage
	TimeoutSeconds       int
	MaxRetry             int
	RetryIntervalSeconds int
}

func (s *TaskService) Create(
	ctx context.Context,
	input CreateTaskInput,
) (*model.TaskDefinition, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	input.CronExpr = strings.TrimSpace(input.CronExpr)
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if len(input.Name) < 1 || len(input.Name) > 128 {
		return nil, apperror.InvalidParams("任务名称长度必须为 1 到 128 个字符")
	}
	if len(input.Description) > 512 {
		return nil, apperror.InvalidParams("任务描述不能超过 512 个字符")
	}
	if input.TimeoutSeconds < 1 || input.TimeoutSeconds > 3600 {
		return nil, apperror.InvalidParams("超时时间必须在 1 到 3600 秒之间")
	}
	if input.MaxRetry < 0 || input.MaxRetry > 10 {
		return nil, apperror.InvalidParams("最大重试次数必须在 0 到 10 之间")
	}
	if input.RetryIntervalSeconds < 1 || input.RetryIntervalSeconds > 86400 {
		return nil, apperror.InvalidParams("重试间隔必须在 1 到 86400 秒之间")
	}
	if err := s.validateSchedule(input); err != nil {
		return nil, err
	}
	if err := validatePayload(input.TaskType, input.Payload); err != nil {
		return nil, err
	}
	if input.ExecuteTime != nil {
		executeTimeUTC := input.ExecuteTime.UTC()
		input.ExecuteTime = &executeTimeUTC
	}
	task := &model.TaskDefinition{
		UserID:               input.UserID,
		Name:                 input.Name,
		Description:          input.Description,
		TaskType:             input.TaskType,
		ScheduleType:         input.ScheduleType,
		CronExpr:             input.CronExpr,
		ExecuteTime:          input.ExecuteTime,
		Payload:              datatypes.JSON(input.Payload),
		TimeoutSeconds:       input.TimeoutSeconds,
		MaxRetry:             input.MaxRetry,
		RetryIntervalSeconds: input.RetryIntervalSeconds,
		Status:               model.TaskDefinitionStatusDisabled,
	}
	//这里主要是让前端指导返回的格式，可以给用户选择
	switch input.TaskType {
	case model.TaskTypeBuiltin:
		outputSchema, err := buildBuiltinOutputSchema(input.Payload)
		if err != nil {
			return nil, err
		}
		task.OutputSchema = outputSchema
	case model.TaskTypeAgent:
		task.OutputSchema = buildAgentOutputSchema()
	}
	if err := s.repository.Create(ctx, task); err != nil {
		return nil, apperror.Internal(fmt.Errorf("保存任务失败: %w", err))
	}
	return task, nil
}

// buildBuiltinOutputSchema 返回 BUILTIN 执行器的稳定输出结构。
// 这里保存的是 JSON Schema 风格的字段定义，供工作流编辑器展示变量，
// 不代表某一次执行的真实输出值。
func buildBuiltinOutputSchema(raw json.RawMessage) (datatypes.JSON, error) {
	var payload builtinPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, apperror.InvalidParams("BUILTIN payload 格式不正确")
	}

	var schema map[string]any
	switch payload.Action {
	case "echo":
		schema = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"message": map[string]any{"type": "string"},
			},
		}
	case "sleep":
		schema = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"slept_seconds": map[string]any{"type": "number"},
			},
		}
	case "fail":
		// fail 不会产生成功结果，保留空对象 Schema 便于结构统一。
		schema = map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}
	default:
		return nil, apperror.InvalidParams("BUILTIN action 不支持输出结构生成")
	}

	encoded, err := json.Marshal(schema)
	if err != nil {
		return nil, fmt.Errorf("编码 BUILTIN 输出结构失败: %w", err)
	}
	return datatypes.JSON(encoded), nil
}

func (s *TaskService) List(ctx context.Context, input ListTaskInput) (*ListTasksOutput, error) {
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.Page == 0 {
		input.Page = 1
	}
	if input.PageSize == 0 {
		input.PageSize = defaultTaskPageSize
	}
	if input.Page < 1 {
		return nil, apperror.InvalidParams("page 必须大于 0")
	}
	if input.PageSize < 1 || input.PageSize > maxTaskPageSize {
		return nil, apperror.InvalidParams(
			"page_size 必须在 1 到 100 之间",
		)
	}
	offset := (input.Page - 1) * input.PageSize
	tasks, total, err := s.repository.FindByUserID(ctx, input.UserID, offset, input.PageSize)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询任务列表失败: %w", err))
	}
	if tasks == nil {
		tasks = make([]*model.TaskDefinition, 0)
	}
	return &ListTasksOutput{
		Items:    tasks,
		Page:     input.Page,
		PageSize: input.PageSize,
		Total:    total,
	}, nil
}

func (s *TaskService) GET(ctx context.Context, taskID uint64, userID uint64) (*model.TaskDefinition, error) {
	if userID == 0 {
		return nil, apperror.Unauthorized()
	}
	if taskID == 0 {
		return nil, apperror.InvalidParams("任务 ID 不正确")
	}
	task, err := s.repository.FindByIDAndUserID(
		ctx,
		taskID,
		userID,
	)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskNotFound()
		}
		return nil, apperror.Internal(
			fmt.Errorf("查询任务详情失败: %w", err),
		)
	}
	return task, nil
}

func (s *TaskService) validateSchedule(input CreateTaskInput) error {
	switch input.ScheduleType {
	case model.ScheduleTypeCron:
		if input.CronExpr == "" {
			return apperror.InvalidParams("CRON 任务必须填写 cron_expr")
		}
		if _, err := s.cronParser.Parse(input.CronExpr); err != nil {
			return apperror.InvalidParams("cron_expr 格式不正确")
		}
		if input.ExecuteTime != nil {
			return apperror.InvalidParams("CRON 任务不能填写 execute_time")
		}
	case model.ScheduleTypeOnce:
		if input.ExecuteTime == nil {
			return apperror.InvalidParams("ONCE 任务必须填写 execute_time")
		}
		if !input.ExecuteTime.After(time.Now()) {
			return apperror.InvalidParams("execute_time 必须晚于当前时间")
		}
		if input.CronExpr != "" {
			return apperror.InvalidParams("ONCE 任务不能填写 cron_expr")
		}
	default:
		return apperror.InvalidParams("schedule_type 只支持 ONCE 或 CRON")
	}
	return nil
}

type httpPayload struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
}
type builtinPayload struct {
	Action  string `json:"action"`
	Message string `json:"message,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
}

func validatePayload(taskType model.TaskType, raw json.RawMessage) error {
	if len(raw) == 0 || !json.Valid(raw) {
		return apperror.InvalidParams("payload 必须是合法 JSON")
	}
	switch taskType {
	case model.TaskTypeAgent:
		return validateAgentPayload(raw)
	case model.TaskTypeHTTP:
		var payload httpPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return apperror.InvalidParams("HTTP payload 格式不正确")
		}
		payload.Method = strings.ToUpper(strings.TrimSpace(payload.Method))
		if payload.Method == "" {
			payload.Method = http.MethodGet
		}
		allowed := map[string]bool{
			http.MethodGet: true, http.MethodPost: true,
			http.MethodPut: true, http.MethodPatch: true,
			http.MethodDelete: true,
		}
		if !allowed[payload.Method] {
			return apperror.InvalidParams("HTTP method 不受支持")
		}
		parsedURL, err := url.ParseRequestURI(payload.URL)
		if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
			return apperror.InvalidParams("HTTP payload.url 必须是合法的 http/https 地址")
		}
	case model.TaskTypeBuiltin:
		var payload builtinPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return apperror.InvalidParams("BUILTIN payload 格式不正确")
		}
		switch payload.Action {
		case "echo":
			if strings.TrimSpace(payload.Message) == "" {
				return apperror.InvalidParams("echo 任务必须填写 message")
			}
		case "sleep":
			if payload.Seconds < 1 || payload.Seconds > 300 {
				return apperror.InvalidParams("sleep seconds 必须在 1 到 300 之间")
			}
		case "fail":
			if strings.TrimSpace(payload.Message) == "" {
				return apperror.InvalidParams("fail 任务必须填写 message")
			}
		default:
			return apperror.InvalidParams("task_type 只支持 HTTP、BUILTIN 或 AGENT")
		}
	default:
		return apperror.InvalidParams("task_type只支持 echo、sleep")
	}
	return nil
}

func (s *TaskService) Enable(ctx context.Context, userID uint64, taskID uint64) (*model.TaskDefinition, error) {
	if userID == 0 {
		return nil, apperror.Unauthorized()
	}
	if taskID == 0 {
		return nil, apperror.InvalidParams("任务 ID 不正确")
	}
	task, err := s.repository.FindByIDAndUserID(ctx, taskID, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskNotFound()
		}
		return nil, apperror.Internal(
			fmt.Errorf("查询待启用任务失败: %w", err),
		)
	}
	if task.Status == model.TaskDefinitionStatusEnabled {
		return nil, apperror.TaskStateConflict("任务已经启用")
	}
	if task.Status != model.TaskDefinitionStatusDisabled {
		return nil, apperror.TaskStateConflict(
			"任务当前状态不允许启用",
		)
	}
	now := time.Now().UTC()
	nextRuntime, err := s.calculateNextRunTime(task, now)
	if err != nil {
		return nil, err
	}
	updated, err := s.repository.UpdateStatus(ctx, userID, taskID, model.TaskDefinitionStatusDisabled, model.TaskDefinitionStatusEnabled, nextRuntime)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("启用任务失败: %w", err))
	}
	if !updated {
		return nil, apperror.TaskStateConflict("任务状态已被其他操作修改，请刷新后重试")
	}
	task.Status = model.TaskDefinitionStatusEnabled
	task.NextRunTime = nextRuntime
	task.UpdatedAt = time.Now()
	return task, nil

}
func (s *TaskService) Disable(
	ctx context.Context,
	userID uint64,
	taskID uint64,
) (*model.TaskDefinition, error) {
	if userID == 0 {
		return nil, apperror.Unauthorized()
	}
	if taskID == 0 {
		return nil, apperror.InvalidParams("任务 ID 不正确")
	}
	task, err := s.repository.FindByIDAndUserID(
		ctx,
		taskID,
		userID,
	)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskNotFound()
		}
		return nil, apperror.Internal(
			fmt.Errorf("查询待禁用任务失败: %w", err),
		)
	}
	if task.Status == model.TaskDefinitionStatusDisabled {
		return nil, apperror.TaskStateConflict("任务已经禁用")
	}
	if task.Status != model.TaskDefinitionStatusEnabled {
		return nil, apperror.TaskStateConflict(
			"任务当前状态不允许禁用",
		)
	}
	updated, err := s.repository.UpdateStatus(
		ctx,
		userID,
		taskID,
		model.TaskDefinitionStatusEnabled,
		model.TaskDefinitionStatusDisabled,
		nil,
	)
	if err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("禁用任务失败: %w", err),
		)
	}
	if !updated {
		return nil, apperror.TaskStateConflict(
			"任务状态已经发生变化，请刷新后重试",
		)
	}
	task.Status = model.TaskDefinitionStatusDisabled
	task.NextRunTime = nil
	task.UpdatedAt = time.Now()
	return task, nil
}
func (s *TaskService) calculateNextRunTime(task *model.TaskDefinition, now time.Time) (*time.Time, error) {
	switch task.ScheduleType {
	case model.ScheduleTypeCron:
		schedule, err := s.cronParser.Parse(task.CronExpr)
		if err != nil {
			// 正常情况下，任务创建时已经校验过 Cron 表达式。
			// 这里再次处理错误，避免历史脏数据导致异常。
			return &time.Time{}, apperror.TaskStateConflict(
				"任务的 Cron 表达式无效，无法启用",
			)
		}
		nextRunTime := schedule.Next(now)
		if nextRunTime.IsZero() {
			return &time.Time{}, apperror.TaskStateConflict(
				"无法计算任务的下一次运行时间",
			)
		}
		return &nextRunTime, nil
	case model.ScheduleTypeOnce:
		if task.ExecuteTime == nil {
			return &time.Time{}, apperror.TaskStateConflict(
				"一次性任务缺少执行时间，无法启用",
			)
		}
		if !task.ExecuteTime.After(now) {
			return &time.Time{}, apperror.TaskStateConflict(
				"一次性任务的执行时间已经过去，请修改执行时间后再启用",
			)
		}
		return task.ExecuteTime, nil
	default:
		return &time.Time{}, apperror.TaskStateConflict(
			"任务调度类型无效，无法启用",
		)
	}

}

func (s *TaskService) Run(ctx context.Context, input RunTaskInput) (*model.TaskInstance, error) {
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.TaskID == 0 {
		return nil, apperror.InvalidParams("任务 ID 不正确")
	}
	if s.instanceRepository == nil {
		return nil, apperror.Internal(
			errors.New("任务实例仓库未配置"),
		)
	}
	task, err := s.repository.FindByIDAndUserID(ctx, input.TaskID, input.UserID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskNotFound()
		}
		return nil, apperror.Internal(
			fmt.Errorf("查询任务定义失败: %w", err),
		)
	}
	payloadSnapshot := append([]byte(nil), task.Payload...)
	now := time.Now().UTC()

	instance := &model.TaskInstance{
		TaskDefinitionID:     input.TaskID,
		UserID:               input.UserID,
		DefinitionVersion:    1,
		TriggerType:          model.TriggerTypeManual,
		ScheduledAt:          &now,
		Status:               model.TaskInstanceStatusPending,
		TimeoutSeconds:       task.TimeoutSeconds,
		MaxRetry:             task.MaxRetry,
		TaskType:             task.TaskType,
		PayloadSnapshot:      payloadSnapshot,
		RetryIntervalSeconds: task.RetryIntervalSeconds,
	}
	if err := s.instanceRepository.Create(ctx, instance); err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("创建任务实例失败: %w", err),
		)
	}

	return instance, nil
}

func (s *TaskService) ListInstance(ctx context.Context, input *ListTaskInstancesInput) (*ListTaskInstancesOutput, error) {
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}

	if input.Page == 0 {
		input.Page = 1
	}
	if input.PageSize == 0 {
		input.PageSize = defaultTaskPageSize
	}

	if input.Page < 1 {
		return nil, apperror.InvalidParams("page 必须大于 0")
	}
	if input.PageSize < 1 || input.PageSize > maxTaskPageSize {
		return nil, apperror.InvalidParams(
			"page_size 必须在 1 到 100 之间",
		)
	}

	offset := (input.Page - 1) * input.PageSize

	instances, num, err := s.instanceRepository.FindByUserID(ctx, input.UserID, offset, input.PageSize)
	if err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("查询任务实例列表失败: %w", err),
		)
	}
	if instances == nil {
		instances = make([]*model.TaskInstance, 0)
	}
	return &ListTaskInstancesOutput{
		Items:    instances,
		Page:     input.Page,
		PageSize: input.PageSize,
		Total:    num,
	}, nil
}

func (s *TaskService) GetInstance(ctx context.Context, userID uint64, instanceID uint64) (*model.TaskInstance, error) {
	if userID == 0 {
		return nil, apperror.Unauthorized()
	}
	if instanceID == 0 {
		return nil, apperror.InvalidParams("任务实例 ID 不正确")
	}
	instance, err := s.instanceRepository.FindByIDAndUserID(ctx, instanceID, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskInstanceNotFound()
		}

		return nil, apperror.Internal(
			fmt.Errorf("查询任务实例详情失败: %w", err),
		)
	}
	return instance, nil
}

func (s *TaskService) CancelInstance(ctx context.Context, userID uint64, instanceID uint64) (*model.TaskInstance, error) {
	if userID == 0 {
		return nil, apperror.Unauthorized()
	}
	if instanceID == 0 {
		return nil, apperror.InvalidParams("任务实例 ID 不正确")
	}

	instance, err := s.instanceRepository.FindByIDAndUserID(
		ctx,
		instanceID,
		userID,
	)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskInstanceNotFound()
		}

		return nil, apperror.Internal(
			fmt.Errorf("查询任务实例失败: %w", err),
		)
	}
	switch instance.Status {

	case model.TaskInstanceStatusPending:
		{
			now := time.Now().UTC()

			updated, err := s.instanceRepository.CancelPending(
				ctx,
				instanceID,
				userID,
				now,
			)
			if err != nil {
				return nil, apperror.Internal(
					fmt.Errorf("取消任务实例失败: %w", err),
				)
			}

			if !updated {
				return nil, apperror.TaskStateConflict(
					"任务实例状态已经发生变化，请刷新后重试",
				)
			}

			instance.Status = model.TaskInstanceStatusCanceled
			instance.FinishedAt = &now

			return instance, nil
		}
	case model.TaskInstanceStatusRunning:
		{
			//通知租约回复时带上cancel字段：赋值model的CancelRequestedAt字段
			now := time.Now().UTC()
			suc, err := s.instanceRepository.CancelRunning(ctx, instanceID, userID, now)

			if err != nil {
				return nil, fmt.Errorf("取消任务实例失败: %w", err)
			}

			if !suc {
				return nil, apperror.TaskStateConflict(
					"任务实例状态已经发生变化，请刷新后重试",
				)
			}
			instance.CancelRequestedAt = &now
			return instance, nil
		}
	default:
		return nil, apperror.TaskStateConflict(
			"当前状态不允许取消任务实例",
		)
	}

}
func (s *TaskService) ListInstanceAttempts(ctx context.Context, userID uint64, instanceID uint64) ([]*model.TaskAttempt, error) {
	if userID == 0 {
		return nil, apperror.Unauthorized()
	}
	if instanceID == 0 {
		return nil, apperror.InvalidParams(
			"任务实例 ID 不正确",
		)
	}
	_, err := s.instanceRepository.FindByIDAndUserID(ctx, instanceID, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.TaskInstanceNotFound()
		}

		return nil, apperror.Internal(
			fmt.Errorf("查询任务实例失败: %w", err),
		)
	}
	attempts, err := s.attemptRepository.FindByInstanceID(ctx, instanceID)
	if err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("查询任务执行尝试失败: %w", err),
		)
	}
	if attempts == nil {
		attempts = make([]*model.TaskAttempt, 0)
	}

	return attempts, nil

}
