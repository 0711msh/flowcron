package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/repository"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type workflowRunRepository interface {
	RunVersion(ctx context.Context, input *repository.RunInput) error
}

type workflowVersionRepository interface {
	FindLatestVersionNo(
		ctx context.Context,
		definitionID uint64,
	) (int, error)

	FindVersionByIDAndDefinitionID(
		ctx context.Context,
		versionID uint64,
		definitionID uint64,
	) (*model.WorkflowVersion, error)
	FindByDefinitionID(ctx context.Context, definitionID uint64, offset int, limit int) ([]*model.WorkflowVersion, int64, error)
	DeleteVersion(ctx context.Context, versionID uint64, definitionID uint64) (bool, error)

	CreateNewVersion(
		ctx context.Context,
		version *model.WorkflowVersion,
	) (*model.WorkflowVersion, error)

	UpdateVersionStatus(
		ctx context.Context,
		versionID uint64,
		definitionID uint64,
		newStatus model.WorkflowVersionStatus,
	) error

	SaveDraftVersion(
		ctx context.Context,
		input *repository.SaveDraftVersionInput,
	) error
}

type workflowDefinitionRepository interface {
	FindDefinitionByIDAndUserID(
		ctx context.Context,
		definitionID uint64,
		userID uint64,
	) (*model.WorkflowDefinition, error)
}

type workflowNodeRepository interface {
	FindNodesByVersionID(ctx context.Context, workflowVersionID uint64) ([]*model.WorkflowNode, error)
}
type workflowEdgeRepository interface {
	FindEdgesByVersionID(ctx context.Context, workflowVersionID uint64) ([]*model.WorkflowEdge, error)
}

//===

type WorkflowVersionService struct {
	repository           workflowVersionRepository
	definitionRepository workflowDefinitionRepository
	nodeRepository       workflowNodeRepository
	edgeRepository       workflowEdgeRepository
	runRepository        workflowRunRepository
	redisClient          *redis.Client
}

func NewWorkflowVersionService(
	repository workflowVersionRepository,
	definitionRepository workflowDefinitionRepository,
	nodeRepository workflowNodeRepository,
	edgeRepository workflowEdgeRepository,
	runRepository workflowRunRepository,
	redisClient *redis.Client,
) *WorkflowVersionService {
	return &WorkflowVersionService{
		repository:           repository,
		definitionRepository: definitionRepository,
		nodeRepository:       nodeRepository,
		edgeRepository:       edgeRepository,
		runRepository:        runRepository,
		redisClient:          redisClient,
	}
}

// 输入输出
type CreateNewVersionInput struct {
	//创建新version 需要definitionid 新创建的version的status都是draft
	WorkflowDefinitionID uint64
	UserID               uint64
}

type FindVersionByIDInput struct {
	WorkflowDefinitionID uint64
	VersionID            uint64
	UserID               uint64
}

type ListVersionsInput struct {
	WorkflowDefinitionID uint64
	UserID               uint64
	Page                 int
	PageSize             int
}

type ListVersionsOutput struct {
	Items    []*model.WorkflowVersion `json:"items"`
	Page     int                      `json:"page"`
	PageSize int                      `json:"page_size"`
	Total    int64                    `json:"total"`
}

type GetVersionGraphInput struct {
	WorkflowDefinitionID uint64
	VersionID            uint64
	UserID               uint64
}

type WorkflowVersionGraph struct {
	Version *model.WorkflowVersion `json:"version"`
	Nodes   []*model.WorkflowNode  `json:"nodes"`
	Edges   []*model.WorkflowEdge  `json:"edges"`
}

// publishedGraphCache 只缓存发布版本的节点和边。
// 版本状态和用户归属每次仍从 MySQL 查询，避免缓存旧的元信息绕过权限校验。
type publishedGraphCache struct {
	Nodes []*model.WorkflowNode `json:"nodes"`
	Edges []*model.WorkflowEdge `json:"edges"`
}

const (
	defaultWorkflowVersionPageSize = 20
	maxWorkflowVersionPageSize     = 100
)

type PublishVersionInput struct {
	WorkflowDefinitionID uint64
	VersionID            uint64
	UserID               uint64
}

