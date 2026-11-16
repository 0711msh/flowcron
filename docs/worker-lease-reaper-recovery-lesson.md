# Worker 宕机恢复：Reaper 如何把卡住的任务交给别人

本节先理解下一阶段，不要求你现在写代码。等 Attempt 自动续租接进 Runner 后，再按本文的开发顺序实现。

## 一、用真实场景看问题

设 Worker A 领取了一个手动运行的任务：

```text
TaskInstance ID = 7
TaskAttempt ID  = 42
Worker          = worker-a
租约             = 15 秒
最大重试次数      = 2
```

正常情况下，Worker A 每 5 秒续租一次。现在假设 A 在第 8 秒突然断电：

```text
10:00:00  A 领取任务，Attempt 42 为 RUNNING，租约到 10:00:15
10:00:05  A 续租，租约延长到 10:00:20
10:00:08  A 宕机
10:00:10  Server 仍认为租约有效，不能抢任务
10:00:20  租约到期
10:00:21  Reaper 发现 Attempt 42 已过期
10:00:21  Reaper 结束旧 Attempt、释放 A 的运行槽位
10:00:21  Instance 回到 PENDING（如果还允许重试）
10:00:22  Worker B 领取 Instance 7，创建 Attempt 43
```

Reaper 可以理解成服务器里的“超时订单巡检员”：它不执行任务，只定期检查那些已经没人续租、却还卡在 RUNNING 的执行记录，并安全地完成状态交接。

## 二、先区分三种时间和两个状态

- `Worker.LastHeartbeatAt`：Worker 进程是否还活着。
- `Attempt.HeartbeatAt`：这个具体任务最近一次续租是什么时候。
- `Attempt.LeaseExpireAt`：Server 最晚信任这个任务持有者的时间。
- `TaskInstance.Status`：这次业务运行整体处于什么状态。
- `TaskAttempt.Status`：第几次具体执行尝试处于什么状态。

Worker A 可能还活着，但某个 goroutine 已卡死；也可能 A 整个进程已经宕机。对“某个任务还能不能由 A 继续写入”的判定，应以 Attempt 租约和 LeaseToken 为准，不只看 Worker 是否在线。

## 三、Reaper 每轮实际要做什么

一轮恢复必须把以下动作作为一个数据库事务处理：

```text
找出 lease_expire_at <= now 的 RUNNING Attempt
→ 锁住对应 Worker、Instance、Attempt
→ 再检查一次仍过期、状态仍 RUNNING
→ 把 Attempt 标记为过期失败并写原因
→ 释放 Worker.current_running
→ 判断是否还允许重试
   ├─ 允许：Instance 改回 PENDING，等待 Acquire 创建下一 Attempt
   └─ 不允许：Instance 改为最终 FAILED
→ 提交事务
```

为什么一定要事务？如果 Attempt 已失败但 Worker 槽位没释放，Worker 会永久少一个并发名额；如果 Instance 回到 PENDING 但 Attempt 没结束，旧 Worker 和新 Worker 可能同时被认为拥有任务。

为什么“锁住后还要再检查一次”？Reaper 查询候选记录与拿到行锁之间，Worker 可能刚好续租成功。锁内二次判断能避免把一份刚续租的 Attempt 错误判死。

## 四、重试次数怎么数

`MaxRetry` 表示“初次执行之外，最多额外执行几次”：

| `MaxRetry` | 最多 Attempt 数 | 编号 |
|---:|---:|---|
| 0 | 1 | 1 |
| 1 | 2 | 1, 2 |
| 2 | 3 | 1, 2, 3 |

因此，如果当前 AttemptNo 是 `n`，下一次尝试只有在 `n <= MaxRetry` 时才允许。例子：`MaxRetry=2`，Attempt 1 过期后可以创建 2；Attempt 2 过期后可以创建 3；Attempt 3 过期后不再重试。

不要把 `MaxRetry` 误读成“总执行次数”。这是最常见的 off-by-one 错误。

## 五、当前代码为什么还不能重试

