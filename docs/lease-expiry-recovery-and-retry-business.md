# 阶段 8：租约过期、Worker 宕机恢复与重试业务逻辑

本文只解释完整业务逻辑，不提供实现代码。目标是让你能先理解系统在真实故障下应如何工作，再自行设计和编写 Go 代码。

## 1. 这一整块要解决什么问题

正常执行链路已经有了：Worker 领取 Instance，创建 Attempt，执行任务，最终 Report。

但生产环境一定会发生下面的情况：

```text
Worker A 领取一个 sleep 60 的任务
→ A 在执行第 8 秒断电
→ Server 中 Instance 和 Attempt 都停在 RUNNING
→ A 占用的 Worker 并发槽位没有释放
→ 没有别的 Worker 能接手
```

本业务块负责把这种“半途消失的执行”恢复成可继续推进的状态。最终必须具备：

```text
Worker A 领取
→ A 宕机
→ Attempt 租约过期
→ Reaper 发现并安全结束旧 Attempt
→ 回收 A 的运行槽位
→ 有重试机会：Instance 等待后重新 PENDING
→ Worker B 创建新 Attempt 接手
→ A 迟到续租或上报被拒绝
→ 重试耗尽：Instance 进入最终失败
```

这就是规划中“至少一次执行”的现实含义：任务可能真的被执行多次，因此每一次执行必须有独立 Attempt 记录，外部副作用以后还要依赖幂等键保护。

## 2. 四个对象分别负责什么

| 对象 | 事实 | 故障恢复中的职责 |
|---|---|---|
| Worker | 一个执行进程 | 记录总并发数和节点在线状态 |
| TaskInstance | 用户的一次逻辑运行 | 表示整次任务最终是否成功，或是否等待下一次尝试 |
| TaskAttempt | 一次物理执行 | 记录由谁执行、持有什么租约、为什么结束 |
| LeaseToken | 本次 Attempt 的执行权凭证 | 防止旧执行者覆盖新执行者 |

不要把 Worker 心跳和 Attempt 租约混为一谈。

```text
Worker 心跳：worker-a 这个进程还活着吗？
Attempt 租约：worker-a 是否仍被允许写 Attempt 42 的最终结果？
```

Worker 活着，并不代表它内部每个任务 goroutine 都正常；Worker 死了，也不需要等节点被标记 OFFLINE 才能判断一个具体 Attempt 已经失去执行权。对任务接管，最精确的事实是 `lease_expire_at`。

## 3. 状态机：哪些状态可以怎么走

现有状态已经足够完成第一版，不必额外增加 `LOST` 状态。

### Attempt

```text
RUNNING
 ├─ 正常上报成功 → SUCCESS
 ├─ Worker 上报执行失败 → FAILED
 ├─ Worker 上报执行超时 → TIMEOUT
 └─ Reaper 发现租约过期 → FAILED，error_code=LEASE_EXPIRED
```

租约过期不是“任务执行超时”。它只能证明 Server 失去了对 Worker 的信任，不能证明任务运行超出 `TimeoutSeconds`，所以第一版使用 `FAILED + LEASE_EXPIRED` 更准确。

### Instance

```text
PENDING
  → RUNNING                         Worker 成功领取
RUNNING
  → SUCCESS                         某个有效 Attempt 成功
  → PENDING                         当前 Attempt 失败，但仍可重试
  → FAILED 或 TIMEOUT               当前 Attempt 失败且重试耗尽
PENDING
  → CANCELED                        当前项目已经支持的取消语义
```

`RUNNING → PENDING` 看起来像回退，其实不是撤销历史。失败的 Attempt 已经保留为终态；Instance 回到 PENDING 的意思是“这次业务运行还没有最终结果，正在等下一次物理尝试”。

## 4. 重试次数的准确语义

`MaxRetry` 表示初次执行以外允许额外再尝试多少次，不是最多执行多少次：

| MaxRetry | 最多 Attempt 数 | 失败后的行为 |
|---:|---:|---|
| 0 | 1 | Attempt 1 失败即最终失败 |
| 1 | 2 | Attempt 1 失败可创建 Attempt 2 |
| 2 | 3 | Attempt 1、2 失败可继续；Attempt 3 失败即最终失败 |

判断公式是：当前 AttemptNo 为 `n` 时，只有 `n <= MaxRetry` 才允许下一次尝试。

例如 `MaxRetry=2`：Attempt 1 失败后 `1 <= 2`，允许重试；Attempt 2 失败后 `2 <= 2`，允许重试；Attempt 3 失败后 `3 <= 2` 不成立，最终结束。

## 5. 为什么需要把重试策略快照到 Instance

现在 `TaskDefinition` 有 `RetryIntervalSeconds`，但 `TaskInstance` 只快照了 `MaxRetry`，没有保存重试间隔。

这会出现历史不一致：用户上午创建了一次 Instance，当时任务重试间隔是 10 秒；下午把定义改成 60 秒；上午的运行到晚上失败时，不应该悄悄改用新定义。

因此完整实现需要给 Instance 增加至少两个事实：

```text
retry_interval_seconds  该次运行固定使用的重试间隔
next_attempt_at         下一次允许领取的时间
```

创建手动 Instance 和 Scheduler 创建定时 Instance 时，都从 Definition 复制 `retry_interval_seconds`。第一次创建后就只看 Instance 快照，不再回读 Definition。

第一版使用固定间隔即可：失败时 `next_attempt_at = now + retry_interval_seconds`。指数退避和随机抖动是后续增强，不应该阻塞故障恢复主闭环。