type RunVersionInput struct {
	WorkflowDefinitionID uint64
	VersionID            uint64
	UserID               uint64
}

type SaveDraftVersionInput struct {
	WorkflowDefinitionID uint64
	VersionID            uint64
	UserID               uint64
	Nodes                []*model.WorkflowNode
	Edges                []*model.WorkflowEdge
}

type DeleteVersionInput struct {
	WorkflowDefinitionID uint64
	VersionID            uint64
	UserID               uint64
}

const publishedGraphKeyPref = "flowcron:workflow:published-graph:"

// 方法===============================
func (s *WorkflowVersionService) CreateNewVersion(ctx context.Context, input *CreateNewVersionInput) (*model.WorkflowVersion, error) {
	if input == nil {
		return nil, apperror.InvalidParams("创建工作流版本输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID 不正确")
	}
	if s.definitionRepository == nil || s.repository == nil {
		return nil, apperror.Internal(errors.New("工作流版本服务仓库未配置"))
	}

	var workflowVersion model.WorkflowVersion
	//查询userid是否有该definition\是否active
	definition, err := s.definitionRepository.FindDefinitionByIDAndUserID(ctx, input.WorkflowDefinitionID, input.UserID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.WorkflowDefinitionNotFound()
		}
		return nil, apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}
	if definition.Status != model.WorkflowDefinitionStatusActive {
		return nil, apperror.TaskStateConflict("工作流定义已归档，不能创建新版本")
	}
	//查询最大的版本号并加一
	version, err := s.repository.FindLatestVersionNo(ctx, input.WorkflowDefinitionID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流最新版本号失败: %w", err))
	}
	version += 1
	//构建对象
	now := time.Now().UTC()
	workflowVersion = model.WorkflowVersion{
		WorkflowDefinitionID: input.WorkflowDefinitionID,
		VersionNo:            version,
		Status:               model.WorkflowVersionStatusDraft,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	//调用repository方法

	createdVersion, err := s.repository.CreateNewVersion(ctx, &workflowVersion)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("创建工作流版本失败: %w", err))
	}
	return createdVersion, nil

}

// DeleteVersion 逻辑删除一个工作流版本，保留节点、边和历史运行记录。
func (s *WorkflowVersionService) DeleteVersion(ctx context.Context, input *DeleteVersionInput) error {
	if input == nil {
		return apperror.InvalidParams("删除工作流版本输入不能为空")
	}
	if input.UserID == 0 {
		return apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 || input.VersionID == 0 {
		return apperror.InvalidParams("工作流定义 ID 或版本 ID 不正确")
	}
	if s.definitionRepository == nil || s.repository == nil {
		return apperror.Internal(errors.New("工作流版本服务仓库未配置"))
	}
	if _, err := s.definitionRepository.FindDefinitionByIDAndUserID(ctx, input.WorkflowDefinitionID, input.UserID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperror.WorkflowDefinitionNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}
	if _, err := s.repository.FindVersionByIDAndDefinitionID(ctx, input.VersionID, input.WorkflowDefinitionID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperror.WorkflowVersionNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询工作流版本失败: %w", err))
	}
	deleted, err := s.repository.DeleteVersion(ctx, input.VersionID, input.WorkflowDefinitionID)
	if err != nil {
		return apperror.Internal(fmt.Errorf("删除工作流版本失败: %w", err))
	}
	if !deleted {
		return apperror.WorkflowVersionNotFound()
	}
	return nil
}

func (s *WorkflowVersionService) FindVersionByID(
	ctx context.Context,
	input *FindVersionByIDInput,
) (*model.WorkflowVersion, error) {
	if input == nil {
		return nil, apperror.InvalidParams("查询工作流版本输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 || input.VersionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID 或版本 ID 不正确")
	}
	if s.definitionRepository == nil || s.repository == nil {
		return nil, apperror.Internal(errors.New("工作流版本服务仓库未配置"))
	}

	// 先确认工作流定义属于当前用户，避免仅凭 ID 读取其他用户的数据。
	_, err := s.definitionRepository.FindDefinitionByIDAndUserID(
		ctx,
		input.WorkflowDefinitionID,
		input.UserID,
	)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.WorkflowDefinitionNotFound()
		}
		return nil, apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}

	version, err := s.repository.FindVersionByIDAndDefinitionID(
		ctx,
		input.VersionID,
		input.WorkflowDefinitionID,
	)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.WorkflowVersionNotFound()
		}
		return nil, apperror.Internal(fmt.Errorf("查询工作流版本失败: %w", err))
	}
	return version, nil
}

