package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"context"
	"fmt"
	"strings"
)

// ==repo=================================
type versionrepository interface {
	FindVersionByIDAndDefinitionID(
		ctx context.Context,
		versionID uint64,
		definitionID uint64,
	) (*model.WorkflowVersion, error)
}

type noderepository interface {
	FindNodeByWorkflowVersionIDAndNodeKey(ctx context.Context, workflowVersionID uint64, nodeKey string) (*model.WorkflowNode, error)
}

type edgeRepository interface {
	CreateEdge(ctx context.Context, edge *model.WorkflowEdge) error
}

type edgeService struct {
	repository        edgeRepository
	versionRepository versionrepository
	nodeRepository    noderepository
}

// ==========================================
type CreateEdgeInput struct {
	UserID               uint64
	WorkflowDefinitionID uint64
	WorkflowVersionID    uint64
	FromNodeKey          string
	ToNodeKey            string
}

func NewEdgeService(repository edgeRepository, versionRepo versionrepository, nodeRepository noderepository) *edgeService {
	return &edgeService{
		repository:        repository,
		versionRepository: versionRepo,
		nodeRepository:    nodeRepository}
}

func (s *edgeService) CreateEdge(ctx context.Context, input *CreateEdgeInput) (*model.WorkflowEdge, error) {
	//检查输入合法
	if input == nil {
		return nil, apperror.InvalidParams("创建工作流边输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID 不正确")
	}
	if input.WorkflowVersionID == 0 {
		return nil, apperror.InvalidParams("工作流版本 ID 不正确")
	}

	fromNodeKey := strings.TrimSpace(input.FromNodeKey)
	toNodeKey := strings.TrimSpace(input.ToNodeKey)
	if fromNodeKey == "" || toNodeKey == "" {
		return nil, apperror.InvalidParams("边的起点和终点 NodeKey 不能为空")
	}
	if len(fromNodeKey) > 128 || len(toNodeKey) > 128 {
		return nil, apperror.InvalidParams("NodeKey 长度不能超过 128 个字符")
	}
	if fromNodeKey == toNodeKey {
		return nil, apperror.InvalidParams("边的起点和终点不能是同一个节点")
	}
	if s.versionRepository == nil || s.repository == nil {
		return nil, apperror.Internal(fmt.Errorf("工作流边服务仓库未配置"))
	}

	//1.检查version是否为该用户所有、状态是否为draft
	version, err := s.versionRepository.FindVersionByIDAndDefinitionID(ctx, input.WorkflowVersionID, input.WorkflowDefinitionID)
	if err != nil {
		return nil, fmt.Errorf("检查版本失败: %w", err)
	}
	if version.Status != model.WorkflowVersionStatusDraft {
		return nil, apperror.TaskStateConflict("工作流版本状态错误")
	}
	if version.WorkflowDefinitionID != input.WorkflowDefinitionID {
		return nil, apperror.TaskStateConflict("工作流版本不属于该工作流定义")
	}

	//2.两个key都在同一版本中
	//查询node进行对比
	var fromNode *model.WorkflowNode
	fromNode, err = s.nodeRepository.FindNodeByWorkflowVersionIDAndNodeKey(ctx, input.WorkflowVersionID, fromNodeKey)
	if err != nil {
		return nil, fmt.Errorf("查询起点node失败: %w", err)
	}
	var toNode *model.WorkflowNode
	toNode, err = s.nodeRepository.FindNodeByWorkflowVersionIDAndNodeKey(ctx, input.WorkflowVersionID, toNodeKey)
	if err != nil {
		return nil, fmt.Errorf("查询终点node失败: %w", err)
	}
	if fromNode.WorkflowVersionID != toNode.WorkflowVersionID {
		return nil, apperror.InvalidParams("两个节点不在同一版本中")
	}

	//构建repo的输入模型
	edge := &model.WorkflowEdge{
		FromNodeKey:       fromNodeKey,
		ToNodeKey:         toNodeKey,
		WorkflowVersionID: input.WorkflowVersionID,
	}

	//调用repo方法返回
	err = s.repository.CreateEdge(ctx, edge)
	if err != nil {
		return nil, fmt.Errorf("创建repo错误%w", err)
	}
	return edge, nil

}
