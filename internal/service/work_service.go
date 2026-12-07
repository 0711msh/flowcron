package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/repository"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"go.uber.org/zap"
)

type WorkerPresenceStore interface {
	RefreshOnline(ctx context.Context, workerID string, ttl time.Duration) error
}

type WorkerRepository interface {
	Register(ctx context.Context, worker *model.Worker) error
	FindWorkerByID(ctx context.Context, workerID string) (*model.Worker, error)
	Heartbeat(ctx context.Context, workerID string, heartbeatAt time.Time) (bool, error)
	MarkOfflineBefore(ctx context.Context, cutoff time.Time) (int64, error)
	Acquire(
		ctx context.Context,
		workerID string,
		limit int,
		now time.Time,
		heartbeatCutoff time.Time,
	) ([]*repository.AcquireTaskResult, error)
	CompleteSuccess(ctx context.Context, input *repository.CompleteSuccessInput) error
	CompleteFailure(ctx context.Context, input *repository.CompleteFailureInput) error
	CompleteCanceled(ctx context.Context, input *repository.CompleteCanceled) error
	RenewAttempt(
		ctx context.Context,
		input *repository.RenewAttemptInput,
	) (*model.TaskAttempt, bool, error)
}

type WorkerService struct {
	workerRepository WorkerRepository
	heartbeatTimeout time.Duration
	presenceStore    WorkerPresenceStore
	logger           *zap.Logger
}

func NewWorkerService(
	repository WorkerRepository,
	heartbeatTimeout time.Duration,
	presenceStore WorkerPresenceStore,
	logger *zap.Logger,
) *WorkerService {
	return &WorkerService{
		workerRepository: repository,
		heartbeatTimeout: heartbeatTimeout,
		presenceStore:    presenceStore,
		logger:           logger,
	}
}

func (s *WorkerService) refreshPresence(ctx context.Context, workerID string) {
	if s.presenceStore == nil {
		return
	}
	// 给缓存留出一点网络抖动余量，在线 Key 不应早于 MySQL 的离线判定窗口消失。
	presenceTTL := s.heartbeatTimeout + 5*time.Second
	cacheCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if err := s.presenceStore.RefreshOnline(cacheCtx, workerID, presenceTTL); err != nil {
		if s.logger != nil {
			s.logger.Warn(
				"刷新 Worker 在线缓存失败，继续以 MySQL 心跳状态为准",
				zap.String("worker_id", workerID),
				zap.Error(err),
			)
		}
	}
}

// 输入输出==========================================================================================
type RegisterWorkerInput struct {
	WorkerID           string
	Hostname           string
	IP                 string
	Labels             map[string]string
	SupportedTaskTypes []model.TaskType
	MaxConcurrency     int
	Version            string
}

type AcquireTaskInput struct {
	WorkerID string
}

type AcquireTaskOutput struct {
	Items []*AcquireTaskItem `json:"items"`
}

