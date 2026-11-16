# 任务取消与超时的完整业务闭环

本节开始前，先记录上一节暂缓处理的技术债。它们不阻塞主线，后续手工验收或出现实际故障时再集中修复：

1. Report 租约判断仍需处理 `LeaseExpireAt == nil`、截止时间相等的边界和错误分类。
2. 成功 Report 的 JSON 幂等比较仍是原始字节比较。
3. `runOne` 的续租错误尚未记录或传递给主流程。
4. Unsupported task type 分支的 Report 总时限仍和普通任务不一致。
5. Reaper 候选查询尚未加入批量上限。
6. 仍缺少真实 Server、MySQL、Worker 的故障手工验收。

这些问题先不作为当前业务的阻塞条件。本节目标是先把阶段 8 的取消和超时语义讲完整，避免继续扩大可靠性缺口。

## 一、本节要解决的实际问题

假设用户启动了一个 HTTP 任务，Worker 正在调用一个卡住的外部接口：

```text
10:00:00  Worker A 领取 Attempt 1
10:00:05  用户在控制台点击“取消”
10:00:06  Worker A 仍在等待外部 HTTP 响应
10:00:07  Worker A 收到取消信号，停止执行并上报 CANCELED
```

这和“任务超时”不是同一件事：

```text
用户取消：用户明确不想继续执行
运行超时：任务超过系统允许的最长执行时间
Worker 丢失：系统失去执行者，只能由 Reaper 恢复
业务失败：Executor 正常返回了失败结果
```

如果把它们都写成 `FAILED`，后续重试策略会错误地重新执行用户明确取消的任务；如果用户点击取消后 Server 立即把 RUNNING 实例改成 CANCELED，又可能让 Worker 继续执行并在稍后提交成功结果。因此取消必须是一个跨 Server、Worker、Executor、Reaper 的协作流程。

## 二、当前代码与完整语义的差距

当前 `CancelInstance` 只允许取消 `PENDING` 实例：数据库条件是 `status = PENDING`，成功后直接写 `CANCELED`。这对“还没被领取”的任务是正确的，但对已经 RUNNING 的任务还缺少取消请求的中间状态。

需要把两个概念分开：

```text
取消请求：用户表达了取消意图，任务可能还在执行
取消完成：Attempt 已停止，Instance 已进入 CANCELED
```

最小可行的模型是在 `task_instances` 增加：

```text
cancel_requested_at  nullable timestamp
cancel_reason        nullable varchar/text（可选）
```

不建议把 RUNNING 直接改成 CANCELED 来表示请求，因为 CANCELED 应该是终态；只要 Executor 还没有停止，系统就不能宣称任务已经取消完成。

## 三、用户取消的完整状态流转

### 场景 A：取消 PENDING 实例

这是最简单的情况：任务还没有 Attempt，也没有 Worker 槽位。

```text
PENDING
  ↓ 用户取消
CANCELED
```

数据库必须使用条件更新：

```text
UPDATE task_instances
SET status = CANCELED, finished_at = now
WHERE id = ? AND user_id = ? AND status = PENDING
```

如果同时有 Acquire：

- Cancel 先拿到行锁，Acquire 之后看见 CANCELED，不得领取。
- Acquire 先拿到行锁，实例变成 RUNNING；Cancel 不能再走 PENDING 终态更新，而应转入“请求取消”流程。

因此不能只在 Service 里先查询状态、解锁后再决定更新；最终更新必须带原状态条件，靠数据库的 `RowsAffected` 判断谁赢得了并发竞争。

### 场景 B：取消 RUNNING 实例

这时不能立即写 CANCELED，而是：

```text
RUNNING + cancel_requested_at = NULL
  ↓ 用户取消
RUNNING + cancel_requested_at = now
  ↓ Worker 发现取消请求并停止 Executor
CANCELED
```

取消请求成功后，API 可以返回“取消请求已接受”，而不是假装任务已经结束。此时：

- Attempt 仍是 RUNNING。
- Worker 的 Server 槽位仍占用。
- Worker 必须停止续租和执行，发送最终 CANCELED Report。
- 只有最终 Report 或 Reaper 才能释放 Server 槽位。

