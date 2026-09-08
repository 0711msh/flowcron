package repository

import (
	"Flowcron/internal/model"
	"context"
	"fmt"

	"gorm.io/gorm"
)

type TaskRepository struct {
	db *gorm.DB
}

func NewTaskRepository(db *gorm.DB) *TaskRepository {
	return &TaskRepository{
		db: db,
	}
}

func (r *TaskRepository) Create(ctx context.Context, task *model.TaskDefinition) error {
	if err := r.db.WithContext(ctx).Create(task).Error; err != nil {
		return fmt.Errorf("创建任务定义失败: %w", err)
	}
	return nil
}

func (r *TaskRepository) FindByIDAndUserID(ctx context.Context, taskID uint64, userID uint64) (*model.TaskDefinition, error) {
	var task model.TaskDefinition
	if err := r.db.WithContext(ctx).Where("id=? AND user_id=?", taskID, userID).First(&task).Error; err != nil {
		return nil, fmt.Errorf("查询任务定义失败: %w", err)
	}
	return &task, nil
}

func (r *TaskRepository) FindByUserID(ctx context.Context, userID uint64, offset int,
	limit int) ([]*model.TaskDefinition, int64, error) {
	var tasks []*model.TaskDefinition
	var total int64
	query := r.db.WithContext(ctx).Model(&model.TaskDefinition{}).Where("user_id = ?", userID)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("查询任务定义总数失败: %w", err)
	}
	if err := query.Order("created_at DESC,id DESC").Offset(offset).Limit(limit).Find(&tasks).Error; err != nil {
		return nil, 0, fmt.Errorf("查询任务定义失败: %w", err)
	}
	return tasks, total, nil
}
