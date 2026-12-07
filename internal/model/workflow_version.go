package model

import (
	"time"

	"gorm.io/gorm"
)

// WorkflowVersionStatus 表示工作流版本所处的生命周期阶段。
type WorkflowVersionStatus string

const (
	// WorkflowVersionStatusDraft 表示版本仍可编辑，不能直接启动。
	WorkflowVersionStatusDraft WorkflowVersionStatus = "DRAFT"
	// WorkflowVersionStatusPublished 表示版本已经通过 DAG 校验并可被启动。
	WorkflowVersionStatusPublished WorkflowVersionStatus = "PUBLISHED"
	// WorkflowVersionStatusArchived 表示版本保留历史记录，但不再接受新的运行。
	WorkflowVersionStatusArchived WorkflowVersionStatus = "ARCHIVED"
)

// WorkflowVersion 表示工作流的一份具体且不可变的配置版本。
//
// 发布后节点和边不应再修改；用户修改流程时应创建新的 Version。
type WorkflowVersion struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	WorkflowDefinitionID uint64 `gorm:"not null;index;uniqueIndex:idx_workflow_version_definition_no,priority:1" json:"workflow_definition_id"`
	// VersionNo 是同一个工作流定义内递增的版本号。
	VersionNo int `gorm:"not null;uniqueIndex:idx_workflow_version_definition_no,priority:2" json:"version_no"`

	Status      WorkflowVersionStatus `gorm:"type:varchar(16);not null;index" json:"status"`
	PublishedAt *time.Time            `json:"published_at"`
	CreatedAt   time.Time             `gorm:"not null" json:"created_at"`
	UpdatedAt   time.Time             `gorm:"not null" json:"updated_at"`

	// DeletedAt 用于逻辑删除，GORM 默认查询会自动排除已删除的版本。
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

func (WorkflowVersion) TableName() string {
	return "workflow_versions"
}
