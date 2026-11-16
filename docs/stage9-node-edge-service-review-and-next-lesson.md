# 阶段 9：Node/Edge Service 审阅与下一步实现指导

## 本节开始前的遗留问题

1. `WorkflowVersionRepository.CreateNewVersion` 的返回值问题已经修复，当前会返回传入对象，GORM 回填的 ID 能正常带回。
2. 阶段 8 真实 Server、MySQL、Worker 手工验收仍未完成，暂不阻塞 DAG 主线。
3. `TaskInstance.ScheduledAt` 的 struct tag 仍需后续整理。
4. 当前还没有发布前 DAG 校验和 `DRAFT → PUBLISHED` 状态转换。

## 一、这次你已经完成了什么

你已经补出了四块主线代码：

```text
WorkflowNodeRepository.CreateNode
WorkflowNodeRepository.FindNodeByWorkflowVersionIDAndNodeKey
WorkflowNodeService.CreateNode
WorkflowEdgeRepository.CreateEdge
WorkflowEdgeService.CreateEdge
```

当前 Node 创建流程已经能表达：

```text
用户提交 TaskDefinitionID
    ↓
读取用户自己的 TaskDefinition
    ↓
复制 TaskType、Payload、超时和重试配置
    ↓
生成 WorkflowNode 快照
```

当前 Edge 创建流程已经能表达：

```text
用户提交 WorkflowVersionID、FromNodeKey、ToNodeKey
    ↓
确认版本属于指定 Definition 且仍是 DRAFT
    ↓
在同一个 WorkflowVersionID 下查询两个 NodeKey
    ↓
创建 WorkflowEdge
```

## 二、如何判断两个 NodeKey 属于同一个 Version

NodeKey 不是全局唯一的，只在一个 Version 内唯一。

例如：

```text
Version 1：A、B
Version 2：A、C
```

两个版本都可以有 `A`，所以不能只比较 NodeKey 字符串。

真正的判断条件是：

```sql
WHERE workflow_version_id = ?
  AND node_key = ?
```

创建边 `A → B` 时：

1. 用当前的 `WorkflowVersionID` 查询 `A`。
2. 用同一个 `WorkflowVersionID` 查询 `B`。
3. 两次都查到，说明两个 key 都属于同一版本。
4. 任意一次查不到，边非法。

你现在的 Edge Service 已经采用了这个思路。这里：

```go
FindNodeByWorkflowVersionIDAndNodeKey(ctx, input.WorkflowVersionID, fromNodeKey)
FindNodeByWorkflowVersionIDAndNodeKey(ctx, input.WorkflowVersionID, toNodeKey)
```

两个查询使用同一个 `WorkflowVersionID`，这就是“同一版本”的真正保证。后面的：

```go
if fromNode.WorkflowVersionID != toNode.WorkflowVersionID
```

属于额外防御检查，逻辑上可以保留，但它不是主要判断依据。

## 三、当前 Node 代码还需要修正的地方

### 1. 必须检查 Definition 状态

当前 Node Service 查询了 Definition，但没有判断：

```go
definition.Status == model.WorkflowDefinitionStatusActive
```

如果 Definition 已经归档，不能继续编辑其中的 DRAFT Version。否则会出现“工作流已经归档，但还能继续添加节点”的状态矛盾。

### 2. 不要把所有查询错误都变成 Internal

当前类似：

```go
return nil, apperror.Internal(fmt.Errorf("查询任务定义失败: %w", err))
```

应该区分：

```text
Definition 不存在或不属于用户 → WorkflowDefinitionNotFound
TaskDefinition 不存在或不属于用户 → TaskNotFound
Version 不存在 → WorkflowVersionNotFound
数据库连接错误 → Internal
```

Repository 会用 `%w` 保留 `gorm.ErrRecordNotFound`，Service 可以使用 `errors.Is` 判断。

### 3. 需要检查 NodeKey 是否重复

现在数据库有唯一索引：

```text
(workflow_version_id, node_key)
```

它能防止最终重复，但 Service 最好先查询：

```text
当前 Version 是否已经存在相同 NodeKey
```

如果存在，直接返回冲突错误。数据库唯一索引仍然保留，因为两个请求可能同时通过 Service 检查。

因此 Node Repository 需要把下面的方法加入 Service 接口：

