# 阶段 9：WorkflowHandler 设计与发布接口接入

## 本节开始前的遗留问题

1. 当前还没有工作流发布 Handler、发布 Service、发布 Repository 或工作流路由。
2. `ValidateWorkflowDAG` 还需要修正队列初始化，否则合法 DAG 可能被错误判定。
3. Node/Edge 的全量查询 Repository 已有，但尚未被发布 Service 串起来。

## 一、要不要新建 Handler

要新建一个工作流专用 Handler 文件：

```text
internal/api/handler/workflow_handler.go
```

原因是现有 Handler 按业务边界拆分：

```text
AuthHandler    用户注册、登录、当前用户
TaskHandler    任务定义和任务实例
WorkerHandler  Worker 注册、领取、续租、上报
WorkflowHandler 工作流定义、版本、节点、边和发布
```

不要把工作流发布方法塞进 `TaskHandler`。工作流和独立任务虽然最终复用 TaskInstance 执行，但它们的配置、版本和 DAG 生命周期不同。

## 二、当前只实现一个 Handler 方法还是一整套

为了尽快推进项目，先实现最关键的一个接口：

```text
WorkflowHandler.PublishVersion
```

以后再把这些接口加到同一个 Handler：

```text
CreateDefinition
CreateVersion
GetVersion
CreateNode
CreateEdge
PublishVersion
```

不是每个接口都要新建一个 Handler。一个 Handler 可以包含同一业务领域的多个 HTTP 方法。

## 三、发布接口的 HTTP 设计

推荐：

```http
POST /api/v1/workflows/:workflow_id/versions/:version_id/publish
Authorization: Bearer <JWT>
```

这个请求不需要 JSON Body。前端只提供：

```text
workflow_id：要发布的 WorkflowDefinition ID
version_id：要发布的 WorkflowVersion ID
JWT：当前用户身份
```

不要让前端传：

```text
user_id
status
published_at
```

这些字段分别由 JWT、服务器业务动作和服务器时间决定。

## 四、Handler 的职责

Handler 只做 HTTP 适配，不做核心业务。

它负责：

1. 从 Gin Context 取 JWT 身份。
2. 解析路径参数。
3. 校验路径参数格式。
4. 组装 Service Input。
5. 调用 Service。
6. 用统一响应函数返回 JSON。

它不负责：

- 查询数据库；
- 查询所有 Node/Edge；
- 执行 DAG 拓扑排序；
- 修改 Version 状态；
- 判断用户是否拥有 Definition；
- 自己生成 SQL。

## 五、Handler 依赖什么 Service

不要让 Handler 直接依赖一大堆具体 Repository。定义一个只包含 Handler 当前需要的方法的接口：

```go
type WorkflowVersionPublishService interface {
    PublishVersion(
        ctx context.Context,
        input *service.PublishVersionInput,
    ) (*model.WorkflowVersion, error)
}
```

Handler 结构体：

```go
type WorkflowHandler struct {
    service WorkflowVersionPublishService
    logger  *zap.Logger
}
```

构造函数：

```go
func NewWorkflowHandler(
    service WorkflowVersionPublishService,
    logger *zap.Logger,
) *WorkflowHandler
```

使用接口而不是具体 `*WorkflowVersionService` 的好处是 Handler 只依赖发布能力，后面更容易替换或手测。

## 六、PublishVersion Handler 的完整流程

伪代码：

```go
func (h *WorkflowHandler) PublishVersion(c *gin.Context) {
    identity, ok := middleware.GetIdentity(c)
    if !ok {
        response.Error(c, h.logger, apperror.Unauthorized())
        return
    }

    definitionID, err := strconv.ParseUint(
        c.Param("workflow_id"), 10, 64,
    )
    if err != nil || definitionID == 0 {
        response.Error(c, h.logger,
            apperror.InvalidParams("工作流定义 ID 不正确"))
        return
    }

    versionID, err := strconv.ParseUint(
        c.Param("version_id"), 10, 64,
    )
    if err != nil || versionID == 0 {
        response.Error(c, h.logger,
            apperror.InvalidParams("工作流版本 ID 不正确"))
        return
    }

    version, err := h.service.PublishVersion(
        c.Request.Context(),
        &service.PublishVersionInput{
            UserID:               identity.UserID,
            WorkflowDefinitionID: definitionID,
            WorkflowVersionID:    versionID,
        },
    )
    if err != nil {
        response.Error(c, h.logger, err)
        return
    }

    response.Success(c, http.StatusOK, version)
}
```

