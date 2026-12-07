package repository

import (
	"Flowcron/internal/model"
	"context"
	"fmt"
	"time"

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

func (r *TaskRepository) UpdateStatus(ctx context.Context, userID uint64, taskID uint64, expectedStatus model.TaskDefinitionStatus, targetStatus model.TaskDefinitionStatus, nextRunTime *time.Time) (updated bool, err error) {
	result := r.db.WithContext(ctx).Model(&model.TaskDefinition{}).Where("id = ? AND user_id = ? AND status = ?",
		taskID,
		userID,
		expectedStatus).Updates(map[string]any{
		"status":        targetStatus,
		"next_run_time": nextRunTime,
		"updated_at":    time.Now().UTC(), // 不用也行
	})
	if result.Error != nil {
		return false, fmt.Errorf("更新失败:%w", result.Error)
	}
	return result.RowsAffected == 1, nil
}

// Delete soft-deletes a task definition only when it is owned by the user and
// has already been disabled. Historical task instances intentionally remain.
func (r *TaskRepository) Delete(ctx context.Context, userID uint64, taskID uint64) (bool, error) {
	result := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ? AND status = ?", taskID, userID, model.TaskDefinitionStatusDisabled).
		Delete(&model.TaskDefinition{})
	if result.Error != nil {
		return false, fmt.Errorf("删除任务定义失败: %w", result.Error)
	}
	return result.RowsAffected == 1, nil
}
