package handler

import (
	"Flowcron/internal/api/middleware"
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"Flowcron/internal/pkg/response"
	"Flowcron/internal/service"
	"context"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type WorkflowVersionService interface {
	CreateNewVersion(ctx context.Context, input *service.CreateNewVersionInput) (*model.WorkflowVersion, error)
	ListVersions(ctx context.Context, input *service.ListVersionsInput) (*service.ListVersionsOutput, error)
	GetVersionGraph(ctx context.Context, input *service.GetVersionGraphInput) (*service.WorkflowVersionGraph, error)
	PublishVersion(ctx context.Context, input *service.PublishVersionInput) error
	RunVersion(ctx context.Context, input *service.RunVersionInput) error
	SaveDraftVersion(ctx context.Context, input *service.SaveDraftVersionInput) error
	DeleteVersion(ctx context.Context, input *service.DeleteVersionInput) error
}

type WorkflowDefinitionService interface {
	CreateDefinition(ctx context.Context, input *service.CreateDefinitionInput) (*model.WorkflowDefinition, error)
	List(ctx context.Context, input service.ListDefinitionsInput) (*service.ListDefinitionsOutput, error)
	FindDefinitionByIDAndUserID(ctx context.Context, input *service.FindDefinitionByIDAndUserIDInput) (*model.WorkflowDefinition, error)
	DeleteDefinition(ctx context.Context, input *service.FindDefinitionByIDAndUserIDInput) error
}

type WorkflowHandler struct {
	logger                    *zap.Logger
	workflowDefinitionService WorkflowDefinitionService
	workflowVersionService    WorkflowVersionService
}

func NewWorkflowHandler(workflowDefinitionService WorkflowDefinitionService, workflowVersionService WorkflowVersionService, logger *zap.Logger) *WorkflowHandler {
	return &WorkflowHandler{
		logger:                    logger,
		workflowDefinitionService: workflowDefinitionService,
		workflowVersionService:    workflowVersionService,
	}
}

type createWorkflowDefinitionRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// CreateVersion 创建一个新的 DRAFT 工作流版本。
func (h *WorkflowHandler) CreateVersion(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}

	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流 ID 不正确"))
		return
	}

	version, err := h.workflowVersionService.CreateNewVersion(
		c.Request.Context(),
		&service.CreateNewVersionInput{
			WorkflowDefinitionID: workflowID,
			UserID:               identity.UserID,
		},
	)
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusCreated, version)
}

// ListVersions 查询某个工作流的版本列表。
func (h *WorkflowHandler) ListVersions(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流 ID 不正确"))
		return
	}
	page, err := parseOptionalPositiveInt(c.Query("page"), 1)
	if err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("page 必须是正整数"))
		return
	}
	pageSize, err := parseOptionalPositiveInt(c.Query("page_size"), 20)
	if err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("page_size 必须是正整数"))
		return
	}
	versions, err := h.workflowVersionService.ListVersions(c.Request.Context(), &service.ListVersionsInput{
		WorkflowDefinitionID: workflowID,
		UserID:               identity.UserID,
		Page:                 page,
		PageSize:             pageSize,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, versions)
}

// GetVersionGraph 查询版本信息及其节点、边，供前端恢复画布。

func (h *WorkflowHandler) GetVersionGraph(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流 ID 不正确"))
		return
	}
	versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
	if err != nil || versionID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流版本 ID 不正确"))
		return
	}
	graph, err := h.workflowVersionService.GetVersionGraph(c.Request.Context(), &service.GetVersionGraphInput{
		WorkflowDefinitionID: workflowID,
		VersionID:            versionID,
		UserID:               identity.UserID,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, graph)
}

type saveDraftVersionRequest struct {
	Nodes []*model.WorkflowNode `json:"nodes"`
	Edges []*model.WorkflowEdge `json:"edges"`
}

// CreateDefinition 创建一个新的工作流定义。
func (h *WorkflowHandler) CreateDefinition(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	var request createWorkflowDefinitionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}
	definition, err := h.workflowDefinitionService.CreateDefinition(c.Request.Context(), &service.CreateDefinitionInput{
		UserID: identity.UserID, Name: request.Name, Description: request.Description,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusCreated, definition)
}

// ListDefinitions 查询当前用户的工作流定义列表。
func (h *WorkflowHandler) ListDefinitions(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	page, err := parseOptionalPositiveInt(c.Query("page"), 1)
	if err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("page 必须是正整数"))
		return
	}
	pageSize, err := parseOptionalPositiveInt(c.Query("page_size"), 20)
	if err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("page_size 必须是正整数"))
		return
	}
	definitions, err := h.workflowDefinitionService.List(c.Request.Context(), service.ListDefinitionsInput{
		UserID: identity.UserID, Page: page, PageSize: pageSize,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, definitions)
}

