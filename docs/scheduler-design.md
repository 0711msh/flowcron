# FlowCron 单机 Scheduler 设计

> 状态：阶段 5 实现前设计
>
> 更新日期：2026-09-16

## 1. 目标与边界

Scheduler 负责将已到期的 `TaskDefinition` 转换为 `PENDING` 的 `TaskInstance`。

Scheduler 不负责执行任务，不创建 `TaskAttempt`，也不负责 HTTP/Builtin 执行结果。

```text
TaskDefinition --Scheduler--> TaskInstance(PENDING)
TaskInstance   --Worker-----> TaskAttempt(RUNNING)
TaskAttempt    --Executor---> SUCCESS/FAILED/TIMEOUT
```

## 2. 第一版运行参数

- 扫描间隔：2 秒。
- 单批最大任务数：50。
- 时间基准：数据库和调度计算统一使用 UTC。
- 到期条件：`status = ENABLED AND next_run_time IS NOT NULL AND next_run_time <= now`。
- 排序：`next_run_time ASC, id ASC`。
- 第一版为单进程单调度循环，但数据库逻辑保留未来多节点演进能力。

## 3. 单次 Tick 流程

```text
1. 开启 MySQL 事务
2. 查询并锁定一批已到期任务
3. 对每个任务记录本次逻辑调度时间
4. 保存 SCHEDULED + PENDING 任务实例快照
5. ONCE：禁用任务并清空 next_run_time
6. CRON：基于本次逻辑调度时间计算下一次时间
7. 更新 last_run_time 和 next_run_time
8. 提交事务
```

创建实例与推进任务时间必须处于同一事务，避免“已创建实例但未推进时间”或“已推进时间但未创建实例”。

## 4. ONCE 与 CRON 规则

### ONCE

- `scheduled_at = task.next_run_time`。
- 创建一个实例后把任务改为 `DISABLED`。
- `last_run_time = scheduled_at`。
- `next_run_time = NULL`。

### CRON

- `scheduled_at = task.next_run_time`，而不是实际扫描时间。
- 下一次时间使用 `schedule.Next(scheduled_at)` 计算。
- `last_run_time = scheduled_at`。
- 任务继续保持 `ENABLED`。

第一版对停机期间错过的 CRON 调度点采用逐步追赶：每个 Tick 对同一任务最多推进一个调度点。后续可增加最大补偿数或跳过历史调度点的策略。

## 5. 防重复实例

一个自动调度实例的自然唯一身份是：

```text
(task_definition_id, scheduled_at, trigger_type)
```

它表示“某个任务定义在某个逻辑时间，由某种触发方式产生的实例”。重试同一调度点时，这三个值不变，数据库因此可以拒绝重复数据。

但是 MySQL 不支持常规的部分唯一索引（例如只对 `trigger_type = SCHEDULED` 生效）。直接对三列建唯一索引会同时限制手动运行，而手动运行应允许用户连续触发。

因此第一版选择增加：

```text
schedule_key: nullable + unique
```

规则：

- 自动调度实例：`schedule_key = "<task_definition_id>:<scheduled_at UTC RFC3339Nano>"`。
- 手动实例：`schedule_key = NULL`。
- MySQL 唯一索引允许多条 `NULL`，所以手动运行不受限制。
- 同一自动调度点的 key 相同，因此重复插入会被数据库拒绝。

这个唯一约束是事务和行锁之外的最后一道幂等防线。

## 6. 并发与锁

到期任务查询使用事务内行锁。MySQL 8 可使用：

```sql
SELECT ...
FROM task_definitions
WHERE status = 'ENABLED'
  AND next_run_time <= ?
ORDER BY next_run_time, id
LIMIT ?
FOR UPDATE SKIP LOCKED;
```

`FOR UPDATE` 防止另一调度器同时处理同一行；`SKIP LOCKED` 让另一调度器跳过已锁定任务，而不是整批等待。

## 7. 生命周期

Scheduler 使用与进程退出信号关联的 Context：

```text
main 创建 stopCtx
-> 启动 Scheduler.Run(stopCtx)
-> 收到 SIGINT/SIGTERM
-> stopCtx.Done()
-> Scheduler 停止 ticker 并退出
-> HTTP Server 优雅关闭
-> MySQL 连接池关闭
```

Scheduler 的单次 Tick 接受 Context，数据库查询和事务应响应取消。

## 8. 错误策略

- 某次 Tick 失败：记录错误，不终止整个 Scheduler。
- 事务内某个任务处理失败：整批回滚，下一 Tick 重试。
- Cron 表达式异常：回滚并记录任务 ID；后续可演进为自动禁用脏数据任务。
- 唯一约束冲突：表示该调度点已生成，需要根据任务当前时间状态继续推进；第一版先通过行锁与事务降低出现概率。

## 9. 验收标准

- ONCE 任务到期只产生一个 `SCHEDULED` 实例，随后自动禁用。
- CRON 任务到期产生实例并推进 `next_run_time`。
- `scheduled_at` 保留逻辑调度时间，不被扫描延迟覆盖。
- 创建实例与推进时间具有原子性。
- 同一自动调度点无法重复插入。
- Scheduler 可响应 Context 取消并优雅停止。

