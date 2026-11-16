# 工作流可视化编辑最小闭环：后端开发文档

## 一、本次目标

当前项目已经有工作流执行内核：

- WorkflowDefinition
- WorkflowVersion
- WorkflowNode
- WorkflowEdge
- DAG 校验和发布
- WorkflowInstance 运行
- 节点成功、失败、重试、取消推进

但用户还不能真正创建工作流。目前前端只能手动输入工作流 ID 和版本 ID，然后发布或运行。

本次要补齐的后端最小闭环是：

1. 用户创建工作流定义。
2. 用户创建 DRAFT 版本。
3. 用户查询版本图。
4. 用户提交一整张节点和边组成的图。
5. 后端事务保存草稿。
6. 用户发布合法版本。
7. 用户运行已发布版本。

前端拖拽画布是后续工作；本次先把它依赖的后端数据接口做好。

---

## 二、真实用户流程

以“每日销售报表”为例：

1. 用户点击新建工作流。
2. 输入名称和描述。
3. 后端创建 WorkflowDefinition。
4. 后端创建一个 DRAFT WorkflowVersion。
5. 页面加载当前用户的任务定义列表。
6. 用户把查询订单、生成报表、发送邮件拖入画布。
7. 用户连接：查询订单 -> 生成报表 -> 发送邮件。
8. 前端点击保存草稿。
9. 后端校验并保存完整图。
10. 用户点击发布。
11. 后端再次校验 DAG，并把版本改为 PUBLISHED。
12. 用户点击运行。
13. 后端创建 WorkflowInstance。

前端拖动鼠标只是编辑过程，后端最终收到的是：

    节点列表 + 边列表 + 节点配置

---

## 三、为什么采用整图保存

不要让前端每添加一个节点或一条边就请求一次数据库。这样容易出现：

- 只保存节点、没有保存边。
- 边保存成功、节点保存失败。
- 浏览器中途崩溃，数据库留下半张图。
- 多次快速请求互相覆盖。

MVP 使用一个接口整体替换 DRAFT 版本的图：

    PUT /api/v1/workflows/{workflow_id}/versions/{version_id}/draft

请求示例：

    {
      "nodes": [
        {
          "node_key": "query_orders",
          "name": "查询订单",
          "task_definition_id": 12
        },
        {
          "node_key": "send_email",
          "name": "发送邮件",
          "task_definition_id": 18
        }
      ],
      "edges": [
        {
          "from_node_key": "query_orders",
          "to_node_key": "send_email"
        }
      ]
    }

后端在一个事务中：

1. 锁定版本。
2. 确认版本是 DRAFT。
3. 删除旧边。
4. 删除旧节点。
5. 创建请求中的新节点。
6. 创建请求中的新边。
7. 提交事务。

这样数据库中的草稿始终是一张完整图。

---

## 四、四个核心模型的职责

### WorkflowDefinition

表示长期存在的工作流身份，例如“每日销售报表”。

保存：

- 名称。
- 描述。
- 用户归属。
- ACTIVE 或 ARCHIVED。

它不直接保存节点和边。

### WorkflowVersion

表示某一张具体流程图，例如 v1、v2。

状态：

- DRAFT：可以编辑。
- PUBLISHED：不可修改，可以运行。
- ARCHIVED：保留历史，不再运行。

发布后不可修改，是为了保证同一个 WorkflowInstance 始终对应稳定的图。

### WorkflowNode

表示图上的一个动作。用户拖入任务时，本质上是选择一个已有 TaskDefinition。

节点保存：

- TaskDefinitionID。
- TaskTypeSnapshot。
- PayloadSnapshot。
- TimeoutSeconds。
- MaxRetry。
- RetryIntervalSeconds。

后端必须从 TaskDefinition 读取这些字段并复制成快照，不能让客户端直接提交快照字段。

### WorkflowEdge

表示节点之间的依赖：

    query_orders -> send_email

MVP 先只保存起点和终点，不加入条件表达式。条件分支等可视化编辑闭环稳定后再做。

---

## 五、API 清单

### 1. 创建工作流定义

    POST /api/v1/workflows

请求：

    {
      "name": "每日销售报表",
      "description": "查询订单、生成报表并发送邮件"
    }

