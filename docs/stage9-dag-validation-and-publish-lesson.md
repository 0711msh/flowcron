# 阶段 9：DAG 校验与工作流版本发布

## 本节开始前的情况

- `WorkflowVersionRepository.CreateNewVersion` 已直接返回传入对象，数据库生成的 ID 可以带回。
- Node 已保存 `TaskDefinition` 的执行配置快照；Edge 已通过同一个 `WorkflowVersionID` 查询起点和终点。
- Node/Edge 的错误映射、重复数据提示和仓储防御性检查还有可改进之处，但先不阻塞主线；数据库唯一索引继续作为重复数据的保护。
- 进入本节前要确认 Node 和 Edge 的创建链路能保存数据。阶段 8 的完整 MySQL/Worker 手工验收和 `TaskInstance.ScheduledAt` tag 仍是后续事项。

## 一、本节的目标

用户已经能把一张图逐步编辑成：

```text
fetch_orders → clean_orders → build_report → send_email
```

但 DRAFT 只是编辑中的草稿，不能启动。本节要实现：

```text
DRAFT 工作流版本
    ↓ 加载节点和边
    ↓ 验证整张图合法且无环
    ↓ 条件更新状态
PUBLISHED 工作流版本
```

发布意味着冻结配置。后续 WorkflowInstance 只能绑定已经发布的版本。

## 二、真实场景：为什么发布前必须验图

假设“每日销售报表”有：

```text
A：拉取订单
B：清洗数据
C：生成报表
D：发送邮件
```

合法依赖是：

```text
A → B → C → D
```

如果用户误连成：

```text
A → B → C → A
```

那么 A 要等 C，C 又要等 B，B 又要等 A。没有任何节点可以开始，工作流永远不会推进。这就是“环”。保存 DRAFT 时用户还在编辑，可以暂时存在不完整结构；点击发布时必须拒绝它。

## 三、第一版发布规则

发布前至少检查：

1. 至少存在一个节点。
2. 每条边的起点和终点都能在本版本节点集合中找到。
3. 至少有一个入口节点，即入度为 0。
4. 至少有一个出口节点，即出度为 0。
5. 图中没有环。

自环和重复边在创建 Edge 时已经应被拒绝；发布校验器仍可防御性检查边端点，但不必把每类小提示都设计成复杂体系。

入口节点是没有前置节点、可以首先执行的节点。出口节点是不再被其他节点依赖的终点。

## 四、拓扑排序如何检测环

使用 Kahn 算法。它不是魔法：它反复找“当前没有任何前置依赖”的节点并移除。

对图：

```text
A → B → C
```

入度是：

```text
A: 0, B: 1, C: 1
```

处理过程：

```text
队列初始为 [A]
处理 A，B 的入度减到 0，把 B 入队
处理 B，C 的入度减到 0，把 C 入队
处理 C
处理节点总数为 3，等于图中节点数 3，所以无环
```

对环：

```text
A → B → C → A
```

```text
A、B、C 的入度都为 1
没有入度为 0 的节点，队列为空
处理节点数为 0，小于总数 3，因此存在环
```

实现时用两个 map：

```text
inDegree[nodeKey]       当前入度
outgoing[nodeKey]       从该节点出发的后继列表
```

算法的核心伪代码：

```text
为每个 NodeKey 初始化 inDegree=0 和 outgoing=[]
遍历 Edge：
    确认 FromNodeKey 和 ToNodeKey 存在
    inDegree[to]++
    outgoing[from] 加入 to

将所有 inDegree=0 的 key 放进队列
processed=0
队列不为空时：
    取出一个 key，processed++
    遍历 outgoing[key]：
        对每个后继 inDegree--
        若后继入度变成 0，加入队列

processed == 节点数 → 无环
否则 → 有环
```

不要只判断“队列里最开始有没有节点”就认定成功；必须处理整张图，并比较 `processed` 和总节点数。

## 五、校验器应该放在哪里

DAG 校验是纯业务计算，不需要直接访问数据库。建议放在 Service 包中作为普通函数，输入为节点 key 列表和边列表，输出 error：

```text
ValidateDAG(nodes, edges) error
```

好处是职责清楚：

