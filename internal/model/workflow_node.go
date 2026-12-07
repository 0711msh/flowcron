package model

import (
	"time"

	"gorm.io/datatypes"
)

type WorkflowNodeType string

const (
	WorkflowNodeTypeTask     WorkflowNodeType = "TASK"
	WorkflowNodeTypeBranch   WorkflowNodeType = "BRANCH" //ifelse分支
	WorkflowNodeTypeLoop     WorkflowNodeType = "LOOP"
	WorkflowNodeTypeParallel WorkflowNodeType = "PARALLEL"
)

// WorkflowNode 是某个 WorkflowVersion 中的一个节点定义。
//
// 节点保存 TaskDefinition 的执行配置快照。这样 TaskDefinition 后续被修改时，
// 已发布的工作流版本仍然按照发布时的配置执行。
type WorkflowNode struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	WorkflowVersionID uint64 `gorm:"not null;index;uniqueIndex:idx_workflow_node_version_key,priority:1" json:"workflow_version_id"`

	// NodeKey 是版本内部稳定的业务标识，例如 fetch_orders、send_email。
	NodeKey string `gorm:"type:varchar(128);not null;uniqueIndex:idx_workflow_node_version_key,priority:2" json:"node_key"`
	Name    string `gorm:"type:varchar(128);not null" json:"name"`

	NodeType WorkflowNodeType `gorm:"type:varchar(16);not null;default:'TASK'" json:"node_type"`
	Config   datatypes.JSON   `gorm:"type:json" json:"config"` // 任务配置

	// OutputSchema 是任务被加入工作流版本时冻结的输出结构快照。
	// 编辑器据此生成 node_key.output.xxx 变量选择项。
	OutputSchema datatypes.JSON `gorm:"type:json" json:"output_schema"`

	// TaskDefinitionID 用于追溯该节点最初引用的任务定义。
	TaskDefinitionID uint64 `gorm:"index" json:"task_definition_id"`

	// 下面字段是发布时复制的执行配置快照，工作流节点运行时使用这些字段。
	TaskTypeSnapshot     TaskType       `gorm:"type:varchar(16)" json:"task_type_snapshot"`
	PayloadSnapshot      datatypes.JSON `gorm:"type:json" json:"payload_snapshot"`
	TimeoutSeconds       int            `json:"timeout_seconds"`
	MaxRetry             int            `json:"max_retry"`
	RetryIntervalSeconds int            `json:"retry_interval_seconds"`

	CreatedAt time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

func (WorkflowNode) TableName() string {
	return "workflow_nodes"
}
