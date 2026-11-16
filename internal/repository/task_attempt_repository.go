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

type TaskAttemptRepository struct {
	db *gorm.DB
}

func NewTaskAttemptRepository(
	db *gorm.DB,
) *TaskAttemptRepository {
	return &TaskAttemptRepository{db: db}
}

func (r *TaskAttemptRepository) FindByInstanceID(
	ctx context.Context,
	instanceID uint64,
) ([]*model.TaskAttempt, error) {
	var attempts []*model.TaskAttempt

	if err := r.db.WithContext(ctx).
		Where("task_instance_id = ?", instanceID).
		Order("attempt_no ASC").
		Find(&attempts).Error; err != nil {
		return nil, fmt.Errorf(
			"查询任务执行尝试失败: %w",
			err,
		)
	}

	return attempts, nil
}

// 查询处于running的过期attempt
func (r *TaskAttemptRepository) FindRunning(ctx context.Context) ([]model.TaskAttempt, error) {
	now := time.Now().UTC()
	var attempts []model.TaskAttempt

	result := r.db.WithContext(ctx).Where("status = ? AND lease_expire_at <= ?",
		model.TaskAttemptStatusRunning,
		now).Find(&attempts)
	if err := result.Error; err != nil {
		return nil, fmt.Errorf("查询attempt失败，%w", err)
	}
	return attempts, nil

}