### 场景 C：重复取消

取消接口应具有幂等行为：

| 当前状态 | 再次取消的结果 |
|---|---|
| PENDING | 第一次改为 CANCELED；之后返回已取消 |
| RUNNING 且已有取消请求 | 返回取消请求已存在，不重复写入 |
| CANCELED | 返回已取消 |
| SUCCESS/FAILED/TIMEOUT | 返回状态冲突，不能篡改历史结果 |

重复点击按钮不能创建新 Attempt，不能重复记录完成时间，也不能多次减少 Worker 槽位。

## 四、Worker 如何知道用户要求取消

取消请求写入 Server 后，Worker 必须能在执行期间发现它。当前 Worker 已经每 5 秒调用 Attempt heartbeat，因此最自然的扩展是让续租响应携带：

```json
{
  "attempt_id": 12,
  "heartbeat_at": "...",
  "lease_expire_at": "...",
  "cancel_requested": true
}
```

Server 处理续租时，仍然要先验证：

```text
AttemptID、InstanceID、WorkerID、LeaseToken 匹配
Attempt = RUNNING
LeaseExpireAt > now
```

验证通过后读取 Instance 的取消请求标记。旧 Worker 或旧 token 不能通过续租接口读取新 Attempt 的取消状态。

Worker 的 `runOne` 需要区分两个动作：

```text
收到 cancel_requested=true
  ↓
调用 cancelTask()
  ↓
等待 Executor 返回
  ↓
停止续租 goroutine
  ↓
构造 CANCELED Report
  ↓
有限重试发送 Report
```

这里的关键是 `context.Cancel` 只是通知 Executor 尽快停止，不代表它已经停止。必须等待 `selected.Execute` 返回，再发送最终结果；否则可能出现 Executor 仍在修改外部系统，Server 却已经把任务记为 CANCELED。

## 五、如何区分取消、超时和普通错误

当前 `buildReport` 能识别 `context.DeadlineExceeded`，但还需要识别“主动取消”的原因。不能简单地把所有 `context.Canceled` 都当作用户取消，因为以下情况也会触发取消：

- Worker 正常关闭。
- `runOne` 自己在执行结束后调用 `cancelTask()`。
- 上层进程退出。

建议在执行生命周期中显式记录取消原因：

```text
timeoutCtx 到期       → TIMEOUT
收到 Server 取消标记   → CANCELED
Worker 关闭但未收到用户取消 → 本次执行无法完成，交给租约恢复
```

实际判断流程可以按先后关系理解：

1. Executor 在响应取消前已经返回成功或业务失败，保留实际执行结果；取消请求不证明业务副作用已经撤销。
2. 系统 deadline 先到，返回 TIMEOUT。
3. Server 取消请求先被 Worker 观察到，主动停止并返回 CANCELED。
4. Worker 进程直接消失，没有机会 Report，由 Reaper 根据 Instance 是否有取消请求决定 CANCELED 或重试。

取消和超时同时发生时，不要在多个 goroutine 中各自写数据库终态。最终由 Server 的事务锁和“谁先成功把 Attempt 从 RUNNING 改成终态”收敛；第一个有效终态写入者获胜，后续相同 Report 幂等，冲突 Report 被拒绝。

实现取消原因时，可以了解 `context.WithCancelCause` 和 `context.Cause`：前者让取消动作带上原因，后者读取原因。Executor 通常仍从 `ctx.Err()` 得到 `context.Canceled`，Worker 主流程再用明确的原因区分用户取消、租约失效与进程退出。不要在任务返回后才调用通用 cancel，然后把这个清理动作误认为用户取消；也不要用没有同步保护的共享 bool 在两个 goroutine 间通信。

## 六、Server 如何接受 CANCELED Report

当前失败上报只允许 `FAILED` 和 `TIMEOUT`，因此 CANCELED 不能硬塞进失败分支。可以增加专门的取消完成路径，或扩展统一终态处理，但业务规则必须明确：

