package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"context"
	"fmt"
	"strings"
)

// repo=========================
type nodeRepository interface {
	CreateNode(ctx context.Context, node *model.WorkflowNode) (*model.WorkflowNode, error)
}
type definitionRepository interface {
	FindDefinitionByIDAndUserID(
		ctx context.Context,
		definitionID uint64,
		userID uint64,
	) (*model.WorkflowDefinition, error)
}
type taskRepository interface {
	FindByIDAndUserID(ctx context.Context, taskID uint64, userID uint64) (*model.TaskDefinition, error)
}
type versionRepository interface {
	FindVersionByIDAndDefinitionID(
		ctx context.Context,
		versionID uint64,
		definitionID uint64,
	) (*model.WorkflowVersion, error)
}

type nodeService struct {
	repository           nodeRepository
	definitionRepository definitionRepository
	taskRepository       taskRepository
	versionRepository    versionRepository
}

// =======================================
func NewNodeService(repository nodeRepository, definitionRepo definitionRepository, taskRepo taskRepository, versionRepo versionRepository) *nodeService {
	return &nodeService{
		repository:           repository,
		definitionRepository: definitionRepo,
		taskRepository:       taskRepo,
		versionRepository:    versionRepo,
	}
}

// 输入输出==========================================
type CreateNodeInput struct {
	UserID               uint64
	WorkflowVersionID    uint64
	TaskDefinitionID     uint64
	Name                 string
	WorkflowDefinitionID uint64

	// TaskTypeSnapshot     model.TaskType
	// PayloadSnapshot      datatypes.JSON
	// TimeoutSeconds       int
	// MaxRetry             int
	// RetryIntervalSeconds int
	NodeKey string
}

func (s *nodeService) CreateNode(ctx context.Context, input *CreateNodeInput) (*model.WorkflowNode, error) {
	//校验输入合法
	if input == nil {
		return nil, apperror.InvalidParams("创建工作流节点输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 ||
		input.WorkflowVersionID == 0 ||
		input.TaskDefinitionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID、版本 ID 和任务定义 ID 都不能为空")
	}

	nodeKey := strings.TrimSpace(input.NodeKey)
	if nodeKey == "" || len(nodeKey) > 128 {
		return nil, apperror.InvalidParams("节点 key 长度必须为 1 到 128 个字符")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len(name) > 128 {
		return nil, apperror.InvalidParams("节点名称长度必须为 1 到 128 个字符")
	}
	if s.repository == nil ||
		s.definitionRepository == nil ||
		s.taskRepository == nil ||
		s.versionRepository == nil {
		return nil, apperror.Internal(fmt.Errorf("工作流节点服务仓库未配置"))
	}

	//查询数据库合法
	//1.确认definition、task属于该用户
	definition, err := s.definitionRepository.FindDefinitionByIDAndUserID(ctx, input.WorkflowDefinitionID, input.UserID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}
	if !(definition.Status == model.WorkflowDefinitionStatusActive) {
		return nil, apperror.TaskStateConflict("工作流定义状态错误")
	}
	if definition.UserID != input.UserID {
		return nil, apperror.Internal(fmt.Errorf("用户非法操作"))
	}
	task, err := s.taskRepository.FindByIDAndUserID(ctx, input.TaskDefinitionID, input.UserID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询任务定义失败: %w", err))
	}
	if task.UserID != input.UserID {
		return nil, apperror.Internal(fmt.Errorf("用户非法操作"))
	}
	//2。查询version 确认状态为draft、且属于definition
	version, err := s.versionRepository.FindVersionByIDAndDefinitionID(ctx, input.WorkflowVersionID, definition.ID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流版本失败: %w", err))
	}
	if version.Status != model.WorkflowVersionStatusDraft {
		return nil, apperror.TaskStateConflict("工作流版本状态错误")
	}
	if version.WorkflowDefinitionID != definition.ID {
		return nil, apperror.TaskStateConflict("工作流版本不属于该工作流定义")
	}

	//构建repo输入
	node := &model.WorkflowNode{
		Name:                 name,
		WorkflowVersionID:    input.WorkflowVersionID,
		TaskDefinitionID:     input.TaskDefinitionID,
		TaskTypeSnapshot:     task.TaskType,
		PayloadSnapshot:      task.Payload,
		OutputSchema:         task.OutputSchema,
		TimeoutSeconds:       task.TimeoutSeconds,
		RetryIntervalSeconds: task.RetryIntervalSeconds,
		MaxRetry:             task.MaxRetry,
		NodeKey:              nodeKey,
		NodeType:             model.WorkflowNodeTypeTask,
	}

	//调用repo方法返回结果

	workflownode, err := s.repository.CreateNode(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("创建repo错误%w", err)
	}

	return workflownode, nil
}

//低头看手机缴费呢 一抬头看见聊天框多了一行字像不像arg旁边电脑也很像老公我要把你的钱都偷走不让你缴不理我 我在缴费呢妹妹后吧拜拜
