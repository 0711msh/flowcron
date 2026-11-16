# 阶段 9：取消上报与工作流收敛

## 本节目标

本节处理 Worker 上报 `CANCELED` 后，如何同时收敛任务层、节点层和工作流层状态。

当前 MVP 采用“取消一个工作流节点，整个工作流停止推进”的语义。也就是说，取消不是跳过一个节点继续执行后面的节点，而是结束这次工作流运行。

## 为什么不能只修改当前任务

一个工作流同时存在三层状态：

```text
TaskAttempt              一次 Worker 执行尝试
TaskInstance             一个节点对应的一次任务
WorkflowNodeInstance     该节点在本次工作流运行中的状态
WorkflowInstance         整个工作流运行的状态
```

例如：

```text
A -> B
A -> C
```

如果 B 被取消，只把 B 的 TaskInstance 改为 CANCELED，工作流仍然可能保持 RUNNING。之后系统既不知道是否应该继续，也没有后继任务可以创建，因此会出现“任务层结束、工作流层卡住”的状态。

所以 MVP 的最终语义是：

```text
Attempt             -> CANCELED
TaskInstance        -> CANCELED
WorkflowNodeInstance-> CANCELED
WorkflowInstance    -> CANCELED
```

并且不再创建后继节点任务。

## 取消上报的完整事务流程

`CompleteCanceled` 已经有事务，所有状态变化必须继续放在同一个事务中：

1. 锁定 Worker。
2. 锁定 TaskInstance。
3. 根据 AttemptID、TaskInstanceID、WorkerID、LeaseToken 锁定 Attempt。
4. 检查这是合法的取消报告：Attempt 和 TaskInstance 仍为 RUNNING，且 TaskInstance 存在 `CancelRequestedAt`。
5. 将 Attempt 改为 CANCELED。
6. 将 TaskInstance 改为 CANCELED。
7. 释放 Worker 槽位。
8. 根据 `TaskInstanceID` 查询 WorkflowNodeInstance。
9. 如果查不到，说明是普通任务，事务到此结束。
10. 如果查到，将当前节点实例改为 CANCELED。
11. 根据节点实例查询 WorkflowInstance。
12. 将 WorkflowInstance 改为 CANCELED。
13. 将还没有开始的 WAITING 节点标记为 CANCELED，避免它们永远等待。
14. 对其他仍在 RUNNING 的工作流任务设置 `CancelRequestedAt`，让它们在下一次续租时收到取消信号。

## 并行节点的实际例子

```text
A -> B
A -> C
```

假设 B、C 都正在执行，用户取消 B：

```text
B 的 Attempt          -> CANCELED
B 的 TaskInstance     -> CANCELED
B 的 NodeInstance     -> CANCELED
WorkflowInstance      -> CANCELED
C 的 TaskInstance     -> CancelRequestedAt != nil
```

C 不应该立刻被服务器强行改为 CANCELED，因为 C 可能仍在 Worker 中执行。服务器只能先发出取消请求，Worker 收到续租响应后取消自己的 context，再上报 CANCELED。

因此“工作流已经 CANCELED”和“所有运行中的节点都已经完成取消上报”可以短暂同时存在。工作流状态表示业务上已经终止，不代表每个 Worker 已经瞬间停止。

## 其他取消报告如何处理

当 C 后续上报 CANCELED 时：

- Attempt 和 TaskInstance 仍然要正常完成 CANCELED 状态收敛。
- C 的 WorkflowNodeInstance 改为 CANCELED。
- WorkflowInstance 已经是 CANCELED，因此不能再次要求它必须是 RUNNING。
- 不能因为 C 的取消报告而返回状态冲突。

这意味着 `CompleteCanceled` 的校验不能永远要求：

```text
WorkflowInstance = RUNNING
```

它只需要确认当前 Attempt 和当前 TaskInstance 的状态合法；工作流已经是 CANCELED 时，应允许其他节点完成取消报告。

## 成功报告与取消后的工作流

取消一个节点后，其他节点可能在取消请求到达前已经成功上报。`CompleteSuccess` 必须先检查所属 WorkflowInstance：

```text
WorkflowInstance != RUNNING
```

此时不能再创建后继节点任务，也不能把工作流改回 SUCCESS。可以完成当前 TaskInstance 的成功记录，但工作流推进逻辑必须直接跳过。

## 本节代码落点

主要修改文件：

```text
internal/repository/work_repository.go
```

主要修改位置：

```text
CompleteCanceled
    当前任务状态收敛后，增加 WorkflowNodeInstance 和 WorkflowInstance 同步

CompleteSuccess
    查询到 WorkflowInstance 后，只有 RUNNING 才允许继续推进后继节点
```

暂时不需要修改 Worker Handler、Worker Service 或客户端协议。

## 本节完成标准

```text
普通任务取消：只结束 Attempt、TaskInstance、释放槽位
工作流节点取消：额外结束 NodeInstance 和 WorkflowInstance
等待中的节点：不再保持 WAITING，统一停止
其他运行节点：通过 CancelRequestedAt 异步取消
取消后的成功报告：不能重新推进 DAG 或把工作流改成 SUCCESS
```