```text
接受 CANCELED 的前提：
1. Worker、Instance、Attempt、LeaseToken 全部匹配
2. Attempt = RUNNING，Instance = RUNNING
3. LeaseExpireAt 严格晚于 now
4. Instance 已存在 cancel_requested_at
```

首次接受后，在同一事务内：

```text
Attempt → CANCELED、写 finished_at
Instance → CANCELED、写 finished_at、清理 next_attempt_at
Worker.current_running → 减一
```

完全相同的 CANCELED Report 重发时，返回幂等成功，不能再次减槽位。没有取消请求的旧 Worker 不能伪造 CANCELED 结果来阻止一次正常任务。

## 七、Reaper 遇到取消中的实例怎么做

Worker 可能在收到取消请求前就宕机，也可能收到请求后还没来得及 Report 就宕机。租约过期后 Reaper 需要区分：

```text
Instance 有 cancel_requested_at
  → Attempt 置为 CANCELED
  → Instance 置为 CANCELED
  → 不创建下一次 Attempt

Instance 没有取消请求
  → Attempt 按 LOST/FAILED 处理
  → 根据 AttemptNo 和 MaxRetry 决定是否 PENDING 重试
```

用户已经明确取消的任务不能因为 Worker 恰好宕机又被自动重跑。Reaper 是最后一道兜底，所以它必须读取 Instance 的取消意图，并在同一恢复事务中完成终态和槽位释放。

这里的 CANCELED 表示平台关闭本次调度并拒绝旧租约继续写入，不证明断网 Worker 的外部副作用已经停止或回滚。比如邮件已经发送，取消不会把邮件收回来；HTTP 请求被取消，也不保证下游尚未提交订单。

## 八、超时与重试的关系

超时通常属于可重试的执行失败：

```text
Attempt 1 TIMEOUT
  ↓ MaxRetry 尚未耗尽
Instance PENDING + next_attempt_at
  ↓ 到期后 Acquire
Attempt 2 RUNNING
```

但取消不是失败重试：

```text
Attempt 1 CANCELED
  ↓
Instance CANCELED
  ↓ 不创建 Attempt 2
```

这就是为什么状态必须分开保存。状态名称不是展示用标签，而是驱动后续调度策略的业务输入。

## 九、并发竞态必须如何收敛

至少要考虑以下四个竞态：

### 1. Cancel 与 Acquire 同时发生

两者都必须锁定 Instance，并用条件更新。先成功者决定状态，后者重新读取最新状态，不得基于旧快照强行覆盖。

### 2. Cancel 与 Report Success 同时发生

本节固定采用“取消请求尽力停止，已经完成的真实结果可以先完成”的规则：写入取消请求并不等于进入取消终态。因此有效租约的成功 Report 即使晚于取消请求到达，只要 Instance/Attempt 仍是 RUNNING，就允许完成为 SUCCESS。例如外部订单已经创建成功，用户恰好点击取消，应保存成功事实，而不是宣称订单被撤销。

如果 CANCELED Report 或 Reaper 已先提交 CANCELED，迟到的首次 SUCCESS 就拒绝。这里竞争的是首次终态提交，不是取消请求时间。

如果取消请求先写入，随后收到有效的 FAILED/TIMEOUT Report，则 Attempt 保留实际的 FAILED/TIMEOUT 结果，但 Instance 结束为 CANCELED，清理 next_attempt_at，释放一次槽位，禁止再排队。这一分支也要写进 CompleteFailure，否则取消可能刚写入，失败报告又把任务放回 PENDING 重试。

### 3. Cancel 与 Reaper 同时发生

Reaper 锁内重新读取取消标记。看到取消请求就 CANCELED，不再排队重试；没有取消标记才按丢失重试处理。

### 4. Worker 收到取消后仍发送旧 SUCCESS

Server 以 Instance/Attempt 当前状态和取消请求标记为准。旧 SUCCESS 不能覆盖已接受的 CANCELED；相同 CANCELED 重发则幂等成功。

## 十、API 和手工验收顺序

这一块不需要一开始引入 MQ 或 Redis，先用现有 HTTP 和 MySQL 完成闭环：

