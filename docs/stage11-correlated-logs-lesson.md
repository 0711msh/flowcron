# 阶段 11：关联 ID 与任务链路结构化日志

> 本文是阶段总览，先不要一次性啃完整篇。按小节逐步学习；当前从[第 1 小节：先看懂一条请求日志](./stage11-correlated-logs-part1.md)开始，只实现 HTTP 请求日志的 `request_id`。后续任务/Attempt/Workflow 日志等内容等前一小节完成后再逐块展开。

## 本次遗留问题

- 条件分支最小后端链路已经实现，但尚未手测 `TASK -> BRANCH -> TASK` 的命中、未命中和工作流最终状态。
- `recursiveSetSkip` 当前没有把递归调用错误向上传递；这项可靠性改进先不阻塞后续阶段，后续联调遇到问题再处理。
- 当前分支发布校验只支持从 TASK 开始、BRANCH 有且只有一个 TASK 前置、BRANCH 出口连接 TASK；LOOP、PARALLEL 控制节点和更复杂汇聚暂缓。

## 本节要解决什么

系统运行失败时，只看一条日志经常不知道它属于哪个用户请求、哪个 TaskInstance 或哪次 Attempt。比如 Worker 打印“任务执行失败”，但 Server 的日志只打印“报告失败”，没有共同标识，就很难确认它们是不是同一次执行。

本节先建立统一的日志关联方式，让一条任务执行链路可以通过稳定 ID 从 API、Scheduler、Server、Worker 一路追踪。这里先做结构化日志和关联字段，不引入 Prometheus、分布式 Trace 或审计表。

## 先区分两类 ID

- `request_id`：标识一次 HTTP 请求。用户重试请求时会产生新的 request_id；它适合定位“这次 API 请求发生了什么”。
- 业务 ID：标识持久化业务对象，例如 `task_instance_id`、`attempt_id`、`worker_id`、`workflow_instance_id`。它们跨多个 HTTP 请求仍然不变，适合定位“这次任务运行发生了什么”。

因此，不要把 request_id 当成任务 ID，也不要指望一个 request_id 覆盖整个异步执行周期。任务可能在 API 请求结束几分钟后才被 Worker 领取。

## 真实执行链路

以用户手动运行一个 HTTP 任务为例：

1. 用户调用运行接口。HTTP 中间件创建或校验 `request_id`，并在请求完成日志中记录它。
2. Service 创建 TaskInstance。此时生成 `task_instance_id`，后续 Scheduler、Worker、Report 都围绕它工作。
3. Worker Acquire 后得到 `task_instance_id` 和新建的 `attempt_id`。Worker 开始、执行结束和上报结果的日志都记录这两个 ID 与 `worker_id`。
4. Server 处理 Report 时也记录相同的 `task_instance_id`、`attempt_id`、`worker_id`。这样即使 Report 是另一个 HTTP 请求，也能按业务 ID 找回整次执行。
5. 如果是 Workflow 节点任务，再额外记录 `workflow_instance_id`、`workflow_node_instance_id` 和 `node_key`，即可从工作流运行定位到具体节点。

关联关系是：

```text
request_id 只串起一次 HTTP 请求
task_instance_id 串起一次逻辑任务运行
attempt_id 串起一次实际执行尝试
workflow_instance_id / node_key 补充工作流上下文
```

## 日志事件怎么设计

不要只打印自由文本，例如“任务失败了”。每条关键日志应有稳定的事件名和结构化字段，便于搜索、聚合和告警。建议先覆盖这些事件：

- `task_instance.created`
- `task.acquire.accepted`
- `attempt.started`
- `attempt.renew.failed`
- `attempt.report.accepted`
- `attempt.report.rejected`
- `attempt.retry.scheduled`
- `workflow.node.transitioned`

每个事件只记录当时确实可得的字段。API 请求日志记录 `request_id`、method、path、status、duration；Worker 执行日志记录 `worker_id`、`task_instance_id`、`attempt_id`；Workflow 日志再增加工作流和节点字段。不要为了字段齐全而在日志里额外查数据库。

## ID 从哪里来、怎么传

- HTTP 入口处的 request_id 应由 Server 生成，或接受格式合法的调用方 ID；无论来源如何，都要限制长度和字符，避免把任意请求头原样写入日志。
- 同一个 HTTP 请求内，Handler 和 Service 应能取得相同的 request_id。完成响应日志时也应记录同一个值。
- 异步任务不依赖原 HTTP Context 存活。TaskInstanceID、AttemptID、WorkerID 来自数据库记录和 Worker 协议，在任务执行日志中直接作为字段记录。
- Workflow 关联字段来自当前 TaskInstance 对应的 WorkflowNodeInstance，不应猜测或由 Worker 自己拼装。

当前 `RequestLogger` 已有 method、path、status、duration 等字段，Zap Logger 也已支持 JSON 格式；本节是在现有基础上补齐关联字段和业务事件，不需要替换日志库。

## 重要设计边界

- 日志用于解释过程，不是最终业务事实。TaskInstance、TaskAttempt 和 WorkflowNodeInstance 的数据库状态才是事实来源。
- 不要记录密码、JWT、LeaseToken、完整敏感 Payload 或未脱敏的执行结果。
- 不要把 task_instance_id、attempt_id 作为 Prometheus 标签。它们数量无限，适合日志检索，不适合指标标签。
- 失败日志应包含错误类型和错误原因，但避免同一错误在每一层重复打印多遍。底层返回错误，上层在真正负责处理或结束请求的边界记录一次即可。

## 本节实现范围

1. HTTP 请求生成并传播 `request_id`，请求完成日志可以按此字段检索。
2. Server 创建任务、领取任务和处理 Report 的关键日志补上业务关联 ID。
3. Worker 的开始、执行失败和 Report 结果日志统一使用 `task_instance_id`、`attempt_id`、`worker_id` 字段名。
4. Workflow 节点推进日志在可取得上下文时补充 `workflow_instance_id` 和 `node_key`。
5. 用一次普通任务和一次工作流任务手动运行，分别按 `task_instance_id` 和 `workflow_instance_id` 搜索日志，确认关键链路能串起来。

本节先不做指标、Trace、审计记录、告警规则和日志查询页面。关联日志建立后，下一块再加入低基数的运行指标，例如队列等待时长、执行耗时、失败数量和在线 Worker 数。

## 完成标准

- 从一个 `task_instance_id` 可以找到创建、领取、Attempt 执行和 Report 处理的关键日志。
- 从一个 `attempt_id` 可以明确知道由哪个 Worker 执行，以及成功或失败原因。
- Workflow 节点任务日志还能定位到对应的 WorkflowInstance 和 NodeKey。
- request_id 与业务 ID 含义清楚，不相互替代；日志中没有 LeaseToken、密码等秘密。