## 6. Acquire 在支持重试后应遵守什么规则

当前 Acquire 只领取 PENDING Instance，且只要发现已有 Attempt 就拒绝。这必须改变，否则 Reaper 把 Instance 放回 PENDING 也没有任何意义。

支持重试后，Acquire 的业务规则是：

1. 只选 `PENDING`、Worker 支持该任务类型、且 `next_attempt_at` 为空或不晚于当前 Server 时间的 Instance。
2. 锁住 Instance，防止两个 Worker 同时为它创建新的 Attempt。
3. 查询该 Instance 已有 Attempt 的最大 `attempt_no`。
4. 新的编号是最大值加一，而不是永远写 1。
5. 新 Attempt 必须生成新的随机 LeaseToken 和新的 LeaseExpireAt。
6. Instance 转为 RUNNING；Worker 的 `current_running` 增加 1。

Instance 的 `StartedAt` 更适合表达“这次逻辑运行首次真正开始”的时间，重试时不要反复覆盖它。每次 Attempt 自己有 `StartedAt`，用于记录本次物理执行的开始时间。

数据库已有 `(task_instance_id, attempt_no)` 唯一索引，这是最后一道防线；真正负责避免两个 Worker 同时创建 Attempt 的主防线仍是 Instance 行锁和条件状态更新。

## 7. Reaper：Server 端的恢复器

Reaper 是 Server 内部后台任务，不是 Worker 内部 ticker。它周期性检查：

```text
status = RUNNING
且 lease_expire_at <= 当前 Server 时间
```

典型工作周期：

```text
候选查询
→ 对每个候选执行一个恢复事务
→ 记录恢复数量或异常
→ 等待下一个周期
```

候选查询不代表已经获得处理权。查询结束到事务开始之间，Worker 可能刚好续租成功。因此真正恢复前必须在事务内再次确认状态和截止时间。

### 单个过期 Attempt 的恢复事务

锁顺序必须与现有 Report 事务一致：

```text
Worker → TaskInstance → TaskAttempt
```

使用统一顺序是为了降低死锁风险。事务内流程：

1. 锁定旧 Attempt 所属 Worker。
2. 锁定对应 TaskInstance。
3. 锁定 TaskAttempt。
4. 重新读取 Server 当前时间，确认 Attempt 仍为 RUNNING、Instance 仍为 RUNNING、`lease_expire_at <= now`。
5. 不满足时直接跳过。这不是错误，说明 Worker 刚续租或已正常上报。
6. 将旧 Attempt 改为 `FAILED`，写入 `finished_at`、`error_code=LEASE_EXPIRED` 和可诊断的错误信息。
7. 将 Worker `current_running` 减 1，且只减一次。
8. 判断是否还有重试机会。
9. 有机会：Instance 改为 PENDING，设置 `next_attempt_at`，不设置 `finished_at`。
10. 无机会：Instance 改为最终 FAILED，设置 `finished_at` 和失败摘要。
11. 提交事务。

Reaper 不应在同一事务里直接创建下一 Attempt。它只把 Instance 放回可领取状态，随后任意满足能力和容量的 Worker 通过正常 Acquire 接手。这样领取、容量控制、任务类型匹配和新 token 仍然只有一条主链路。

## 8. 正常失败也必须走相同重试策略

不能只给“Worker 宕机”重试，而让 `fail`、Executor 错误和任务超时直接终结 Instance。否则同一个任务是否重试会取决于故障发生的位置，业务语义不一致。

建议第一版统一：有效的失败/超时 Report 完成当前 Attempt 后，释放槽位，再根据 `MaxRetry` 决定：

```text
仍可重试 → Instance=PENDING，next_attempt_at=now+固定间隔
重试耗尽 → Instance=FAILED 或 TIMEOUT，finished_at=now
```

第一版的可重试分类可以保持简单：`EXECUTION_FAILED`、`TASK_TIMEOUT`、`LEASE_EXPIRED` 都按任务配置重试；配置错误、未知任务类型、非法 payload 等不可重试，直接最终失败。以后再引入更细的错误分类和指数退避。

### 接入重试时对现有 Report 事务的影响

当前 `CompleteFailure` 的旧逻辑是：失败上报后把 Attempt 结束、把 Instance 直接改成 FAILED/TIMEOUT、释放 Worker 槽位。接入重试后，前两步仍然保留，但 Instance 的处理必须改为分支：

```text
结束当前 Attempt
→ 判断当前 AttemptNo 与 MaxRetry
→ 还有重试机会：Instance=PENDING，写入 next_attempt_at，不写 finished_at
→ 没有重试机会：Instance=FAILED/TIMEOUT，写入 finished_at
→ 释放 Worker 槽位
```

失败报告的幂等判断也必须以“同一个 Attempt 已经接受过同一个终态”为准，而不能只判断 Instance 当前是否是 FAILED/TIMEOUT。因为第一次 Attempt 失败后，Instance 可能已经回到 PENDING，甚至已经由另一个 Worker 创建了第二个 RUNNING Attempt；此时旧 Worker 重放第一次失败报告，不能影响第二次执行。

因此恢复和 Report 的共同原则是：Attempt 是物理执行的边界，Instance 是逻辑运行的边界。任何旧 Attempt 的迟到请求，都必须先确认它没有被终结、没有被新 Attempt 替代，并且租约仍有效；已经接受过的同一 Attempt 同一终态结果才可以幂等成功返回。

