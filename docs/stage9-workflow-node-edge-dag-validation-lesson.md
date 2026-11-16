# 阶段 9：WorkflowNode、WorkflowEdge 与 DAG 发布校验

## 本节开始前必须先修的问题

1. `WorkflowVersionRepository.CreateNewVersion` 当前把数据写入传入的 `version`，却返回了另一个局部变量；GORM 回填的 ID 不会出现在返回值中。应返回传入的 `version`，或者直接使用它作为创建对象。
2. 阶段 8 的真实 Server、MySQL、Worker 手工验收仍未完成，暂不阻塞 DAG 主线。
3. `TaskInstance.ScheduledAt` 的 struct tag 仍需后续整理。

## 一、本节要完成什么

上一节已经能创建：

```text
WorkflowDefinition：每日销售报表
WorkflowVersion：v1，状态 DRAFT
```

但这个版本目前还没有流程结构。本节要把下面这张图保存下来：

```text
fetch_orders → clean_orders → build_report → send_email
```

在数据库里，它由两类记录表达：

```text
WorkflowNode：节点是什么、执行什么任务
WorkflowEdge：节点之间谁依赖谁
```

最后，在版本发布前验证它确实是一张合法 DAG。只有合法版本才能从 `DRAFT` 变成 `PUBLISHED`。

## 二、真实业务例子

“每日销售报表”可能有四个节点：

```text
fetch_orders   拉取订单
clean_orders   清洗数据
build_report   生成报表
send_email     发送邮件
```

边表示依赖：

```text
fetch_orders → clean_orders
clean_orders → build_report
build_report → send_email
```

运行时不是看到节点就执行，而是等待它的前置节点完成。比如 `send_email` 必须等 `build_report` 成功后才可以创建对应的 TaskInstance。

## 三、为什么节点保存 TaskDefinition 快照

`WorkflowNode` 中既保存 `TaskDefinitionID`，又保存：

- `TaskTypeSnapshot`
- `PayloadSnapshot`
- `TimeoutSeconds`
- `MaxRetry`
- `RetryIntervalSeconds`

原因是 TaskDefinition 可能在未来被修改。例如 v1 发布时，邮件地址是 `a@example.com`；后来用户把 TaskDefinition 改成 `b@example.com`。如果运行 v1 时重新读取 TaskDefinition，历史版本会被悄悄改变。

所以发布时复制快照：

```text
TaskDefinition 当前配置
        ↓ 发布时复制
WorkflowNode 快照
        ↓ 运行时使用
TaskInstance
```

`TaskDefinitionID` 只用于追溯来源，真正执行以快照为准。

## 四、DRAFT 和 PUBLISHED 的编辑边界

```text
DRAFT：允许新增、修改、删除 Node 和 Edge
PUBLISHED：只读，不允许再修改图
ARCHIVED：只读，也不能启动新运行
```

因此 Node/Edge 的每个写操作都必须先确认 Version 是 `DRAFT`。不能只依赖 Handler 判断，因为未来可能还有脚本、后台任务或其他入口调用 Service。

## 五、节点保存业务

创建节点时，Service 应完成：

1. 校验用户身份、Version ID、NodeKey、名称和 TaskDefinition ID。
2. 查询 Definition，确认当前用户拥有它。
3. 查询 Version，确认它属于这个 Definition。
4. 确认 Version 状态是 `DRAFT`。
5. 查询 TaskDefinition，确认它属于当前用户。
6. 从 TaskDefinition 复制执行配置到 Node 快照。
7. 保存 Node。

NodeKey 是版本内部稳定的业务标识，例如 `fetch_orders`。同一版本不能有两个相同 NodeKey，数据库唯一索引会兜底，但 Service 应返回清楚的冲突错误。

不要让客户端直接提交快照字段作为可信配置。客户端只提交“引用哪个 TaskDefinition”，快照由服务端读取并生成。

## 六、边保存业务

创建边时，Service 应完成：

1. 校验 Version 存在且属于当前用户。
2. 确认 Version 仍是 `DRAFT`。
3. 校验 `FromNodeKey` 和 `ToNodeKey` 不为空。
4. 拒绝自环：`A → A`。
5. 查询同一版本中的两个 NodeKey 都存在。
6. 保存 Edge。

