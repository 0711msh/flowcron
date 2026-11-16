# 工作流版本发布：从前端点击到数据库的完整业务链路

## 当前状态

当前前端 `WorkflowsPage.vue` 仍然是占位页面，后端也还没有发布 Handler、发布 Service、发布 Repository 和发布路由。现在已经有 DAG 校验函数和 Node/Edge 全量查询方法，但它们还没有串成一次真正的发布请求。

本文件只讲“发布一个工作流版本”这件事：用户已经创建了 Definition、Version、Node、Edge，现在点击发布，系统如何判断并冻结这个版本。

## 一、真实例子

用户配置了“每日销售报表”工作流：

```text
WorkflowDefinition ID = 10
WorkflowVersion ID    = 3
状态                  = DRAFT
```

节点：

```text
fetch_orders
clean_orders
send_email
```

边：

```text
fetch_orders → clean_orders
clean_orders → send_email
```

用户点击前端的“发布”按钮。系统要做的不是简单把状态字符串改成 `PUBLISHED`，而是确认：

1. 这个版本确实属于当前登录用户。
2. 工作流定义仍然是 ACTIVE。
3. 版本当前还是 DRAFT。
4. 所有边的两端节点都存在。
5. 图中至少有节点、入口和出口。
6. 图中没有环。
7. 校验通过后，才把数据库状态改成 PUBLISHED。

## 二、前端访问什么接口

推荐接口：

```http
POST /api/v1/workflows/10/versions/3/publish
Authorization: Bearer <用户登录后得到的 JWT>
Content-Type: application/json
```

这个请求不需要 JSON 请求体，因为要发布的两个 ID 已经在路径里，用户身份在 JWT 里。

请求体可以为空：

```text
没有 body
```

前端真正发送的信息只有三部分：

```text
HTTP 方法：POST
路径：workflow_id=10，version_id=3
请求头：Authorization: Bearer <token>
```

不应该让前端传这些字段：

```json
{
  "user_id": 99,
  "status": "PUBLISHED",
  "published_at": "2026-11-02T10:00:00Z"
}
```

原因是：

- `user_id` 应该来自 JWT，客户端可以伪造请求体中的 user_id。
- `status` 是服务器业务动作决定的，不由客户端随意指定。
- `published_at` 应由服务器使用自己的 UTC 时间生成。

前端按钮的逻辑大致是：

```text
用户点击发布
    ↓
确认对话框：“发布后节点和边将不可修改，确定吗？”
    ↓
调用 publishWorkflowVersion(definitionID, versionID)
    ↓
成功：刷新版本详情，显示 PUBLISHED
失败：显示后端返回的错误信息
```

发布按钮只负责发请求和展示结果，不能在浏览器里自己判断 DAG 后直接认为发布成功。浏览器校验可以作为用户体验优化，但最终可信判断必须在后端完成。

## 三、请求到 Router 的过程

请求进入 Go 服务后，依次经过：

```text
Gin Engine
    ↓
全局日志中间件
    ↓
JWT 鉴权中间件
    ↓
WorkflowHandler.PublishVersion
```

路由应该放在受保护的用户路由组中：

```go
userGroup := apiV1.Group("/workflows")
userGroup.Use(authMiddleware)
userGroup.POST(
    "/:workflow_id/versions/:version_id/publish",
    workflowHandler.PublishVersion,
)
```

路由层只做“把路径匹配到哪个 Handler”，不做数据库操作和 DAG 算法。

## 四、JWT 中间件做什么

JWT 中间件读取：

```http
Authorization: Bearer eyJ...
```

它负责：

1. 检查 Header 格式。
2. 验证 JWT 签名和有效期。
3. 从 token 中取出 `UserID`。
4. 把 Identity 放进 Gin Context。

例如：

```go
identity.UserID = 7
```

后面的 Handler 通过：

```go
identity, ok := middleware.GetIdentity(c)
```

取得用户 ID。

如果 token 缺失或无效，中间件直接返回 401，Handler 和 Service 都不会执行。

## 五、Handler 接收什么、负责什么

Handler 是 HTTP 适配层。它把 HTTP 世界转换成 Service 能理解的 Go 输入对象。

它要做四件事：

### 1. 取得用户身份

```go
identity, ok := middleware.GetIdentity(c)
```

