package repository

import (
	"Flowcron/internal/model"
	"context"
	"fmt"

	"gorm.io/gorm"
)

type nodeRepository struct {
	db *gorm.DB
}

func NewNodeRepository(db *gorm.DB) *nodeRepository {
	return &nodeRepository{
		db: db,
	}
}

// 创建
func (r *nodeRepository) CreateNode(ctx context.Context, node *model.WorkflowNode) (*model.WorkflowNode, error) {
	//防御性判断

	//执行
	err := r.db.WithContext(ctx).Create(node).Error

	if err != nil {
		return nil, fmt.Errorf("创建node失败%w", err)
	}

	return node, nil

}

func (r *nodeRepository) FindNodeByWorkflowVersionIDAndNodeKey(ctx context.Context, workflowVersionID uint64, nodeKey string) (*model.WorkflowNode, error) {
	//根据version id和node key查询node
	var node model.WorkflowNode
	err := r.db.WithContext(ctx).Where("workflow_version_id = ? and node_key = ?", workflowVersionID, nodeKey).First(&node).Error
	if err != nil {
		return nil, fmt.Errorf("查询node失败: %w", err)
	}
	return &node, nil
}

func (r *nodeRepository) FindNodesByVersionID(ctx context.Context, workflowVersionID uint64) ([]*model.WorkflowNode, error) {
	//根据version id查询node
	var nodes []*model.WorkflowNode
	err := r.db.WithContext(ctx).Where("workflow_version_id = ?", workflowVersionID).Find(&nodes).Error
	if err != nil {
		return nil, fmt.Errorf("查询node失败: %w", err)
	}
	return nodes, nil
}