处理：

1. 从 JWT 获取 UserID。
2. 校验名称和描述。
3. 创建 ACTIVE 的 WorkflowDefinition。
4. 返回完整定义和 ID。

### 2. 查询工作流列表

    GET /api/v1/workflows

必须按当前 JWT 用户过滤，第一版按创建时间倒序即可。

### 3. 查询工作流详情

    GET /api/v1/workflows/{workflow_id}

查询必须同时使用资源 ID 和用户 ID：

    WHERE id = ? AND user_id = ?

不能只根据 ID 查询。

### 4. 创建 DRAFT 版本

    POST /api/v1/workflows/{workflow_id}/versions

处理：

1. 校验工作流属于当前用户。
2. 校验 Definition 是 ACTIVE。
3. 查询最大 VersionNo。
4. 生成最大值加一。
5. 创建 DRAFT 版本。
6. 返回新版本 ID。

### 5. 查询版本列表

    GET /api/v1/workflows/{workflow_id}/versions

用于显示 v1、v2 及其状态。

### 6. 查询版本图

    GET /api/v1/workflows/{workflow_id}/versions/{version_id}

返回：

    {
      "version": {
        "id": 200,
        "workflow_definition_id": 100,
        "version_no": 1,
        "status": "DRAFT"
      },
      "nodes": [],
      "edges": []
    }

前端画布依赖这个接口加载图。

当前 WorkflowNode 没有画布坐标。MVP 可以让前端自动布局，暂时不保存坐标，因为坐标不影响执行逻辑。

### 7. 保存 DRAFT 整图

    PUT /api/v1/workflows/{workflow_id}/versions/{version_id}/draft

只允许 DRAFT。请求结构应使用专门的 Request/Input，不要直接绑定 GORM Model。

节点输入：

    NodeKey
    Name
    TaskDefinitionID

边输入：

    FromNodeKey
    ToNodeKey

客户端不能决定：

- 数据库 ID。
- WorkflowVersionID。
- CreatedAt。
- TaskTypeSnapshot。
- PayloadSnapshot。
- 任务超时和重试快照。

### 8. 发布版本

已有：

    POST /api/v1/workflows/{workflow_id}/versions/{version_id}/publish

发布时重新读取数据库中的节点和边并校验，不能相信上一次保存时的校验结果。

### 9. 运行版本

已有：

    POST /api/v1/workflows/{workflow_id}/versions/{version_id}/run

只允许运行 PUBLISHED 版本。请求不携带节点图，因为运行的是数据库中已经发布的版本。

---

## 六、保存节点时的快照流程

前端只提交：

    {
      "node_key": "query_orders",
      "name": "查询订单",
      "task_definition_id": 12
    }

后端需要：

1. 使用 task_definition_id 和 user_id 查询任务定义。
2. 确认任务存在且属于当前用户。
3. 读取任务当前执行配置。
4. 组装 WorkflowNode。
5. 复制 TaskType 到 TaskTypeSnapshot。
6. 复制 Payload 到 PayloadSnapshot。
7. 复制 TimeoutSeconds、MaxRetry、RetryIntervalSeconds。
8. 写入当前 DRAFT 版本。

之后即使用户修改 TaskDefinition，已经保存的工作流版本仍使用旧快照；新建版本才读取新配置。

---

## 七、Repository、Service、Handler 的分工

### Handler

只做 HTTP 适配：

1. 读取 JWT 用户 ID。
2. 读取路径参数。
3. 绑定 JSON。
4. 调用 Service。
5. 返回统一响应。

Handler 不负责事务、DAG、任务归属、快照组装和删除旧图。

### Service

负责业务规则：

1. 输入校验。
2. 用户和资源归属校验。
3. Definition 和 Version 状态校验。
4. 节点 key 去重。
5. 查询 TaskDefinition。
6. 组装节点快照。
7. 调用整图 Repository。
8. 把数据库错误转换为业务错误。

### Repository

负责数据库事实和事务：

1. 锁定目标 Version。
2. 确认 Version 属于指定 Definition。
3. 确认状态为 DRAFT。
4. 先删除旧边。
5. 再删除旧节点。
6. 插入新节点和新边。
7. 提交事务。

