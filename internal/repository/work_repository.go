package repository

import (
	"Flowcron/internal/model"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WorkRepository struct {
	db *gorm.DB
}

func NewWorkRepository(db *gorm.DB) *WorkRepository {
	return &WorkRepository{
		db: db,
	}
}

var (
	ErrWorkerNotFound        = errors.New("Worker 不存在")
	ErrWorkerUnavailable     = errors.New("Worker 当前状态不允许领取任务")
	ErrAttemptReportRejected = errors.New("执行尝试不存在、归属不匹配或凭证无效")
	ErrAttemptStateConflict  = errors.New("执行尝试状态不允许成功上报")
	ErrAttemptLeaseRejected  = errors.New("执行尝试不存在、状态不允许或租约凭证无效")
)

const attemptLeaseDuration = 15 * time.Second

//结果结构=======================================

// worker领取一次任务成功后返回任务实例和执行尝试
type AcquireTaskResult struct {
	Instance *model.TaskInstance
	Attempt  *model.TaskAttempt
}

// worker完成任务上报结果
type CompleteSuccessInput struct {
	WorkerID   string
	InstanceID uint64
	AttemptID  uint64
	LeaseToken string
	Summary    string
	Result     json.RawMessage
}

// worker失败上报
type CompleteFailureInput struct {
	WorkerID     string
	InstanceID   uint64
	AttemptID    uint64
	LeaseToken   string
	Status       model.TaskAttemptStatus
	ErrorCode    string
	ErrorMessage string
}

// worker上报cancel的input
type CompleteCanceled struct {
	WorkerID   string
	InstanceID uint64
	AttemptID  uint64
	LeaseToken string
	Status     model.TaskAttemptStatus
}

// attempt续租输入
type RenewAttemptInput struct {
	WorkerID   string
	InstanceID uint64
	AttemptID  uint64
	LeaseToken string
}

func (r *WorkRepository) FindWorkerByID(
	ctx context.Context,
	workerID string,
) (*model.Worker, error) {

	var worker model.Worker

	err := r.db.WithContext(ctx).
		Model(&model.Worker{}).
		Where("worker_id = ?", workerID).
		First(&worker).Error

	if err != nil {
		return nil, fmt.Errorf("根据 ID 查询 worker 失败: %w", err)
	}

	return &worker, nil
}

func (r *WorkRepository) Register(ctx context.Context, model *model.Worker) error {
	err := r.db.WithContext(ctx).Clauses(
		clause.OnConflict{
			Columns: []clause.Column{{Name: "worker_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"hostname",
				"ip",
				"labels",
				"supported_task_types",
				"max_concurrency",
				"status",
				"version",
				"last_heartbeat_at",
				"started_at",
				"updated_at",
			}),
		}).Create(model).Error
	if err != nil {
		return fmt.Errorf("注册或更新失败: %w", err)
	}
	return nil
}

func (r *WorkRepository) Heartbeat(ctx context.Context, workerID string, heartbeatAt time.Time) (bool, error) {
	result := r.db.WithContext(ctx).Model(&model.Worker{}).Where("worker_id = ? and status in ?", workerID, []model.WorkerStatus{model.WorkerStatusOnline, model.WorkerStatusDraining}).Updates(map[string]any{"last_heartbeat_at": heartbeatAt,
		"updated_at": heartbeatAt})

	if result.Error != nil {
		return false, fmt.Errorf("更新 Worker 心跳失败: %w", result.Error)
	}
	return result.RowsAffected == 1, nil
}

func (r *WorkRepository) MarkOfflineBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	result := r.db.WithContext(ctx).Model(&model.Worker{}).Where("status in ? and last_heartbeat_at < ?", []model.WorkerStatus{model.WorkerStatusDraining, model.WorkerStatusOnline}, cutoff).Updates(map[string]any{"status": model.WorkerStatusOffline, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return 0, fmt.Errorf("标记离线 Worker 失败: %w", result.Error)
	}

	return result.RowsAffected, nil
}

func (r *WorkRepository) Acquire(
	ctx context.Context,
	workerID string,
	limit int,
	now time.Time,
	heartbeatCutoff time.Time,
) ([]*AcquireTaskResult, error) {

	if limit != 1 {
		return nil, fmt.Errorf("当前仅支持每次领取一个任务")
	}
	now = now.UTC()

	var worker model.Worker
	var instance *model.TaskInstance
	var attempt *model.TaskAttempt

	err := r.db.WithContext(ctx).Transaction(
		func(tx *gorm.DB) error {
			//查询worker确保可用
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("worker_id = ?", workerID).First(&worker).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWorkerNotFound
			}
			if err != nil {
				return fmt.Errorf("查询 Worker 失败: %w", err)
			}
			checkTime := time.Now().UTC()
			heartbeatCutoff = heartbeatCutoff.Add(checkTime.Sub(now))
			now = checkTime
			if worker.LastHeartbeatAt.Before(heartbeatCutoff) {
				return ErrWorkerUnavailable
			}
			if worker.Status != model.WorkerStatusOnline {
				return ErrWorkerUnavailable
			}
			if worker.CurrentRunning >= worker.MaxConcurrency {
				return nil
			}

			var taskTypes []model.TaskType

			if err := json.Unmarshal(
				worker.SupportedTaskTypes,
				&taskTypes,
			); err != nil {
				return fmt.Errorf("解析 Worker 支持类型失败: %w", err)
			}

			if len(taskTypes) == 0 {
				return nil
			}

			//查询未被锁的instance并上锁
			err = tx.
				Clauses(clause.Locking{
					Strength: "UPDATE",
					Options:  "SKIP LOCKED",
				}).
				Where(
					"status = ? AND task_type IN ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)",
					model.TaskInstanceStatusPending,
					taskTypes,
					now,
				).
				Order("scheduled_at ASC, id ASC").
				First(&instance).Error

			if err != nil {
				if err == gorm.ErrRecordNotFound {
					return nil // 没有可用的任务实例，返回 nil 表示没有错误
				}
				return fmt.Errorf("查询任务实例失败: %w", err)
			}

			//创建attempt

			var maxAttemptNo int
			err = tx.Model(&model.TaskAttempt{}).
				Where("task_instance_id = ?", instance.ID).
				Select("COALESCE(MAX(attempt_no), 0)").
				Scan(&maxAttemptNo).Error
			if err != nil {
				return fmt.Errorf("查询最大 Attempt 编号失败: %w", err)
			}
			leaseExpireAt := now.Add(attemptLeaseDuration)

			tokenBytes := make([]byte, 32)
			if _, err := rand.Read(tokenBytes); err != nil {
				return fmt.Errorf("生成租约凭证失败: %w", err)
			}

			attempt = &model.TaskAttempt{
				TaskInstanceID: instance.ID,
				AttemptNo:      maxAttemptNo + 1,
				WorkerID:       worker.WorkerID,
				LeaseToken:     hex.EncodeToString(tokenBytes),
				Status:         model.TaskAttemptStatusRunning,
				StartedAt:      &now,
				HeartbeatAt:    &now,
				LeaseExpireAt:  &leaseExpireAt,
			}

			if err := tx.Create(attempt).Error; err != nil {
				return fmt.Errorf("创建 Attempt 失败: %w", err)
			}

			//更新查询出来的任务，要改成running了
			result := tx.
				Model(&model.TaskInstance{}).
				Where(
					"id = ? AND status = ?",
					instance.ID,
					model.TaskInstanceStatusPending,
				).
				Updates(map[string]any{
					"status":          model.TaskInstanceStatusRunning,
					"started_at":      now,
					"next_attempt_at": nil,
				})
			if result.Error != nil {
				return fmt.Errorf("更新任务实例状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("任务实例状态更新失败，可能已被其他 Worker 领取")
			}

			instance.Status = model.TaskInstanceStatusRunning
			instance.StartedAt = &now
			instance.NextAttemptAt = nil

			//修改worker增加并发数目

			result = tx.
				Model(&model.Worker{}).
				Where(
					"worker_id = ? AND status = ? AND current_running < max_concurrency",
					worker.WorkerID,
					model.WorkerStatusOnline,
				).Updates(map[string]any{
				"current_running": gorm.Expr("current_running + ?", 1),
				"updated_at":      now,
			})

			if result.Error != nil {
				return fmt.Errorf("更新 Worker 并发数失败: %w", result.Error)
			}

			if result.RowsAffected != 1 {
				return fmt.Errorf("Worker 并发容量发生冲突")
			}

			return nil

		})

	if err != nil {
		return nil, fmt.Errorf("领取任务失败: %w", err)
	}
	if attempt == nil {
		return []*AcquireTaskResult{}, nil
	}
	return []*AcquireTaskResult{
		{
			Instance: instance,
			Attempt:  attempt,
		},
	}, nil
}

func (r *WorkRepository) CompleteSuccess(ctx context.Context, input *CompleteSuccessInput) error {
	//判断输入
	if input == nil {
		return fmt.Errorf("成功上报输入不能为空")
	}
	if strings.TrimSpace(input.WorkerID) == "" ||
		input.InstanceID == 0 || input.AttemptID == 0 ||
		strings.TrimSpace(input.LeaseToken) == "" {
		return fmt.Errorf("成功上报缺少必要标识或凭证")
	}
	if len(input.Summary) > 4096 {
		return fmt.Errorf("结果摘要不能超过 4096 字节")
	}
	if len(input.Result) == 0 || len(input.Result) > 64*1024 ||
		!json.Valid(input.Result) {
		return fmt.Errorf("执行结果必须是非空且不超过 64 KiB 的合法 JSON")
	}
	//开启事务
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		//查询worker
		var worker model.Worker
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("worker_id = ?", input.WorkerID).
			First(&worker).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAttemptReportRejected
		}
		if err != nil {
			return fmt.Errorf("查询 Worker 失败: %w", err)
		}
		//查询instance
		var instance model.TaskInstance
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", input.InstanceID).
			First(&instance).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAttemptReportRejected
		}
		if err != nil {
			return fmt.Errorf("worker工作成功上报-查询instance失败: %w", err)
		}
		//查询attempt
		var attempt model.TaskAttempt
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND task_instance_id = ? AND worker_id = ? AND lease_token = ?", input.AttemptID, input.InstanceID, input.WorkerID, input.LeaseToken).
			First(&attempt).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAttemptReportRejected
		}
		if err != nil {
			return fmt.Errorf("worker工作成功上报-查询attempt失败: %w", err)
		}
		// 已成功的 Attempt 只有在本次提交内容相同的情况下，
		// 才能作为重复请求幂等返回。
		if attempt.Status == model.TaskAttemptStatusSuccess {
			if instance.Status == model.TaskInstanceStatusSuccess &&
				instance.ResultSummary == input.Summary &&
				bytes.Equal(attempt.Result, input.Result) {
				return nil
			}

			return ErrAttemptStateConflict
		}

		// 首次成功上报必须来自仍在运行的 Attempt 和 Instance。
		if attempt.Status != model.TaskAttemptStatusRunning ||
			instance.Status != model.TaskInstanceStatusRunning {
			return ErrAttemptStateConflict
		}

		//判断租约过期 即使租约过期 幂等成功也要放过去 所以在后面判断

		now := time.Now().UTC()

		if now.After(*attempt.LeaseExpireAt) {
			return fmt.Errorf("租约过期")
		}

		//更新三者

		result := tx.Model(&model.TaskAttempt{}).Where("id = ? and status = ? and lease_token = ?", attempt.ID, model.TaskAttemptStatusRunning, input.LeaseToken).
			Updates(map[string]any{
				"status":        model.TaskAttemptStatusSuccess,
				"finished_at":   now,
				"result":        datatypes.JSON(input.Result),
				"error_code":    "",
				"error_message": "",
			})
		if result.Error != nil {
			return fmt.Errorf("更新 Attempt 状态失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrAttemptStateConflict
		}

		result = tx.Model(&instance).
			Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusRunning).
			Updates(map[string]any{
				"status":         model.TaskInstanceStatusSuccess,
				"finished_at":    now,
				"result_summary": input.Summary,
			})
		if result.Error != nil {
			return fmt.Errorf("保存实例成功结果失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrAttemptStateConflict
		}

		result = tx.Model(&model.Worker{}).
			Where("worker_id = ? AND current_running > 0", worker.WorkerID).
			Updates(map[string]any{
				"current_running": gorm.Expr("current_running - ?", 1),
				"updated_at":      now,
			})
		if result.Error != nil {
			return fmt.Errorf("释放 Worker 槽位失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("Worker 运行计数异常，不能释放槽位")
		}

		//下面的逻辑是为了在工作流运行中推进节点实例的状态
		// 查询 instance 所属的工作流运行，如果不属于，直接返回
		var nodeinstance model.WorkflowNodeInstance
		result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_instance_id = ? and status = ?", instance.ID, model.WorkflowNodeInstanceStatusRunning).First(&nodeinstance)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if result.Error != nil {
			return fmt.Errorf("查询工作流节点实例失败: %w", result.Error)
		}
		//查询当前node
		var currentnode model.WorkflowNode
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", nodeinstance.WorkflowNodeID).First(&currentnode).Error
		if err != nil {
			return fmt.Errorf("查询工作流节点失败: %w", err)
		}
		//更新工作流节点运行状态等
		result = tx.Model(&model.WorkflowNodeInstance{}).
			Where("id = ? AND status = ?", nodeinstance.ID, model.WorkflowNodeInstanceStatusRunning).
			Updates(map[string]any{
				"status":      model.WorkflowNodeInstanceStatusSuccess,
				"updated_at":  now,
				"finished_at": now,
				"output":      input.Result, //输出结果
			})
		if result.Error != nil {
			return fmt.Errorf("更新工作流节点状态失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrAttemptStateConflict
		}
		//查找节点对应的工作流版本
		var workflowinstance model.WorkflowInstance
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", nodeinstance.WorkflowInstanceID).First(&workflowinstance).Error
		if err != nil {
			return fmt.Errorf("查询工作流实例失败: %w", err)
		}
		// 工作流已经进入终态时，只记录当前任务的成功结果，
		// 不再创建任何后继节点任务，也不能把工作流重新推进。
		// CancelRequestedAt 只是取消请求，不是最终状态。
		// 如果成功上报事务先完成，则本次 SUCCESS 胜出，避免工作流停留在 RUNNING。
		// 只有 WorkflowInstance 已经进入终态时，才禁止继续推进 DAG。
		if workflowinstance.Status != model.WorkflowInstanceStatusRunning {
			return nil
		}
		//查找工作流版本对应的所有节点和边
		var edges []*model.WorkflowEdge
		var nodes []*model.WorkflowNode
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("workflow_version_id = ?", workflowinstance.WorkflowVersionID).Find(&nodes).Error
		if err != nil {
			return fmt.Errorf("查询工作流节点失败: %w", err)
		}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("workflow_version_id = ?", workflowinstance.WorkflowVersionID).Find(&edges).Error
		if err != nil {
			return fmt.Errorf("查询工作流边失败: %w", err)
		}
		//查找其后继节点并判断该节点的全部前置节点是否为success，如果是则为该节点创建instance状态为runing，并创建相应的taskinstance
		continuenodes, err := FindContinueNodes(ctx, tx, workflowinstance.ID, &currentnode, nodes, edges)

		if err != nil {
			return fmt.Errorf("查找工作流后继节点失败: %w", err)
		}
		// 工作流启动时已经创建了全部 WorkflowNodeInstance。
		// 这里仅为依赖满足的节点创建 TaskInstance，并更新已有节点实例。
		for _, node := range continuenodes {
			//这里需要判断一下后继节点是否为tasknode，如果不是，需要额外的执行逻辑
			if node.NodeType != model.WorkflowNodeTypeTask {
				//创建数据上下文
				context, err := BuildWorkflowRuntimeContext(ctx, tx, workflowinstance.ID)
				//调用函数处理
				err, port := handeleNotTasknode(ctx, node, *context)
				if err != nil {
					return fmt.Errorf("处理非任务节点失败: %w", err)
				}
				if port == nil || strings.TrimSpace(*port) == "" {
					return fmt.Errorf("非任务节点 %s 未返回有效出口", node.NodeKey)
				}
				//对其他没有命中的port的边所连接的后续节点，全部记为skip
				err = SetSKip(ctx, node, *port, tx, workflowinstance.ID)
				if err != nil {
					return fmt.Errorf("处理非任务节点失败: %w", err)
				}

				// 分支判断完成后，更新本次运行对应的 WorkflowNodeInstance。
				// 不能更新 node：node 是工作流节点定义，不保存本次运行状态。
				selectedPorts, err := json.Marshal([]string{*port})
				if err != nil {
					return fmt.Errorf("保存分支选中出口失败: %w", err)
				}

				var branchNodeInstance model.WorkflowNodeInstance
				result := tx.WithContext(ctx).
					Clauses(clause.Locking{Strength: "UPDATE"}).
					Where(
						"workflow_instance_id = ? AND workflow_node_id = ?",
						workflowinstance.ID,
						node.ID,
					).
					First(&branchNodeInstance)
				if errors.Is(result.Error, gorm.ErrRecordNotFound) {
					return fmt.Errorf("找不到分支节点实例，节点 ID: %d", node.ID)
				}
				if result.Error != nil {
					return fmt.Errorf("查询分支节点实例失败: %w", result.Error)
				}

				// 此时这个分支节点就算成功了，并保存本次命中的出口。
				result = tx.WithContext(ctx).
					Model(&model.WorkflowNodeInstance{}).
					Where(
						"id = ? AND status = ?",
						branchNodeInstance.ID,
						model.WorkflowNodeInstanceStatusWaiting,
					).
					Updates(map[string]any{
						"status":         model.WorkflowNodeInstanceStatusSuccess,
						"selected_ports": datatypes.JSON(selectedPorts),
						"started_at":     now,
						"finished_at":    now,
						"updated_at":     now,
					})
				if result.Error != nil {
					return fmt.Errorf("更新工作流节点实例状态失败: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					return ErrAttemptStateConflict
				}
				//对于该port，需要找到相应的边并检查边所连接的节点是否为tasknode，如果是，则调用函数处理；如果不是，暂时不考虑
				nodes, err := FindPort(ctx, tx, *port, node)
				if err != nil {
					return fmt.Errorf("查找端口对应的节点失败: %w", err)
				}
				for _, node := range nodes {
					//检查前置节点并进行相应的instance创建
					err := HandelAfterNode(ctx, tx, workflowinstance.ID, node)
					if err != nil {
						return fmt.Errorf("处理后继节点失败: %w", err)
					}
				}
				continue

			}
			var nextNodeInstance model.WorkflowNodeInstance
			result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where(
					"workflow_instance_id = ? AND workflow_node_id = ?",
					workflowinstance.ID,
					node.ID,
				).
				First(&nextNodeInstance)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				return fmt.Errorf("找不到后继节点实例，节点 ID: %d", node.ID)
			}
			if result.Error != nil {
				return fmt.Errorf("查询后继节点实例失败: %w", result.Error)
			}

			// 可能已经被并发的成功报告推进，不能重复创建任务。
			if nextNodeInstance.Status != model.WorkflowNodeInstanceStatusWaiting {
				continue
			}

			taskInstance := &model.TaskInstance{
				TaskDefinitionID:     node.TaskDefinitionID,
				UserID:               workflowinstance.UserID,
				TriggerType:          model.TriggerTypeWorkflow,
				ScheduledAt:          &now,
				Status:               model.TaskInstanceStatusPending,
				TimeoutSeconds:       node.TimeoutSeconds,
				MaxRetry:             node.MaxRetry,
				RetryIntervalSeconds: node.RetryIntervalSeconds,
				TaskType:             node.TaskTypeSnapshot,
				PayloadSnapshot:      node.PayloadSnapshot,
				CreatedAt:            now,

				// StartedAt 不在这里设置。
				// 当前任务还没有被 Worker 领取，仍然是 PENDING。
			}
			if err := tx.WithContext(ctx).Create(taskInstance).Error; err != nil {
				return fmt.Errorf("创建后继任务失败: %w", err)
			}

			result = tx.Model(&model.WorkflowNodeInstance{}).
				Where(
					"id = ? AND status = ?",
					nextNodeInstance.ID,
					model.WorkflowNodeInstanceStatusWaiting,
				).
				Updates(map[string]any{
					"status":           model.WorkflowNodeInstanceStatusRunning,
					"task_instance_id": taskInstance.ID,
					"started_at":       now,
					"updated_at":       now,
				})
			if result.Error != nil {
				return fmt.Errorf("更新后继节点实例失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}

		}

		// 没有未完成节点时，本次工作流才真正完成。
		var unfinishedCount int64
		if err := tx.Model(&model.WorkflowNodeInstance{}).
			Where(
				"workflow_instance_id = ? AND status NOT IN ?",
				workflowinstance.ID,
				[]model.WorkflowNodeInstanceStatus{
					model.WorkflowNodeInstanceStatusSuccess,
					model.WorkflowNodeInstanceStatusSkipped,
				},
			).
			Count(&unfinishedCount).Error; err != nil {
			return fmt.Errorf("检查工作流完成状态失败: %w", err)
		}
		if unfinishedCount == 0 {
			result = tx.Model(&model.WorkflowInstance{}).
				Where("id = ? AND status = ?", workflowinstance.ID, model.WorkflowInstanceStatusRunning).
				Updates(map[string]any{
					"status":      model.WorkflowInstanceStatusSuccess,
					"finished_at": now,
				})
			if result.Error != nil {
				return fmt.Errorf("更新工作流成功状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("成功上报事务失败: %w", err)
	}
	return nil
}

func (r *WorkRepository) CompleteFailure(
	ctx context.Context,
	input *CompleteFailureInput,
) error {
	if input == nil {
		return fmt.Errorf("失败上报输入不能为空")
	}
	if strings.TrimSpace(input.WorkerID) == "" ||
		input.InstanceID == 0 || input.AttemptID == 0 ||
		strings.TrimSpace(input.LeaseToken) == "" {
		return fmt.Errorf("失败上报缺少必要标识或凭证")
	}

	var instanceStatus model.TaskInstanceStatus
	switch input.Status {
	case model.TaskAttemptStatusFailed:
		instanceStatus = model.TaskInstanceStatusFailed
	case model.TaskAttemptStatusTimeout:
		instanceStatus = model.TaskInstanceStatusTimeout
	default:
		return fmt.Errorf("失败上报只支持 FAILED 或 TIMEOUT")
	}
	if strings.TrimSpace(input.ErrorCode) == "" || len(input.ErrorCode) > 64 {
		return fmt.Errorf("ErrorCode 必须非空且不超过 64 字节")
	}
	if len(input.ErrorMessage) > 4096 {
		return fmt.Errorf("ErrorMessage 不能超过 4096 字节")
	}
	//开启事务
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		//查询worker
		var worker model.Worker
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("worker_id = ?", input.WorkerID).
			First(&worker).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAttemptReportRejected
		}
		if err != nil {
			return fmt.Errorf("锁定失败上报 Worker 失败: %w", err)
		}
		//查询instance
		var instance model.TaskInstance
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", input.InstanceID).
			First(&instance).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAttemptReportRejected
		}
		if err != nil {
			return fmt.Errorf("锁定失败上报实例失败: %w", err)
		}
		//查询attempt
		var attempt model.TaskAttempt
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"id = ? AND task_instance_id = ? AND worker_id = ? AND lease_token = ?",
				input.AttemptID, input.InstanceID, input.WorkerID, input.LeaseToken,
			).First(&attempt).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAttemptReportRejected
		}
		if err != nil {
			return fmt.Errorf("锁定失败上报 Attempt 失败: %w", err)
		}

		// 同一 Attempt 已经处理过完全相同的失败报告。
		// Instance 可能已经回到 PENDING，甚至正在执行下一次 Attempt，
		// 所以幂等判断不能依赖 Instance 的当前状态。
		if attempt.Status == input.Status {
			if attempt.ErrorCode == input.ErrorCode &&
				attempt.ErrorMessage == input.ErrorMessage {
				return nil
			}

			// Attempt 已经结束，但本次报告内容不同。
			return ErrAttemptStateConflict
		}

		// 不是重放时，只有仍在执行的 Attempt 和 Instance 才能首次上报。
		if attempt.Status != model.TaskAttemptStatusRunning ||
			instance.Status != model.TaskInstanceStatusRunning {
			return ErrAttemptStateConflict
		}
		//租约
		now := time.Now().UTC()

		if now.After(*attempt.LeaseExpireAt) {
			return fmt.Errorf("租约过期")
		}
		//判断一下 因为存在用户取消但是同时worker上报了fail的问题 这样需要把instance改为cancel但是attempt就按照正常失败

		//更新attempt
		result := tx.Model(&model.TaskAttempt{}).
			Where(
				"id = ? AND status = ? AND lease_token = ?",
				attempt.ID, model.TaskAttemptStatusRunning, input.LeaseToken,
			).Updates(map[string]any{
			"status":        input.Status,
			"finished_at":   now,
			"error_code":    input.ErrorCode,
			"error_message": input.ErrorMessage,
		})

		if result.Error != nil {
			return fmt.Errorf("保存 Attempt 失败结果失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrAttemptStateConflict
		}
		// MaxRetry 是额外允许的重试次数，需与当前 AttemptNo 比较。
		// 重试期间 Instance 仍未结束，因此 finished_at 必须为空。
		if attempt.AttemptNo <= instance.MaxRetry {
			result = tx.Model(&model.TaskInstance{}).
				Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusRunning).
				Updates(map[string]any{
					"status":          model.TaskInstanceStatusPending,
					"finished_at":     nil,
					"next_attempt_at": now.Add(time.Duration(instance.RetryIntervalSeconds) * time.Second),
				})
			if result.Error != nil {
				return fmt.Errorf("保存实例重试状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}
		} else {
			result = tx.Model(&model.TaskInstance{}).
				Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusRunning).
				Updates(map[string]any{
					"status":          instanceStatus,
					"finished_at":     now,
					"next_attempt_at": nil,
				})
			if result.Error != nil {
				return fmt.Errorf("保存实例失败结果失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}

			// TaskInstance 最终失败时，如果它属于工作流，
			// 还需要同步结束对应的节点和整个工作流。
			var nodeInstance model.WorkflowNodeInstance
			result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where(
					"task_instance_id = ? AND status = ?",
					instance.ID,
					model.WorkflowNodeInstanceStatusRunning,
				).
				First(&nodeInstance)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				// 普通任务没有 WorkflowNodeInstance，不需要工作流同步。
			} else if result.Error != nil {
				return fmt.Errorf("查询失败任务对应的工作流节点失败: %w", result.Error)
			} else {
				result = tx.Model(&model.WorkflowNodeInstance{}).
					Where(
						"id = ? AND status = ?",
						nodeInstance.ID,
						model.WorkflowNodeInstanceStatusRunning,
					).
					Updates(map[string]any{
						"status":        model.WorkflowNodeInstanceStatusFailed,
						"finished_at":   now,
						"error_message": input.ErrorMessage,
						"updated_at":    now,
					})
				if result.Error != nil {
					return fmt.Errorf("更新工作流节点失败状态失败: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					return ErrAttemptStateConflict
				}

				result = tx.Model(&model.WorkflowInstance{}).
					Where(
						"id = ? AND status = ?",
						nodeInstance.WorkflowInstanceID,
						model.WorkflowInstanceStatusRunning,
					).
					Updates(map[string]any{
						"status":      model.WorkflowInstanceStatusFailed,
						"finished_at": now,
					})
				if result.Error != nil {
					return fmt.Errorf("更新工作流失败状态失败: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					return ErrAttemptStateConflict
				}
			}
		}

		result = tx.Model(&model.Worker{}).
			Where("worker_id = ? AND current_running > 0", worker.WorkerID).
			Updates(map[string]any{
				"current_running": gorm.Expr("current_running - ?", 1),
				"updated_at":      now,
			})
		if result.Error != nil {
			return fmt.Errorf("释放失败任务 Worker 槽位失败: %w", result.Error)
		}
		//GORM 用 map 更新会写入空字符串；结构体 Updates 默认跳过零值，
		// 空 ErrorMessage 就可能写不进去。所有更新同时检查 Error 和 RowsAffected。
		if result.RowsAffected != 1 {
			return fmt.Errorf("Worker 运行计数异常，不能释放槽位")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("失败上报事务失败: %w", err)
	}
	return nil
}

func (r *WorkRepository) CompleteCanceled(ctx context.Context, input *CompleteCanceled) error {
	//输入验证
	if input == nil {
		return ErrAttemptReportRejected
	}
	if strings.TrimSpace(input.WorkerID) == "" ||
		input.InstanceID == 0 || input.AttemptID == 0 ||
		strings.TrimSpace(input.LeaseToken) == "" {
		return ErrAttemptReportRejected
	}

	//事务中进行多表的修改等
	err := r.db.WithContext(ctx).Transaction(
		func(tx *gorm.DB) error {
			//查询worker
			var worker model.Worker
			err := tx.WithContext(ctx).Model(&worker).Clauses(clause.Locking{Strength: "UPDATE"}).Where("worker_id = ?", input.WorkerID).First(&worker).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAttemptReportRejected
			}
			if err != nil {
				return fmt.Errorf("查找workre失败%w", err)
			}
			//查询instance
			var instance model.TaskInstance
			err = tx.
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ?", input.InstanceID).
				First(&instance).Error

			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAttemptReportRejected
			}
			if err != nil {
				return fmt.Errorf("查询 Instance 失败: %w", err)
			}

			//查询attempt
			var attempt model.TaskAttempt

			err = tx.
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where(
					"id = ? AND task_instance_id = ? AND worker_id = ? AND lease_token = ?",
					input.AttemptID,
					input.InstanceID,
					input.WorkerID,
					input.LeaseToken,
				).
				First(&attempt).Error

			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAttemptReportRejected
			}
			if err != nil {
				return fmt.Errorf("查询 Attempt 失败: %w", err)
			}

			//幂等判断：如果instance和attempt已经是cancel了，就直接返回就可以
			if attempt.Status == model.TaskAttemptStatusCanceled {
				if instance.Status == model.TaskInstanceStatusCanceled {
					return nil
				}

				return ErrAttemptStateConflict
			}
			//首次 CANCELED Report 需要检查这些条件
			if attempt.Status != model.TaskAttemptStatusRunning ||
				instance.Status != model.TaskInstanceStatusRunning {
				return ErrAttemptStateConflict
			}

			if instance.CancelRequestedAt == nil {
				return ErrAttemptStateConflict
			}

			now := time.Now().UTC()

			if attempt.LeaseExpireAt == nil ||
				!attempt.LeaseExpireAt.After(now) {
				return ErrAttemptStateConflict
			}

			//修改instance与attempt的status、worker的余量
			//attempt
			result := tx.Model(&model.TaskAttempt{}).
				Where(
					"id = ? AND status = ? AND lease_token = ?",
					attempt.ID,
					model.TaskAttemptStatusRunning,
					input.LeaseToken,
				).
				Updates(map[string]any{
					"status":      model.TaskAttemptStatusCanceled,
					"finished_at": now,
				})

			if result.Error != nil {
				return fmt.Errorf("更新 Attempt 取消状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}
			//instance
			result = tx.Model(&model.TaskInstance{}).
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
				return fmt.Errorf("更新 Instance 取消状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}
			//work
			result = tx.Model(&model.Worker{}).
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
				return fmt.Errorf("Worker 运行计数异常，不能释放槽位")
			}
			// cancel 会影响到当前工作流节点以及同一工作流中的其他节点。
			// 先通过当前 TaskInstance 找到本次运行中的节点实例。
			var workflowNodeInstance model.WorkflowNodeInstance
			result = tx.WithContext(ctx).
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where(
					"task_instance_id = ? AND status = ?",
					instance.ID,
					model.WorkflowNodeInstanceStatusRunning,
				).
				First(&workflowNodeInstance)
			err = result.Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("查询 WorkflowNodeInstance 失败: %w", err)
			}

			// 当前节点已经完成取消上报，现在把节点状态落库。
			result = tx.Model(&model.WorkflowNodeInstance{}).
				Where(
					"id = ? AND status = ?",
					workflowNodeInstance.ID,
					model.WorkflowNodeInstanceStatusRunning,
				).
				Updates(map[string]any{
					"status":      model.WorkflowNodeInstanceStatusCanceled,
					"finished_at": now,
					"updated_at":  now,
				})
			if result.Error != nil {
				return fmt.Errorf("更新当前工作流节点取消状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptStateConflict
			}

			// 锁定工作流实例，先把工作流标记为业务上的取消终态。
			var workflowInstance model.WorkflowInstance
			result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ?", workflowNodeInstance.WorkflowInstanceID).
				First(&workflowInstance)
			if result.Error != nil {
				return fmt.Errorf("查询 WorkflowInstance 失败: %w", result.Error)
			}

			result = tx.Model(&model.WorkflowInstance{}).
				Where(
					"id = ? AND status = ?",
					workflowInstance.ID,
					model.WorkflowInstanceStatusRunning,
				).
				Updates(map[string]any{
					"status":      model.WorkflowInstanceStatusCanceled,
					"finished_at": now,
				})
			if result.Error != nil {
				return fmt.Errorf("更新 WorkflowInstance 取消状态失败: %w", result.Error)
			}
			if result.RowsAffected != 1 && workflowInstance.Status == model.WorkflowInstanceStatusRunning {
				return ErrAttemptStateConflict
			}

			// 找出本次工作流中尚未结束的其他节点。
			var otherNodeInstances []model.WorkflowNodeInstance
			result = tx.WithContext(ctx).
				Where(
					"workflow_instance_id = ? AND id <> ? AND status IN ?",
					workflowInstance.ID,
					workflowNodeInstance.ID,
					[]model.WorkflowNodeInstanceStatus{
						model.WorkflowNodeInstanceStatusWaiting,
						model.WorkflowNodeInstanceStatusRunning,
					},
				).
				Find(&otherNodeInstances)
			if result.Error != nil {
				return fmt.Errorf("查询工作流其他节点失败: %w", result.Error)
			}

			for _, otherNodeInstance := range otherNodeInstances {
				if otherNodeInstance.TaskInstanceID == nil {
					// WAITING 节点尚未创建任务，可以直接结束。
					result = tx.Model(&model.WorkflowNodeInstance{}).
						Where(
							"id = ? AND status = ?",
							otherNodeInstance.ID,
							model.WorkflowNodeInstanceStatusWaiting,
						).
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
					Where("id = ?", *otherNodeInstance.TaskInstanceID).
					First(&otherTaskInstance)
				if errors.Is(result.Error, gorm.ErrRecordNotFound) {
					return fmt.Errorf("找不到工作流节点对应的任务实例: %d", *otherNodeInstance.TaskInstanceID)
				}
				if result.Error != nil {
					return fmt.Errorf("查询工作流其他任务失败: %w", result.Error)
				}

				switch otherTaskInstance.Status {
				case model.TaskInstanceStatusPending:
					// 任务尚未被 Worker 领取，可以直接取消任务和节点。
					result = tx.Model(&model.TaskInstance{}).
						Where(
							"id = ? AND status = ?",
							otherTaskInstance.ID,
							model.TaskInstanceStatusPending,
						).
						Updates(map[string]any{
							"status":          model.TaskInstanceStatusCanceled,
							"finished_at":     now,
							"next_attempt_at": nil,
						})
					if result.Error != nil {
						return fmt.Errorf("取消等待领取的任务失败: %w", result.Error)
					}
					if result.RowsAffected != 1 {
						return ErrAttemptStateConflict
					}

					result = tx.Model(&model.WorkflowNodeInstance{}).
						Where(
							"id = ? AND status = ?",
							otherNodeInstance.ID,
							model.WorkflowNodeInstanceStatusRunning,
						).
						Updates(map[string]any{
							"status":      model.WorkflowNodeInstanceStatusCanceled,
							"finished_at": now,
							"updated_at":  now,
						})
					if result.Error != nil {
						return fmt.Errorf("取消待领取任务节点失败: %w", result.Error)
					}

				case model.TaskInstanceStatusRunning:
					// Worker 可能正在执行，只发送取消请求，等待它主动上报 CANCELED。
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
						return fmt.Errorf("发送工作流任务取消请求失败: %w", result.Error)
					}
				}
			}

			return nil
		},
	)
	if err != nil {
		return fmt.Errorf("取消上报事务失败: %w", err)
	}
	return nil
}

// 租约更新
func (r *WorkRepository) RenewAttempt(ctx context.Context, input *RenewAttemptInput) (*model.TaskAttempt, bool, error) {
	if input == nil ||
		strings.TrimSpace(input.WorkerID) == "" ||
		input.InstanceID == 0 ||
		input.AttemptID == 0 ||
		strings.TrimSpace(input.LeaseToken) == "" {
		return nil, false, ErrAttemptLeaseRejected
	}
	taskAttempt := &model.TaskAttempt{}
	var isInstanceCanceled bool
	//事务中进行attempt表的租约更新与instance表的是否取消查询
	err := r.db.WithContext(ctx).Transaction(
		func(tx *gorm.DB) error {
			now := time.Now().UTC()
			nextExpireAt := now.Add(attemptLeaseDuration)
			// return nil
			result := tx.WithContext(ctx).Model(taskAttempt).Where(
				"id = ? AND task_instance_id = ? AND worker_id = ? AND lease_token = ? AND status = ? AND lease_expire_at > ?",
				input.AttemptID,
				input.InstanceID,
				input.WorkerID,
				input.LeaseToken,
				model.TaskAttemptStatusRunning,
				now,
			).Updates(
				map[string]any{
					"heartbeat_at":    now,
					"lease_expire_at": nextExpireAt,
				})
			if result.Error != nil {
				return fmt.Errorf("更新 Attempt 租约失败: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return ErrAttemptLeaseRejected
			}
			*taskAttempt = model.TaskAttempt{
				ID:             input.AttemptID,
				TaskInstanceID: input.InstanceID,
				WorkerID:       input.WorkerID,
				Status:         model.TaskAttemptStatusRunning,
				HeartbeatAt:    &now,
				LeaseExpireAt:  &nextExpireAt,
			}
			//判断是否 instance 已经收到取消请求
			var instance model.TaskInstance
			if err := tx.WithContext(ctx).
				Select("cancel_requested_at").
				Where("id = ?", input.InstanceID).
				First(&instance).Error; err != nil {
				return fmt.Errorf("查询任务实例取消状态失败: %w", err)
			}
			isInstanceCanceled = instance.CancelRequestedAt != nil

			return nil
		},
	)
	if err != nil {
		return nil, false, err
	}
	return taskAttempt, isInstanceCanceled, nil

}

// 查找后继节点
func FindContinueNodes(
	ctx context.Context,
	tx *gorm.DB,
	workflowInstanceID uint64,
	currentNode *model.WorkflowNode,
	nodes []*model.WorkflowNode,
	edges []*model.WorkflowEdge,
) ([]*model.WorkflowNode, error) {
	if tx == nil {
		return nil, fmt.Errorf("数据库事务不能为空")
	}
	if currentNode == nil {
		return nil, fmt.Errorf("当前工作流节点不能为空")
	}

	// 先查出这一次工作流运行中的所有节点实例状态。
	// 同一个 WorkflowNode 可以出现在多次运行中，所以必须带 workflow_instance_id。
	var nodeInstances []model.WorkflowNodeInstance
	if err := tx.WithContext(ctx).
		Where("workflow_instance_id = ?", workflowInstanceID).
		Find(&nodeInstances).Error; err != nil {
		return nil, fmt.Errorf("查询工作流节点实例失败: %w", err)
	}

	// 将静态节点和本次运行中的节点状态分别按 NodeKey 建索引。
	nodeByKey := make(map[string]*model.WorkflowNode, len(nodes))
	for _, workflowNode := range nodes {
		if workflowNode == nil {
			continue
		}
		nodeByKey[workflowNode.NodeKey] = workflowNode
	}

	statusByNodeKey := make(map[string]model.WorkflowNodeInstanceStatus, len(nodeInstances))
	for i := range nodeInstances {
		statusByNodeKey[nodeInstances[i].NodeKey] = nodeInstances[i].Status
	}

	var continueNodes []*model.WorkflowNode
	added := make(map[uint64]bool)

	// 找当前节点指向的每个后继节点。
	for _, outgoingEdge := range edges {
		if outgoingEdge == nil || outgoingEdge.FromNodeKey != currentNode.NodeKey {
			continue
		}

		successorNode, ok := nodeByKey[outgoingEdge.ToNodeKey]
		if !ok {
			return nil, fmt.Errorf(
				"工作流边引用了不存在的后继节点: %s",
				outgoingEdge.ToNodeKey,
			)
		}

		// 检查这个后继节点的全部前置节点，而不是只检查当前节点。
		allPredecessorsSucceeded := true
		for _, incomingEdge := range edges {
			if incomingEdge == nil || incomingEdge.ToNodeKey != successorNode.NodeKey {
				continue
			}

			if statusByNodeKey[incomingEdge.FromNodeKey] != model.WorkflowNodeInstanceStatusSuccess {
				allPredecessorsSucceeded = false
				break
			}
		}

		if allPredecessorsSucceeded && !added[successorNode.ID] {
			continueNodes = append(continueNodes, successorNode)
			added[successorNode.ID] = true
		}
	}

	return continueNodes, nil
}
