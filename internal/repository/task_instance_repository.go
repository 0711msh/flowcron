package repository

import (
	"Flowcron/internal/model"
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TaskInstanceRepository struct {
	db *gorm.DB
}

func NewTaskInstanceRepository(db *gorm.DB) *TaskInstanceRepository {
	return &TaskInstanceRepository{db: db}
}

func (r *TaskInstanceRepository) Create(ctx context.Context, instance *model.TaskInstance) error {
	if err := r.db.WithContext(ctx).Create(instance).Error; err != nil {
		return fmt.Errorf("创建任务实例失败: %w", err)
	}
	return nil
}

func (r *TaskInstanceRepository) FindByIDAndUserID(ctx context.Context, instanceID uint64, userID uint64) (*model.TaskInstance, error) {
	var instance model.TaskInstance
	if err := r.db.WithContext(ctx).
		Model(&model.TaskInstance{}).
		Select("task_instances.*, task_definitions.name AS task_definition_name").
		Joins("LEFT JOIN task_definitions ON task_definitions.id = task_instances.task_definition_id").
		Where("task_instances.id = ? AND task_instances.user_id = ?", instanceID, userID).
		First(&instance).Error; err != nil {
		return nil, fmt.Errorf("查询任务实例失败: %w", err)
	}
	return &instance, nil
}

func (r *TaskInstanceRepository) FindByUserID(ctx context.Context, userID uint64, offset int, limit int) ([]*model.TaskInstance, int64, error) {
	var instances []*model.TaskInstance
	var total int64

	query := r.db.WithContext(ctx).
		Model(&model.TaskInstance{}).
		Select("task_instances.*, task_definitions.name AS task_definition_name").
		Joins("LEFT JOIN task_definitions ON task_definitions.id = task_instances.task_definition_id").
		Where("task_instances.user_id = ?", userID)

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("查询任务实例总数失败: %w", err)
	}

	if err := query.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&instances).Error; err != nil {
		return nil, 0, fmt.Errorf("查询任务实例失败: %w", err)
	}
	return instances, total, nil
}

