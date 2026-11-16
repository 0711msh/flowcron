package repository

import (
	"Flowcron/internal/model"
	"context"
	"fmt"

	"gorm.io/gorm"
)

type WorkflowDefinitionRepository struct {
	db *gorm.DB
}

// NewWorkflowDefinitionRepository 创建工作流定义 Repository。
func NewWorkflowDefinitionRepository(db *gorm.DB) *WorkflowDefinitionRepository {
	return &WorkflowDefinitionRepository{db: db}
}

func (r *WorkflowDefinitionRepository) CreateDefinition(
	ctx context.Context,
	definition *model.WorkflowDefinition,
) error {
	if definition == nil {
		return fmt.Errorf("创建工作流定义输入不能为空")
	}

	if err := r.db.WithContext(ctx).Create(definition).Error; err != nil {
		return fmt.Errorf("创建工作流定义失败: %w", err)
	}
	return nil
}

func (r *WorkflowDefinitionRepository) FindDefinitionByIDAndUserID(
	ctx context.Context,
	definitionID uint64,
	userID uint64,
) (*model.WorkflowDefinition, error) {
	var definition model.WorkflowDefinition

	err := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ?", definitionID, userID).
		First(&definition).Error
	if err != nil {
		return nil, fmt.Errorf("查询工作流定义失败: %w", err)
	}

	return &definition, nil
}

// FindByUserID 按用户查询工作流定义列表。
func (r *WorkflowDefinitionRepository) FindByUserID(
	ctx context.Context,
	userID uint64,
	offset int,
	limit int,
) ([]*model.WorkflowDefinition, int64, error) {
	var definitions []*model.WorkflowDefinition
	var total int64
	query := r.db.WithContext(ctx).Model(&model.WorkflowDefinition{}).Where("user_id = ?", userID)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("查询工作流定义总数失败: %w", err)
	}
	if err := query.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&definitions).Error; err != nil {
		return nil, 0, fmt.Errorf("查询工作流定义列表失败: %w", err)
	}
	return definitions, total, nil
}