// GetDefinition 查询当前用户拥有的单个工作流定义。
func (h *WorkflowHandler) GetDefinition(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流 ID 不正确"))
		return
	}
	definition, err := h.workflowDefinitionService.FindDefinitionByIDAndUserID(c.Request.Context(), &service.FindDefinitionByIDAndUserIDInput{
		DefinitionID: workflowID, UserID: identity.UserID,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, definition)
}

// DeleteDefinition 逻辑删除工作流定义及其版本。
func (h *WorkflowHandler) DeleteDefinition(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流 ID 不正确"))
		return
	}
	if err := h.workflowDefinitionService.DeleteDefinition(c.Request.Context(), &service.FindDefinitionByIDAndUserIDInput{
		DefinitionID: workflowID,
		UserID:       identity.UserID,
	}); err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, gin.H{"deleted": true})
}

// DeleteVersion 逻辑删除工作流版本。
func (h *WorkflowHandler) DeleteVersion(c *gin.Context) {
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流 ID 不正确"))
		return
	}
	versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
	if err != nil || versionID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流版本 ID 不正确"))
		return
	}
	if err := h.workflowVersionService.DeleteVersion(c.Request.Context(), &service.DeleteVersionInput{
		WorkflowDefinitionID: workflowID,
		VersionID:            versionID,
		UserID:               identity.UserID,
	}); err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, gin.H{"deleted": true})
}

func (h *WorkflowHandler) PublishVersion(c *gin.Context) {
	//POST /api/v1/workflows/:workflow_id/versions/:version_id/publish
	//用户id从jwt中获取
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	userID := identity.UserID
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流ID不正确"))
		return
	}
	versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
	if err != nil || versionID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流版本ID不正确"))
		return
	}
	err = h.workflowVersionService.PublishVersion(c.Request.Context(), &service.PublishVersionInput{
		UserID:               userID,
		WorkflowDefinitionID: workflowID,
		VersionID:            versionID,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return

	}
	response.Success(c, http.StatusOK, "工作流版本发布成功")

}

func (h *WorkflowHandler) RunVersion(c *gin.Context) {
	//POST /api/v1/workflows/:workflow_id/versions/:version_id/run

	//用户信息获取
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	userID := identity.UserID

	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流ID不正确"))
		return
	}
	versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
	if err != nil || versionID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流版本ID不正确"))
		return
	}
	//调用service运行工作流版本
	err = h.workflowVersionService.RunVersion(c.Request.Context(), &service.RunVersionInput{
		UserID:               userID,
		WorkflowDefinitionID: workflowID,
		VersionID:            versionID,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, "工作流版本运行成功")
}

func (h *WorkflowHandler) SaveDraftVersion(c *gin.Context) {
	//保存前端用户在画布上编辑的draft版本
	//PUT /api/v1/workflows/{workflow_id}/versions/{version_id}/draft
	//请求中携带节点和边的信息如：
	// 	{
	//   "nodes": [
	//     {
	//       "node_key": "query_orders",
	//       "name": "查询订单",
	//       "task_definition_id": 12
	//     },
	//     {
	//       "node_key": "send_email",
	//       "name": "发送邮件",
	//       "task_definition_id": 18
	//     }
	//   ],
	//   "edges": [
	//     {
	//       "from_node_key": "query_orders",
	//       "to_node_key": "send_email"
	//     }
	//   ]
	// }
	identity, ok := middleware.GetIdentity(c)
	if !ok {
		response.Error(c, h.logger, apperror.Unauthorized())
		return
	}
	userID := identity.UserID
	var request saveDraftVersionRequest
	err := c.ShouldBindBodyWithJSON(&request)
	if err != nil {
		response.Error(c, h.logger, apperror.InvalidParams("请求 JSON 格式不正确"))
		return
	}
	nodes := request.Nodes
	edges := request.Edges
	workflowID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
	if err != nil || workflowID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流ID不正确"))
		return
	}
	versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
	if err != nil || versionID == 0 {
		response.Error(c, h.logger, apperror.InvalidParams("工作流版本ID不正确"))
		return
	}
	//调用service层方法
	err = h.workflowVersionService.SaveDraftVersion(c.Request.Context(), &service.SaveDraftVersionInput{
		UserID:               userID,
		WorkflowDefinitionID: workflowID,
		VersionID:            versionID,
		Nodes:                nodes,
		Edges:                edges,
	})
	if err != nil {
		response.Error(c, h.logger, err)
		return
	}
	response.Success(c, http.StatusOK, "保存工作流版本成功")

}
