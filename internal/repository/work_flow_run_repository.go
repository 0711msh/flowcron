package repository

import (
	"Flowcron/internal/model"
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type WorkflowRunRepository struct {
	db *gorm.DB
}

func NewWorkflowRunRepository(db *gorm.DB) *WorkflowRunRepository {
	return &WorkflowRunRepository{
		db: db,
	}
}

// 输入输出
type RunInput struct {
	WorkflowDefinitionID uint64
	WorkflowVersionID    uint64
	UserID               uint64
}

func (r *WorkflowRunRepository) RunVersion(ctx context.Context, input *RunInput) error {
	//输出合法校验

	//执行：（在事务中）
	err := r.db.WithContext(ctx).Transaction(
		func(tx *gorm.DB) error {
			//1.创建workflowInstance：需要workflowDefinitionID、WorkflowVersionID、UserID
			now := time.Now().UTC()
			workflowInstance := &model.WorkflowInstance{
				WorkflowDefinitionID: input.WorkflowDefinitionID,
				WorkflowVersionID:    input.WorkflowVersionID,
				UserID:               input.UserID,
				Status:               model.WorkflowInstanceStatusRunning,
				CreatedAt:            now,
				StartedAt:            &now,
			}
			err := tx.Create(workflowInstance).Error
			if err != nil {
				return fmt.Errorf("创建工作流实例失败: %w", err)
			}

			//3.查询edge和node，并查找入度为0节点 通过workflowVersionID
			var nodes []*model.WorkflowNode
			var edges []*model.WorkflowEdge
			var zeroInDegreeNodes []*model.WorkflowNode
			err = tx.Where("workflow_version_id = ?", input.WorkflowVersionID).Find(&nodes).Error
			if err != nil {
				return fmt.Errorf("查询工作流节点失败: %w", err)
			}
			err = tx.Where("workflow_version_id = ?", input.WorkflowVersionID).Find(&edges).Error
			if err != nil {
				return fmt.Errorf("查询工作流边失败: %w", err)
			}
			zeroInDegreeNodes, err = FindZeroInDegreeNodes(nodes, edges)
			if err != nil {
				return fmt.Errorf("查找入度为 0 的节点失败: %w", err)
			}

			//4.创建node的instance:需要WorkflowInstanceID,WorkflowNodeID,NodeKey,Status
			//TaskInstanceID等后面创建了再补上
			nodeInstances := make([]*model.WorkflowNodeInstance, 0, len(nodes))
			nodeInstanceByNodeID := make(map[uint64]*model.WorkflowNodeInstance, len(nodes))

			for _, node := range nodes {
				nodeInstance := &model.WorkflowNodeInstance{
					WorkflowInstanceID: workflowInstance.ID,
					WorkflowNodeID:     node.ID,
					NodeKey:            node.NodeKey,
					Status:             model.WorkflowNodeInstanceStatusWaiting,
					CreatedAt:          now,
					UpdatedAt:          now,
				}
				err = tx.Create(nodeInstance).Error
				if err != nil {
					return fmt.Errorf("创建工作流节点实例失败: %w", err)
				}
				nodeInstances = append(nodeInstances, nodeInstance)
				nodeInstanceByNodeID[node.ID] = nodeInstance

			}

			//入度为0的节点，创建taskinstance，执行时间是workflowInstance的执行时间，相关的nodeinstance状态、taskinstanceid、StartedAt需要更新
			taskInstances := []*model.TaskInstance{}

			for _, node := range zeroInDegreeNodes {
				taskInstance := &model.TaskInstance{
					TaskDefinitionID:     node.TaskDefinitionID,
					UserID:               input.UserID,
					TriggerType:          model.TriggerTypeWorkflow,
					ScheduledAt:          &now,
					Status:               model.TaskInstanceStatusPending,
					TimeoutSeconds:       node.TimeoutSeconds,
					MaxRetry:             node.MaxRetry,
					RetryIntervalSeconds: node.RetryIntervalSeconds,
					TaskType:             node.TaskTypeSnapshot,
					PayloadSnapshot:      node.PayloadSnapshot,
					CreatedAt:            now,
				}

				if err := tx.Create(taskInstance).Error; err != nil {
					return fmt.Errorf("创建工作流根任务失败: %w", err)
				}
				taskInstances = append(taskInstances, taskInstance)
			}
			//修改相应的nodeinstance的状态为running，taskinstanceid为创建的taskinstance的id，startedat为now
			// 根节点和任务按相同顺序追加，因此可以通过下标找到对应任务。
			for i, node := range zeroInDegreeNodes {
				taskInstance := taskInstances[i]

				// 创建节点实例时保存了 NodeID -> NodeInstance 的映射，
				// 这里用 WorkflowNode.ID 找到这次运行对应的节点实例。
				nodeInstance, ok := nodeInstanceByNodeID[node.ID]
				if !ok {
					return fmt.Errorf("找不到工作流节点 %d 对应的节点实例", node.ID)
				}

				// 只允许把仍在等待的节点推进为运行中，并关联刚创建的任务。
				result := tx.Model(&model.WorkflowNodeInstance{}).
					Where("id = ? AND status = ?", nodeInstance.ID, model.WorkflowNodeInstanceStatusWaiting).
					Updates(map[string]any{
						"status":           model.WorkflowNodeInstanceStatusRunning,
						"task_instance_id": taskInstance.ID,
						"started_at":       now,
						"updated_at":       now,
					})
				if result.Error != nil {
					return fmt.Errorf("更新工作流根节点实例失败: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					return fmt.Errorf("工作流根节点实例状态已发生变化，节点 ID: %d", node.ID)
				}

				// 同步内存中的对象，便于事务后续逻辑使用。
				nodeInstance.Status = model.WorkflowNodeInstanceStatusRunning
				nodeInstance.TaskInstanceID = &taskInstance.ID
				nodeInstance.StartedAt = &now
				nodeInstance.UpdatedAt = now
			}

			return nil

		})
	if err != nil {
		return fmt.Errorf("启动工作流事务失败: %w", err)
	}
	return nil

}

func FindZeroInDegreeNodes(nodes []*model.WorkflowNode, edges []*model.WorkflowEdge) ([]*model.WorkflowNode, error) {

	//输出校验

	//入度
	indegree := make(map[string]int, len(nodes))
	for _, edge := range edges {
		indegree[edge.ToNodeKey]++
	}
	var zeroInDegreeNodes []*model.WorkflowNode
	for _, node := range nodes {
		if indegree[node.NodeKey] == 0 {
			zeroInDegreeNodes = append(zeroInDegreeNodes, node)
		}
	}
	return zeroInDegreeNodes, nil

}
