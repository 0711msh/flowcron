package model

import (
	"time"

	"gorm.io/gorm"
)

// WorkflowDefinitionStatus 表示工作流身份当前是否还可以被使用。
//
// 工作流的具体节点和边属于 WorkflowVersion，不直接放在定义上。
type WorkflowDefinitionStatus string

const (
	// WorkflowDefinitionStatusActive 表示工作流定义可以创建新版本或启动已发布版本。
	WorkflowDefinitionStatusActive WorkflowDefinitionStatus = "ACTIVE"
	// WorkflowDefinitionStatusArchived 表示工作流定义已归档，不再创建新的运行实例。
	WorkflowDefinitionStatusArchived WorkflowDefinitionStatus = "ARCHIVED"
)

// WorkflowDefinition 表示一个长期存在的工作流身份。
//
// 例如“每日销售报表”是一个 Definition；它的 v1、v2 等具体配置由
// WorkflowVersion 保存，一次实际运行则由 WorkflowInstance 表示。
type WorkflowDefinition struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	// UserID 表示工作流归属的用户，用于数据隔离。
	UserID uint64 `gorm:"not null;index:idx_workflow_definition_user_created,priority:1" json:"user_id"`

	Name        string `gorm:"type:varchar(128);not null" json:"name"`
	Description string `gorm:"type:varchar(512);not null" json:"description"`

	Status WorkflowDefinitionStatus `gorm:"type:varchar(16);not null;index" json:"status"`

	CreatedAt time.Time `gorm:"not null;index:idx_workflow_definition_user_created,priority:2" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`

	// DeletedAt 用于逻辑删除，GORM 默认查询会自动排除已删除的工作流。
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

func (WorkflowDefinition) TableName() string {
	return "workflow_definitions"
}