## 9. fencing：旧 Worker 为什么不能覆盖结果

实际竞态：

```text
10:00:00 A 创建 Attempt 42，token=A-token
10:00:20 租约到期，Reaper 结束 Attempt 42
10:00:21 B 创建 Attempt 43，token=B-token
10:00:22 A 网络恢复，试图为 Attempt 42 上报 SUCCESS
```

Server 必须拒绝 A。原因不是 A 的进程是否在线，而是 Attempt 42 已不是 RUNNING，且它的租约已失效。新的 Attempt 使用了不同 ID 和不同 token。

对续租、成功上报、失败上报，都要使用 Server 时间检查：

```text
Attempt ID、Instance ID、Worker ID、LeaseToken 匹配
AND Attempt 仍为 RUNNING
AND lease_expire_at > now
```

但是幂等重放必须先处理：同一 Worker 用同一 token 重复提交一个已经被成功接受的最终结果，应返回成功，不应因为租约后来到期而变成失败。正确顺序是：

```text
锁定 Attempt
→ 若请求正是已经接受的同一最终结果：幂等成功
→ 否则只有 RUNNING 且租约尚有效才允许第一次改变最终状态
→ 其他情况拒绝
```

## 10. 三类并发竞态如何收敛

### Worker 续租与 Reaper 同时发生

Reaper 先查候选，Worker 在此后续租成功。Reaper 的事务锁住 Attempt 后重新检查截止时间，发现已延长，跳过即可。

反过来，Reaper 先锁住已过期 Attempt 并结束它，Worker 的续租更新因状态不是 RUNNING 或租约已过期而失败。

### Worker Report 与 Reaper 同时发生

两者按相同 Worker → Instance → Attempt 顺序锁定，谁先拿锁谁决定结果。

- 有效 Report 先提交：Attempt 已终结，Reaper 后续跳过。
- Reaper 先提交：Attempt 已被标记失败，迟到 Report 被拒绝。

### 两个 Reaper 周期同时处理同一 Attempt

第一个事务终结 Attempt；第二个事务锁到行后发现不再 RUNNING，跳过。槽位不会被减两次。

## 11. 与现有 runOne 的边界

runOne 的 ticker 负责尽力续租；Reaper 负责在续租最终停止后恢复系统。

续租失败一次不能立刻断言任务失败，可能只是短暂网络抖动。第一版继续执行、记录错误即可。连续失败后租约最终过期，Server 会通过 Reaper 做可信状态切换。

另一方面，续租并不等于业务一定正常：Executor 卡死但续租 goroutine 仍活着时，租约仍可能不断延长。任务超时 Context 和 Executor 是否尊重 Context，负责限制这种情况。

## 12. 建议你自行编码的完整顺序

1. 修复 runOne：任务取消要同时取消续租请求；任务结束后等待续租 goroutine 退出，之后才最终 Report；记录非预期续租错误。
2. 补 Instance 的 `retry_interval_seconds` 与 `next_attempt_at`，并在手动运行和 Scheduler 创建 Instance 时完成快照。
3. 改 Acquire：只领取到期的 PENDING Instance；计算下一个 AttemptNo；不再因有历史 Attempt 直接拒绝。
4. 抽清“当前 Attempt 失败后的 Instance 去向”：重试时重排 PENDING，耗尽时最终结束。让正常失败/超时 Report 走这条规则。
5. 实现 Reaper 候选扫描和单条恢复事务；接入 Server 生命周期和周期日志。
6. 为首次终结状态更新增加有效租约检查，同时保留已接受结果的幂等重放。
7. 最后做真实演练：A 领取后杀掉；等待过期；B 接手；验证 AttemptNo、槽位和旧 A 的迟到请求。

## 13. 本块完成的验收标准

不要以“有一个 Reaper goroutine”作为完成标志。必须完成这些真实结果：

```text
sleep 20 任务执行时，lease_expire_at 持续延后
任务完成后续租停止，Report 成功
Worker A 宕机后，旧 Attempt 在租约到期后变为 FAILED/LEASE_EXPIRED
Worker A 的 current_running 恢复
未耗尽重试时，Instance 延迟后回到 PENDING
Worker B 创建 AttemptNo+1 并可正常成功
旧 A 的迟到续租和首次迟到上报都被拒绝
重试耗尽时，Instance 最终 FAILED 或 TIMEOUT，历史 Attempt 完整保留
重复发送已经接受的同一最终 Report 仍然成功，不会重复减槽位
```

## 14. 2026-10-21 Reaper 代码审阅与下一块实施重点

用户已经写入 Reaper 候选扫描、逐 Attempt 恢复事务和 Server 启动接线。当前恢复事务已包含关键骨架：锁顺序为 Worker → Instance → Attempt；加锁后重新判断租约；结束旧 Attempt；释放槽位；按 `AttemptNo <= MaxRetry` 决定 Instance 重试或最终失败。

当前代码仍有这些必须补齐的业务行为：

