package workerclient

import (
	"encoding/json"
	"errors"
	"time"

	"Flowcron/internal/model"
)

type RegisterRequest struct {
	WorkerID           string            `json:"worker_id"`
	Hostname           string            `json:"hostname"`
	IP                 string            `json:"ip"`
	Labels             map[string]string `json:"labels"`
	SupportedTaskTypes []model.TaskType  `json:"supported_task_types"`
	MaxConcurrency     int               `json:"max_concurrency"`
	Version            string            `json:"version"`
}

type WorkerInfo struct {
	WorkerID       string             `json:"worker_id"`
	MaxConcurrency int                `json:"max_concurrency"`
	Status         model.WorkerStatus `json:"status"`
}

type AcquireRequest struct {
	WorkerID string `json:"worker_id"`
}

type AcquireItem struct {
	//server分配给worker的任务清单
	//server完成任务领取后 交给worker的一次具体执行信息
	InstanceID     uint64          `json:"instance_id"`
	AttemptID      uint64          `json:"attempt_id"`
	AttemptNo      int             `json:"attempt_no"`
	TaskType       model.TaskType  `json:"task_type"`
	Payload        json.RawMessage `json:"payload"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	LeaseToken     string          `json:"lease_token"`
}

type AcquireResponse struct {
	Items []AcquireItem `json:"items"`
}

type ReportRequest struct {
	WorkerID     string                  `json:"worker_id"`
	InstanceID   uint64                  `json:"instance_id"`
	LeaseToken   string                  `json:"lease_token"`
	Status       model.TaskAttemptStatus `json:"status"`
	Summary      string                  `json:"summary,omitempty"`
	Result       json.RawMessage         `json:"result,omitempty"`
	ErrorCode    string                  `json:"error_code,omitempty"`
	ErrorMessage string                  `json:"error_message,omitempty"`
}

type RenewAttemptRequest struct {
	//attempt续租输入
	WorkerID   string `json:"worker_id"`
	InstanceID uint64 `json:"instance_id"`
	LeaseToken string `json:"lease_token"`
}

type RenewAttemptResponse struct {
	//attempt续租返回结果
	AttemptID       uint64     `json:"attempt_id"`
	HeartbeatAt     *time.Time `json:"heartbeat_at"`
	LeaseExpireAt   *time.Time `json:"lease_expire_at"`
	CancelRequested bool       `json:"cancel_requested"`
}

// report返回错误
var ErrCanceledByServer = errors.New("task cancellation requested by server")
