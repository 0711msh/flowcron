# 阶段 9：WorkflowVersion 发布 API 完整闭环

## 本节开始前的遗留问题

1. 拓扑校验函数中的队列初始化需要修正：`make([]string, len(nodes))` 会先创建一批空元素，再追加入口节点，导致合法图的处理数量错误。应使用长度为 0、容量为节点数的队列。
2. 阶段 8 的真实 Server、MySQL、Worker 手工验收仍未完成，暂不阻塞当前工作流主线。
3. Node/Edge 仓储和错误映射还有细节可整理，但本节只关注发布闭环。

## 一、你现在已经完成到哪里

目前已经有：

```text
WorkflowDefinition
WorkflowVersion
WorkflowNode
WorkflowEdge
```

也有独立的：

```go
ValidateWorkflowDAG(nodes, edges) error
```

但是它还没有被业务调用。也就是说，现在即使图有环，数据库中的 Version 仍然不会自动改变；它只是一个等待 Service 使用的工具函数。

## 二、发布接口到底做什么

用户点击“发布工作流”时，请求只需要表达：

```text
我要发布哪个工作流的哪个版本
```

例如：

```http
POST /api/v1/workflows/10/versions/3/publish
Authorization: Bearer <jwt>
```

Handler 从 JWT 中拿到 `UserID`，从路径中解析：

```text
WorkflowDefinitionID = 10
WorkflowVersionID = 3
```

不要从 JSON 请求体接收 `user_id`，也不要让客户端传 `status=PUBLISHED`。用户身份来自认证上下文，目标状态由服务器的发布动作决定。

## 三、完整发布流程

```text
HTTP Handler
    ↓ 解析路径 + JWT UserID
WorkflowVersionService.PublishVersion
    ↓ 验证 Definition 所属用户
    ↓ 验证 Definition ACTIVE
    ↓ 查询 Version
    ↓ 验证 Version 为 DRAFT
    ↓ 查询全部 Nodes 和 Edges
    ↓ ValidateWorkflowDAG
    ↓ Repository 条件更新 DRAFT → PUBLISHED
    ↓ 返回发布后的版本
```

任何一步失败，都不能把版本改成 `PUBLISHED`。

## 四、Repository 还缺什么

你现在已经有：

```text
FindNodesByVersionID
FindEdgesByVersionID
```

WorkflowVersion Repository 还需要：

```go
PublishVersion(
    ctx context.Context,
    versionID uint64,
    now time.Time,
) (updated bool, err error)
```

它执行：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED',
    published_at = ?,
    updated_at = ?
WHERE id = ?
  AND status = 'DRAFT'
```

`RowsAffected == 1`：发布成功。

`RowsAffected == 0`：版本已经被发布、归档，或者 ID 不存在。Service 返回状态冲突或版本不存在即可，第一版不需要过度细分。

为什么必须带 `status = 'DRAFT'`？

因为两个请求可能同时发布：

```text
请求 A：校验通过
请求 B：校验通过
请求 A：更新成功
请求 B：更新 0 行
```

这样数据库保证状态只从 DRAFT 成功转换一次。

## 五、Service 需要新增什么

建议在 `WorkflowVersionService` 中新增：

```go
type PublishVersionInput struct {
    UserID               uint64
    WorkflowDefinitionID uint64
    WorkflowVersionID    uint64
}