1. `runOne` 的续租错误分支仍为空。记录短暂续租故障但继续执行；不要把任务正常取消导致的错误记成故障。
2. Reaper 应启动后立即扫一次，不应无条件等待第一个 ticker 周期。
3. 单次扫描错误不能让 Reaper 永久退出。记录本轮错误并等待下个周期重试；逐条处理候选时尽可能记录单条失败并继续剩余候选，避免一条坏数据使整批任务一直饥饿。
4. Server 生命周期必须观察 Reaper 错误并等待它退出。当前 `main` 忽略 `Run` 的返回错误，也没有等待 `reaperDone`；此外 Reaper 不应因为 `Scheduler.Enabled=false` 就一并停掉，除非配置明确表达“禁用所有后台恢复组件”。
5. 候选查询应有批量上限，避免故障积压时一次把大量 Attempt 拉入内存并长时间串行处理。每个周期按批处理，后续周期继续。
6. 当前 `TaskInstance` 没有重试间隔快照和下一次允许尝试时间，Acquire 也仍会拒绝有历史 Attempt 的 Instance。因此 Reaper 现在可以把 Instance 改成 PENDING，但不能让 Worker 真正接手重试。
7. Reaper 恢复事务将 Instance 立即设为 PENDING。接入固定间隔后，应写入 `next_attempt_at = now + retry_interval_seconds`，Acquire 只领取到期实例。
8. 普通失败 Report 目前仍把 Instance 直接终结。它要和 Reaper 一样，根据同一个 `AttemptNo <= MaxRetry` 规则决定重排或最终失败。
9. 首次 SUCCESS/FAILED/TIMEOUT Report 仍需检查数据库中的 `lease_expire_at > now`。仅检查 token 匹配并不代表租约仍有效；已经接受的同 Attempt 同结果重放则应先走幂等分支。

### 重试队列的完整时间线

例子：Instance 的 `MaxRetry=2`，固定重试间隔为 30 秒。

```text
10:00:00 Acquire 第一次：AttemptNo=1，Instance=RUNNING
10:00:05 Attempt 1 失败：Attempt 1=FAILED，Instance=PENDING，next_attempt_at=10:00:35
10:00:10 Worker 再次 Acquire：该 Instance 尚未到期，不能领取
10:00:35 Worker Acquire：锁住 Instance，发现重试时间已到
10:00:35 查到历史最大 AttemptNo=1，创建 AttemptNo=2 和新 LeaseToken
10:00:40 Attempt 2 失败：因为 2 <= MaxRetry(2)，排队第三次
10:01:10 Acquire 创建 AttemptNo=3
10:01:20 Attempt 3 失败：3 <= 2 不成立，Instance 最终 FAILED
```

### Acquire 的业务决策顺序

一次 Acquire 不是简单地“查一条 PENDING”。它必须原子地完成一次执行权转移：

```text
锁定并确认 Worker 在线且有空槽
→ 找到一个任务类型匹配、PENDING 且重试时间已到的 Instance
→ 锁住 Instance，保证同一 Instance 只能被一个 Worker 推进
→ 查询历史最大 AttemptNo 并加一
→ 创建新的 Attempt 和全新 LeaseToken/LeaseExpireAt
→ Instance 改为 RUNNING，并清空 next_attempt_at
→ Worker.current_running 加一
→ 提交事务后才把任务返回给 Worker
```

如果事务中任何一步失败，所有数据库改变都回滚。不能先把 Instance 设 RUNNING 再单独插入 Attempt，否则进程崩溃可能留下没有执行记录的 RUNNING Instance。

Instance 行锁是同一逻辑任务的串行化边界；数据库 `(task_instance_id, attempt_no)` 唯一索引是最终防线。Worker 锁负责容量，Instance 锁负责“谁拿到这次逻辑运行”，Attempt 记录负责给每次物理执行分配独立身份。

### 两种失败入口必须汇合

```text
Executor 失败/超时 ──有效 Report──┐
                                  ├→ 结束当前 Attempt → 共用重试判定 → 重排或终结 Instance
Worker 宕机/租约过期 ─── Reaper ──┘
```

它们的故障原因不同，但“还要不要给这次逻辑运行下一次机会”的业务规则必须相同。两条路径都只结束自己的当前 Attempt、释放它所属 Worker 的一个槽位，并且只在该 Attempt 仍为 RUNNING 时做这件事。

## 15. 本轮代码进展后的完整重试排队业务

本轮代码已经完成了两件重要的事：Reaper 能立即开始扫描并在单个候选失败后继续处理其他候选；Acquire 能读取历史最大 AttemptNo 并创建下一个编号。这说明“恢复旧执行”和“创建新执行”两个边界已经开始分开。

但仅有递增编号还不等于完整重试。还必须增加“什么时候允许下一次执行”的规则，否则任务失败后会立即再次执行，多个失败任务可能瞬间形成重试风暴。

### Instance 需要保存的两个运行时事实

创建 Instance 时，从 TaskDefinition 复制：

```text
retry_interval_seconds
```

失败重排时写入：

```text
next_attempt_at
```

前者是这次逻辑运行固定使用的策略，后者是当前这次失败之后最早允许再次领取的时间。不要在重试时重新读取 TaskDefinition，否则用户修改任务定义会改变已经开始的历史运行。

### 失败后的固定间隔时间线

```text
10:00:00 Attempt 1 开始
10:00:05 Attempt 1 失败
10:00:05 Instance=PENDING
          next_attempt_at=10:00:35

10:00:20 Acquire 查询：PENDING，但 next_attempt_at 在未来，跳过
10:00:35 Acquire 查询：PENDING 且 next_attempt_at<=now，允许领取
```

`PENDING` 只表示“等待被领取”，不表示“现在马上可以领取”。真正可领取条件是：

```text
status = PENDING
AND (next_attempt_at IS NULL OR next_attempt_at <= server_now)
```

第一轮执行通常让 `next_attempt_at` 为空；成功领取后也应清空它，避免下一次状态回到 PENDING 时误用旧时间。

### Acquire 接入重试后的原子操作