```go
FindNodeByWorkflowVersionIDAndNodeKey(
    ctx context.Context,
    workflowVersionID uint64,
    nodeKey string,
) (*model.WorkflowNode, error)
```

查询不到是正常的“可以创建”情况，查询到则是重复；其他数据库错误才是 Internal。

### 4. Repository 需要防御性检查

`CreateNode` 目前没有检查：

- `node == nil`
- `r.db == nil`

否则错误装配时会出现空指针 panic。Repository 应返回包装后的普通 error，由 Service 统一转换。

## 四、当前 Edge 代码还需要修正的地方

### 1. 必须检查 nodeRepository 是否为空

当前 nil 防护只检查了：

```go
if s.versionRepository == nil || s.repository == nil
```

但后面调用了：

```go
s.nodeRepository.FindNodeByWorkflowVersionIDAndNodeKey(...)
```

所以必须把 `s.nodeRepository == nil` 一起检查，否则服务装配错误会 panic。

### 2. 版本不存在的错误要单独转换

现在版本查询错误直接返回普通 `fmt.Errorf`。应当使用：

```go
errors.Is(err, gorm.ErrRecordNotFound)
```

将其转换成 `WorkflowVersionNotFound`；其他错误转换成 `Internal`。

### 3. 两端节点不存在要返回明确错误

起点或终点查询不到时，不应该返回 500。更合适的是：

```text
边引用的节点不存在 → InvalidParams 或 WorkflowNodeNotFound
```

第一版可以使用 `InvalidParams("边引用的节点不存在")`，后续再增加专门的 NodeNotFound 错误码。

### 4. 需要防止重复边

数据库唯一索引：

```text
(workflow_version_id, from_node_key, to_node_key)
```

会阻止完全相同的边重复写入。但 Service 最好把唯一冲突转换为状态冲突，而不是 500。

### 5. 清理无关注释

`workflow_edge_repository.go` 顶部存在一大段与项目无关的聊天文本。它不会影响编译，但会严重影响代码维护和代码审查，应删除，只保留正常的 Repository 注释。

## 五、Node 与 Edge 的正确业务边界

### Node Service 负责

```text
用户身份校验
Definition 归属和 ACTIVE 校验
Version 归属和 DRAFT 校验
TaskDefinition 归属校验
NodeKey/Name 参数校验
NodeKey 重复检查
复制 TaskDefinition 执行配置快照
```

### Node Repository 负责

```text
CreateNode
FindNodeByVersionIDAndKey
FindNodesByVersionID
DeleteNode
```

### Edge Service 负责

```text
用户身份校验
Definition/Version 归属校验
Version 必须为 DRAFT
FromNodeKey/ToNodeKey 参数校验
拒绝自环 A → A
确认两个 NodeKey 在同一个 Version 中
重复边冲突转换
```

### Edge Repository 负责

```text
CreateEdge
FindEdgeByVersionIDAndFromTo
FindEdgesByVersionID
```

## 六、下一步实际修改顺序

先不要写拓扑排序，按这个顺序收敛当前代码：

1. 给 Node Repository 的创建和查询补 nil/db 防护与错误包装。
2. 给 Node Repository 增加按 Version + NodeKey 查询的接口声明。
3. 在 Node Service 中增加 Definition ACTIVE 校验。
4. 在 Node Service 中增加 NodeKey 重复检查。
5. 给 Edge Repository 清理无关文本，并补 nil/db 防护。
6. 在 Edge Service 中补 `nodeRepository == nil` 检查。
7. 在 Edge Service 中完善 NotFound 和数据库错误映射。
8. 增加重复边查询。
9. 执行 `gofmt` 和使用可写 `GOCACHE` 执行 `go build ./...`。
10. 最后再实现 DAG 校验器和发布操作。

## 七、手工验收场景

```text
1. DRAFT Version 可以创建 Node。
2. 同一 Version 创建重复 NodeKey 必须失败。
3. PUBLISHED Version 创建 Node 必须失败。
4. 归档 Definition 下创建 Node/Edge 必须失败。
5. Edge 的起点不存在必须失败。
6. Edge 的终点不存在必须失败。
7. A → A 必须失败。
8. A → B 可以成功。
9. 重复创建 A → B 必须失败。
10. Version 1 的 A 不能和 Version 2 的 B 组成一条边。
```

本节完成后，Node 和 Edge 的数据边界才稳定，下一块才适合实现 DAG 拓扑排序、环检测、入口/出口判断和版本发布。