这里每一步的意义：

```text
GetIdentity       确认用户已登录，并取得可信 UserID
ParseUint          防止路径字符串直接进入业务层
PublishVersion     把核心业务交给 Service
response.Error     统一处理 400、401、404、409、500
response.Success   统一返回 code/message/data
```

## 七、前端实际如何调用

前端 API 文件可以提供：

```ts
export function publishWorkflowVersion(
  workflowID: number,
  versionID: number,
) {
  return api.post(
    `/api/v1/workflows/${workflowID}/versions/${versionID}/publish`,
  )
}
```

点击按钮时：

```text
确认发布
    ↓
调用 API
    ↓
按钮进入 loading，防止重复点击
    ↓
成功后刷新版本详情
    ↓
显示 PUBLISHED 和 PublishedAt
```

如果后端返回 409，前端提示“版本状态已变化，请刷新”；如果返回 DAG 错误，提示用户修复节点或边。

## 八、Router 怎么接

当前 Router 只接收 Auth、Task、Worker Handler。需要新增参数：

```go
workflowHandler *handler.WorkflowHandler
```

然后在 JWT 保护区域注册：

```go
workflowGroup := apiV1.Group("/workflows")
workflowGroup.Use(authMiddleware)
{
    workflowGroup.POST(
        "/:workflow_id/versions/:version_id/publish",
        workflowHandler.PublishVersion,
    )
}
```

如果 `workflowHandler == nil`，可以像现有 Handler 一样不注册；但正常生产装配应保证它不为空。

## 九、main.go 怎么装配

`main.go` 负责把具体实现串起来：

```text
definitionRepository = NewWorkflowDefinitionRepository(db)
versionRepository    = NewWorkflowVersionRepository(db)
nodeRepository       = NewNodeRepository(db)
edgeRepository       = NewEdgeRepository(db)
workflowVersionService = NewWorkflowVersionPublishService(...)
workflowHandler      = NewWorkflowHandler(workflowVersionService, logger)
router               = NewRouter(..., workflowHandler)
```

如果发布方法放在现有 `WorkflowVersionService`，就直接：

```go
workflowVersionService := service.NewWorkflowVersionService(
    versionRepository,
    definitionRepository,
    nodeRepository,
    edgeRepository,
)
```

然后把它传给 `NewWorkflowHandler`。

这里的依赖方向是：

```text
main
 ├── 创建 Repository
 ├── 创建 Service
 ├── 创建 Handler
 └── 创建 Router
```

Handler 不应该自己 `NewWorkflowVersionRepository`，否则依赖关系会散落到 HTTP 层。

## 十、一个请求经过哪些层

以用户 7 发布 Definition 10 的 Version 3 为例：

```text
前端：POST /api/v1/workflows/10/versions/3/publish
    ↓
JWT Middleware：解析出 UserID=7
    ↓
Router：匹配到 WorkflowHandler.PublishVersion
    ↓
Handler：解析 10、3，创建 PublishVersionInput
    ↓
Service：查询 Definition(10,7)
    ↓
Service：查询 Version(3,10)
    ↓
Service：查询 Nodes(3)
    ↓
Service：查询 Edges(3)
    ↓
Service：ValidateWorkflowDAG
    ↓
Repository：UPDATE ... WHERE id=3 AND status='DRAFT'
    ↓
Service：返回 PUBLISHED Version
    ↓
Handler：response.Success
    ↓
前端：刷新并显示已发布
```

## 十一、当前实现范围建议

为了尽快跑通项目，本轮只实现：

```text
WorkflowHandler
PublishVersion 方法
PublishVersionService 接口
Router 发布路由
main.go 依赖装配
```

暂时不要在 Handler 中同时实现所有工作流 CRUD。Definition、Version 创建、Node 创建、Edge 创建可以后面逐个补 API；发布接口先把已经能通过代码或数据库准备好的 DAG 发布出去。

## 十二、完成标准

```text
可以从前端或 curl 调用发布 URL
没有 JWT 时返回 401
路径 ID 非法时返回 400
用户无法发布其他人的 Version
非法 DAG 不会改变数据库状态
合法 DRAFT DAG 变成 PUBLISHED
重复发布被拒绝
前端能收到统一 code/message/data 响应
```