当前 Acquire 查询已经支持历史 AttemptNo 递增，但还要把重试时间加入查询和事务：

```text
锁 Worker，确认在线且有容量
→ 查询类型匹配、状态 PENDING、next_attempt_at 已到期的 Instance
→ 锁住 Instance
→ 再次确认状态和 next_attempt_at，避免查询后被其他事务改变
→ 查询 MAX(attempt_no)
→ 创建 AttemptNo=max+1、全新 LeaseToken、全新 LeaseExpireAt
→ Instance=RUNNING，next_attempt_at=NULL
→ Worker.current_running+1
→ 提交事务
```

查询条件和锁内二次确认都要存在。查询条件负责减少无效候选，锁内确认负责应对并发变化。不能只依赖查询时的条件。

### Reaper 的职责边界

当租约过期时，Reaper 只做：

```text
结束旧 Attempt
→ 释放旧 Worker 槽位
→ 有重试机会：Instance=PENDING，next_attempt_at=now+retry_interval_seconds
→ 无重试机会：Instance=FAILED，finished_at=now
```

Reaper 不创建新的 Attempt。下一次 Attempt 仍由正常 Acquire 创建，这样 Worker 能力、容量、租约生成和任务领取始终只有一个入口。

### 普通失败上报也必须设置 next_attempt_at

例如 `fail` Executor 上报失败：

```text
锁 Worker → Instance → Attempt
→ 确认首次终结请求仍满足租约条件
→ Attempt=FAILED 或 TIMEOUT
→ 释放 Worker 槽位
→ AttemptNo <= MaxRetry：Instance=PENDING，next_attempt_at=now+interval
→ 否则 Instance=FAILED/TIMEOUT，finished_at=now
```

这样“执行器失败”和“Worker 宕机”才会产生一致的用户体验：两者都会按照同一个重试策略继续或结束。

### 为什么 next_attempt_at 必须由 Server 时间决定

Worker 的本地时钟可能不准，甚至 Worker 可能恶意或错误地提前领取。因此重试时间必须由 Server 在事务中使用自己的 UTC 时间判断。Worker 只请求 Acquire，不能传入“我认为现在已经到重试时间”的时间。

### 当前代码的下一次编码目标

下一轮应围绕一个闭环完成：

```text
TaskDefinition.retry_interval_seconds
→ 创建手动/定时 Instance 时快照
→ Reaper 或失败 Report 写 next_attempt_at
→ Acquire 过滤未到期 PENDING
→ 成功领取时清空 next_attempt_at
→ AttemptNo 继续递增
```

这个闭环完成后，租约过期恢复才真正能让 Worker B 在正确时间接手，而不是仅仅把旧 Attempt 标记失败。

## 16. 2026-10-21 新代码审阅：重试分支的修正清单

最新代码已有 `RetryIntervalSeconds`、`NextAttemptAt`、Acquire 到期过滤，以及普通失败后的重试分支。业务方向是对的，但下列差异会改变线上行为，修正后再进入下一块：

| 位置 | 当前行为 | 应有行为 | 为什么 |
|---|---|---|---|
| Reaper、CompleteFailure 的重试时间 | 把秒数直接转成 `time.Duration` | 先按秒换算成 Duration，再加到 Server 当前时间 | Go 的 Duration 基本单位是纳秒；配置 30 秒若直接转换，实际只延迟 30 纳秒 |
| 手动 Run、Scheduler 创建 Instance | 没有复制任务定义的重试间隔 | 两条创建路径都把定义中的间隔快照到 Instance | Instance 是一次运行的历史事实，之后不能被定义修改改变 |
| 普通失败重试判断 | 只看 MaxRetry 是否至少为 1 | 比较当前 AttemptNo 与 MaxRetry：只有 `AttemptNo <= MaxRetry` 才能再试 | 否则 MaxRetry=1 也会无限重试 |
| 普通失败进入 PENDING | 仍设置 `finished_at=now` | 清空 `finished_at` | PENDING 表示逻辑运行尚未结束，不能同时记录最终结束时间 |
| Acquire 成功 | 尚未清空已到期的 NextAttemptAt | Instance 转 RUNNING 时清空 NextAttemptAt | 领取后该字段不再描述当前运行；避免残留旧排队时间 |
| 成功和最终失败 | 应显式清理 NextAttemptAt | 所有逻辑终态的排队时间为空 | 终态不应残留“未来还能领取”的暗示 |

重试判断用当前失败的 Attempt 编号，而不是已完成重试总次数的模糊口径：初次 AttemptNo=1；`MaxRetry=2` 时 1 和 2 失败后可排下一次，3 失败后结束。

## 17. 下一整块业务：租约 fencing 与最终上报幂等

固定间隔重试修正后，系统会真的创建 Attempt 2。此时必须防止 Attempt 1 的旧 Worker 在网络恢复后覆盖第二次执行的状态。

### 真实竞态

```text
10:00:00 Worker A 获得 Attempt 1，LeaseToken=A
10:00:08 A 与 Server 网络断开，但本地任务继续运行
10:00:15 Attempt 1 的租约到期
10:00:20 Reaper 结束 Attempt 1，Instance 进入重试等待
10:00:50 Worker B 获得 Attempt 2，LeaseToken=B
10:00:55 A 的网络恢复，A 上报 Attempt 1 成功
```

如果 Server 只检查“token 字符串和旧 Attempt 保存的 token 相同”，A 可能成功改写 Instance；这会把正在由 B 执行的任务标成成功。因此第一次终结 Attempt 必须同时验证身份、状态和租约：

