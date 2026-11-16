# 阶段 9：发布闭环功能性收尾指导

## 当前进度

你已经把发布链路的结构接起来了：

```text
前端路由预留
  ↓
JWT Router
  ↓
WorkflowHandler.PublishVersion
  ↓
WorkflowVersionService.PublishVersion
  ↓
Node/Edge Repository 查询
  ↓
ValidateWorkflowDAG
  ↓
WorkflowVersionRepository.UpdateVersionStatus
```

`main.go` 也已经完成依赖装配，接口路径已经注册。下一步不需要再新建 Handler，而是修正几个会影响实际功能的点，然后手测发布接口。

## 一、Handler 成功时必须返回响应

你当前 Handler 在 Service 没有报错时直接结束了方法，没有调用统一成功响应：

```go
if err != nil {
    response.Error(...)
    return
}
// 这里还需要成功响应
```

正确业务结果应该是：

```text
Service 成功
    ↓
Handler 写 HTTP 200
    ↓
返回 {code: 0, message: "success", data: ...}
```

否则前端只能收到一个空的 200 响应，无法知道发布后的状态和时间。

如果当前 Service 只返回 `error`，有两种选择：

### 方案 A：保留 `error` 返回

Handler 成功时返回：

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "accepted": true
  }
}
```

这能最快跑通闭环。

### 方案 B：让 Service 返回 Version

把签名改成：

```go
PublishVersion(
    ctx context.Context,
    input *PublishVersionInput,
) (*model.WorkflowVersion, error)
```

Handler 返回完整版本对象，前端可以直接显示 `PUBLISHED` 和 `PublishedAt`。这是更完整的项目形态，但不是当前必须项。

## 二、Service 必须检查 Version 当前状态

你现在查询了 Version，但如果只判断“能查到”，就可能出现：

```text
PUBLISHED Version 再次调用 PublishVersion
    ↓
继续查询节点和边
    ↓
再次执行 UpdateVersionStatus
```

发布业务必须明确只允许：

```text
DRAFT → PUBLISHED
```

因此查询 Version 后要检查：

```go
if version.Status != model.WorkflowVersionStatusDraft {
    return apperror.TaskStateConflict("工作流版本不是 DRAFT 状态")
}
```

这个检查是用户体验层面的快速失败；Repository 里的条件更新仍然必须保留，作为并发安全的最后保护。

## 三、Repository 更新必须是条件更新

当前如果使用：

```go
Where("id = ? AND workflow_definition_id = ?", versionID, definitionID).
Update("status", newStatus)
```

那么 PUBLISHED 版本仍然可能再次被更新，且无法区分第一次发布和重复发布。

发布专用方法应该表达完整业务动作：

```go
PublishVersion(
    ctx context.Context,
    versionID uint64,
    definitionID uint64,
    now time.Time,
) (bool, error)
```

SQL 语义：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED',
    published_at = ?,
    updated_at = ?
WHERE id = ?
  AND workflow_definition_id = ?
  AND status = 'DRAFT'
```

判断：

```text
RowsAffected = 1 → 本次发布成功
RowsAffected = 0 → 状态已变化或版本不存在
```

不要让 Service 先查状态、然后 Repository 无条件更新。因为两个请求可能同时通过 Service 的查询。

## 四、为什么要写 PublishedAt 和 UpdatedAt

`status` 只能说明当前状态，`published_at` 才能回答：

```text
这个版本是什么时候正式冻结的？
```

发布更新至少包含：

```text
status = PUBLISHED
published_at = now
updated_at = now
```

三者应该在一次 SQL UPDATE 中完成，避免出现状态已经 PUBLISHED 但时间为空的半完成状态。

## 五、Service 必须检查依赖是否装配

PublishVersion 会调用：

```text
definitionRepository
repository
nodeRepository
edgeRepository
```

如果任何一个为 nil，就不能继续执行，否则会 panic。第一版可在方法开始统一检查：

```text
任一 Repository 未配置 → Internal
```

这属于服务启动配置错误，不是用户请求参数错误。

## 六、Validator 还必须验证边端点

拓扑算法中的 map 有一个容易忽略的行为：

```go
inDegree[unknownKey]++
```

如果 `unknownKey` 不在节点集合中，Go 会自动把它当成 map 的新键。这样非法边可能影响入度计算，却不一定被判定为错误。

发布前应对每条边先检查：

```text
FromNodeKey 存在于 nodeSet
ToNodeKey 存在于 nodeSet
```

不存在就直接返回错误：

```text
边引用了不存在的节点
```

这比单纯依赖拓扑排序更可靠。

## 七、推荐的最终发布 Service 顺序

```text
1. input nil / ID 校验
2. Repository nil 校验
3. 查询 Definition + UserID
4. Definition 必须 ACTIVE
5. 查询 Version + DefinitionID
6. Version 必须 DRAFT
7. 查询全部 Nodes
8. 查询全部 Edges
9. ValidateWorkflowDAG
10. Repository 条件更新并写 PublishedAt
11. 返回成功
```

校验失败发生在第 9 步时，数据库必须仍然保持：

```text
status = DRAFT
published_at = NULL
```

## 八、手工验收顺序

### 场景 1：合法发布

```text
A → B → C
```

预期：

```text
HTTP 200
code = 0
数据库 status = PUBLISHED
published_at 非空
```

### 场景 2：环图发布

```text
A → B → C → A
```

预期：

```text
HTTP 4xx
数据库 status 仍为 DRAFT
published_at 仍为空
```

### 场景 3：重复发布

```text
第一次：成功
第二次：失败
```

预期第二次返回状态冲突，不能重新覆盖发布时间。

### 场景 4：跨用户发布

```text
用户 B 携带自己的 JWT，尝试发布用户 A 的版本
```

预期：找不到或无权访问，不能改变数据库。

## 九、完成后的下一块

当上述发布闭环通过手测后，阶段 9 才进入运行时：

```text
选择 PUBLISHED Version
    ↓
创建 WorkflowInstance
    ↓
复制 WorkflowNodeInstance
    ↓
找到入度为 0 的入口节点
    ↓
创建 READY NodeInstance
    ↓
创建对应 TaskInstance
    ↓
接入现有 Worker Acquire/Report/Retry/Cancel
```

发布解决的是“这张图是否可以执行”；WorkflowInstance 解决的是“这次具体运行如何推进”。
