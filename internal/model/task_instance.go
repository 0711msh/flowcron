package model

import (
	"time"

	"gorm.io/datatypes"
)

type TriggerType string

const (
	TriggerTypeManual    TriggerType = "MANUAL"
	TriggerTypeScheduled TriggerType = "SCHEDULED"
	// TriggerTypeWorkflow 表示任务实例由工作流节点推进产生。
	TriggerTypeWorkflow TriggerType = "WORKFLOW"
)

type TaskInstanceStatus string

const (
	TaskInstanceStatusPending  TaskInstanceStatus = "PENDING"
	TaskInstanceStatusRunning  TaskInstanceStatus = "RUNNING"
	TaskInstanceStatusSuccess  TaskInstanceStatus = "SUCCESS"
	TaskInstanceStatusFailed   TaskInstanceStatus = "FAILED"
	TaskInstanceStatusTimeout  TaskInstanceStatus = "TIMEOUT"
	TaskInstanceStatusCanceled TaskInstanceStatus = "CANCELED"
)

type TaskInstance struct {
	ID               uint64 `gorm:"primaryKey;autoIncrement" json:"id"`
	TaskDefinitionID uint64 `gorm:"not null;index;" json:"task_definition_id"`
	// TaskDefinitionName 是查询运行记录时通过关联查询得到的只读名称。
	// 它不存储在 task_instances 表中，任务定义被删除后仍可用于展示历史记录。
	TaskDefinitionName string `gorm:"column:task_definition_name;->" json:"task_definition_name"`
	UserID             uint64 `gorm:"not null;index" json:"user_id"`
	// 创建实例时保存任务定义当时的版本。
	// 当前阶段还没有真正的 version 字段，因此先使用 1。
	DefinitionVersion int                `gorm:"not null;default:1" json:"definition_version"`
	TriggerType       TriggerType        `gorm:"type:varchar(16);not null;" json:"trigger_type"`
	ScheduledAt       *time.Time         ` json:"scheduled_at"`
	Status            TaskInstanceStatus `gorm:"type:varchar(16);not null;index" json:"status"`

	TimeoutSeconds       int        `gorm:"not null" json:"timeout_seconds"`
	MaxRetry             int        `gorm:"not null" json:"max_retry"`
	RetryIntervalSeconds int        `gorm:"not null;default:10" json:"retry_interval_seconds"`
	NextAttemptAt        *time.Time `gorm:"index" json:"next_attempt_at"`

	TaskType        TaskType       `gorm:"type:varchar(16);not null;" json:"task_type"`
	PayloadSnapshot datatypes.JSON `gorm:"type:json;not null" json:"payload_snapshot"`

	ResultSummary     string     `gorm:"type:text;not null;" json:"result_summary"`
	CreatedAt         time.Time  `gorm:"not null" json:"created_at"`
	StartedAt         *time.Time `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at"`
	CancelRequestedAt *time.Time `json:"cancel_requested_at"`
	ScheduleKey       *string    `gorm:"type:varchar(128);uniqueIndex" json:"-"`
}

func (TaskInstance) TableName() string {
	return "task_instances"
}