边只保存 NodeKey，不直接保存 Node ID，是因为 NodeKey 是版本内部稳定的业务标识，导出、导入和发布校验更容易理解。

## 七、发布前 DAG 校验

发布不能只判断“至少有一个节点”。至少需要验证：

1. 节点数量大于 0。
2. 每条边的起点和终点都存在。
3. 不存在自环。
4. 不存在重复边。
5. 至少有一个入口节点：入度为 0。
6. 至少有一个出口节点：出度为 0。
7. 整张图无环。

例如：

```text
A → B → C
```

入度：A=0、B=1、C=1；出度：A=1、B=1、C=0，合法。

下面这张图不合法：

```text
A → B → C → A
```

每个节点都在环里，没有节点能作为拓扑排序的起点。

## 八、环检测：拓扑排序的实际思路

使用 Kahn 拓扑排序：

1. 统计每个节点的入度。
2. 把所有入度为 0 的节点放入队列。
3. 取出一个节点，把它指向的节点入度减 1。
4. 某个节点入度变成 0，就加入队列。
5. 直到队列为空。
6. 如果处理数量等于节点总数，无环；否则有环。

例子：

```text
A → B → C
```

```text
初始队列：[A]
处理 A：B 入度变 0
处理 B：C 入度变 0
处理 C：结束
处理数量 3 = 节点数量 3，合法
```

环图：

```text
A → B → C → A
```

初始没有入度为 0 的节点，处理数量为 0，小于节点数量，因此判定有环。

## 九、发布必须是条件更新

校验通过后，不能无条件执行：

```sql
UPDATE workflow_versions SET status = 'PUBLISHED' WHERE id = ?
```

正确条件是：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED', published_at = ?, updated_at = ?
WHERE id = ? AND status = 'DRAFT'
```

检查 `RowsAffected`：

- 1：本次发布成功；
- 0：版本已经被发布、归档，或状态发生变化，返回状态冲突。

这样即使两个请求同时点击发布，也只有一个请求能完成状态转换。

## 十、Repository 和 Service 的下一步接口

Repository 可以逐步增加：

```text
CreateNode(ctx, node)
FindNodesByVersionID(ctx, versionID)
FindNodeByVersionIDAndKey(ctx, versionID, nodeKey)
CreateEdge(ctx, edge)
FindEdgesByVersionID(ctx, versionID)
PublishVersion(ctx, versionID, now) (updated bool, err error)
```

Service 再提供：

```text
CreateNode
CreateEdge
PublishVersion
```

其中 `PublishVersion` 负责加载整张图和 DAG 校验，Repository 只负责保存、查询和条件更新。

## 十一、推荐编码顺序

1. 先修复 `CreateNewVersion` 返回对象的问题。
2. 实现 Node Repository。
3. 实现 Edge Repository。
4. 实现 Node Service，只允许 DRAFT 版本编辑。
5. 实现 Edge Service，检查两端 Node 存在且禁止自环。
6. 实现内存中的 DAG 校验器，先完成入度统计和拓扑排序。
7. 实现 `PublishVersion`，校验通过后条件更新状态。
8. 执行 `gofmt` 和 `go build ./...`。

## 十二、手工验收场景

1. DRAFT 版本可以新增两个节点和一条边。
2. PUBLISHED 版本新增节点必须被拒绝。
3. 边引用不存在的 NodeKey 必须被拒绝。
4. `A → A` 自环必须被拒绝。
5. `A → B → C` 可以发布。
6. `A → B → C → A` 不能发布。
7. 没有入口或没有出口的图不能发布。
8. 两个并发发布请求只能有一个成功。
9. 发布后修改原 TaskDefinition，已发布 Node 的快照不能变化。

## 本节完成标准

```text
DRAFT 版本可以逐步编辑节点和边
PUBLISHED 版本不可再编辑
节点执行配置在发布时被冻结为快照
发布前能识别非法边、自环、孤立图和环
只有合法 DAG 才能发布
发布状态转换具备并发安全性
```