// ListVersions 查询某个工作流下的版本元信息，不返回节点和边。
func (s *WorkflowVersionService) ListVersions(ctx context.Context, input *ListVersionsInput) (*ListVersionsOutput, error) {
	if input == nil {
		return nil, apperror.InvalidParams("查询工作流版本列表输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID 不正确")
	}
	if input.Page == 0 {
		input.Page = 1
	}
	if input.PageSize == 0 {
		input.PageSize = defaultWorkflowVersionPageSize
	}
	if input.Page < 1 {
		return nil, apperror.InvalidParams("page 必须大于 0")
	}
	if input.PageSize < 1 || input.PageSize > maxWorkflowVersionPageSize {
		return nil, apperror.InvalidParams("page_size 必须在 1 到 100 之间")
	}
	if s.definitionRepository == nil || s.repository == nil {
		return nil, apperror.Internal(errors.New("工作流版本服务仓库未配置"))
	}

	if _, err := s.definitionRepository.FindDefinitionByIDAndUserID(ctx, input.WorkflowDefinitionID, input.UserID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.WorkflowDefinitionNotFound()
		}
		return nil, apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}

	versions, total, err := s.repository.FindByDefinitionID(
		ctx,
		input.WorkflowDefinitionID,
		(input.Page-1)*input.PageSize,
		input.PageSize,
	)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流版本列表失败: %w", err))
	}
	if versions == nil {
		versions = make([]*model.WorkflowVersion, 0)
	}
	return &ListVersionsOutput{Items: versions, Page: input.Page, PageSize: input.PageSize, Total: total}, nil
}

// GetVersionGraph 查询某个版本的元信息、节点和边，供前端恢复画布。
// 11/17 此部分接入redis。redis缓存已经publish的图信息便于快速恢复(只针对publish的图)
func (s *WorkflowVersionService) GetVersionGraph(ctx context.Context, input *GetVersionGraphInput) (*WorkflowVersionGraph, error) {
	if input == nil {
		return nil, apperror.InvalidParams("查询工作流版本图输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 || input.VersionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID 或版本 ID 不正确")
	}
	// 必须先从 MySQL 校验用户归属和版本状态，不能让 Redis 命中绕过数据隔离。
	version, err := s.FindVersionByID(ctx, &FindVersionByIDInput{
		WorkflowDefinitionID: input.WorkflowDefinitionID,
		VersionID:            input.VersionID,
		UserID:               input.UserID,
	})
	if err != nil {
		return nil, err
	}

	// 草稿仍可能被保存修改，因此不读写发布图缓存。
	usePublishedCache := version.Status == model.WorkflowVersionStatusPublished
	key := publishedGraphKeyPref + strconv.FormatUint(input.VersionID, 10)
	if usePublishedCache && s.redisClient != nil {
		cached, cacheErr := s.redisClient.Get(ctx, key).Result()
		if cacheErr == nil && cached != "" {
			var cachedGraph publishedGraphCache
			if err := json.Unmarshal([]byte(cached), &cachedGraph); err == nil {
				return &WorkflowVersionGraph{
					Version: version,
					Nodes:   cachedGraph.Nodes,
					Edges:   cachedGraph.Edges,
				}, nil
			}
			// 缓存不存在、读取失败或 JSON 损坏时，统一回源 MySQL。
		}
	}

	if s.nodeRepository == nil || s.edgeRepository == nil {
		return nil, apperror.Internal(errors.New("工作流图仓库未配置"))
	}

	nodes, err := s.nodeRepository.FindNodesByVersionID(ctx, version.ID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流节点失败: %w", err))
	}
	edges, err := s.edgeRepository.FindEdgesByVersionID(ctx, version.ID)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流边失败: %w", err))
	}
	if nodes == nil {
		nodes = make([]*model.WorkflowNode, 0)
	}
	if edges == nil {
		edges = make([]*model.WorkflowEdge, 0)
	}
	graph := &WorkflowVersionGraph{Version: version, Nodes: nodes, Edges: edges}

	// 只有已发布版本才回填缓存；Redis 写入失败不影响 MySQL 查询结果返回。
	if usePublishedCache && s.redisClient != nil {
		cacheValue, marshalErr := json.Marshal(&publishedGraphCache{Nodes: nodes, Edges: edges})
		if marshalErr == nil {
			_ = s.redisClient.Set(ctx, key, cacheValue, time.Hour).Err()
		}
	}
	return graph, nil
}