1. 创建一个 `sleep` 60 秒的任务并手动运行。
2. Worker 领取后确认 Instance=RUNNING、Attempt=RUNNING。
3. 调用取消接口，确认只写入取消请求，不立即减少 `current_running`。
4. 下一次 Attempt heartbeat 返回 `cancel_requested=true`。
5. Worker 停止 sleep，发送 CANCELED Report。
6. 确认 Instance/Attempt 都是 CANCELED，Server 槽位只减一次。
7. 重发相同 CANCELED Report，确认幂等成功且槽位不再减少。
8. 再做一个没有取消请求的超时任务，确认 TIMEOUT 按 MaxRetry 进入 PENDING 或最终 TIMEOUT。
9. 取消一个 PENDING 实例，确认它不会被 Acquire。
10. Worker 在取消请求后立即宕机，等待租约过期，确认 Reaper 直接结束为 CANCELED，不创建新 Attempt。

## 十一、本节完成标准

- PENDING 取消是原子终态变更，不能被并发 Acquire 覆盖。
- RUNNING 取消先记录请求，不能假装 Executor 已经停止。
- Worker 能通过续租/心跳发现取消并协作式终止执行。
- CANCELED、TIMEOUT、FAILED 的含义和后续重试策略不同；已有取消请求的失败或超时不再进入重试队列。
- CANCELED Report 需要有效租约和已存在的取消请求。
- 相同取消结果重放幂等，Worker 槽位只释放一次。
- Worker 在取消后宕机时，Reaper 能把实例收敛为 CANCELED，不错误重试。
- 完整链路可以用真实 Server、MySQL 和 Worker 手工演示。

## 十二、实现边界

本节完成后，阶段 8 的核心运行语义才闭合：

```text
正常执行 → 成功/失败/超时
用户取消 → 协作式停止 → CANCELED
Worker 丢失 → Reaper → 重试或最终失败
Report 重复 → 幂等确认
旧租约迟到 → fencing 拒绝
```

这几条路径是后续 DAG 节点复用的执行基础。本节是阶段 8 中取消功能的教学和实现范围，不表示整个阶段 8 已验收完成；旧技术债、内部 Worker 身份认证、下游幂等键等规划能力仍按实际完成情况跟踪。

## 十三、落到现有项目，哪些位置需要变化

| 位置 | 业务职责 |
|---|---|
| TaskInstance 模型与迁移 | 保存可空 cancel_requested_at，查询结果能表达取消请求与最终状态 |
| CancelInstance Service / Instance Repository | 按用户归属处理 PENDING 直接取消、RUNNING 记录意图、重复取消幂等和终态冲突 |
| RenewAttempt Repository / Service / Handler | 在有效租约下读取 Instance 的取消意图，通过明确响应字段传回 Worker |
| Worker types.go 与 runOne | 解析取消指令，传递明确原因，取消 Executor，等待执行与续租退出 |
| buildReport 与 Report 分发 | 区分 CANCELED、TIMEOUT 和 FAILED，将 CANCELED 接到服务端取消完成路径 |
| 取消完成事务 | 幂等检查、租约与取消意图检查、结束 Attempt/Instance、释放一次 Server 槽位 |
| CompleteFailure | 取消意图已存在时不再安排重试，保留 Attempt 实际失败信息并结束 Instance |
| RecoveryExpired | 锁内读取取消请求，有请求就结束为 CANCELED，不创建下一轮执行 |

先完成 Server 的取消请求和 heartbeat 响应，再接 Worker 的停止与 Report，最后补 Server 的取消完成事务和 Reaper 兜底。这里不需要新增定时轮询器：复用已有的 Attempt heartbeat 即可，当前 5 秒周期意味着正常网络下取消通知通常在下一个周期被观察到，不承诺立即停止。

Renew 当前是单条条件更新，不需要为了本节凭空给它加一整套 Worker 锁；若扩展为跨 Instance/Attempt 的事务，就和 Report/Reaper 保持一致锁顺序。单条条件更新本身也能保证原子性，不能把“所有方法都必须查询并锁三张表”当成通用规则。