- Repository：把某个 Version 的 Node/Edge 从数据库读出来。
- Validator：检查这批内存数据是不是合法 DAG。
- Service：验证用户归属和状态，调用 Repository 加载图，调用 Validator，最后请求发布。

这样以后从 HTTP、命令行或后台工具发布工作流，都能复用相同的验证逻辑。

## 六、Repository 需要的最小能力

为了发布一个 Version，至少要补：

```go
FindNodesByVersionID(ctx context.Context, versionID uint64) ([]*model.WorkflowNode, error)
FindEdgesByVersionID(ctx context.Context, versionID uint64) ([]*model.WorkflowEdge, error)
PublishVersion(ctx context.Context, versionID uint64, now time.Time) (bool, error)
```

`PublishVersion` 应执行条件更新：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED', published_at = ?, updated_at = ?
WHERE id = ? AND status = 'DRAFT'
```

`RowsAffected == 1` 表示本次发布成功；等于 0 表示版本状态已经变化，Service 返回状态冲突。

条件更新很重要：如果两个请求同时点击发布，数据库会让状态转换只成功一次。

## 七、Service 的完整发布流程

`PublishVersionInput` 至少包含：

```text
UserID
WorkflowDefinitionID
WorkflowVersionID
```

发布 Service 按下面顺序执行：

1. 校验输入和用户 ID。
2. 通过 `WorkflowDefinitionID + UserID` 查询 Definition，确认归属且为 ACTIVE。
3. 通过 `WorkflowVersionID + WorkflowDefinitionID` 查询 Version。
4. 确认 Version 当前是 DRAFT。
5. 加载该版本所有 Node 和 Edge。
6. 调用 DAG 校验器；非法则返回参数/状态错误，不更改版本状态。
7. 调用 `PublishVersion` 条件更新状态并设置 `PublishedAt`。
8. 更新成功后返回发布后的版本信息。

重要：校验失败时不能有任何发布状态写入。数据库状态仍应是 DRAFT，用户修正图后可以再试。

## 八、关于“校验后图又被改”的并发问题

发布会同时读取 Node/Edge 和改变 Version 状态。理论上另一个请求可能在校验完成、发布更新之前添加一条边。

第一版至少让每个 Node/Edge 写入操作都先查询 Version 且要求状态为 DRAFT，发布使用 `WHERE status='DRAFT'` 条件更新。这样发布完成之后的新编辑会被拒绝。

如果以后要严格处理“恰好并发编辑和发布”的竞态，可在事务中锁定 Version 行，并让所有 Node/Edge 写入也遵守相同的 Version 行锁。当前先完成单版本状态机和条件更新，不要因此停下 DAG 主线；将此并发强化作为后续可靠性工作。

## 九、推荐实现顺序

1. Node Repository 增加 `FindNodesByVersionID`。
2. Edge Repository 增加 `FindEdgesByVersionID`。
3. 编写纯内存 DAG 校验函数：空图、边端点、入口/出口、环检测。
4. WorkflowVersion Repository 增加 `PublishVersion` 条件更新。
5. WorkflowVersion Service 增加 `PublishVersion`，按定义归属、版本状态、加载图、校验、发布的顺序串起来。
6. 执行 `gofmt` 和 `go build ./...`。
7. 手动创建一张合法 DAG 发布，再尝试发布一张有环的 DAG。

## 十、手工验收场景

```text
1. 没有节点的版本不能发布。
2. A → B → C 能发布。
3. A → B → C → A 不能发布，版本仍为 DRAFT。
4. 引用不存在 NodeKey 的边不能发布。
5. 有入口、无出口的异常图不能发布。
6. PUBLISHED 版本不能再次发布或编辑。
7. 用户不能发布其他用户的版本。
8. 两个并发发布请求最多一个成功。
```

## 本节完成标准

```text
服务可以加载某版本的全部节点和边
校验器能接受合法 DAG 并拒绝有环图
无节点、坏边和无入口/出口图不能发布
只有属于当前用户的 DRAFT Version 可以发布
发布状态使用条件更新，重复发布不会产生错误状态
```

完成后，下一块就可以进入 WorkflowInstance 创建和节点运行时推进：从已发布版本复制 NodeInstance，再把 READY 节点接入现有 TaskInstance/Worker 执行链路。
