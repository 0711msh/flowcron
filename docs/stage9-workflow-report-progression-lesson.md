# 阶段 9：Worker Report 推进工作流

## 本轮开始前的遗留问题

- `RunVersion` 的 Service 仍需要补充输入、用户归属和 `PUBLISHED` 版本校验；这些属于启动接口的核心权限和状态保护，手工验收前需要补上。
- `WorkflowRunRepository` 当前使用简化语义：创建根节点 `TaskInstance` 后就把根节点实例设为 `RUNNING`，暂不在 `Acquire` 时再次更新节点状态。
- `WorkflowNodeInstance` 当前保留了 `NodeKey` 快照。推进逻辑的权威关联应优先使用 `WorkflowNodeID`，不要依赖可能重复保存的字段判断身份。

## 当前项目已经具备什么

统一 Report 已经由 `WorkerHandler.Report` 按状态分发到三个 Service 方法：

```text
SUCCESS  -> ReportSuccess -> CompleteSuccess
FAILED   -> ReportFailure -> CompleteFailure
TIMEOUT  -> ReportFailure -> CompleteFailure
CANCELED -> ReportCanceled -> CompleteCanceled
```

因此工作流不需要新增另一套 Worker 上报接口。普通任务和工作流节点都走同一条执行链路，Repository 在事务中判断当前 `TaskInstance` 是否关联了工作流节点即可。

## 工作流任务如何被识别

工作流启动时创建的任务具有：

```text
TaskInstance.TriggerType = WORKFLOW
WorkflowNodeInstance.TaskInstanceID = TaskInstance.ID
```

Report 处理时，可以通过 `TaskInstanceID` 查询：

```text
workflow_node_instances.task_instance_id = task_instances.id
```

查不到节点实例，说明这是普通手动任务或定时任务，只执行原来的任务完成逻辑；查到了，说明需要额外推进 DAG。

## 成功 Report 的完整流程

以以下流程为例：

```text
A -> B
A -> C
B、C -> D
```

Worker 上报 A 成功时，`CompleteSuccess` 应在现有事务中依次完成：

1. 锁定 Worker、TaskInstance、TaskAttempt。
2. 判断是否是幂等重放；相同成功结果直接返回。
3. 检查 Attempt、TaskInstance 仍是运行状态，且租约仍有效。
4. 将 Attempt 标记为 `SUCCESS`。
5. 将 TaskInstance 标记为 `SUCCESS`，写入摘要和完成时间。
6. 释放 Worker 运行槽位。
7. 查询 `WorkflowNodeInstance`，确认这个任务是否属于工作流。
8. 如果属于工作流，将当前节点标记为 `SUCCESS`，写入 `FinishedAt`。
9. 查询当前节点的出边，也就是它的后继节点。
10. 对每个后继节点，检查它的全部入边对应的前置节点实例是否都是 `SUCCESS`。
11. 所有前置节点都成功时，锁定该后继节点实例，创建它的 `TaskInstance`，回写 `TaskInstanceID`，并将节点推进为 `RUNNING`。
12. 检查该 `WorkflowInstance` 是否所有节点都成功；如果是，将工作流标记为 `SUCCESS`。

A 成功后，B 和 C 都满足条件，因此会同时创建两个 `PENDING` 的 TaskInstance。它们之后由现有 Worker Acquire 机制分别获取，可以并行执行。

## 为什么汇聚节点必须检查全部前置节点

对于：

```text
A -> D
B -> D
```

A 先成功时，D 仍然必须保持 `WAITING`，因为 B 可能还在执行。

只有当 B 也成功后，系统再次检查 D，确认：

```text
A = SUCCESS
B = SUCCESS
```

才可以创建 D 的任务。

当前模型没有保存一个可直接递减的入度计数，因此 MVP 阶段应根据 `WorkflowEdge` 查询全部前置节点，再读取对应 `WorkflowNodeInstance.Status` 判断。以后需要性能优化时，再考虑维护完成计数或缓存。

## 并发和防重复创建

两个前置节点可能几乎同时成功，并同时发现 D 已满足条件。为了避免创建两个 D 任务：

1. 在事务中锁定 D 的 `WorkflowNodeInstance`。
2. 只允许状态仍为 `WAITING` 的节点被推进。
3. 创建 D 的 TaskInstance。
4. 回写 D 的 `TaskInstanceID` 并改为 `RUNNING`。 

另一个事务拿到锁后会发现 D 已经不是 `WAITING`，直接跳过。所有操作必须在同一个数据库事务中，创建任务失败时状态更新也会回滚。

## 失败 Report 与重试的边界

`CompleteFailure` 中已经区分了重试和最终失败，这个边界必须保留：

### 仍可重试

```text
Attempt = FAILED/TIMEOUT
TaskInstance = PENDING
NextAttemptAt = 未来时间
WorkflowNodeInstance = 继续 RUNNING
WorkflowInstance = 继续 RUNNING
```

此时不能把工作流节点标记为失败，因为下一次 Attempt 仍然属于同一个 TaskInstance。

### 重试耗尽

```text
Attempt = FAILED/TIMEOUT
TaskInstance = FAILED/TIMEOUT
WorkflowNodeInstance = FAILED
WorkflowInstance = FAILED
```

工作流进入失败终态后，不再创建后继节点任务。尚未执行的节点可以暂时保留 `WAITING`；如果以后要求每个节点都必须是终态，再统一将未启动节点标记为 `CANCELED`。

## 取消 Report 的边界

当前项目的 MVP 可以采用：工作流节点被用户取消后，整个工作流停止推进：

```text
Attempt = CANCELED
TaskInstance = CANCELED
WorkflowNodeInstance = CANCELED
WorkflowInstance = CANCELED
```

不再创建任何后继任务。若以后需要“某个分支取消但其他分支继续”，需要新增更细的分支策略和跳过状态，当前先不做。

## 代码落点

本轮优先修改：

```text
internal/repository/work_repository.go
```

建议在这个文件中增加私有辅助方法，接收当前事务的 `*gorm.DB`，例如：

```text
推进工作流成功节点
创建满足条件的后继任务
完成工作流节点失败
完成工作流节点取消
检查工作流是否全部成功
```

这些辅助方法不能自己重新开启事务，必须复用 `CompleteSuccess`、`CompleteFailure`、`CompleteCanceled` 已经开启的事务。

本轮不需要修改：

- `WorkerHandler.Report`
- `WorkerService.ReportSuccess`
- `WorkerService.ReportFailure`
- `WorkerService.ReportCanceled`
- Worker 客户端协议

## 一个重要的安全检查

当前 `CompleteSuccess` 在检查租约时直接使用 `*attempt.LeaseExpireAt`。在解引用前必须确认它不为 `nil`，否则异常数据可能导致 Server panic：

```text
LeaseExpireAt == nil -> 拒绝本次首次成功上报
LeaseExpireAt <= now  -> 租约过期，拒绝本次首次成功上报
```

## 本轮实现顺序

1. 先在成功 Report 中识别 `WorkflowNodeInstance`。
2. 完成当前节点成功状态。
3. 实现后继节点全部前置成功判断。
4. 创建后继 TaskInstance 并回写节点实例。
5. 检查 WorkflowInstance 是否整体成功。
6. 再把同样的节点状态同步接入最终失败和取消 Report。
7. 最后手工验收线性流程、并行分支、汇聚节点、重试和取消。
