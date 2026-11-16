package model

import (
	"time"

	"gorm.io/datatypes"
)

// WorkflowNodeInstanceStatus 表示一次工作流运行中某个节点的状态。
type WorkflowNodeInstanceStatus string

const (
	// WorkflowNodeInstanceStatusWaiting 表示仍有前置节点没有成功完成。
	WorkflowNodeInstanceStatusWaiting WorkflowNodeInstanceStatus = "WAITING"
	// WorkflowNodeInstanceStatusReady 表示依赖已经满足，可以创建执行任务。
	WorkflowNodeInstanceStatusReady WorkflowNodeInstanceStatus = "READY"
	// WorkflowNodeInstanceStatusRunning 表示已经关联 TaskInstance，正在执行。
	WorkflowNodeInstanceStatusRunning WorkflowNodeInstanceStatus = "RUNNING"
	// WorkflowNodeInstanceStatusSuccess 表示节点对应的 TaskInstance 最终成功。
	WorkflowNodeInstanceStatusSuccess WorkflowNodeInstanceStatus = "SUCCESS"
	// WorkflowNodeInstanceStatusFailed 表示节点最终失败，通常会使工作流失败。
	WorkflowNodeInstanceStatusFailed WorkflowNodeInstanceStatus = "FAILED"
	// WorkflowNodeInstanceStatusCanceled 表示节点被取消，通常会使工作流取消。
	WorkflowNodeInstanceStatusCanceled WorkflowNodeInstanceStatus = "CANCELED"
	// WorkflowNodeInstanceStatusSkipped 节点被跳过
	WorkflowNodeInstanceStatusSkipped WorkflowNodeInstanceStatus = "SKIPPED"
)

// WorkflowNodeInstance 表示一次 WorkflowInstance 中某个节点的运行状态。
//
// 它负责工作流层面的依赖推进；真正的 Worker 执行仍然通过 TaskInstance 完成。
type WorkflowNodeInstance struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	WorkflowInstanceID uint64 `gorm:"not null;index;uniqueIndex:idx_workflow_node_instance_instance_node,priority:1" json:"workflow_instance_id"`
	WorkflowNodeID     uint64 `gorm:"not null;index;uniqueIndex:idx_workflow_node_instance_instance_node,priority:2" json:"workflow_node_id"`
	NodeKey            string `gorm:"type:varchar(128);not null" json:"node_key"`

	Status        WorkflowNodeInstanceStatus `gorm:"type:varchar(16);not null;index" json:"status"`
	Output        datatypes.JSON             `gorm:"type:json" json:"output"`
	SelectedPorts datatypes.JSON             `gorm:"type:json" json:"selected_ports"`

	// TaskInstanceID 在节点从 READY 进入 RUNNING、创建执行任务后才有值。
	TaskInstanceID *uint64 `gorm:"index" json:"task_instance_id"`

	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	ErrorMessage string     `gorm:"type:text;not null" json:"error_message"`

	CreatedAt time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

func (WorkflowNodeInstance) TableName() string {
	return "workflow_node_instances"
}