```text
AttemptID / InstanceID / WorkerID / LeaseToken 都匹配
AND Attempt 仍为 RUNNING
AND Instance 仍为这次 Attempt 对应的 RUNNING 状态
AND lease_expire_at > Server 当前时间
```

token 是本次执行的凭证，不是永不过期的通行证。租约到期后，即使 token 正确也不能首次写入终态。

### 为什么幂等判断必须先于“租约仍有效”判断

另一种正常故障不是旧 Worker，而是网络响应丢失：

```text
Worker 上报 SUCCESS
Server 已提交事务
HTTP 成功响应在网络中丢失
Worker 不知道是否成功，再发同一个 Report
```

第二次请求到达时，Attempt 已经是 SUCCESS，租约也可能刚好过期。若只检查租约，就会把一个已成功接受的请求误报失败；若重复执行事务，又会重复释放 Worker 槽位。

因此 Report 的决策顺序应是：

```text
按身份和 token 找到同一个 Attempt 并加锁
→ 如果这个 Attempt 已保存相同的最终状态和相同结果：幂等成功，不再改数据、不再减槽位
→ 否则确认 Attempt/Instance 仍允许首次终结
→ 确认租约尚未过期
→ 在一个事务里写终态并释放一次槽位
→ 不符合条件则拒绝
```

“相同结果”也要有明确口径。成功至少比较终态和持久化结果摘要/Result；失败至少比较 FAILED/TIMEOUT、ErrorCode 和 ErrorMessage。不同内容不能因为 Attempt 已经终态就都返回成功。

重试之后，幂等归属必须是 Attempt，而不能要求 Instance 永远处于旧 Attempt 的最终状态。Attempt 1 失败后，Instance 会回到 PENDING，随后可能已是 Attempt 2 的 RUNNING；此时重放 Attempt 1 已接受的同一失败结果，应只对 Attempt 1 幂等返回，绝不能改动 Instance 2 的状态或槽位。

### 续租、Reaper、Report 如何竞争

三者都可能同时操作一个 Attempt：

```text
续租：尝试延长 RUNNING Attempt 的 LeaseExpireAt
Reaper：尝试把已过期 RUNNING Attempt 结束
Report：尝试把仍有效的 RUNNING Attempt 结束
```

Reaper 和 Report 使用相同的 `Worker → Instance → Attempt` 行锁顺序；事务内读取最新状态和数据库记录的截止时间。续租使用带状态、token、截止时间条件的原子更新。结果只有两类：

- 续租先成功：Reaper 加锁后看到新的未来截止时间，跳过恢复。
- Reaper 或有效 Report 先终结：续租更新的 RUNNING 条件不再成立；另一个终结请求读取到终态后幂等或拒绝。

任何槽位减一都必须和“首次成功终结一个 RUNNING Attempt”处于同一事务。幂等重放、过期 Report、已被 Reaper 结束的 Attempt 都不能再减槽位。

### 本业务块完成的手工验收

使用 A/B 两个 Worker：A 领取并执行长任务后断开或被结束；等待租约到期并让 Reaper 回收；B 在重试时间到达后领取新 Attempt；再让 A 用旧 token 分别续租和上报。确认旧请求被拒绝、B 的 Instance 不受影响、A 的槽位只释放一次。随后模拟“Report 已提交但响应丢失”，重复发送完全相同的最终 Report，确认返回幂等成功且不会再次减槽位。

## 18. 2026-10-21 重试修正审阅与结果上报重试业务

最新代码已把重试延迟换成秒、让普通失败按当前 AttemptNo 判断耗尽、重试期间清空 finished_at、领取时清理 next_attempt_at，并让失败 Report 基于“同一个 Attempt + 相同错误内容”判断重放。闭环方向正确，但还有三类问题要补：

1. 手动 Run 和 Scheduler 创建 Instance 时仍没有快照任务定义的 RetryIntervalSeconds；没有这一步，Instance 的重试策略不是用户配置值。
2. CompleteSuccess/CompleteFailure 首次写终态前仍没有检查 LeaseExpireAt；token 匹配且仍为 RUNNING 不代表执行权仍有效。幂等分支之后应确认截止时间非空且晚于 Server 当前时间，否则返回状态冲突。
3. 成功幂等比较用 bytes.Equal 比较 Result。MySQL JSON 字段可能规范化空白和键顺序，原始字节比较会把同一 JSON 内容误判为不同请求。比较必须基于 JSON 语义内容（对象键顺序无关），且不能让大整数经过 float64 丢失精度。

runOne 的续租错误日志和 validatePayload 外层 default 缺少 return 仍是遗留问题。

### 两种“重试”不要混淆

```
业务执行重试：Attempt 失败后创建下一个 Attempt
由 Server 事务决策，与 Worker 无关

结果上报重试：Worker 已有最终结果，但 Report HTTP 请求失败
Worker 重发同一个 Report，直到 Server 接受
```

Report HTTP 失败可能来自网络闪断、Server 滚动重启、请求超时或 5xx。任务可能已经在 Server 成功终结，只是 Worker 不知道结果。因此上报失败不能创建新 Attempt，也不能把任务重新执行一遍；正确动作只是把同一个终态 Report 再发几次。

### 上报重试规则

```
最多 5 次请求，间隔 1/2/4/8 秒
总耗时不超过 30 秒
Context 独立于任务执行 Context，任务结束后仍能继续上报
同一份终态请求体原样重发，不重算结果
网络错误、超时和服务端临时错误可以重试
所有尝试用尽后记录错误，交给 Server 的租约恢复作为最终兜底
```