// 批量处理attempt
func (r *TaskAttemptRepository) RecoveryExpired(
	ctx context.Context,
	candidate model.TaskAttempt,
) error {
	if candidate.ID == 0 ||
		candidate.TaskInstanceID == 0 ||
		candidate.WorkerID == "" {
		return fmt.Errorf("过期 Attempt 候选缺少必要标识")
	}

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 按 Worker → Instance → Attempt 的顺序加锁。
		var worker model.Worker
		err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("worker_id = ?", candidate.WorkerID).
			First(&worker).Error
		if err != nil {
			return fmt.Errorf("锁定 Worker 失败: %w", err)
		}

		var instance model.TaskInstance
		err = tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", candidate.TaskInstanceID).
			First(&instance).Error
		if err != nil {
			return fmt.Errorf("锁定 TaskInstance 失败: %w", err)
		}

		var attempt model.TaskAttempt
		err = tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"id = ? AND task_instance_id = ? AND worker_id = ?",
				candidate.ID,
				candidate.TaskInstanceID,
				candidate.WorkerID,
			).
			First(&attempt).Error
		if err != nil {
			return fmt.Errorf("锁定 TaskAttempt 失败: %w", err)
		}
		//======以上是锁定

		// 可能已经被续租、Report 或另一个 Reaper 处理。
		if attempt.Status != model.TaskAttemptStatusRunning {
			return nil
		}
		if instance.Status != model.TaskInstanceStatusRunning {
			return fmt.Errorf(
				"Attempt %d 仍为 RUNNING，但 Instance 状态为 %s",
				attempt.ID,
				instance.Status,
			)
		}
		if attempt.LeaseExpireAt == nil {
			return fmt.Errorf("Attempt %d 缺少租约截止时间", attempt.ID)
		}

		// 必须在加锁后重新取当前时间，不能沿用候选查询时的时间。
		now := time.Now().UTC()
		if attempt.LeaseExpireAt.After(now) {
			// 候选查询之后已经成功续租，这次不需要恢复。
			return nil
		}
		// 用户已经请求取消，但 Worker 没有正常上报时，Reaper 负责兜底收敛。
		// 取消不是普通失败，不能进入 PENDING，也不能创建下一次 Attempt。
		if instance.CancelRequestedAt != nil {
			result := tx.
				Model(&model.TaskAttempt{}).
				Where(
					"id = ? AND status = ?",
					attempt.ID,
					model.TaskAttemptStatusRunning,
				).
				Updates(map[string]any{
					"status":        model.TaskAttemptStatusCanceled,
					"finished_at":   now,
					"error_code":    "CANCELED_BY_REQUEST",
					"error_message": "任务已收到取消请求，Worker 租约已过期",
				})
			if result.Error != nil {
				return fmt.Errorf("结束取消 Attempt 失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("Attempt %d 状态已变化，无法标记取消", attempt.ID)
			}

			result = tx.
				Model(&model.TaskInstance{}).
				Where(
					"id = ? AND status = ?",
					instance.ID,
					model.TaskInstanceStatusRunning,
				).
				Updates(map[string]any{
					"status":          model.TaskInstanceStatusCanceled,
					"finished_at":     now,
					"next_attempt_at": nil,
				})
			if result.Error != nil {
				return fmt.Errorf("结束取消 TaskInstance 失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("TaskInstance %d 状态已变化，无法标记取消", instance.ID)
			}

			result = tx.
				Model(&model.Worker{}).
				Where(
					"worker_id = ? AND current_running > 0",
					worker.WorkerID,
				).
				Updates(map[string]any{
					"current_running": gorm.Expr("current_running - ?", 1),
					"updated_at":      now,
				})
			if result.Error != nil {
				return fmt.Errorf("释放取消任务 Worker 槽位失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf(
					"Worker %s 的运行计数异常，无法释放取消任务槽位",
					worker.WorkerID,
				)
			}
			// 兜底处理工作流相关状态。
			// 先读取当前任务对应的节点实例；Update 不会把关联字段填充到结构体中。
			var nodeInstance model.WorkflowNodeInstance
			result = tx.WithContext(ctx).
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where(
					"task_instance_id = ? AND status = ?",
					instance.ID,
					model.WorkflowNodeInstanceStatusRunning,
				).
				First(&nodeInstance)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				// 普通过期任务，不属于工作流。
				return nil
			}
			if result.Error != nil {
				return fmt.Errorf("查询过期任务对应的工作流节点失败: %w", result.Error)
			}

			result = tx.Model(&model.WorkflowNodeInstance{}).
				Where(
					"id = ? AND status = ?",
					nodeInstance.ID,
					model.WorkflowNodeInstanceStatusRunning,
				).
				Updates(map[string]any{
					"status":        model.WorkflowNodeInstanceStatusCanceled,
					"finished_at":   now,
					"error_message": "Worker 租约过期，取消请求由 Reaper 兜底处理",
					"updated_at":    now,
				})
			if result.Error != nil {
				return fmt.Errorf("更新当前工作流节点取消状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("当前工作流节点状态已变化，无法兜底取消")
			}

			var workflowInstance model.WorkflowInstance
			result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ?", nodeInstance.WorkflowInstanceID).
				First(&workflowInstance)
			if result.Error != nil {
				return fmt.Errorf("查询工作流实例失败: %w", result.Error)
			}

			// 工作流可能已经被另一个取消报告收敛；此时保持终态即可。
			if workflowInstance.Status == model.WorkflowInstanceStatusRunning {
				result = tx.Model(&model.WorkflowInstance{}).
					Where("id = ? AND status = ?", workflowInstance.ID, model.WorkflowInstanceStatusRunning).
					Updates(map[string]any{
						"status":      model.WorkflowInstanceStatusCanceled,
						"finished_at": now,
					})
				if result.Error != nil {
					return fmt.Errorf("更新工作流取消状态失败: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					return fmt.Errorf("工作流状态已变化，无法兜底取消")
				}
			}

			// 其他节点不能全部直接改成 CANCELED：运行中的节点必须等待自己的 Worker
			// 收到取消请求并上报，否则 Attempt 和 Worker 槽位不会正确收敛。
			var otherNodeInstances []model.WorkflowNodeInstance
			result = tx.WithContext(ctx).
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where(
					"workflow_instance_id = ? AND id <> ? AND status IN ?",
					workflowInstance.ID,
					nodeInstance.ID,
					[]model.WorkflowNodeInstanceStatus{
						model.WorkflowNodeInstanceStatusWaiting,
						model.WorkflowNodeInstanceStatusRunning,
					},
				).
				Find(&otherNodeInstances)
			if result.Error != nil {
				return fmt.Errorf("查询工作流其他节点失败: %w", result.Error)
			}

			for _, otherNode := range otherNodeInstances {
				if otherNode.TaskInstanceID == nil {
					// 没有任务的 WAITING 节点可以直接取消。
					result = tx.Model(&model.WorkflowNodeInstance{}).
						Where("id = ? AND status = ?", otherNode.ID, model.WorkflowNodeInstanceStatusWaiting).
						Updates(map[string]any{
							"status":      model.WorkflowNodeInstanceStatusCanceled,
							"finished_at": now,
							"updated_at":  now,
						})
					if result.Error != nil {
						return fmt.Errorf("取消等待中的工作流节点失败: %w", result.Error)
					}
					continue
				}

				var otherTaskInstance model.TaskInstance
				result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("id = ?", *otherNode.TaskInstanceID).
					First(&otherTaskInstance)
				if errors.Is(result.Error, gorm.ErrRecordNotFound) {
					return fmt.Errorf("找不到工作流节点对应的任务实例: %d", *otherNode.TaskInstanceID)
				}
				if result.Error != nil {
					return fmt.Errorf("查询工作流其他任务失败: %w", result.Error)
				}

				switch otherTaskInstance.Status {
				case model.TaskInstanceStatusPending:
					// 尚未领取的任务可以直接结束，并同步节点。
					result = tx.Model(&model.TaskInstance{}).
						Where("id = ? AND status = ?", otherTaskInstance.ID, model.TaskInstanceStatusPending).
						Updates(map[string]any{
							"status":          model.TaskInstanceStatusCanceled,
							"finished_at":     now,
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
								"finished_at": now,
								"updated_at":  now,
							})
						if result.Error != nil {
							return fmt.Errorf("取消工作流其他节点失败: %w", result.Error)
						}
					}

				case model.TaskInstanceStatusRunning:
					// 正在执行的任务只能发送取消请求，不能绕过 Worker 直接结束。
					result = tx.Model(&model.TaskInstance{}).
						Where(
							"id = ? AND status = ? AND cancel_requested_at IS NULL",
							otherTaskInstance.ID,
							model.TaskInstanceStatusRunning,
						).
						Updates(map[string]any{
							"cancel_requested_at": now,
						})
					if result.Error != nil {
						return fmt.Errorf("发送工作流其他任务取消请求失败: %w", result.Error)
					}
				}
			}

			return nil
		}

		// 结束过期 Attempt。
		result := tx.
			Model(&model.TaskAttempt{}).
			Where(
				"id = ? AND status = ?",
				attempt.ID,
				model.TaskAttemptStatusRunning,
			).
			Updates(map[string]any{
				"status":        model.TaskAttemptStatusFailed,
				"finished_at":   now,
				"error_code":    "LEASE_EXPIRED",
				"error_message": "Attempt lease expired",
			})
		if result.Error != nil {
			return fmt.Errorf("结束过期 Attempt 失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("Attempt %d 状态已变化，无法结束", attempt.ID)
		}

		// 释放这个 Attempt 占用的 Worker 并发槽位。
		result = tx.
			Model(&model.Worker{}).
			Where(
				"worker_id = ? AND current_running > 0",
				worker.WorkerID,
			).
			Updates(map[string]any{
				"current_running": gorm.Expr("current_running - ?", 1),
				"updated_at":      now,
			})
		if result.Error != nil {
			return fmt.Errorf("释放 Worker 槽位失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf(
				"Worker %s 的运行计数异常，无法释放槽位",
				worker.WorkerID,
			)
		}

		// MaxRetry 表示额外允许的重试次数。
		// 例如 MaxRetry=2，AttemptNo=1、2 失败后都还能再试；
		// AttemptNo=3 失败后重试耗尽。
		if attempt.AttemptNo <= instance.MaxRetry {
			result = tx.
				Model(&model.TaskInstance{}).
				Where(
					"id = ? AND status = ?",
					instance.ID,
					model.TaskInstanceStatusRunning,
				).
				Updates(map[string]any{
					"status":          model.TaskInstanceStatusPending,
					"finished_at":     nil,
					"next_attempt_at": now.Add(time.Duration(instance.RetryIntervalSeconds) * time.Second),
				})
		} else {
			result = tx.
				Model(&model.TaskInstance{}).
				Where(
					"id = ? AND status = ?",
					instance.ID,
					model.TaskInstanceStatusRunning,
				).
				Updates(map[string]any{
					"status":          model.TaskInstanceStatusFailed,
					"finished_at":     now,
					"result_summary":  "任务租约过期，重试次数已耗尽",
					"next_attempt_at": nil,
				})
		}

		if result.Error != nil {
			return fmt.Errorf("更新 TaskInstance 状态失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("更新 TaskInstance 状态失败，状态可能已变化")
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("恢复过期 Attempt 失败: %w", err)
	}

	return nil
}
