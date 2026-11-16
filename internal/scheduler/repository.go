package scheduler

import (
	"Flowcron/internal/model"
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repository struct {
	db         *gorm.DB
	cronParser cron.Parser
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{
		db: db,
		cronParser: cron.NewParser(
			cron.Minute |
				cron.Hour |
				cron.Dom |
				cron.Month |
				cron.Dow,
		),
	}
}

// 永久错误==================================
type permanentTaskError struct {
	err error
}

func (e *permanentTaskError) Error() string {
	return e.err.Error()
}

func (e *permanentTaskError) Unwrap() error {
	return e.err
}

func permanentError(err error) error {
	return &permanentTaskError{err: err}
}

//=========================================

//批量查询到期任务并批量更新================================

func (r *Repository) ProcessDueTasks(ctx context.Context, now time.Time, limit int) (int, error) {
	var taskIDs []uint64
	err := r.db.WithContext(ctx).Model(&model.TaskDefinition{}).Where("status = ? and next_run_time is not null and next_run_time <= ?", model.TaskDefinitionStatusEnabled, now.UTC()).Order("next_run_time ASC, id ASC").Limit(limit).Pluck("id", &taskIDs).Error
	if err != nil {
		return 0, fmt.Errorf(
			"查询到期任务 ID 失败: %w",
			err,
		)
	}

	processed := 0

	taskErrors := make([]error, 0)

	for _, taskID := range taskIDs {
		ok, err := r.processTaskByID(ctx, taskID, now.UTC())
		if err != nil {
			taskErrors = append(taskErrors, fmt.Errorf(
				"处理任务 %d 失败: %w",
				taskID,
				err,
			))
			continue
		}
		if ok {
			processed++
		}
	}

	return processed, errors.Join(taskErrors...)
}

//===========================================================

// 根据ID单独启用事务，调用processTask创建实例============
func (r *Repository) processTaskByID(ctx context.Context, taskID uint64, now time.Time) (bool, error) {
	processed := false
	var taskErr error
	err := r.db.WithContext(ctx).Transaction(
		func(tx *gorm.DB) error {
			var task model.TaskDefinition

			err := tx.Clauses(
				clause.Locking{
					Strength: "UPDATE",
					Options:  "SKIP LOCKED",
				}).Where("id = ? and status = ? and next_run_time is not null and next_run_time <= ?", taskID, model.TaskDefinitionStatusEnabled, now).First(&task).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return fmt.Errorf(
					"锁定到期任务失败: %w",
					err,
				)
			}

			err = r.processTask(tx, &task)
			processed = false

			var permanentErr *permanentTaskError
			if err == nil {
				processed = true
			}
			if !errors.As(err, &permanentErr) && err != nil {
				return err
			}
			if errors.As(err, &permanentErr) {
				result := tx.Model(&model.TaskDefinition{}).Where("id = ? AND status = ?", taskID, model.TaskDefinitionStatusEnabled).Updates(map[string]any{
					"status":        model.TaskDefinitionStatusDisabled,
					"next_run_time": nil,
					"updated_at":    time.Now().UTC(),
				})
				if result.Error != nil {
					return fmt.Errorf(
						"隔离无效任务 %d 失败: %w",
						task.ID,
						result.Error,
					)
				}
				if result.RowsAffected != 1 {
					return fmt.Errorf(
						"隔离无效任务 %d 时状态已变化",
						task.ID,
					)
				}
			}
			taskErr = err
			return nil

		},
	)

	if err != nil {
		return false, err
	}
	return processed, taskErr

}

//====================================================

// 创建实例并进行原来的task信息的更新=======================
func (r *Repository) processTask(tx *gorm.DB, task *model.TaskDefinition) error {
	if task.NextRunTime == nil {
		return fmt.Errorf(
			"任务 %d 缺少 next_run_time",
			task.ID,
		)
	}
	scheduledAt := task.NextRunTime.UTC()
	scheduleKey := buildScheduleKey(task.ID, scheduledAt)

	payloadSnapshot := append([]byte(nil), task.Payload...)

	instance := &model.TaskInstance{
		TaskDefinitionID:     task.ID,
		UserID:               task.UserID,
		DefinitionVersion:    1,
		TriggerType:          model.TriggerTypeScheduled,
		ScheduledAt:          &scheduledAt,
		ScheduleKey:          &scheduleKey,
		Status:               model.TaskInstanceStatusPending,
		TimeoutSeconds:       task.TimeoutSeconds,
		MaxRetry:             task.MaxRetry,
		TaskType:             task.TaskType,
		PayloadSnapshot:      payloadSnapshot,
		RetryIntervalSeconds: task.RetryIntervalSeconds,
	}

	updates, err := r.nextTaskState(task, scheduledAt)
	if err != nil {
		return err
	}
	createerr := tx.Create(instance).Error

	if createerr != nil && !errors.Is(createerr, gorm.ErrDuplicatedKey) {
		return fmt.Errorf(
			"为任务 %d 创建调度实例失败: %w",
			task.ID,
			createerr,
		)
	}

	result := tx.Model(&model.TaskDefinition{}).Where("id = ? AND status = ? AND next_run_time = ?",
		task.ID,
		model.TaskDefinitionStatusEnabled,
		scheduledAt).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf(
			"推进任务 %d 调度时间失败: %w",
			task.ID,
			result.Error,
		)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf(
			"任务 %d 的调度状态已发生变化",
			task.ID,
		)
	}
	return nil
}

func buildScheduleKey(taskID uint64, scheduledAt time.Time) string {
	return strconv.FormatUint(taskID, 10) +
		":" +
		scheduledAt.UTC().Format(time.RFC3339Nano)
}

func (r *Repository) nextTaskState(
	task *model.TaskDefinition,
	scheduledAt time.Time,
) (map[string]any, error) {
	switch task.ScheduleType {
	case model.ScheduleTypeOnce:
		return map[string]any{
			"status":        model.TaskDefinitionStatusDisabled,
			"last_run_time": scheduledAt,
			"next_run_time": nil,
			"updated_at":    time.Now().UTC(),
		}, nil
	case model.ScheduleTypeCron:
		schedule, err := r.cronParser.Parse(task.CronExpr)
		if err != nil {
			return nil, permanentError(fmt.Errorf(
				"任务 %d 的 Cron 表达式无效: %w",
				task.ID,
				err,
			))
		}
		nextRunTime := schedule.Next(scheduledAt)
		return map[string]any{
			"last_run_time": scheduledAt,
			"next_run_time": nextRunTime.UTC(),
			"updated_at":    time.Now().UTC(),
		}, nil

	default:
		return nil, permanentError(
			fmt.Errorf(
				"任务 %d 的调度类型无效: %s",
				task.ID,
				task.ScheduleType,
			),
		)
	}
}
