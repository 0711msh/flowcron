package repository

import (
	"Flowcron/internal/model"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// branch节点结构体
type BranchConfig struct {
	Rules    []BranchRule `json:"rules"`
	ElsePort string       `json:"else_port"`
}

type BranchRule struct {
	Port      string        `json:"port"`
	Condition ConditionExpr `json:"condition"`
}

type ConditionExpr struct {
	Path     string          `json:"path"` //path存储nodeoutputcontext的前缀
	Operator string          `json:"operator"`
	Value    json.RawMessage `json:"value"`
}

// 输入输出上下文结构体（用来让分支节点取工作流目前可以取的数据）
type WorkflowRuntimeContext struct {
	Inputs      map[string]any // workflow.input.xxx
	NodeOutputs map[string]any // node_key.output.xxx
	System      map[string]any // system.xxx
}

//责工作流节点推进

func handeleNotTasknode(ctx context.Context, node *model.WorkflowNode, context WorkflowRuntimeContext) (error, *string) {
	//返回port

	switch node.NodeType {
	case model.WorkflowNodeTypeTask:
		//TODO: 节点是任务节点
	case model.WorkflowNodeTypeBranch:
		//TODO: 节点是分支节点
		//其判断的逻辑写在config里面
		var branchConfig BranchConfig
		err := json.Unmarshal(node.Config, &branchConfig)
		if err != nil {
			return fmt.Errorf("解析分支节点配置失败: %w", err), nil
		}

		for _, rule := range branchConfig.Rules {
			//此时应该是每个contition都满足才行，如果有一个不满足就返回elseport
			//进行条件的判断-先判断一下path的第一位：用来确定是在context的哪个map里匹配
			pathParts := strings.SplitN(rule.Condition.Path, ".", 2)
			switch pathParts[0] {
			case "workflow":
				//todo
			case "system":
				//todo
			default: //是node节点的output
				suc, err := matchCondition(rule.Condition, context.NodeOutputs)
				if err != nil {
					return fmt.Errorf("判断出错:%w", err), nil
				}
				if !suc {
					return nil, &branchConfig.ElsePort
				}

			}

		}
		return nil, &branchConfig.Rules[0].Port //目前暂且认为只有ifelse两个分支

	case model.WorkflowNodeTypeLoop:
		//TODO: 节点是循环节点
	case model.WorkflowNodeTypeParallel:
		//TODO: 节点是并行节点
	}
	return nil, nil

}

func matchCondition(condition ConditionExpr, data map[string]any) (bool, error) {
	actual, exists := lookupConditionPath(data, condition.Path)
	var expected any
	if len(condition.Value) > 0 {
		if err := json.Unmarshal(condition.Value, &expected); err != nil {
			return false, fmt.Errorf("解析条件值失败: %w", err)
		}
	}
	switch condition.Operator {
	case "==":
		return exists && reflect.DeepEqual(actual, expected), nil
	case "!=":
		return !exists || !reflect.DeepEqual(actual, expected), nil
	case ">", ">=", "<", "<=":
		if !exists {
			return false, nil
		}
		left, leftOK := actual.(float64)
		right, rightOK := expected.(float64)
		if !leftOK || !rightOK {
			return false, fmt.Errorf("比较符 %s 仅支持数字", condition.Operator)
		}
		switch condition.Operator {
		case ">":
			return left > right, nil
		case ">=":
			return left >= right, nil
		case "<":
			return left < right, nil
		default:
			return left <= right, nil
		}
	case "in":
		if !exists {
			return false, nil
		}
		if options, ok := expected.([]any); ok {
			for _, option := range options {
				if reflect.DeepEqual(actual, option) {
					return true, nil
				}
			}
			return false, nil
		}
		if haystack, ok := expected.(string); ok {
			if needle, isString := actual.(string); isString {
				return strings.Contains(haystack, needle), nil
			}
		}
		return false, fmt.Errorf("in 操作符的比较值必须是数组或字符串")
	default:
		return false, fmt.Errorf("不支持的比较符: %s", condition.Operator)
	}
}

func lookupConditionPath(data map[string]any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	path = strings.TrimPrefix(path, "$.")
	path = strings.TrimPrefix(path, "$")
	if path == "" {
		return nil, false
	}
	current := data[path]
	if current == nil {
		return nil, false
	}
	return current, true
}

// 寻找该workflowversion的节点的port对应的边连接的边，并处理：这些节点还要进一步判断其前直节点是否全都为success，如果是，
// 就需要为他们创建nodeinstance并且创建taskinstance
// FindPort 查询指定节点的某个出口所连接的后继节点。
// 这里只查找节点，不判断依赖，也不创建实例。
func FindPort(
	ctx context.Context,
	tx *gorm.DB,
	port string,
	node *model.WorkflowNode,
) ([]*model.WorkflowNode, error) {
	if node == nil {
		return nil, fmt.Errorf("节点不能为空")
	}
	if port == "" {
		return nil, fmt.Errorf("分支出口不能为空")
	}

	// 1. 查询当前节点指定出口的所有出边。
	var nodeEdges []*model.WorkflowEdge
	err := tx.WithContext(ctx).
		Where(
			"workflow_version_id = ? AND from_node_key = ? AND from_port = ?",
			node.WorkflowVersionID,
			node.NodeKey,
			port,
		).
		Find(&nodeEdges).Error
	if err != nil {
		return nil, fmt.Errorf("查询分支出口的边失败: %w", err)
	}

	if len(nodeEdges) == 0 {
		return nil, fmt.Errorf("分支出口 %s 没有连接后继节点", port)
	}

	// 2. 从边中提取目标节点的 NodeKey，并去重。
	nodeKeys := make([]string, 0, len(nodeEdges))
	seen := make(map[string]bool, len(nodeEdges))

	for _, edge := range nodeEdges {
		if !seen[edge.ToNodeKey] {
			seen[edge.ToNodeKey] = true
			nodeKeys = append(nodeKeys, edge.ToNodeKey)
		}
	}

	// 3. 根据版本 ID 和目标 NodeKey，批量查询后继节点。
	var nodes []*model.WorkflowNode
	err = tx.WithContext(ctx).
		Where(
			"workflow_version_id = ? AND node_key IN ?",
			node.WorkflowVersionID,
			nodeKeys,
		).
		Find(&nodes).Error
	if err != nil {
		return nil, fmt.Errorf("查询分支后继节点失败: %w", err)
	}

	// 每一个目标 NodeKey 都应该能找到对应节点。
	if len(nodes) != len(nodeKeys) {
		return nil, fmt.Errorf("分支出口 %s 连接了不存在的节点", port)
	}

	return nodes, nil
}

// 查找节点的前置节点们，如果前置节点全都为success，则创建节点实例和任务实例
// HandelAfterNode 检查指定任务节点的前置依赖。
// 满足条件时创建 TaskInstance，并关联已有的 WorkflowNodeInstance。
// 必须在外层事务中调用，返回错误时外层事务应回滚。
func HandelAfterNode(
	ctx context.Context,
	tx *gorm.DB,
	workflowInstanceID uint64,
	node *model.WorkflowNode,
) error {
	if node == nil || workflowInstanceID == 0 {
		return fmt.Errorf("工作流实例 ID 或节点不正确")
	}
	if node.NodeType != model.WorkflowNodeTypeTask {
		return fmt.Errorf("节点 %s 不是任务节点，不能创建任务实例", node.NodeKey)
	}

	// 1. 锁定本次工作流运行，避免同一次运行被并发推进。
	var workflowInstance model.WorkflowInstance
	err := tx.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", workflowInstanceID).
		First(&workflowInstance).Error
	if err != nil {
		return fmt.Errorf("查询工作流实例失败: %w", err)
	}

	// 工作流已经结束，不再创建新任务。
	if workflowInstance.Status != model.WorkflowInstanceStatusRunning {
		return nil
	}
	if node.WorkflowVersionID != workflowInstance.WorkflowVersionID {
		return fmt.Errorf("节点不属于本次运行的工作流版本")
	}

	// 2. 锁定目标节点实例。它在工作流启动时就已创建。
	var nodeInstance model.WorkflowNodeInstance
	err = tx.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where(
			"workflow_instance_id = ? AND workflow_node_id = ?",
			workflowInstanceID,
			node.ID,
		).
		First(&nodeInstance).Error
	if err != nil {
		return fmt.Errorf("查询目标节点实例失败: %w", err)
	}

	// 已经推进过或已经结束，不能重复创建任务。
	if nodeInstance.Status != model.WorkflowNodeInstanceStatusWaiting {
		return nil
	}
	if nodeInstance.TaskInstanceID != nil {
		return fmt.Errorf("等待中的节点 %s 已关联任务实例", node.NodeKey)
	}

	// 3. 查询所有指向目标节点的入边。
	var incomingEdges []model.WorkflowEdge
	err = tx.WithContext(ctx).
		Where(
			"workflow_version_id = ? AND to_node_key = ?",
			node.WorkflowVersionID,
			node.NodeKey,
		).
		Find(&incomingEdges).Error
	if err != nil {
		return fmt.Errorf("查询节点入边失败: %w", err)
	}

	// 4. 逐个检查前置节点。
	for _, edge := range incomingEdges {
		// 查询前置节点定义，确定它是不是分支节点。
		var predecessor model.WorkflowNode
		err = tx.WithContext(ctx).
			Where(
				"workflow_version_id = ? AND node_key = ?",
				node.WorkflowVersionID,
				edge.FromNodeKey,
			).
			First(&predecessor).Error
		if err != nil {
			return fmt.Errorf("查询前置节点 %s 失败: %w", edge.FromNodeKey, err)
		}

		// 必须限定本次运行，不能拿其他运行的成功状态来判断。
		var predecessorInstance model.WorkflowNodeInstance
		err = tx.WithContext(ctx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"workflow_instance_id = ? AND workflow_node_id = ?",
				workflowInstanceID,
				predecessor.ID,
			).
			First(&predecessorInstance).Error
		if err != nil {
			return fmt.Errorf("查询前置节点实例失败: %w", err)
		}

		// 尚未全部成功：本次不推进，不属于数据库错误。
		if predecessorInstance.Status != model.WorkflowNodeInstanceStatusSuccess {
			return nil
		}

		// 分支成功还不够，还必须确认指向当前节点的出口被选中了。
		if predecessor.NodeType == model.WorkflowNodeTypeBranch {
			var selectedPorts []string
			if err := json.Unmarshal(
				predecessorInstance.SelectedPorts,
				&selectedPorts,
			); err != nil {
				return fmt.Errorf("解析前置分支选中出口失败: %w", err)
			}

			selected := false
			for _, port := range selectedPorts {
				if port == edge.FromPort {
					selected = true
					break
				}
			}

			if !selected {
				return nil
			}
		}
	}

	// 5. 全部依赖满足，使用节点保存的配置快照创建任务。
	now := time.Now().UTC()

	taskInstance := &model.TaskInstance{
		TaskDefinitionID:     node.TaskDefinitionID,
		UserID:               workflowInstance.UserID,
		DefinitionVersion:    1,
		TriggerType:          model.TriggerTypeWorkflow,
		ScheduledAt:          &now,
		Status:               model.TaskInstanceStatusPending,
		TaskType:             node.TaskTypeSnapshot,
		PayloadSnapshot:      node.PayloadSnapshot,
		TimeoutSeconds:       node.TimeoutSeconds,
		MaxRetry:             node.MaxRetry,
		RetryIntervalSeconds: node.RetryIntervalSeconds,
		CreatedAt:            now,
	}

	if err := tx.WithContext(ctx).Create(taskInstance).Error; err != nil {
		return fmt.Errorf("创建后继任务实例失败: %w", err)
	}

	// 6. 关联已有的节点实例。
	// 节点层面的 RUNNING 表示已经进入执行流程；
	// TaskInstance 仍然是 PENDING，等待 Worker 领取。
	result := tx.WithContext(ctx).
		Model(&model.WorkflowNodeInstance{}).
		Where(
			"id = ? AND status = ? AND task_instance_id IS NULL",
			nodeInstance.ID,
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
		return fmt.Errorf("节点 %s 状态已发生变化", node.NodeKey)
	}

	return nil
}

// SetSKip 设置节点没命中的port边的后续节点全部为skip
func SetSKip(ctx context.Context, node *model.WorkflowNode, port string, tx *gorm.DB, workflowInstanceID uint64) error {
	if node == nil || node.NodeType != model.WorkflowNodeTypeBranch {
		return fmt.Errorf("只能跳过条件分支未命中的路径")
	}
	var allnodes []*model.WorkflowNode
	var alledges []*model.WorkflowEdge
	err := tx.WithContext(ctx).Where("workflow_version_id = ?", node.WorkflowVersionID).Find(&allnodes).Error
	if err != nil {
		return fmt.Errorf("查询节点失败: %w", err)
	}
	err = tx.WithContext(ctx).Where("workflow_version_id = ?", node.WorkflowVersionID).Find(&alledges).Error
	if err != nil {
		return fmt.Errorf("查询连线失败: %w", err)
	}
	var instances []model.WorkflowNodeInstance
	if err := tx.WithContext(ctx).Where("workflow_instance_id = ?", workflowInstanceID).Find(&instances).Error; err != nil {
		return fmt.Errorf("查询节点运行状态失败: %w", err)
	}
	nodeMap := make(map[string]*model.WorkflowNode, len(allnodes))
	incoming := make(map[string][]*model.WorkflowEdge, len(allnodes))
	outgoing := make(map[string][]*model.WorkflowEdge, len(allnodes))
	for _, edge := range alledges {
		incoming[edge.ToNodeKey] = append(incoming[edge.ToNodeKey], edge)
		outgoing[edge.FromNodeKey] = append(outgoing[edge.FromNodeKey], edge)
	}
	instanceByKey := make(map[string]model.WorkflowNodeInstance, len(instances))
	for _, instance := range instances {
		instanceByKey[instance.NodeKey] = instance
	}
	for _, definition := range allnodes {
		nodeMap[definition.NodeKey] = definition
	}
	branchInstance := instanceByKey[node.NodeKey]
	selected, _ := json.Marshal([]string{port})
	branchInstance.Status = model.WorkflowNodeInstanceStatusSuccess
	branchInstance.SelectedPorts = selected
	instanceByKey[node.NodeKey] = branchInstance

	var skipPath func(string) error
	skipPath = func(nodeKey string) error {
		definition := nodeMap[nodeKey]
		instance, ok := instanceByKey[nodeKey]
		if definition == nil || !ok || instance.Status != model.WorkflowNodeInstanceStatusWaiting {
			return nil
		}
		for _, edge := range incoming[nodeKey] {
			predecessor := nodeMap[edge.FromNodeKey]
			predecessorInstance, exists := instanceByKey[edge.FromNodeKey]
			if predecessor == nil || !exists {
				continue
			}
			viable := predecessorInstance.Status == model.WorkflowNodeInstanceStatusWaiting || predecessorInstance.Status == model.WorkflowNodeInstanceStatusRunning || predecessorInstance.Status == model.WorkflowNodeInstanceStatusSuccess
			if predecessor.NodeType == model.WorkflowNodeTypeBranch && predecessorInstance.Status == model.WorkflowNodeInstanceStatusSuccess {
				var ports []string
				if err := json.Unmarshal(predecessorInstance.SelectedPorts, &ports); err != nil {
					return fmt.Errorf("解析前置分支出口失败: %w", err)
				}
				viable = false
				for _, selectedPort := range ports {
					if selectedPort == edge.FromPort {
						viable = true
						break
					}
				}
			}
			if viable {
				return nil
			}
		}
		now := time.Now().UTC()
		result := tx.WithContext(ctx).Model(&model.WorkflowNodeInstance{}).
			Where("workflow_instance_id = ? AND workflow_node_id = ? AND status = ?", workflowInstanceID, definition.ID, model.WorkflowNodeInstanceStatusWaiting).
			Updates(map[string]any{"status": model.WorkflowNodeInstanceStatusSkipped, "finished_at": now, "updated_at": now, "error_message": "分支路径未被选中"})
		if result.Error != nil {
			return fmt.Errorf("更新节点实例状态失败: %w", result.Error)
		}
		if result.RowsAffected == 1 {
			instance.Status = model.WorkflowNodeInstanceStatusSkipped
			instanceByKey[nodeKey] = instance
			for _, edge := range outgoing[nodeKey] {
				if err := skipPath(edge.ToNodeKey); err != nil {
					return err
				}
			}
		}
		return nil
	}

	for _, edge := range outgoing[node.NodeKey] {
		if edge.FromPort != port {
			if err := skipPath(edge.ToNodeKey); err != nil {
				return fmt.Errorf("跳过未命中分支路径失败: %w", err)
			}
		}
	}
	return nil
}

// 分支需要传入判断上下文，该方法用来构造 当前先只把output输入进去
func BuildWorkflowRuntimeContext(ctx context.Context, tx *gorm.DB, workflowInstanceID uint64) (*WorkflowRuntimeContext, error) {
	var nodes []*model.WorkflowNodeInstance

	err := tx.WithContext(ctx).
		Select("node_key", "output").
		Where(
			"workflow_instance_id = ? AND status = ?",
			workflowInstanceID,
			model.WorkflowNodeInstanceStatusSuccess,
		).
		Find(&nodes).Error
	if err != nil {
		return nil, fmt.Errorf("查询已成功节点输出失败: %w", err)
	}
	//遍历nodes找到success的并将其output输入进去
	nodeoutputs := make(map[string]any)
	for _, node := range nodes {
		var value any //用来解析json
		_ = json.Unmarshal(node.Output, &value)
		prefix := node.NodeKey + ".output"
		flattenJSON(nodeoutputs, prefix, value)

	}
	context := &WorkflowRuntimeContext{
		NodeOutputs: nodeoutputs,
	}
	return context, nil

}

// 拆解json为xxx.xxx.xxx:xxx这种map
func flattenJSON(
	target map[string]any, //最终保存结果的map
	prefix string, //路径前缀，随着递归改变
	value any,
) {
	switch current := value.(type) {
	case map[string]any:
		// 保存当前对象本身，支持读取 query_order.output.customer
		target[prefix] = current

		for key, child := range current {
			childPrefix := prefix + "." + key
			flattenJSON(target, childPrefix, child)
		}

	case []any:
		// 保存数组本身
		target[prefix] = current

		// 同时支持通过下标访问数组元素：
		// items.0、items.1
		for index, child := range current {
			childPrefix := fmt.Sprintf("%s.%d", prefix, index)
			flattenJSON(target, childPrefix, child)
		}

	default:
		// string、float64、bool、nil 等基本类型
		target[prefix] = current
	}
}