整图保存必须由一个 Repository 方法完成，不要让 Handler 或 Service 依次调用 NodeRepository 和 EdgeRepository 并假设它们自动原子。

建议语义：

    ReplaceDraftGraph(ctx, input)

它的意思是：用请求中的完整图替换指定 DRAFT 版本的旧图。

---

## 八、整图保存事务

推荐顺序：

1. SELECT workflow_versions ... FOR UPDATE。
2. 确认 version.status = DRAFT。
3. 确认 version.workflow_definition_id 等于路径参数。
4. DELETE workflow_edges WHERE workflow_version_id = ?。
5. DELETE workflow_nodes WHERE workflow_version_id = ?。
6. INSERT 新节点。
7. INSERT 新边。
8. 更新版本 UpdatedAt。
9. COMMIT。

先删边再删节点，是为了兼容未来增加数据库外键时的依赖顺序。

锁定版本是为了让两个同时保存请求串行执行。MVP 可以接受最后一次保存覆盖前一次保存；以后再增加 Revision 乐观锁解决误覆盖。

---

## 九、校验规则

### 节点

- 节点数量至少 1 个，或者明确允许空草稿。
- NodeKey 非空，长度不超过 128。
- NodeKey 只允许字母、数字、下划线和短横线。
- 同一版本内 NodeKey 不能重复。
- Name 非空，长度不超过 128。
- TaskDefinitionID 大于 0。
- 任务存在且属于当前用户。

### 边

- 起点和终点非空。
- 起点和终点都出现在本次请求的节点列表中。
- 起点不能等于终点。
- 同一对起点和终点不能重复。

### 保存与发布的校验分层

保存草稿时做结构校验：

- JSON 格式正确。
- 字段格式正确。
- 节点 key 唯一。
- 边引用存在节点。
- 边不能自指。

发布时做完整校验：

- 至少有一个入度为零的入口节点。
- 图无环。
- 所有节点可从入口到达。
- 所有节点配置完整。

这样用户可以保存编辑中的半成品，但不能发布非法图。

如果你希望实现更简单，也可以保存和发布都做完整 DAG 校验；但学习和使用体验上，保存允许半成品更合理。

---

## 十、发布后为什么必须创建新版本

不能对 PUBLISHED 版本执行整图替换。原因是运行实例会引用发布版本中的节点。

正确修改流程：

    v1 PUBLISHED
        |
        +-> 创建 v2 DRAFT
                |
                +-> 复制 v1 的节点和边
                +-> 用户继续编辑
                +-> 发布 v2

这样：

- v1 的历史运行仍然可解释。
- v2 可以独立修改。
- 新运行选择 v2。
- 不会破坏正在运行的 v1 实例。

---

## 十一、建议新增文件和方法

### Handler

可以先继续放在 workflow_handler.go，方法包括：

    CreateDefinition
    ListDefinitions
    GetDefinition
    CreateVersion
    ListVersions
    GetVersionGraph
    SaveDraftGraph

后续文件过大再拆为：

    workflow_definition_handler.go
    workflow_version_handler.go
    workflow_graph_handler.go

### Service

建议增加：

    WorkflowDefinitionService.List
    WorkflowVersionService.CreateNewVersion
    WorkflowVersionService.ListVersions
    WorkflowVersionService.GetVersionGraph
    WorkflowVersionService.SaveDraftGraph

SaveDraftGraph 的输入包括完整 Nodes 和 Edges。

### Repository

建议增加：

    WorkflowDefinitionRepository.ListByUserID
    WorkflowVersionRepository.ListByDefinitionID
    WorkflowVersionRepository.FindVersionGraph
    WorkflowGraphRepository.ReplaceDraftGraph

新增 workflow_graph_repository.go 的优点是把节点和边的整图事务集中在一个地方。

### Router

增加：

    POST   /api/v1/workflows
    GET    /api/v1/workflows
    GET    /api/v1/workflows/:workflow_id
    POST   /api/v1/workflows/:workflow_id/versions
    GET    /api/v1/workflows/:workflow_id/versions
    GET    /api/v1/workflows/:workflow_id/versions/:version_id
    PUT    /api/v1/workflows/:workflow_id/versions/:version_id/draft