不要从请求体读取 UserID。

### 2. 解析路径参数

```go
definitionID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
```

解析失败或为 0，返回 400。

### 3. 组装 Service 输入

```go
input := &service.PublishVersionInput{
    UserID:               identity.UserID,
    WorkflowDefinitionID: definitionID,
    WorkflowVersionID:    versionID,
}
```

### 4. 调用 Service 并返回统一响应

成功：

```go
response.Success(c, http.StatusOK, version)
```

失败：

```go
response.Error(c, h.logger, err)
```

Handler 不应该做：

- 直接查询数据库；
- 直接修改版本状态；
- 自己加载 Node 和 Edge；
- 自己执行拓扑排序；
- 相信客户端传来的 UserID 或 status。

## 六、Service 做什么：它是业务总指挥

Service 接收的不是 HTTP 请求，而是已经转换好的业务输入：

```text
UserID = 7
WorkflowDefinitionID = 10
WorkflowVersionID = 3
```

它按严格顺序执行。

### 第一步：输入校验

检查：

```text
input != nil
UserID != 0
WorkflowDefinitionID != 0
WorkflowVersionID != 0
```

### 第二步：确认 Definition 归属

调用：

```go
FindDefinitionByIDAndUserID(ctx, 10, 7)
```

SQL 语义：

```sql
WHERE id = 10 AND user_id = 7
```

如果查不到，不告诉用户“这个 Definition 属于别人”，统一返回“工作流定义不存在”。这样不会泄露其他用户的数据。

### 第三步：确认 Definition 仍可使用

必须是：

```text
WorkflowDefinition.Status == ACTIVE
```

如果已经 ARCHIVED，不允许发布新的版本。

### 第四步：查询 Version 并确认归属

调用：

```go
FindVersionByIDAndDefinitionID(ctx, 3, 10)
```

SQL 语义：

```sql
WHERE id = 3 AND workflow_definition_id = 10
```

这一步保证 Version 3 确实是 Definition 10 的版本。

### 第五步：确认版本仍是 DRAFT

只有：

```text
DRAFT → PUBLISHED
```

才是合法转换。若已经 PUBLISHED 或 ARCHIVED，应直接返回状态冲突。

### 第六步：加载整张图

调用 Node Repository：

```go
FindNodesByVersionID(ctx, 3)
```

调用 Edge Repository：

```go
FindEdgesByVersionID(ctx, 3)
```

得到内存数据：

```text
nodes = [fetch_orders, clean_orders, send_email]
edges = [fetch_orders→clean_orders, clean_orders→send_email]
```

### 第七步：调用 DAG Validator

```go
err := ValidateWorkflowDAG(nodes, edges)
```

Validator 只关心图结构，不关心用户权限和 HTTP。

它会判断：

- 节点是否为空；
- 边的起点和终点是否存在；
- 是否有入口；
- 是否有出口；
- 拓扑排序是否能处理全部节点；
- 是否存在环。

如果有环：

```text
Service 立即返回
数据库仍保持 DRAFT
```

### 第八步：调用 Repository 条件发布

Service 不自己写 SQL，而是调用：

```go
updated, err := versionRepository.PublishVersion(
    ctx,
    version.ID,
    time.Now().UTC(),
)
```

## 七、Repository 做什么

Repository 是数据库访问层，只把业务 Service 的要求翻译成 SQL。

发布 Repository 执行：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED',
    published_at = ?,
    updated_at = ?
WHERE id = ?
  AND status = 'DRAFT'
