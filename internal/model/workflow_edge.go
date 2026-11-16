package model

import (
	"time"
)

// WorkflowEdge 表示同一版本中两个节点之间的有向依赖关系。
//
// FromNodeKey → ToNodeKey 表示 ToNodeKey 必须等待 FromNodeKey 满足条件后才可推进。
type WorkflowEdge struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	WorkflowVersionID uint64 `gorm:"not null;index;uniqueIndex:idx_workflow_edge_version_from_to,priority:1" json:"workflow_version_id"`
	FromNodeKey       string `gorm:"type:varchar(128);not null;uniqueIndex:idx_workflow_edge_version_from_to,priority:2" json:"from_node_key"`
	ToNodeKey         string `gorm:"type:varchar(128);not null;uniqueIndex:idx_workflow_edge_version_from_to,priority:3" json:"to_node_key"`
	// Port 表示分支出口，例如 TRUE、FALSE、ELSE。
	// 普通任务节点的边可以为空。
	FromPort string `gorm:"type:varchar(64);not null;default:''" json:"from_port"`

	// 同一个条件节点有多条出口时，用于确定判断顺序。
	SortOrder int `gorm:"not null;default:0" json:"sort_order"`

	CreatedAt time.Time `gorm:"not null" json:"created_at"`
}

func (WorkflowEdge) TableName() string {
	return "workflow_edges"
}