func (s *WorkflowVersionService) PublishVersion(
    ctx context.Context,
    input *PublishVersionInput,
) (*model.WorkflowVersion, error)
```

Service 内部按顺序做：

1. 校验输入不为空。
2. 校验 `UserID`、Definition ID、Version ID 不为 0。
3. 通过 Definition Repository 查询 `definitionID + userID`，确认用户归属。
4. 确认 Definition 是 `ACTIVE`。
5. 通过 Version Repository 查询 `versionID + definitionID`。
6. 确认 Version 是 `DRAFT`。
7. 通过 Node Repository 查询全部节点。
8. 通过 Edge Repository 查询全部边。
9. 调用 `ValidateWorkflowDAG(nodes, edges)`。
10. 校验失败直接返回，不执行数据库更新。
11. 调用 `PublishVersion` 条件更新。
12. 如果 `updated == false`，返回状态冲突。
13. 把内存中的 `version.Status` 改为 `PUBLISHED`，设置 `PublishedAt` 和 `UpdatedAt`，返回它；或者重新查询一次返回数据库结果。

这里 Service 是业务总指挥：Repository 不知道什么是合法 DAG，Validator 不知道用户是谁，Handler 不应该自己访问数据库。

## 六、DAG Validator 当前必须修的功能问题

你当前的代码类似：

```go
queue := make([]string, len(nodes))
```

这会得到长度为 `len(nodes)` 的空字符串队列。正确写法是：

```go
queue := make([]string, 0, len(nodes))
```

这样才是“空队列，最多容纳节点数”。

此外，发布主线至少要保证：

- NodeKey 在节点集合中存在；
- Edge 的起点和终点属于节点集合；
- 拓扑排序处理数量等于节点数量。

如果暂时追求快速闭环，入口/出口可以先依赖 DAG 的基本性质；但边端点不存在不能忽略，否则 map 会自动产生不存在节点的默认入度，结果可能错误。

## 七、Handler 需要做什么

Handler 只负责 HTTP 适配：

1. 从认证中间件取 `UserID`。
2. 解析路径参数。
3. 组装 `PublishVersionInput`。
4. 调用 Service。
5. 将 Service 错误交给统一响应函数。
6. 成功返回版本对象。

伪代码：

```go
func (h *WorkflowHandler) PublishVersion(c *gin.Context) {
    identity, ok := middleware.GetIdentity(c)
    if !ok {
        response.Error(c, h.logger, apperror.Unauthorized())
        return
    }

    definitionID, err := strconv.ParseUint(c.Param("workflow_id"), 10, 64)
    if err != nil || definitionID == 0 { ... }

    versionID, err := strconv.ParseUint(c.Param("version_id"), 10, 64)
    if err != nil || versionID == 0 { ... }

    version, err := h.service.PublishVersion(
        c.Request.Context(),
        &service.PublishVersionInput{
            UserID: identity.UserID,
            WorkflowDefinitionID: definitionID,
            WorkflowVersionID: versionID,
        },
    )
    if err != nil { ... }

    response.Success(c, http.StatusOK, version)
}
```

Handler 不应该：

- 自己读取 Node/Edge；
- 自己执行拓扑排序；
- 自己修改 Version 状态；
- 相信请求体里的 UserID。

## 八、路由和 main 装配

路由需要放在 JWT 保护的用户路由组中，例如：

```text
POST /api/v1/workflows/:workflow_id/versions/:version_id/publish
```

`cmd/server/main.go` 需要完成依赖装配：

```text
WorkflowDefinitionRepository
WorkflowVersionRepository
NodeRepository
EdgeRepository
WorkflowVersionService
WorkflowHandler
```

并把 Handler 传给 Router。只写 Handler 而不在 main 创建它，服务器启动时仍然不会有这个接口。

## 九、推荐实现顺序

1. 修复 Validator 队列初始化。
2. 在 Version Repository 实现条件发布方法。
3. 扩展 Version Service 的 Repository 接口，注入 Node/Edge Repository。
4. 实现 `PublishVersion` Service。
5. 创建 Workflow Handler 的发布方法。
6. 在 Router 增加受 JWT 保护的发布路由。
7. 在 `main.go` 完成 Repository、Service、Handler 装配。
8. 使用可写 GOCACHE 执行 `gofmt` 和 `go build ./...`。

## 十、手工验收

```text
1. A → B → C 的 DRAFT 版本可以发布。
2. A → B → C → A 的版本发布失败，状态保持 DRAFT。
3. 空节点版本发布失败。
4. 用户 B 发布用户 A 的版本失败。
5. PUBLISHED 版本再次发布失败。
6. 两次并发发布最多一次成功。
7. 发布成功后 Version 有 PublishedAt，状态为 PUBLISHED。
```

## 本节完成标准

```text
拓扑校验真正被 PublishVersion Service 调用
只有合法 DAG 才能变为 PUBLISHED
发布动作经过 JWT 用户隔离
数据库 Repository 用条件更新保证并发安全
HTTP Handler、路由和 main 装配完整
```
