# 阶段 9 收尾：取消边界、Reaper 兜底与手工验收

## 本节遗留问题

取消 Report 主流程已经接入，但阶段 9 还剩三个边界需要收口：

1. 用户取消一个尚未被 Worker 领取的工作流任务时，当前 `CancelPending` 只会结束 `TaskInstance`，可能留下 `WorkflowNodeInstance=RUNNING`、`WorkflowInstance=RUNNING`。
2. Worker 没有正常上报取消、租约过期时，Reaper 已能结束任务层状态，但还需要确认工作流节点层是否同步收敛。
3. 成功、失败、取消三个 Report 都需要保证工作流进入终态后不再被后续迟到报告重新推进。

## 一、先理解“用户取消”和“Worker 取消报告”的区别

用户点击取消不是最终结果，而是一个请求：

```text
用户请求取消
    -> Server 写 CancelRequestedAt
    -> Worker 续租时收到 CancelRequested=true
    -> Worker 取消执行 context
    -> Worker 上报 CANCELED
    -> Server 才把 Attempt 和 TaskInstance 收敛为 CANCELED
```

但 `PENDING` 任务没有 Worker，也没有 Attempt。它不需要等待 Worker，所以可以直接结束：

```text
PENDING TaskInstance       -> CANCELED
对应 NodeInstance           -> CANCELED
WorkflowInstance            -> CANCELED
```

这就是为什么“运行中取消”和“尚未领取取消”必须分开处理。

## 二、PENDING 工作流任务取消的正确流程

以工作流入口节点 A 为例：

```text
WorkflowInstance = RUNNING
NodeInstance A = RUNNING
TaskInstance A = PENDING
```

用户取消 A 时，事务内应该：

1. 锁定 `TaskInstance`。
2. 确认它仍为 `PENDING`。
3. 通过 `WorkflowNodeInstance.TaskInstanceID` 查找节点实例。
4. 锁定并将节点实例改为 `CANCELED`。
5. 将任务实例改为 `CANCELED`，写入 `FinishedAt`。
6. 通过节点实例的 `WorkflowInstanceID` 锁定工作流实例。
7. 将工作流实例改为 `CANCELED`。

整个过程不涉及 Attempt，也不涉及 Worker 槽位。

## 三、Reaper 为什么必须同步工作流

Reaper 处理的是 Worker 消失或租约过期：

```text
Attempt = RUNNING
LeaseExpireAt < now
Worker 没有正常 Report
```

如果这是普通任务，Reaper 只需要按重试策略处理任务实例。

如果这是工作流任务，则要分两种：

### 普通过期

```text
Attempt 失败
TaskInstance 可重试 -> PENDING
NodeInstance 继续 RUNNING
WorkflowInstance 继续 RUNNING
```

### 已请求取消后过期

```text
Attempt -> CANCELED
TaskInstance -> CANCELED
NodeInstance -> CANCELED
WorkflowInstance 已经是 CANCELED
```

Reaper 不能把“收到取消请求但 Worker 没有回来”的任务当作普通失败重试，否则取消的任务会被重新执行。

## 四、三个 Report 的终态保护

工作流状态是一个单向终态机：

```text
RUNNING -> SUCCESS
RUNNING -> FAILED
RUNNING -> CANCELED
```

终态不能反向变化：

```text
SUCCESS 不能 -> RUNNING
FAILED   不能 -> SUCCESS
CANCELED 不能 -> SUCCESS
```

因此迟到报告到达时：

- Attempt 和 TaskInstance 是否能幂等收敛，按各自状态判断。
- 工作流已经是终态时，绝不能创建后继 TaskInstance。
- 工作流已经是 `CANCELED` 或 `FAILED` 时，成功报告只能记录任务层结果，不能推进 DAG。
- 取消报告允许把其他仍在运行的节点逐个收敛为 `CANCELED`，但不能重复修改已结束节点。

## 五、阶段 9 的最终手工验收场景

不需要先写自动化测试，可以按下面顺序手测：

### 场景 1：线性成功

```text
A -> B
A 成功 -> 创建 B
B 成功 -> WorkflowInstance SUCCESS
```

### 场景 2：并行分支

```text
A -> B
A -> C
A 成功 -> B、C 都创建
```

### 场景 3：汇聚节点

```text
B、C -> D
B 成功 -> D 不创建
C 成功 -> D 创建
```

### 场景 4：最终失败

```text
A 重试耗尽
NodeInstance A = FAILED
WorkflowInstance = FAILED
B 不再创建
```

### 场景 5：运行中取消

```text
B 正在运行
用户取消 B
CancelRequestedAt 写入
Worker 续租收到取消
Worker 上报 CANCELED
WorkflowInstance = CANCELED
```

### 场景 6：PENDING 取消

```text
A 已创建但还没被 Worker 领取
用户取消 A
TaskInstance = CANCELED
NodeInstance = CANCELED
WorkflowInstance = CANCELED
```

### 场景 7：取消后迟到成功

```text
WorkflowInstance 已 CANCELED
Worker 随后上报 SUCCESS
不能创建后继节点
不能把 WorkflowInstance 改为 SUCCESS
```

## 阶段 9 完成标准

满足下面条件，就可以进入阶段 10：

```text
工作流定义可发布
工作流实例可启动
入口节点可执行
成功节点能推进后继节点
并行和汇聚依赖正确
重试耗尽能结束工作流
运行中取消能异步收敛
PENDING 取消不会留下 RUNNING 工作流
Reaper 取消兜底不会重新重试
终态工作流不会被迟到报告重新推进
```

