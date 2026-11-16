package model

import (
	"time"

	"gorm.io/datatypes"
)

type TaskAttemptStatus string

const (
	TaskAttemptStatusRunning  TaskAttemptStatus = "RUNNING"
	TaskAttemptStatusSuccess  TaskAttemptStatus = "SUCCESS"
	TaskAttemptStatusFailed   TaskAttemptStatus = "FAILED"
	TaskAttemptStatusTimeout  TaskAttemptStatus = "TIMEOUT"
	TaskAttemptStatusCanceled TaskAttemptStatus = "CANCELED"
)

type TaskAttempt struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	TaskInstanceID uint64 `gorm:"not null;index;uniqueIndex:idx_attempt_instance_no,priority:1" json:"task_instance_id"`

	AttemptNo int `gorm:"not null;uniqueIndex:idx_attempt_instance_no,priority:2" json:"attempt_no"`

	WorkerID string `gorm:"type:varchar(128);not null" json:"worker_id"`
	//将来 Worker 上报结果时使用的凭证。即使旧 Worker 在超时后才上报结果，只要租约已经失效，它就不能覆盖新 Worker 的执行状态。
	LeaseToken string `gorm:"type:varchar(128);not null" json:"-"`

	Status TaskAttemptStatus `gorm:"type:varchar(16);not null;index" json:"status"`

	StartedAt     *time.Time `json:"started_at"`
	HeartbeatAt   *time.Time `json:"heartbeat_at"`
	LeaseExpireAt *time.Time `json:"lease_expire_at"`
	FinishedAt    *time.Time `json:"finished_at"`

	ErrorCode    string `gorm:"type:varchar(64);not null" json:"error_code"`
	ErrorMessage string `gorm:"type:text;not null" json:"error_message"`

	Result datatypes.JSON `gorm:"type:json" json:"result"`

	CreatedAt time.Time `gorm:"not null" json:"created_at"`
}

func (TaskAttempt) TableName() string {
	return "task_attempts"
}
