package repository

import (
	"Flowcron/internal/model"
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// WorkflowVersionRepository 负责工作流版本的数据访问。
// Definition 的归属和状态校验由 Service 负责。
type WorkflowVersionRepository struct {
	db *gorm.DB
}

// NewWorkflowVersionRepository 创建工作流版本 Repository。
func NewWorkflowVersionRepository(db *gorm.DB) *WorkflowVersionRepository {
	return &WorkflowVersionRepository{db: db}
}

// 输入输出
type SaveDraftVersionInput struct {
	Edges                []*model.WorkflowEdge
	Nodes                []*model.WorkflowNode
	UserID               uint64
	VersionID            uint64
	WorkflowDefinitionID uint64
}

// CreateNewVersion 创建一个由 Service 组装好的工作流版本。
// 数据库唯一索引会兜底防止同一 Definition 出现重复版本号。
func (r *WorkflowVersionRepository) CreateNewVersion(
	ctx context.Context,
	version *model.WorkflowVersion,
) (*model.WorkflowVersion, error) {
	if version == nil {
		return nil, fmt.Errorf("创建工作流版本输入不能为空")
	}
	if r.db == nil {
		return nil, fmt.Errorf("工作流版本数据库未配置")
	}

	if err := r.db.WithContext(ctx).Create(version).Error; err != nil {
		return nil, fmt.Errorf("创建工作流版本失败: %w", err)
	}
	return version, nil
}

// FindLatestVersionNo 查询某个 Definition 当前最大的版本号。
// 没有版本时返回 0，Service 创建的第一个版本就是 1。
func (r *WorkflowVersionRepository) FindLatestVersionNo(
	ctx context.Context,
	definitionID uint64,
) (int, error) {
	if r.db == nil {
		return 0, fmt.Errorf("工作流版本数据库未配置")
	}

	var latestVersionNo int
	err := r.db.WithContext(ctx).
		Model(&model.WorkflowVersion{}).
		Where("workflow_definition_id = ?", definitionID).
		Select("COALESCE(MAX(version_no), 0)").
		Scan(&latestVersionNo).Error
	if err != nil {
		return 0, fmt.Errorf("查询工作流最新版本号失败: %w", err)
	}
	return latestVersionNo, nil
}

// FindVersionByIDAndDefinitionID 根据版本 ID 和 Definition ID 查询单个版本。
// Service 应先验证 Definition 属于当前用户，再调用本方法。
func (r *WorkflowVersionRepository) FindVersionByIDAndDefinitionID(
	ctx context.Context,
	versionID uint64,
	definitionID uint64,
) (*model.WorkflowVersion, error) {
	if r.db == nil {
		return nil, fmt.Errorf("工作流版本数据库未配置")
	}

	var version model.WorkflowVersion
	err := r.db.WithContext(ctx).
		Where("id = ? AND workflow_definition_id = ?", versionID, definitionID).
		First(&version).Error
	if err != nil {
		return nil, fmt.Errorf("查询工作流版本失败: %w", err)
	}
	return &version, nil
}

// FindByDefinitionID 按工作流定义查询版本列表。
func (r *WorkflowVersionRepository) FindByDefinitionID(
	ctx context.Context,
	definitionID uint64,
	offset int,
	limit int,
) ([]*model.WorkflowVersion, int64, error) {
	if r.db == nil {
		return nil, 0, fmt.Errorf("工作流版本数据库未配置")
	}

	var versions []*model.WorkflowVersion
	var total int64
	query := r.db.WithContext(ctx).
		Model(&model.WorkflowVersion{}).
		Where("workflow_definition_id = ?", definitionID)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("查询工作流版本总数失败: %w", err)
	}
	if err := query.
		Order("version_no DESC, id DESC").
		Offset(offset).
		Limit(limit).
		Find(&versions).Error; err != nil {
		return nil, 0, fmt.Errorf("查询工作流版本列表失败: %w", err)
	}
	return versions, total, nil
}

func (r *WorkflowVersionRepository) UpdateVersionStatus(
	ctx context.Context,
	versionID uint64,
	definitionID uint64,
	newStatus model.WorkflowVersionStatus,
) error {
	if r.db == nil {
		return fmt.Errorf("工作流版本数据库未配置")
	}

	result := r.db.WithContext(ctx).
		Model(&model.WorkflowVersion{}).
		Where("id = ? AND workflow_definition_id = ? and status = ?", versionID, definitionID, model.WorkflowVersionStatusDraft).
		Updates(map[string]any{"status": newStatus, "updated_at": time.Now().UTC(), "published_at": time.Now().UTC()})

	if result.Error != nil {
		return fmt.Errorf("更新工作流版本状态失败: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("未找到要更新的工作流版本")
	}
	return nil

}

func (r *WorkflowVersionRepository) CreateVersionInstance(ctx context.Context, instance *model.WorkflowInstance) (*model.WorkflowInstance, error) {
	if r.db == nil {
		return nil, fmt.Errorf("工作流实例数据库未配置")
	}

	err := r.db.WithContext(ctx).Create(instance).Error
	if err != nil {
		return nil, fmt.Errorf("批量创建工作流实例失败: %w", err)
	}
	return instance, nil
}

// 为用户的相应版本draft保存
func (r *WorkflowVersionRepository) SaveDraftVersion(
	ctx context.Context,
	input *SaveDraftVersionInput,
) error {
	//合法性校验

	// Replace the draft graph atomically so saving an edited draft is repeatable.
	err := r.db.WithContext(ctx).Transaction(
		func(tx *gorm.DB) error {
			if err := tx.Where("workflow_version_id = ?", input.VersionID).Delete(&model.WorkflowEdge{}).Error; err != nil {
				return fmt.Errorf("删除旧工作流边失败: %w", err)
			}
			if err := tx.Where("workflow_version_id = ?", input.VersionID).Delete(&model.WorkflowNode{}).Error; err != nil {
				return fmt.Errorf("删除旧工作流节点失败: %w", err)
			}
			now := time.Now().UTC()
			for _, node := range input.Nodes {
				node.WorkflowVersionID = input.VersionID
				node.CreatedAt = now
				node.UpdatedAt = now
				if err := tx.Create(node).Error; err != nil {
					return fmt.Errorf("批量创建工作流节点失败: %w", err)
				}
			}
			for _, edge := range input.Edges {
				edge.WorkflowVersionID = input.VersionID
				edge.CreatedAt = now
				if err := tx.Create(edge).Error; err != nil {
					return fmt.Errorf("批量创建工作流边失败: %w", err)
				}
			}
			return nil

		})
	if err != nil {
		return fmt.Errorf("成功上报事务失败: %w", err)
	}
	return nil

}