// 发布version
func (s *WorkflowVersionService) PublishVersion(ctx context.Context, input *PublishVersionInput) error {
	//输入校验：包括合法性校验以及归属校验
	if input == nil {
		return apperror.InvalidParams("发布工作流版本输入不能为空")
	}
	if input.UserID == 0 {
		return apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 || input.VersionID == 0 {
		return apperror.InvalidParams("工作流定义 ID 或版本 ID 不正确")
	}
	//确认工作流定义属于用户、版本id属于工作流
	workflowdefinition, err0 := s.definitionRepository.FindDefinitionByIDAndUserID(
		ctx,
		input.WorkflowDefinitionID,
		input.UserID,
	)
	if err0 != nil {
		if errors.Is(err0, gorm.ErrRecordNotFound) {
			return apperror.WorkflowDefinitionNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err0))
	}
	if workflowdefinition.Status != model.WorkflowDefinitionStatusActive {
		return apperror.TaskStateConflict("工作流定义已归档，不能发布")
	}
	if workflowdefinition.UserID != input.UserID {
		return apperror.Internal(fmt.Errorf("用户非法操作"))
	}
	version, err1 := s.repository.FindVersionByIDAndDefinitionID(
		ctx,
		input.VersionID,
		input.WorkflowDefinitionID,
	)
	if err1 != nil {
		if errors.Is(err1, gorm.ErrRecordNotFound) {
			return apperror.WorkflowVersionNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询工作流版本失败: %w", err1))
	}
	if version.Status != model.WorkflowVersionStatusDraft {
		return apperror.TaskStateConflict("工作流版本状态错误")
	}

	//查询所有点和边 点：根据versionnode
	var nodes []*model.WorkflowNode
	var edges []*model.WorkflowEdge
	var err error

	nodes, err = s.nodeRepository.FindNodesByVersionID(ctx, input.VersionID)
	if err != nil {
		return apperror.Internal(fmt.Errorf("查询工作流节点失败: %w", err))
	}
	edges, err = s.edgeRepository.FindEdgesByVersionID(ctx, input.VersionID)
	if err != nil {
		return apperror.Internal(fmt.Errorf("查询工作流边失败: %w", err))
	}
	//判断是否存在环
	err = ValidateWorkflowDAG(nodes, edges)
	if err != nil {
		return apperror.InvalidParams(fmt.Sprintf("工作流存在环: %v", err))
	}
	if err := validateWorkflowBranchGraph(nodes, edges); err != nil {
		return apperror.InvalidParams(err.Error())
	}

	//更新version状态为published

	err = s.repository.UpdateVersionStatus(ctx, input.VersionID, input.WorkflowDefinitionID, model.WorkflowVersionStatusPublished)
	if err != nil {
		return apperror.Internal(fmt.Errorf("更新工作流版本状态失败: %w", err))
	}
	return nil

}

func validateWorkflowBranchGraph(nodes []*model.WorkflowNode, edges []*model.WorkflowEdge) error {
	nodeByKey := make(map[string]*model.WorkflowNode, len(nodes))
	for _, node := range nodes {
		if node == nil || strings.TrimSpace(node.NodeKey) == "" {
			return fmt.Errorf("节点标识不能为空")
		}
		if _, exists := nodeByKey[node.NodeKey]; exists {
			return fmt.Errorf("节点标识 %s 重复", node.NodeKey)
		}
		if node.NodeType != model.WorkflowNodeTypeTask && node.NodeType != model.WorkflowNodeTypeBranch {
			return fmt.Errorf("节点 %s 使用了暂不支持的类型 %s", node.NodeKey, node.NodeType)
		}
		nodeByKey[node.NodeKey] = node
	}

	incoming := make(map[string][]*model.WorkflowEdge, len(nodes))
	outgoing := make(map[string][]*model.WorkflowEdge, len(nodes))
	seenEdges := make(map[string]struct{}, len(edges))
	for _, edge := range edges {
		if edge == nil || nodeByKey[edge.FromNodeKey] == nil || nodeByKey[edge.ToNodeKey] == nil {
			return fmt.Errorf("连线引用了不存在的节点")
		}
		identity := edge.FromNodeKey + "\x00" + edge.ToNodeKey
		if _, exists := seenEdges[identity]; exists {
			return fmt.Errorf("节点 %s 到 %s 只能创建一条连线", edge.FromNodeKey, edge.ToNodeKey)
		}
		seenEdges[identity] = struct{}{}
		from := nodeByKey[edge.FromNodeKey]
		if from.NodeType == model.WorkflowNodeTypeTask && edge.FromPort != "" {
			return fmt.Errorf("任务节点 %s 不支持出口标识", from.NodeKey)
		}
		incoming[edge.ToNodeKey] = append(incoming[edge.ToNodeKey], edge)
		outgoing[edge.FromNodeKey] = append(outgoing[edge.FromNodeKey], edge)
	}

	for _, node := range nodes {
		if node.NodeType == model.WorkflowNodeTypeTask {
			continue
		}
		if len(incoming[node.NodeKey]) != 1 {
			return fmt.Errorf("条件分支 %s 必须且只能有一个前置任务", node.NodeKey)
		}
		if nodeByKey[incoming[node.NodeKey][0].FromNodeKey].NodeType != model.WorkflowNodeTypeTask {
			return fmt.Errorf("条件分支 %s 必须直接读取任务节点的输出", node.NodeKey)
		}
		if len(outgoing[node.NodeKey]) == 0 {
			return fmt.Errorf("条件分支 %s 至少需要一个已连接的出口", node.NodeKey)
		}
		var config repository.BranchConfig
		if err := json.Unmarshal(node.Config, &config); err != nil {
			return fmt.Errorf("条件分支 %s 配置无效: %v", node.NodeKey, err)
		}
		elsePort := strings.TrimSpace(config.ElsePort)
		if elsePort == "" {
			return fmt.Errorf("条件分支 %s 缺少 ELSE 出口", node.NodeKey)
		}
		ports := map[string]struct{}{elsePort: {}}
		for _, rule := range config.Rules {
			port := strings.TrimSpace(rule.Port)
			if port == "" || strings.TrimSpace(rule.Condition.Path) == "" {
				return fmt.Errorf("条件分支 %s 的出口和字段路径不能为空", node.NodeKey)
			}
			if _, exists := ports[port]; exists {
				return fmt.Errorf("条件分支 %s 存在重复出口 %s", node.NodeKey, port)
			}
			ports[port] = struct{}{}
			if rule.Condition.Operator != "==" && rule.Condition.Operator != "!=" && rule.Condition.Operator != ">" && rule.Condition.Operator != ">=" && rule.Condition.Operator != "<" && rule.Condition.Operator != "<=" && rule.Condition.Operator != "in" {
				return fmt.Errorf("条件分支 %s 使用了不支持的比较符 %s", node.NodeKey, rule.Condition.Operator)
			}
			if len(rule.Condition.Value) == 0 || !json.Valid(rule.Condition.Value) {
				return fmt.Errorf("条件分支 %s 的比较值必须是合法 JSON", node.NodeKey)
			}
		}
		connectedPorts := make(map[string]struct{}, len(outgoing[node.NodeKey]))
		for _, edge := range outgoing[node.NodeKey] {
			if nodeByKey[edge.ToNodeKey].NodeType != model.WorkflowNodeTypeTask {
				return fmt.Errorf("条件分支 %s 目前只能连接任务节点", node.NodeKey)
			}
			if _, exists := ports[edge.FromPort]; !exists {
				return fmt.Errorf("条件分支 %s 的连线出口 %s 未配置", node.NodeKey, edge.FromPort)
			}
			connectedPorts[edge.FromPort] = struct{}{}
		}
		for port := range ports {
			if _, exists := connectedPorts[port]; !exists {
				return fmt.Errorf("条件分支 %s 的出口 %s 尚未连接", node.NodeKey, port)
			}
		}
	}
	for _, node := range nodes {
		if len(incoming[node.NodeKey]) == 0 && node.NodeType != model.WorkflowNodeTypeTask {
			return fmt.Errorf("工作流必须从任务节点开始，条件分支 %s 不能作为起始节点", node.NodeKey)
		}
	}
	return nil
}

func (s *WorkflowVersionService) RunVersion(ctx context.Context, input *RunVersionInput) error {
	//目前先做手动运行
	//运行时，即刻创建workflowinstance，为工作流全部的node创建nodeinstance，找到入度为0的节点，为其创建taskinstance，设置执行时间为即刻，并且将这些节点的status设置为running，taskinstance的status设置为pending，等待调度器去执行
	//在一个attempt执行上报后，同步反馈nodeinstance，将完成的节点设置为success，并再次修改相应的入度，重复上述工作（此部分逻辑在report部分完成）
	//——————————————————————————————————————————————————
	if input == nil {
		return apperror.InvalidParams("运行工作流版本输入不能为空")
	}
	if input.UserID == 0 {
		return apperror.Unauthorized()
	}
	if input.WorkflowDefinitionID == 0 || input.VersionID == 0 {
		return apperror.InvalidParams("工作流定义 ID 或版本 ID 不正确")
	}
	version, err := s.FindVersionByID(ctx, &FindVersionByIDInput{
		WorkflowDefinitionID: input.WorkflowDefinitionID,
		VersionID:            input.VersionID,
		UserID:               input.UserID,
	})
	if err != nil {
		return err
	}
	if version.Status != model.WorkflowVersionStatusPublished {
		return apperror.TaskStateConflict("只有已发布的工作流版本可以运行")
	}
	if s.runRepository == nil {
		return apperror.Internal(errors.New("工作流运行仓库未配置"))
	}
	//剩余部分需要在repository的事务中完成
	runinput := &repository.RunInput{
		UserID:               input.UserID,
		WorkflowDefinitionID: input.WorkflowDefinitionID,
		WorkflowVersionID:    input.VersionID,
	}
	err = s.runRepository.RunVersion(ctx, runinput)

	if err != nil {
		return apperror.Internal(fmt.Errorf("运行工作流版本失败: %w", err))
	}
	return nil

}

// 保存用户在画布上编辑的相应version的workflowdfaft
func (s *WorkflowVersionService) SaveDraftVersion(ctx context.Context, input *SaveDraftVersionInput) error {
	//输出合法校验

	//权限校验：确认工作流定义属于用户、版本id属于工作流
	definition, err := s.definitionRepository.FindDefinitionByIDAndUserID(ctx, input.WorkflowDefinitionID, input.UserID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperror.WorkflowDefinitionNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}
	if definition.Status != model.WorkflowDefinitionStatusActive {
		return apperror.TaskStateConflict("工作流定义已归档，不能保存")
	}

	version, err := s.repository.FindVersionByIDAndDefinitionID(ctx, input.VersionID, input.WorkflowDefinitionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperror.WorkflowVersionNotFound()
		}
		return apperror.Internal(fmt.Errorf("查询工作流版本失败: %w", err))
	}
	if version.Status != model.WorkflowVersionStatusDraft {
		return apperror.TaskStateConflict("工作流版本状态错误")
	}
	//调用repo方法，在事务中为这个draft保存节点和边

	err = s.repository.SaveDraftVersion(ctx, &repository.SaveDraftVersionInput{
		UserID:               input.UserID,
		WorkflowDefinitionID: definition.ID,
		VersionID:            version.ID,
		Nodes:                input.Nodes,
		Edges:                input.Edges,
	})
	if err != nil {
		return apperror.Internal(fmt.Errorf("保存工作流版本失败: %w", err))
	}
	return nil

}