槽位不能依赖上报成功才释放。每次执行在本地占用一个并发名额，runOne 无论执行结果或上报结果如何都必须释放，否则一次上报丢失就会让 Worker 永久少一个可用并发。Server 侧槽位在事务内首次终态时释放；若 Report 始终没到 Server，则由 Reaper 在租约过期后释放。

### 为什么幂等让上报重试安全

同一份请求重发时，第一次已成功会命中幂等分支；尚未成功则走首次终态。Worker 不需要判断“第一次是否提交”，只需保证请求体不变。这也是为什么必须先修正 Result 的 JSON 语义比较：否则语义相同但序列化不同的内容会被误判为冲突，让上报重试一直失败。

## 19. 下一整块业务：Worker 结果上报失败后的有限重试

### 本节剩余问题：明天编码前先处理

1. 手动 Run 和 Scheduler 创建 Instance 时，都要快照任务定义的 RetryIntervalSeconds。
2. CompleteSuccess/CompleteFailure 首次写终态前，检查 LeaseExpireAt 非空且晚于 Server 当前时间；相同已接受 Report 要先走幂等分支。
3. 成功 Report 不要用原始 JSON 字节判断相同结果；比较 JSON 语义内容，并避免大整数被 float64 破坏。
4. runOne 的续租错误分支记录非预期错误；正常 Context 取消不应误记故障。
5. validatePayload 外层非法 task_type 分支补上 return。
6. Reaper 候选扫描增加固定批量上限。
7. 完成后手工验证长任务续租、租约过期、重试、旧 token 拒绝、相同 Report 幂等和槽位只释放一次。

### 这一整块要解决什么

任务执行完成后，Report HTTP 请求可能因为网络闪断、Server 重启或超时而失败。Worker 无法判断 Server 是否已经提交，因此不能直接重新执行任务。正确做法是保存同一份最终 Report，在有限时间内重复发送，依赖 Server 幂等处理。

必须区分两类重试：

~~~text
业务执行重试：Attempt 失败，Server 创建新的 AttemptNo 和 LeaseToken。
结果上报重试：Attempt 已有最终结果，Worker 重发同一个 Report，不重新执行。
~~~

### Worker 端完整流程

~~~text
Executor 返回结果
→ 构造固定的 ReportRequest
→ 结束任务 Context 和续租 goroutine
→ 创建独立 reportCtx
→ 发送 Report
→ 临时错误时按退避策略重发同一请求
→ accepted=true 或幂等成功后结束
→ 达到总时限后记录失败并返回
→ Runner 的 defer 释放本地槽位
~~~

重试期间 AttemptID、InstanceID、LeaseToken、Status、Result、ErrorCode、ErrorMessage 都不能变化。不能重新执行 Executor，也不能重新生成结果。

第一版可以采用固定策略：最多 5 次，间隔 1、2、4、8 秒，总耗时不超过 30 秒。这样既给短暂网络故障恢复机会，也避免 Worker 无限占用本地槽位。

### 为什么必须使用独立的 Report Context

任务 Context 负责 Executor 超时和停止续租；Report Context 负责任务结束后的上报和有限重试。如果继续使用已经取消的 taskCtx，任务一结束，所有 Report 请求都会立刻取消，重试机制就失效。

### 哪些错误可以重试

~~~text
可重试：网络连接失败、请求超时、HTTP 500/502/503/504。
不可重试：LeaseToken 无效、Attempt 已结束、归属错误、参数非法、不同结果冲突。
~~~

明确的旧租约错误不应无限重试，因为相同 token 再发不会改变结果。第一版不要把所有非 2xx 都盲目重试。

### Server 幂等如何配合

~~~text
请求未到达 Server → 下一次请求首次写入终态。
请求已提交但响应丢失 → 下一次请求命中同一 Attempt 的幂等分支。
请求使用旧 token → 每次都拒绝，Worker 不重新执行任务。
~~~

相同的最终 Report 只返回幂等成功，不能再次修改状态或减少槽位；不同内容不能因为 Attempt 已终态就全部放行。

### 两种槽位

~~~text
Worker 本地槽位：runOne 返回后由 Runner 的 defer 释放。
Server 数据库槽位：首次有效 Report 在事务内释放，或租约过期后由 Reaper 释放。
~~~

Report 重试期间本地 goroutine 仍占用一个槽位；如果上报最终失败，必须在有限时间后退出，交给 Server 的租约过期和 Reaper 兜底。

### 本块验收标准

~~~text
任务成功但第一次 Report 网络失败时，Worker 重发同一 Report。
Server 已接受后重复 Report 返回幂等成功。
重复 Report 不会重复减少 Worker.current_running。
Report 重试不会重新执行任务。
旧租约错误不会无限重试。
Report 使用独立 Context 且总时长有限。
Report 最终失败后，Reaper 仍能在租约过期时恢复。
~~~

### 实现时建议的职责拆分

这一块不要把“重试循环”散落在 `runOne` 的各个分支里。建议按职责理解和组织：

1. `Client.Report` 只负责发送一次 HTTP 请求，并返回这一次请求的结果。
2. Worker 侧新增一个“有限重试上报”流程，负责决定是否等待、是否再次调用 `Client.Report`。
3. `runOne` 负责执行任务、停止续租、构造一次固定的 Report，然后调用有限重试流程。
4. Runner 仍然负责本地槽位的生命周期；`runOne` 返回后才释放槽位。
5. Server 负责最终一致性：首次有效 Report 提交终态，重复相同 Report 幂等成功，过期或错误凭证拒绝；Worker 最终放弃后由 Reaper 兜底。