func (r *TaskInstanceRepository) CancelPending(ctx context.Context, instanceID uint64, userID uint64, finishedAt time.Time) (bool, error) {
	updated := false

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先锁定任务，确认它仍然属于当前用户且还没有被 Worker 领取。
		var instance model.TaskInstance
		result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"id = ? AND user_id = ? AND status = ?",
				instanceID,
				userID,
				model.TaskInstanceStatusPending,
			).
			First(&instance)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if result.Error != nil {
			return fmt.Errorf("查询待取消任务实例失败: %w", result.Error)
		}

		// 工作流启动时已经创建了节点实例；普通任务查不到这条记录。
		var nodeInstance model.WorkflowNodeInstance
		result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"task_instance_id = ? AND status = ?",
				instance.ID,
				model.WorkflowNodeInstanceStatusRunning,
			).
			First(&nodeInstance)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			// 普通任务只需要结束自己的 TaskInstance。
			result = tx.Model(&model.TaskInstance{}).
				Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusPending).
				Updates(map[string]any{
					"status":      model.TaskInstanceStatusCanceled,
					"finished_at": finishedAt,
				})
			if result.Error != nil {
				return fmt.Errorf("取消普通任务实例失败: %w", result.Error)
			}
			updated = result.RowsAffected == 1
			return nil
		}
		if result.Error != nil {
			return fmt.Errorf("查询工作流节点实例失败: %w", result.Error)
		}

		// 锁定本次工作流运行，后续节点和任务的取消都在同一事务中完成。
		var workflowInstance model.WorkflowInstance
		result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", nodeInstance.WorkflowInstanceID).
			First(&workflowInstance)
		if result.Error != nil {
			return fmt.Errorf("查询工作流实例失败: %w", result.Error)
		}

		// 先结束当前尚未领取的任务和节点。
		result = tx.Model(&model.TaskInstance{}).
			Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusPending).
			Updates(map[string]any{
				"status":          model.TaskInstanceStatusCanceled,
				"finished_at":     finishedAt,
				"next_attempt_at": nil,
			})
		if result.Error != nil {
			return fmt.Errorf("取消工作流任务实例失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return nil
		}

		result = tx.Model(&model.WorkflowNodeInstance{}).
			Where(
				"id = ? AND status = ?",
				nodeInstance.ID,
				model.WorkflowNodeInstanceStatusRunning,
			).
			Updates(map[string]any{
				"status":      model.WorkflowNodeInstanceStatusCanceled,
				"finished_at": finishedAt,
				"updated_at":  finishedAt,
			})
		if result.Error != nil {
			return fmt.Errorf("取消当前工作流节点失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("当前工作流节点状态已发生变化")
		}

		// 工作流本身进入取消终态，后续不再创建新节点任务。
		result = tx.Model(&model.WorkflowInstance{}).
			Where(
				"id = ? AND status = ?",
				workflowInstance.ID,
				model.WorkflowInstanceStatusRunning,
			).
			Updates(map[string]any{
				"status":      model.WorkflowInstanceStatusCanceled,
				"finished_at": finishedAt,
			})
		if result.Error != nil {
			return fmt.Errorf("取消工作流实例失败: %w", result.Error)
		}

		// 处理同一工作流中的其他节点。
		var otherNodeInstances []model.WorkflowNodeInstance
		result = tx.Where(
			"workflow_instance_id = ? AND id <> ? AND status IN ?",
			workflowInstance.ID,
			nodeInstance.ID,
			[]model.WorkflowNodeInstanceStatus{
				model.WorkflowNodeInstanceStatusWaiting,
				model.WorkflowNodeInstanceStatusRunning,
			},
		).Find(&otherNodeInstances)
		if result.Error != nil {
			return fmt.Errorf("查询工作流其他节点失败: %w", result.Error)
		}

		for _, otherNode := range otherNodeInstances {
			if otherNode.TaskInstanceID == nil {
				// 尚未生成任务的 WAITING 节点直接取消。
				result = tx.Model(&model.WorkflowNodeInstance{}).
					Where("id = ? AND status = ?", otherNode.ID, model.WorkflowNodeInstanceStatusWaiting).
					Updates(map[string]any{
						"status":      model.WorkflowNodeInstanceStatusCanceled,
						"finished_at": finishedAt,
						"updated_at":  finishedAt,
					})
				if result.Error != nil {
					return fmt.Errorf("取消等待中的工作流节点失败: %w", result.Error)
				}
				continue
			}

			var otherTask model.TaskInstance
			result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ?", *otherNode.TaskInstanceID).
				First(&otherTask)
			if result.Error != nil {
				return fmt.Errorf("查询工作流其他任务失败: %w", result.Error)
			}

			switch otherTask.Status {
			case model.TaskInstanceStatusPending:
				result = tx.Model(&model.TaskInstance{}).
					Where("id = ? AND status = ?", otherTask.ID, model.TaskInstanceStatusPending).
					Updates(map[string]any{
						"status":          model.TaskInstanceStatusCanceled,
						"finished_at":     finishedAt,
						"next_attempt_at": nil,
					})
				if result.Error != nil {
					return fmt.Errorf("取消工作流其他待领取任务失败: %w", result.Error)
				}
				if result.RowsAffected == 1 {
					result = tx.Model(&model.WorkflowNodeInstance{}).
						Where("id = ? AND status = ?", otherNode.ID, model.WorkflowNodeInstanceStatusRunning).
						Updates(map[string]any{
							"status":      model.WorkflowNodeInstanceStatusCanceled,
							"finished_at": finishedAt,
							"updated_at":  finishedAt,
						})
					if result.Error != nil {
						return fmt.Errorf("取消工作流其他节点失败: %w", result.Error)
					}
				}
			case model.TaskInstanceStatusRunning:
				// 已被 Worker 领取，只写取消请求，等待续租和取消 Report。
				result = tx.Model(&model.TaskInstance{}).
					Where("id = ? AND status = ? AND cancel_requested_at IS NULL", otherTask.ID, model.TaskInstanceStatusRunning).
					Updates(map[string]any{"cancel_requested_at": finishedAt})
				if result.Error != nil {
					return fmt.Errorf("发送工作流其他任务取消请求失败: %w", result.Error)
				}
			}
		}

		updated = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("取消任务实例失败: %w", err)
	}

	return updated, nil
}

// running中的instance如果要取消，先记录一个取消时间 后面由worker进行cancel report之后取消
func (r *TaskInstanceRepository) CancelRunning(ctx context.Context, instanceID uint64, userID uint64, now time.Time) (bool, error) {
	result := r.db.WithContext(ctx).Model(&model.TaskInstance{}).Where("status = ? and id = ? and user_id = ?", model.TaskInstanceStatusRunning, instanceID, userID).Updates(map[string]any{"cancel_requested_at": now})
	if err := result.Error; err != nil {
		return false, fmt.Errorf("取消任务实例失败: %w", result.Error)
	}
	return result.RowsAffected == 1, nil
}
