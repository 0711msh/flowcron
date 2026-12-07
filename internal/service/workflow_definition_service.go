package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

type WorkflowDefinitionRepository interface {
	CreateDefinition(
		ctx context.Context,
		definition *model.WorkflowDefinition,
	) error
	FindDefinitionByIDAndUserID(
		ctx context.Context,
		definitionID uint64,
		userID uint64,
	) (*model.WorkflowDefinition, error)
	FindByUserID(ctx context.Context, userID uint64, offset int, limit int) ([]*model.WorkflowDefinition, int64, error)
	DeleteDefinition(ctx context.Context, definitionID uint64, userID uint64) (bool, error)
}

type WorkflowDefinitionService struct {
	workflowDefinitionRepository WorkflowDefinitionRepository
}

func NewWorkflowDefinitionService(repo WorkflowDefinitionRepository) *WorkflowDefinitionService {
	return &WorkflowDefinitionService{
		workflowDefinitionRepository: repo,
	}
}

// ===============输入输出
type CreateDefinitionInput struct {
	UserID      uint64
	Name        string
	Description string
}

type FindDefinitionByIDAndUserIDInput struct {
	DefinitionID uint64
	UserID       uint64
}

type ListDefinitionsInput struct {
	UserID   uint64
	Page     int
	PageSize int
}

type ListDefinitionsOutput struct {
	Items    []*model.WorkflowDefinition `json:"items"`
	Page     int                         `json:"page"`
	PageSize int                         `json:"page_size"`
	Total    int64                       `json:"total"`
}

const (
	defaultWorkflowPageSize = 20
	maxWorkflowPageSize     = 100
)

func (s *WorkflowDefinitionService) CreateDefinition(
	ctx context.Context,
	input *CreateDefinitionInput,
) (*model.WorkflowDefinition, error) {
	if input == nil {
		return nil, apperror.InvalidParams("创建工作流定义输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}

	name := strings.TrimSpace(input.Name)
	description := strings.TrimSpace(input.Description)
	if len(name) < 1 || len(name) > 128 {
		return nil, apperror.InvalidParams("工作流名称长度必须为 1 到 128 个字符")
	}
	if len(description) > 512 {
		return nil, apperror.InvalidParams("工作流描述不能超过 512 个字符")
	}
	if s.workflowDefinitionRepository == nil {
		return nil, apperror.Internal(errors.New("工作流定义仓库未配置"))
	}

	//组装并调用repository
	definition := &model.WorkflowDefinition{
		UserID:      input.UserID,
		Name:        name,
		Description: description,
		Status:      model.WorkflowDefinitionStatusActive,
	}

	if err := s.workflowDefinitionRepository.CreateDefinition(ctx, definition); err != nil {
		return nil, apperror.Internal(fmt.Errorf("保存工作流定义失败: %w", err))
	}

	return definition, nil
}

func (s *WorkflowDefinitionService) FindDefinitionByIDAndUserID(
	ctx context.Context,
	input *FindDefinitionByIDAndUserIDInput,
) (*model.WorkflowDefinition, error) {
	if input == nil {
		return nil, apperror.InvalidParams("查询工作流定义输入不能为空")
	}
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.DefinitionID == 0 {
		return nil, apperror.InvalidParams("工作流定义 ID 不正确")
	}
	if s.workflowDefinitionRepository == nil {
		return nil, apperror.Internal(errors.New("工作流定义仓库未配置"))
	}

	definition, err := s.workflowDefinitionRepository.FindDefinitionByIDAndUserID(
		ctx,
		input.DefinitionID,
		input.UserID,
	)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.WorkflowDefinitionNotFound()
		}
		return nil, apperror.Internal(fmt.Errorf("查询工作流定义失败: %w", err))
	}

	return definition, nil
}

// List 查询当前用户拥有的工作流定义。
func (s *WorkflowDefinitionService) List(ctx context.Context, input ListDefinitionsInput) (*ListDefinitionsOutput, error) {
	if input.UserID == 0 {
		return nil, apperror.Unauthorized()
	}
	if input.Page == 0 {
		input.Page = 1
	}
	if input.PageSize == 0 {
		input.PageSize = defaultWorkflowPageSize
	}
	if input.Page < 1 {
		return nil, apperror.InvalidParams("page 必须大于 0")
	}
	if input.PageSize < 1 || input.PageSize > maxWorkflowPageSize {
		return nil, apperror.InvalidParams("page_size 必须在 1 到 100 之间")
	}
	if s.workflowDefinitionRepository == nil {
		return nil, apperror.Internal(errors.New("工作流定义仓库未配置"))
	}

	offset := (input.Page - 1) * input.PageSize
	definitions, total, err := s.workflowDefinitionRepository.FindByUserID(ctx, input.UserID, offset, input.PageSize)
	if err != nil {
		return nil, apperror.Internal(fmt.Errorf("查询工作流定义列表失败: %w", err))
	}
	if definitions == nil {
		definitions = make([]*model.WorkflowDefinition, 0)
	}
	return &ListDefinitionsOutput{Items: definitions, Page: input.Page, PageSize: input.PageSize, Total: total}, nil
}

// DeleteDefinition 逻辑删除工作流定义及其版本。
func (s *WorkflowDefinitionService) DeleteDefinition(ctx context.Context, input *FindDefinitionByIDAndUserIDInput) error {
	if input == nil {
		return apperror.InvalidParams("删除工作流定义输入不能为空")
	}
	if input.UserID == 0 {
		return apperror.Unauthorized()
	}
	if input.DefinitionID == 0 {
		return apperror.InvalidParams("工作流定义 ID 不正确")
	}
	if s.workflowDefinitionRepository == nil {
		return apperror.Internal(errors.New("工作流定义仓库未配置"))
	}
	deleted, err := s.workflowDefinitionRepository.DeleteDefinition(ctx, input.DefinitionID, input.UserID)
	if err != nil {
		return apperror.Internal(fmt.Errorf("删除工作流定义失败: %w", err))
	}
	if !deleted {
		return apperror.WorkflowDefinitionNotFound()
	}
	return nil
}