```

它不负责：

- JWT；
- 用户权限；
- DAG 算法；
- 判断是否有入口和出口；
- 生成 HTTP 错误响应。

它只返回：

```text
updated = true/false
err = 数据库错误或 nil
```

`updated == false` 表示这次没有更新任何行。常见原因是：

- 版本已经被另一个请求发布；
- 版本已经归档；
- 版本 ID 不存在。

## 八、为什么发布必须使用条件更新

假设两个用户界面或两个重复请求同时发布同一个版本：

```text
请求 A：读取到 DRAFT，DAG 校验通过
请求 B：读取到 DRAFT，DAG 校验通过
请求 A：UPDATE ... WHERE status=DRAFT，成功 1 行
请求 B：UPDATE ... WHERE status=DRAFT，成功 0 行
```

因此只有一个请求真正完成状态转换。

如果写成：

```sql
UPDATE workflow_versions SET status='PUBLISHED' WHERE id=?
```

两个请求都可能返回成功，数据库无法表达“只能从 DRAFT 发布一次”。

## 九、数据库更新成功后 Service 做什么

当 `updated == true` 时，Service 可以：

1. 更新内存中的 `version.Status`。
2. 设置 `version.PublishedAt`。
3. 设置 `version.UpdatedAt`。
4. 返回版本对象。

或者再查一次数据库，返回最新记录。第一版直接更新内存对象即可。

最终返回：

```json
{
  "id": 3,
  "workflow_definition_id": 10,
  "version_no": 1,
  "status": "PUBLISHED",
  "published_at": "2026-11-02T10:30:00Z",
  "created_at": "2026-11-02T10:00:00Z",
  "updated_at": "2026-11-02T10:30:00Z"
}
```

## 十、HTTP 响应长什么样

成功响应：

```http
HTTP/1.1 200 OK
```

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "id": 3,
    "workflow_definition_id": 10,
    "version_no": 1,
    "status": "PUBLISHED",
    "published_at": "2026-11-02T10:30:00Z"
  }
}
```

典型失败：

```text
没有 JWT                  → 401 Unauthorized
路径 ID 不是数字           → 400 InvalidParams
Definition 不属于当前用户  → 404 WorkflowDefinitionNotFound
Version 不属于 Definition  → 404 WorkflowVersionNotFound
Version 已经发布           → 409 TaskStateConflict
DAG 有环                   → 400 InvalidParams 或状态错误
数据库异常                 → 500 Internal
```

前端只根据 `HTTP 状态码 + code/message` 展示结果，不需要知道数据库错误详情。

## 十一、一次完整时序

```text
用户点击发布
  ↓
Vue 调用 POST /api/v1/workflows/10/versions/3/publish
  ↓
Axios 自动带 Authorization JWT
  ↓
Gin Router 匹配发布路由
  ↓
JWT Middleware 验证 token，得到 UserID=7
  ↓
Handler 解析 10、3，组装 PublishVersionInput
  ↓
Service 查询 Definition(10, user=7)
  ↓
Service 查询 Version(3, definition=10)
  ↓
Service 加载 Version 3 的 Nodes 和 Edges
  ↓
Validator 执行拓扑排序，确认无环
  ↓
Version Repository 条件更新 DRAFT → PUBLISHED
  ↓
Service 返回版本对象
  ↓
Handler 用 response.Success 包装
  ↓
Axios 收到 code=0，前端刷新页面
```

## 十二、发布成功后发生什么

发布不是执行工作流。它只是把“可编辑配置”冻结为“可运行配置”。

后续用户点击“运行工作流”时，才会走另一条业务：

```text
选择 PUBLISHED Version
    ↓
创建 WorkflowInstance
    ↓
根据入口节点创建 READY 的 WorkflowNodeInstance
    ↓
创建对应 TaskInstance
    ↓
复用现有 Worker Acquire/Report/Retry/Cancel 链路
```

所以发布接口的完成标志不是 Worker 已经执行，而是：

```text
这个版本以后可以被安全地启动，并且节点和边不能再被修改。
```

## 十三、你接下来真正要写的代码

按这个顺序实现：

1. 修正 DAG Validator 队列初始化和边端点检查。
2. 给 Version Repository 增加 `PublishVersion` 条件更新。
3. 给 `WorkflowVersionService` 注入 Node/Edge Repository。
4. 实现 `PublishVersion` Service。
5. 新增 `WorkflowHandler` 和发布 Handler 方法。
6. 在 Router 注册 JWT 保护的发布路由。
7. 在 `cmd/server/main.go` 装配所有 Repository、Service 和 Handler。
8. 用前端按钮或 curl 手工验证合法图和有环图。

## 本节完成标准

```text
前端能发起发布请求
Handler 能提取 JWT 用户和路径 ID
Service 能验证归属、状态并调用 DAG 校验
Repository 能用条件 SQL 完成状态转换
合法版本返回 PUBLISHED
非法 DAG 保持 DRAFT
发布链路接入路由和 main 装配
```