保留现有发布和运行接口。

---

## 十二、main.go 依赖注入顺序

1. 创建 GORM DB。
2. 创建 DefinitionRepository。
3. 创建 VersionRepository。
4. 创建 NodeRepository。
5. 创建 EdgeRepository。
6. 创建 GraphRepository。
7. 创建 DefinitionService。
8. 创建 VersionService。
9. 创建 WorkflowHandler。
10. 把 WorkflowHandler 传入 NewRouter。

依赖方向保持：

    Handler -> Service -> Repository -> DB

不要出现：

    Handler -> DB
    Service -> Gin Context
    Repository -> HTTP Request

---

## 十三、统一错误语义

建议错误码稳定：

    WORKFLOW_NOT_FOUND
    WORKFLOW_VERSION_NOT_FOUND
    WORKFLOW_VERSION_NOT_EDITABLE
    WORKFLOW_ARCHIVED
    TASK_NOT_FOUND
    FORBIDDEN
    INVALID_GRAPH
    WORKFLOW_REVISION_CONFLICT

不要把数据库原始错误直接返回给前端。Duplicate key 等数据库错误应转换成稳定的业务错误。

---

## 十四、前端未来的调用顺序

    POST /workflows
        -> 得到 workflow_id

    POST /workflows/{id}/versions
        -> 得到 version_id

    GET /workflows/{id}/versions/{version_id}
        -> 加载画布

    用户拖拽和连线

    PUT /workflows/{id}/versions/{version_id}/draft
        -> 保存整张图

    POST /workflows/{id}/versions/{version_id}/publish
        -> 发布

    POST /workflows/{id}/versions/{version_id}/run
        -> 运行

前端负责展示和编辑，后端是最终校验者。

---

## 十五、开发顺序

### 第 1 步：Definition API

完成创建、列表、详情，并手测用户隔离。

### 第 2 步：Version API

完成创建 DRAFT、列表、详情，并手测归档限制和版本号递增。

### 第 3 步：版本图查询

返回 version、nodes、edges，让前端可以加载画布。

### 第 4 步：整图保存

完成输入校验、任务归属、快照组装和节点/边事务替换。

### 第 5 步：接入路由和 main.go

确保依赖注入完成，接口可调用。

### 第 6 步：前端画布

后端接口稳定后再引入画布组件。前端只负责：

    展示图
    编辑图
    组装 nodes/edges
    调用保存接口

---

## 十六、手工验收

### 创建工作流

预期返回 workflow_id，状态 ACTIVE。

### 创建版本

预期 version_no 递增，状态 DRAFT。

### 保存图

提交两个节点和一条边，查询版本图能看到完整数据。

### 非法边

提交指向 unknown_node 的边，返回 INVALID_GRAPH，数据库原图不被破坏。

### 环

提交 A -> B、B -> A。保存可以允许半成品，但发布必须失败。

### 发布后修改

发布版本后再次保存草稿，返回 WORKFLOW_VERSION_NOT_EDITABLE。

### 跨用户访问

用户 B 使用用户 A 的 ID 查询或保存，不能泄露或修改 A 的数据。

### 运行

发布成功后运行，创建 WorkflowInstance，入口节点生成 TaskInstance，Worker 可以领取。

---

## 十七、本次 MVP 不做

本次先不做：

- 条件分支和边条件表达式。
- 节点位置持久化。
- 多人协同编辑。
- Revision 乐观锁。
- 单节点独立增删接口。
- 子工作流。
- 人工审批。
- 输入输出映射。
- 前端运行态动画。

完成本次后，再进入条件分支等阶段 10 高级能力。

---

## 十八、完成标准

后端完成后，即使没有前端画布，也能通过 API：

    创建工作流定义
    创建 DRAFT 版本
    查询版本图
    提交节点和边
    保存整张草稿图
    拒绝非法节点和边
    发布合法 DAG
    运行已发布版本

前端完成后，用户可以：

    新建工作流
    拖入任务
    拖动连线
    保存
    发布
    运行

这时 FlowCron 才从“有工作流执行内核”进入“用户可以实际创建和使用工作流”的最小产品形态。