可以把它想成快递：`Client.Report` 是“送一次快递”，有限重试流程是“快递失败后按规则再送几次”，而不是每次失败都重新生产一件货物。货物就是同一份最终 Report。

### 一次上报的状态机

```text
准备 Report
  ↓
第 1 次发送
  ├─ 成功/幂等成功 → 结束
  ├─ 明确业务拒绝 → 结束，不重试
  └─ 临时失败 → 等待退避
                  ↓
              第 2～5 次发送
                  ├─ 成功/幂等成功 → 结束
                  ├─ 明确业务拒绝 → 结束
                  └─ 临时失败 → 到总时限后结束
```

每次发送都必须使用同一组值：`AttemptID`、`InstanceID`、`LeaseToken`、`Status`、`Summary`、`Result`、`ErrorCode`、`ErrorMessage`。不要在重试前重新调用 Executor、重新生成 token、重新构造时间或改变错误信息。

### 如何判断一次错误能不能重试

`Client.Report` 当前返回普通 `error`，但 HTTP 错误会被包装成 `APIError`。实现重试判断时，思路是先用 `errors.As` 取出 `APIError`，再按 HTTP 状态分类；网络错误和请求超时则作为临时错误处理。

建议第一版规则：

| 错误 | 处理 |
|---|---|
| 连接失败、DNS 临时失败、读写超时 | 重试 |
| HTTP 500、502、503、504 | 重试 |
| HTTP 400、401、403、404、409 | 不重试 |
| LeaseToken 无效、Attempt 已结束、归属错误 | 不重试 |
| 参数非法、结果冲突 | 不重试 |
| `context.Canceled` 因 Worker 停止 | 直接结束 |

这里的关键不是“错误看起来严重不严重”，而是判断“同一个请求稍后再发，结果有没有机会改变”。网络暂时断开有机会改变；旧 token 和参数错误不会改变。

### 退避和总时限

第一版固定为最多 5 次发送，发送间等待 `1s、2s、4s、8s`，并受 30 秒总时限约束。每次等待都应该使用 `time.NewTimer` 或可取消的等待，而不是不可中断的 `Sleep`，这样 Worker 关闭时可以及时退出。

伪流程如下：

```text
reportCtx = context.WithTimeout(processCtx, 30s)
for attempt := 1..5 {
    err = Client.Report(reportCtx, 同一个 report)
    if err == nil: return nil
    if err 不可重试: return err
    if attempt == 5: return err
    wait = 1s << (attempt-1)
    等待 wait，但 reportCtx 取消时立即退出
}
```

这里的 `attempt` 是“HTTP 上报次数”，不是数据库里的 `TaskAttempt.AttemptNo`。前者只表示网络重试次数，后者表示任务实际执行次数，两个数字绝不能混用。

### 为什么上报耗尽后不能立刻重新执行任务

假设 Worker 已经执行成功，但五次 Report 都失败。如果此时重新执行任务，可能产生两次扣款、两封邮件或两条订单。Worker 无法证明第一次执行是否已经被 Server 接受，因此不能通过重新执行来“补偿上报”。

正确结果是：

```text
任务只执行一次
→ Report 在 Worker 侧有限重试
→ 仍失败就记录日志并退出本次 runOne
→ Server 租约到期后由 Reaper 回收
→ 是否重新执行由 AttemptNo/MaxRetry 统一决定
```

这会牺牲一部分“尽快完成”，但保护了任务执行的至少一次语义和业务安全。真正需要避免重复副作用的任务，后续还要在业务系统中使用幂等键；本项目这一层先保证调度状态不被重复上报破坏。

### 与本地槽位和 Server 槽位的关系

Report 重试期间，任务其实已经执行完，但 `runOne` 尚未返回，所以 Runner 的本地槽位仍被占用。这是有意的：避免同一 Worker 在大量上报失败时继续无限领取新任务。

Server 槽位则由两条路径之一释放：

```text
首次有效 Report/相同 Report 重放成功 → Report 事务释放一次
Report 始终没到达 Server，租约过期 → Reaper 事务释放一次
```

因此 `current_running` 必须放在事务和条件更新中保护，重复 Report 不能再次减一；Reaper 看到 Attempt 已终态时也不能重复释放。

### 明天编码顺序

1. 先处理本节开头列出的 7 个遗留问题，并运行 `gofmt`、`go build ./...`。
2. 确认 `APIError` 可以通过 `errors.As` 被识别，且 `Client.Report` 每次只发一次请求。
3. 在 Worker 侧实现一个有限重试上报流程，固定接收一份 `ReportRequest`，不要在内部重新执行任务。
4. 把 `runOne` 的最终 Report 改为调用该流程；Unsupported task type 分支也走同一流程。
5. 记录“第几次上报、是否可重试、最终失败原因”，但不要把临时上报失败改写成任务执行失败。
6. 最后做手工验收：第一次请求断网、Server 已提交但响应丢失、HTTP 500、HTTP 409、旧 token、超过总时限，以及 Reaper 后续恢复。

本块完成的标志不是“循环能发 5 次”，而是：同一个最终结果最多执行一次，网络不确定时安全重放，明确拒绝时及时停止，最终仍由 Server 的租约和 Reaper 保证状态能收敛。