type AcquireTaskItem struct {
	InstanceID     uint64          `json:"instance_id"`
	AttemptID      uint64          `json:"attempt_id"`
	AttemptNo      int             `json:"attempt_no"`
	TaskType       model.TaskType  `json:"task_type"`
	Payload        json.RawMessage `json:"payload"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	LeaseToken     string          `json:"lease_token"`
}

type ReportSuccessInput struct {
	WorkerID   string
	InstanceID uint64
	AttemptID  uint64
	LeaseToken string
	Summary    string
	Result     json.RawMessage
}

type ReportFailureInput struct {
	WorkerID     string
	InstanceID   uint64
	AttemptID    uint64
	LeaseToken   string
	Status       model.TaskAttemptStatus
	ErrorCode    string
	ErrorMessage string
}

type ReportCanceledInput struct {
	WorkerID   string
	InstanceID uint64
	AttemptID  uint64
	LeaseToken string
	Status     model.TaskAttemptStatus
}

type RenewAttemptInput struct {
	//worker续租输入
	WorkerID   string
	InstanceID uint64
	AttemptID  uint64
	LeaseToken string
}

// 注册worker==================================================================================
func (s *WorkerService) Register(
	ctx context.Context,
	input *RegisterWorkerInput,
) (*model.Worker, error) {

	// 0. 输入不能为空
	if input == nil {
		return nil, apperror.InvalidParams("输入为空")
	}

	// 1. TrimSpace，并检查不能为空
	workerID := strings.TrimSpace(input.WorkerID)
	hostname := strings.TrimSpace(input.Hostname)
	ip := strings.TrimSpace(input.IP)
	version := strings.TrimSpace(input.Version)

	if workerID == "" {
		return nil, apperror.InvalidParams("Worker ID 不能为空")
	}

	if hostname == "" {
		return nil, apperror.InvalidParams("Hostname 不能为空")
	}

	if ip == "" {
		return nil, apperror.InvalidParams("IP 不能为空")
	}

	if version == "" {
		return nil, apperror.InvalidParams("Version 不能为空")
	}

	// 2. 检查 IP 是否有效
	if net.ParseIP(ip) == nil {
		return nil, apperror.InvalidParams("IP 地址无效")
	}

	// 3. 检查最大并发数
	if input.MaxConcurrency < 1 || input.MaxConcurrency > 1000 {
		return nil, apperror.InvalidParams("最大并发数必须在 1 到 1000 之间")
	}

	// 4. 检查支持的任务类型
	for _, taskType := range input.SupportedTaskTypes {
		switch taskType {
		case model.TaskTypeHTTP, model.TaskTypeBuiltin, model.TaskTypeAgent:
			// 合法
		default:
			return nil, apperror.InvalidParams("存在不支持的任务类型")
		}
	}
	//json归一化
	label := input.Labels
	if label == nil {
		label = map[string]string{}
	}
	supportTaskTypes := input.SupportedTaskTypes
	if supportTaskTypes == nil {
		supportTaskTypes = []model.TaskType{}
	}
	// 5. JSON 编码
	labelsJSON, err := json.Marshal(label)
	if err != nil {
		return nil, apperror.InvalidParams("Labels 编码失败")
	}

	supportedTaskTypesJSON, err := json.Marshal(supportTaskTypes)
	if err != nil {
		return nil, apperror.InvalidParams("支持的任务类型编码失败")
	}
	now := time.Now().UTC()

	// DTO -> Model
	worker := &model.Worker{
		WorkerID:           workerID,
		Hostname:           hostname,
		IP:                 ip,
		Labels:             labelsJSON,
		SupportedTaskTypes: supportedTaskTypesJSON,
		MaxConcurrency:     input.MaxConcurrency,
		Status:             model.WorkerStatusOnline,
		Version:            version,
		StartedAt:          now,
		LastHeartbeatAt:    now,
	}

	// 持久化
	if err := s.workerRepository.Register(ctx, worker); err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("注册 Worker 失败: %w", err),
		)
	}
	s.refreshPresence(ctx, workerID)

	return worker, nil
}

// =================================================================================================
// 心跳===========================================================================
func (s *WorkerService) Heartbeat(
	ctx context.Context,
	workerID string,
) (*model.Worker, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return nil, apperror.InvalidParams("workerid为空")
	}
	now := time.Now().UTC()
	result, err := s.workerRepository.Heartbeat(ctx, workerID, now)
	if err != nil {
		return nil, apperror.Internal(err)
	}
	if !result {
		return nil, apperror.InvalidParams(
			"Worker 不存在或当前状态不允许心跳",
		)
	}
	s.refreshPresence(ctx, workerID)
	worker, err := s.workerRepository.FindWorkerByID(ctx, workerID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("worker不存在"))
	}
	return worker, nil

}

// offline====================================================================
func (s *WorkerService) MarkOffline(
	ctx context.Context,
	timeout time.Duration,
) (int64, error) {
	if timeout <= 0 {
		return 0, apperror.InvalidParams(
			"Worker 心跳超时时间必须大于 0",
		)
	}
	cutoff := time.Now().UTC().Add(-timeout)

	count, err := s.workerRepository.MarkOfflineBefore(
		ctx,
		cutoff,
	)
	if err != nil {
		return 0, apperror.Internal(
			fmt.Errorf("扫描离线 Worker 失败: %w", err),
		)
	}

	return count, nil

}

// acquire====================================================================
func (s *WorkerService) Acquire(
	ctx context.Context,
	input *AcquireTaskInput,
) (*AcquireTaskOutput, error) {
	if input == nil {
		return nil, apperror.InvalidParams("输入为空")
	}
	workerID := strings.TrimSpace(input.WorkerID)
	if workerID == "" || len(workerID) > 128 {
		return nil, apperror.InvalidParams("Worker ID 长度必须为 1 到 128 字节")
	}

	now := time.Now().UTC()
	heartbeatCutoff := now.Add(-s.heartbeatTimeout)
	results, err := s.workerRepository.Acquire(
		ctx, workerID, 1, now, heartbeatCutoff,
	)

	if err != nil {
		switch {
		case errors.Is(err, repository.ErrWorkerNotFound):
			return nil, apperror.InvalidParams("Worker 不存在，请先注册")
		case errors.Is(err, repository.ErrWorkerUnavailable):
			return nil, apperror.InvalidParams("Worker 当前状态不允许领取任务")
		default:
			return nil, apperror.Internal(err)
		}
	}

	output := &AcquireTaskOutput{
		Items: make([]*AcquireTaskItem, 0, len(results)),
	}
	for _, result := range results {
		if result == nil || result.Instance == nil || result.Attempt == nil {
			return nil, apperror.Internal(fmt.Errorf("领取结果缺少实例或 Attempt"))
		}
		output.Items = append(output.Items, &AcquireTaskItem{
			InstanceID:     result.Instance.ID,
			AttemptID:      result.Attempt.ID,
			AttemptNo:      result.Attempt.AttemptNo,
			TaskType:       result.Instance.TaskType,
			Payload:        json.RawMessage(result.Instance.PayloadSnapshot),
			TimeoutSeconds: result.Instance.TimeoutSeconds,
			LeaseToken:     result.Attempt.LeaseToken,
		})
	}
	return output, nil
}

// worker上报成功
func (s *WorkerService) ReportSuccess(ctx context.Context, input *ReportSuccessInput) error {
	//输入校验
	if input == nil {
		return apperror.InvalidParams("上报输入不能为空")
	}

	workerID := strings.TrimSpace(input.WorkerID)
	token := strings.TrimSpace(input.LeaseToken)
	if workerID == "" || len(workerID) > 128 ||
		input.InstanceID == 0 || input.AttemptID == 0 || token == "" {
		return apperror.InvalidParams("上报标识或租约凭证无效")
	}
	if len(input.Summary) > 4096 {
		return apperror.InvalidParams("结果摘要不能超过 4096 字节")
	}
	if len(input.Result) == 0 || len(input.Result) > 64*1024 ||
		!json.Valid(input.Result) {
		return apperror.InvalidParams("执行结果必须是合法 JSON 且不超过 64 KiB")
	}

	//调用仓库方法
	err := s.workerRepository.CompleteSuccess(ctx, &repository.CompleteSuccessInput{
		WorkerID:   workerID,
		InstanceID: input.InstanceID,
		AttemptID:  input.AttemptID,
		LeaseToken: token,
		Summary:    input.Summary,
		Result:     input.Result,
	})
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrAttemptReportRejected):
			return apperror.InvalidParams("上报归属或租约凭证无效")
		case errors.Is(err, repository.ErrAttemptStateConflict):
			return apperror.TaskStateConflict("执行尝试当前状态不允许成功上报")
		default:
			return apperror.Internal(fmt.Errorf("成功上报失败: %w", err))
		}
	}
	return nil

}

// worker失败上报
func (s *WorkerService) ReportFailure(
	ctx context.Context,
	input *ReportFailureInput,
) error {
	//判断输入
	if input == nil {
		return apperror.InvalidParams("失败上报输入不能为空")
	}
	workerID := strings.TrimSpace(input.WorkerID)
	token := strings.TrimSpace(input.LeaseToken)
	if workerID == "" || len(workerID) > 128 ||
		input.InstanceID == 0 || input.AttemptID == 0 || token == "" {
		return apperror.InvalidParams("失败上报标识或租约凭证无效")
	}
	if input.Status != model.TaskAttemptStatusFailed &&
		input.Status != model.TaskAttemptStatusTimeout {
		return apperror.InvalidParams("失败上报状态必须是 FAILED 或 TIMEOUT")
	}
	input.ErrorCode = strings.TrimSpace(input.ErrorCode)
	if input.ErrorCode == "" || len(input.ErrorCode) > 64 {
		return apperror.InvalidParams("失败错误码必须为 1 到 64 字节")
	}
	if len(input.ErrorMessage) > 4096 {
		return apperror.InvalidParams("失败错误信息不能超过 4096 字节")
	}
	//调用仓库方法
	err := s.workerRepository.CompleteFailure(ctx, &repository.CompleteFailureInput{
		WorkerID: workerID, InstanceID: input.InstanceID, AttemptID: input.AttemptID,
		LeaseToken: token, Status: input.Status,
		ErrorCode: input.ErrorCode, ErrorMessage: input.ErrorMessage,
	})
	//判断错误类型
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrAttemptReportRejected):
			return apperror.InvalidParams("上报归属或租约凭证无效")
		case errors.Is(err, repository.ErrAttemptStateConflict):
			return apperror.TaskStateConflict("执行尝试当前状态不允许失败上报")
		default:
			return apperror.Internal(fmt.Errorf("失败上报失败: %w", err))
		}
	}
	return nil
}

// worker上报取消结果
func (s *WorkerService) ReportCanceled(
	ctx context.Context,
	input *ReportCanceledInput,
) error {
	if input == nil {
		return apperror.InvalidParams("取消上报输入不能为空")
	}

	workerID := strings.TrimSpace(input.WorkerID)
	token := strings.TrimSpace(input.LeaseToken)
	if workerID == "" || len(workerID) > 128 ||
		input.InstanceID == 0 || input.AttemptID == 0 || token == "" {
		return apperror.InvalidParams("取消上报标识或租约凭证无效")
	}
	if input.Status != model.TaskAttemptStatusCanceled {
		return apperror.InvalidParams("取消上报状态必须是 CANCELED")
	}

	err := s.workerRepository.CompleteCanceled(
		ctx,
		&repository.CompleteCanceled{
			WorkerID:   workerID,
			InstanceID: input.InstanceID,
			AttemptID:  input.AttemptID,
			LeaseToken: token,
			Status:     input.Status,
		},
	)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrAttemptReportRejected):
			return apperror.InvalidParams("取消上报归属或租约凭证无效")
		case errors.Is(err, repository.ErrAttemptStateConflict):
			return apperror.TaskStateConflict("执行尝试当前状态不允许取消上报")
		default:
			return apperror.Internal(fmt.Errorf("取消上报失败: %w", err))
		}
	}

	return nil
}

// worker续租
func (s *WorkerService) RenewAttempt(ctx context.Context, input *RenewAttemptInput) (*model.TaskAttempt, bool, error) {
	if input == nil ||
		strings.TrimSpace(input.WorkerID) == "" ||
		input.InstanceID == 0 ||
		input.AttemptID == 0 ||
		strings.TrimSpace(input.LeaseToken) == "" {
		return nil, false, apperror.InvalidParams("续租标识或租约凭证无效")
	}

	attempt, iscanceled, err := s.workerRepository.RenewAttempt(ctx, &repository.RenewAttemptInput{
		WorkerID: input.WorkerID, InstanceID: input.InstanceID,
		AttemptID: input.AttemptID, LeaseToken: input.LeaseToken,
	})
	if err != nil {
		if errors.Is(err, repository.ErrAttemptLeaseRejected) {
			return nil, false, apperror.TaskStateConflict("Attempt 租约无效或已经过期")
		}
		return nil, false, apperror.Internal(fmt.Errorf("Attempt 续租失败: %w", err))
	}
	return attempt, iscanceled, nil
}
