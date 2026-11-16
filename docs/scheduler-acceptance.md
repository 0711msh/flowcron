# FlowCron 单机 Scheduler 手工验收清单

> 用于阶段 5 完成前的手工验收。
>
> 更新日期：2026-09-20

## 1. 启动与配置

- 服务使用 `server.host`、`server.port`、`read_header_timeout_seconds` 启动。
- Scheduler 启用时输出扫描间隔和批量大小。
- Scheduler 禁用时 HTTP Server 仍可正常运行。
- MySQL 连接时区为 UTC。

## 2. ONCE 任务

- 创建并启用一个未来时间的 ONCE 任务。
- 到期前不产生自动实例。
- 到期后只产生一个 `SCHEDULED + PENDING` 实例。
- 实例 `scheduled_at` 等于原 `next_run_time`，`schedule_key` 非空。
- 任务自动变为 `DISABLED`，`next_run_time` 清空，`last_run_time` 记录原调度时间。

## 3. CRON 任务

- 启用一个每分钟触发的 CRON 任务。
- 每个调度点只产生一个实例。
- 任务保持 `ENABLED`，`last_run_time` 和 `next_run_time` 按 Cron 规则推进。
- 服务暂停后恢复时，按设计逐个补偿已错过的调度点。

## 4. 幂等与恢复

- 将任务 `next_run_time` 人工回退到已存在的 `schedule_key` 调度点。
- Scheduler 不创建重复实例，实例数仍为 1。
- Scheduler 仍能推进任务的 `last_run_time` 和 `next_run_time`。

## 5. 坏任务隔离

- 人工将一个到期 CRON 任务的表达式改为非法值。
- 该任务被改为 `DISABLED`，`next_run_time` 被清空，且不创建实例。
- 错误日志记录一次后，后续 Tick 不再重复处理该任务。
- 同一批中的合法任务仍然正常产生实例。

## 6. 用户隔离与手动运行

- 手动运行的 `schedule_key` 为 `NULL`，连续运行两次都能成功。
- 用户 A 无法查询、取消或读取用户 B 的实例和 Attempt。

## 7. 优雅关闭

- 按下 Ctrl+C 后 Scheduler 停止新 Tick。
- 当前 Scheduler 事务响应 Context 取消并退出。
- HTTP Server 在配置的关闭超时内停止。
- Scheduler 退出后才关闭 MySQL 连接池。

## 8. 数据库结构

- `task_instances.schedule_key` 存在唯一索引。
- 旧的 `idx_task_schedule` 组合唯一索引不存在。
- `task_attempts` 上 `(task_instance_id, attempt_no)` 组合唯一索引存在。