当前 Acquire 在发现该 Instance 已有任何 Attempt 时直接报错，而且新 Attempt 被固定写成 `AttemptNo: 1`。所以即使 Reaper 把 Instance 重新设为 PENDING，Acquire 也会拒绝它。

接入重试时 Acquire 至少要改变两点：

1. 查询这个 Instance 已有 Attempt 的最大编号，而不是只要存在记录就拒绝。
2. 新 Attempt 的编号使用 `maxAttemptNo + 1`。

数据库已有 `(task_instance_id, attempt_no)` 唯一索引，这是很好的最后防线：两个并发执行者不能创建同一编号的尝试。但真正避免重复领取的主防线仍然是锁和 `PENDING -> RUNNING` 条件更新。

## 六、重试间隔快照问题

当前 `TaskDefinition` 有 `RetryIntervalSeconds`，但 `TaskInstance` 还没有保存它。任务定义是长期配置，Instance 是某一次运行的快照。如果用户今天把重试间隔从 10 秒改成 60 秒，昨天已经创建的 Instance 不应被悄悄改变策略。

因此在实现退避前，需要把重试间隔复制到 Instance：

```text
TaskDefinition.RetryIntervalSeconds
→ 创建 TaskInstance 时复制
→ Reaper 计算下一次可运行时间
```

不过为了尽快跑通故障恢复主闭环，可以分两步：

1. 第一版先立即重试，完成“宕机 → 租约到期 → B 接手 → 成功/重试耗尽”的端到端链路。
2. 随后再快照 `RetryIntervalSeconds` 并增加延迟/退避。

不要在第一版同时引入指数退避、随机抖动和复杂调度，否则会拖慢最重要的恢复闭环。

## 七、旧 Worker 为什么不能回来覆盖结果

假设 A 宕机后租约过期，Reaper 让 B 创建了新的 Attempt 43。后来 A 网络恢复，拿着 Attempt 42 的旧 token 上报成功。

服务器必须拒绝 A，因为它上报匹配的是旧 Attempt 和旧 token。所有续租、成功上报、失败上报都要校验：

```text
Attempt ID + Instance ID + Worker ID + LeaseToken + 当前状态
```

新的 Attempt 使用新的随机 LeaseToken。即使 A、B 同时还在运行，A 也不能覆盖 B 的结果。这叫 fencing：旧执行者的写入权被明确隔离。

## 八、推荐的编码顺序

明天先完成当前未完工作：

1. 把 `Client.RenewAttempt` 改成一次 HTTP 调用，路径使用 `/heartbeat`。
2. 在 `runOne` 中给每个 Attempt 启动独立续租 ticker，任务结束后取消并等待续租 goroutine。
3. `gofmt`、`go build ./...`，再用 `sleep 60` 手工观察续租和最终 Report。

然后进入本节 Reaper：

4. 扩展 Acquire：已有 Attempt 时取最大 AttemptNo，并创建下一编号；保留 Instance 行锁和状态条件更新。
5. 增加 Repository 的过期扫描/恢复事务：锁定过期 RUNNING Attempt，二次确认过期，结束 Attempt，释放 Worker 槽位，并按重试上限决定 Instance 回到 PENDING 还是最终 FAILED。
6. 接入后台周期任务（可沿用项目现有 Monitor 的 Run/ticker/Context 生命周期模式）。
7. 手工演练：启动 Worker A 领取长任务后强制停止 A；等待租约过期和 Reaper 扫描；启动 Worker B，确认新 AttemptNo 增加且执行结束；如果旧 A 恢复并上报，确认被拒绝。
8. 主闭环通过后，再把 `RetryIntervalSeconds` 快照到 Instance，加入延迟重试。

## 九、这一阶段的完成标准

不是“Reaper 能扫出过期行”就算完成，而是下面整条实际流程成立：

```text
Worker A 领取
→ Worker A 宕机
→ 租约到期
→ Reaper 结束旧 Attempt 并释放槽位
→ 允许重试时 Instance 回到 PENDING
→ Worker B 创建新的 Attempt 并完成
→ A 的迟到续租/上报被旧 token 拒绝
→ 超过重试上限时 Instance 进入最终 FAILED
```

