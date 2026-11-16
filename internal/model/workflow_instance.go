package model

import "time"

// WorkflowInstanceStatus 表示一次工作流运行的整体状态。
type WorkflowInstanceStatus string

const (
	// WorkflowInstanceStatusPending 表示实例已创建，但还没有开始推进根节点。
	WorkflowInstanceStatusPending WorkflowInstanceStatus = "PENDING"
	// WorkflowInstanceStatusRunning 表示至少一个节点正在推进或执行。
	WorkflowInstanceStatusRunning WorkflowInstanceStatus = "RUNNING"
	// WorkflowInstanceStatusSuccess 表示所有节点都成功完成。
	WorkflowInstanceStatusSuccess WorkflowInstanceStatus = "SUCCESS"
	// WorkflowInstanceStatusFailed 表示至少一个节点最终失败，且工作流不再继续。
	WorkflowInstanceStatusFailed WorkflowInstanceStatus = "FAILED"
	// WorkflowInstanceStatusCanceled 表示工作流被用户或系统取消。
	WorkflowInstanceStatusCanceled WorkflowInstanceStatus = "CANCELED"
)

// WorkflowInstance 表示某个 WorkflowVersion 的一次实际运行。
//
// WorkflowDefinition 可以有多个版本，但一次运行必须固定绑定一个版本，
// 避免运行过程中工作流配置发生变化。
type WorkflowInstance struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	WorkflowDefinitionID uint64 `gorm:"not null;index" json:"workflow_definition_id"`
	WorkflowVersionID    uint64 `gorm:"not null;index" json:"workflow_version_id"`
	UserID               uint64 `gorm:"not null;index" json:"user_id"`

	Status WorkflowInstanceStatus `gorm:"type:varchar(16);not null;index" json:"status"`

	CreatedAt  time.Time  `gorm:"not null" json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func (WorkflowInstance) TableName() string {
	return "workflow_instances"
}
