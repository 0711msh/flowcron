# 租约 fencing 与终态 Report 幂等

本节开始前，先处理上一节遗留问题。下面这些问题不需要扩展新的业务范围，但会直接影响可靠性：

1. 已修复：退避现在是 `1 << (attempt-1)`，等待 1、2、4、8 秒，不再创建零间隔 ticker。
2. 普通执行的 Report 总时限已改为 30 秒；Unsupported task type 分支仍为 5 秒，若采用统一上报策略也应统一此处。5 次是次数上限，总时限先到时允许提前结束。
3. 已修复：Scheduler 与手动 Run 都已复制任务定义的 `RetryIntervalSeconds`。
4. 更正此前审阅：`validatePayload` 的非法 `task_type` 分支已经有 `return`，只需把错误文案修为 `task_type 只支持 HTTP 或 BUILTIN`；不能继续把它记作漏返回的逻辑错误。
5. `runOne` 的续租错误分支为空。应记录非预期续租失败；任务正常结束触发的 Context 取消不能误报成故障。
6. Reaper 的过期候选查询仍一次读取全部记录，需要固定批量上限，避免过期任务很多时占满内存和数据库连接。
7. 仍需使用真实 Server、MySQL 和 Worker 手工验收租约续期、上报重放、过期恢复、并发竞争和槽位只释放一次。

### 最新租约代码的修正说明

成功和失败 Report 都已把租约校验放在幂等分支之后，这个顺序正确。当前两处 `now.After(*attempt.LeaseExpireAt)` 还需要同时修正空值、等于截止时间的边界和错误分类。对应判断可以写成：

```go
if attempt.LeaseExpireAt == nil || !attempt.LeaseExpireAt.After(now) {
    return ErrAttemptStateConflict
}
```

左侧先判空，Go 的 `||` 短路求值会保证 nil 时不执行右侧；有效条件是截止时间严格晚于 now，因此相等时也必须拒绝。租约字段是 `*time.Time`，现有模型允许为空，不能直接解引用。

返回已有 `ErrAttemptStateConflict` 的原因是当前 Service 已用 `errors.Is` 把它转换为状态冲突。普通 `fmt.Errorf("租约过期")` 不在已识别错误中，会落入 Internal 路径，最终返回 500，导致 Worker 把永久失效的租约当成可重试故障。若附加说明，须用 `%w` 包装这个哨兵错误以保留错误链。

成功幂等仍使用 `bytes.Equal`，尚需完成 JSON 内容比较。续租 goroutine 改成 `go func() error` 并不会把错误传给 `runOne`：其返回值会被丢弃，`leaseDone` 只负责通知结束。若当前目标只是记录续租失败，保留不返回值的 goroutine 并接入日志即可；若需要通知主流程租约已失效，则必须显式传递原因，不能指望 `return err` 跨 goroutine 自动返回。

退避的 Context 取消分支没有显式停止 ticker，建议改用单次 Timer 并在两条退出路径停止。当前 Go 版本能回收未被引用的 ticker，不应把这里夸大为永久泄漏；重点是等待只发生一次，让资源生命周期更清晰。

## 本节要解决什么

上一节解决的是“Worker 发送 Report 失败时，如何安全地重发同一份结果”。本节解决的是更核心的问题：

> Server 如何判断一个 Report 还有资格修改数据库？

假设 Worker A 领取 Attempt 1，后来 A 卡死，租约过期。Reaper 把 Attempt 1 结束并让 Instance 进入下一次重试，Worker B 领取 Attempt 2。此时 Worker A 可能又恢复，并拿着旧的 `AttemptID=1` 和旧 `LeaseToken` 上报成功。

如果 Server 只检查“Worker ID 对不对”，A 的迟到结果就可能覆盖 B 的新执行结果。fencing 的作用就是给每次租约一个边界：旧租约即使请求晚到，也没有权限越过这个边界。

幂等解决的是另一个问题：Server 已经接受了 Report，但响应在网络中丢失，Worker 于是重发完全相同的 Report。Server 应该返回成功，而不是再次扣减槽位或再次推进状态。

## 一、三个身份必须同时匹配

一次有效上报至少绑定下面四个事实：

```text
WorkerID
InstanceID
AttemptID
LeaseToken
```

它们的含义不同：

- `WorkerID`：谁在执行。
- `InstanceID`：哪一次逻辑任务运行。
- `AttemptID`：这次物理执行尝试是哪一轮。
- `LeaseToken`：这轮尝试当前持有的租约凭证。

只用其中一个字段都不够。例如同一个 Worker 可以先执行 Attempt 1，之后又执行 Attempt 2；同一个 Instance 也可以有多个 Attempt。Server 必须同时确认 Instance、Attempt、Worker 和 token 的关系。

## 二、首次 Report 的正确判断顺序

以成功 Report 为例，事务内建议按下面顺序处理：

```text
开始事务
  ↓
按固定顺序锁定 Worker → Instance → Attempt
  ↓
确认 Attempt 属于 Instance，且 WorkerID 与 LeaseToken 匹配
  ↓
如果该 Attempt 已经接受过完全相同的结果：幂等成功
  ↓
否则要求 Attempt=RUNNING、Instance=RUNNING
  ↓
检查 LeaseExpireAt 非空且晚于 Server 当前时间
  ↓
写 Attempt 终态
  ↓
写 Instance 终态
  ↓
释放 Worker.current_running 一次
  ↓
提交事务
```

“先幂等，再检查租约”不能调换。因为第一次 Report 可能已经提交，只是响应丢失；Worker 重发时租约可能刚好过期。如果先检查租约，会把一个已经成功的相同重放错误地拒绝掉。

但幂等判断必须足够严格：必须是同一个 Attempt、同一个 token 对应的已接受结果，且结果内容完全相同。旧 Attempt 上报另一个结果，或者 token 不匹配，都不能幂等成功。

失败和超时 Report 也遵循同样规则。比较的字段至少包括：

```text
Attempt.Status
Attempt.ErrorCode
Attempt.ErrorMessage
```

失败 Attempt 的重放不能要求 Instance 仍然保持 FAILED/TIMEOUT，因为它可能已经被排入下一次重试，甚至下一 Attempt 已经 RUNNING。幂等判断应基于这条 Attempt 自己保存的结果。

## 三、为什么必须检查 LeaseExpireAt

`LeaseToken` 只说明“这个 Worker 曾经拿到过租约”，不能说明“现在仍然拥有租约”。时间边界由 `LeaseExpireAt` 决定。

真实场景：

```text
10:00:00  Worker A 领取 Attempt 1，租约到 10:00:30
10:00:31  A 已失联，Reaper 准备恢复
10:00:32  A 恢复并发送旧成功结果
```

如果 Report 只检查 Attempt 还是 RUNNING，就可能在 Reaper 之前抢先写入；如果 Reaper 已经处理，又可能出现状态竞争。首次终态写入必须在锁内用 Server 当前时间检查 `LeaseExpireAt > now`，过期就拒绝这次写入。

续租接口已有类似条件：只有 `status=RUNNING` 且 `lease_expire_at > now` 才能延长租约。但 Report 也必须单独检查，不能因为 Renew 做过检查就省略。

## 四、Report、Renew、Reaper 如何并发收敛

三条路径可能同时访问同一个 Attempt：

| 路径 | 目的 | 成功后的状态 |
|---|---|---|
| Renew | 延长仍在执行的租约 | `lease_expire_at` 向后移动 |
| Report | 接受执行结果 | Attempt/Instance 进入终态或排队重试 |
| Reaper | 接管已过期执行 | 结束旧 Attempt，释放槽位，排队重试或最终失败 |

它们不能各自先读状态、解锁后再写。必须在事务中锁定并重新检查。推荐统一锁顺序：

```text
Worker → Instance → Attempt
```

这样做有两个作用：

1. 同一 Attempt 的 Report 和 Reaper 不会同时基于旧的 RUNNING 快照各自释放槽位。
2. 多个 Worker/恢复任务之间不容易形成相反的锁顺序，降低死锁概率。

最终只有一个路径能够把 Attempt 从 RUNNING 改成终态，并把 `Worker.current_running` 减一。另一个路径看到状态已变化后，应返回状态冲突，或对完全相同的已接受 Report 返回幂等成功。

## 五、槽位为什么只能释放一次

Server 的 `Worker.current_running` 是一个计数器：Acquire 成功加一；Attempt 首次终结时减一。

下面两种情况只能选一条释放路径：

```text
Report 首次有效 → Report 事务减一
Report 一直没到达 → Reaper 事务减一
```

重复 Report 不得再次减一；Reaper 处理已经终态的 Attempt 也不得再次减一。否则计数器会小于真实运行数，Worker 会超额领取任务。

`runOne` 的本地槽位是另一套计数。它由 Runner 的 `defer` 释放，和 Server 数据库计数不能混为一谈。Report 重试期间本地槽位仍占用；最终失败返回后本地释放，而 Server 是否已经释放由 Report 或 Reaper 决定。

## 六、成功结果的 JSON 比较

成功 Report 的幂等判断不能简单使用 `bytes.Equal`：

```json
{"a":1,"b":2}
{"b":2,"a":1}
```

这两份 JSON 语义相同，但原始字节不同。空格和换行也不应影响幂等判断。

同时不能把 JSON 反序列化为 `map[string]any` 后直接比较，因为数字默认可能变成 `float64`，大整数会失去精度。实现时要选择能够保留 JSON 数字文本精度的比较方式，并明确数组顺序仍然有意义、对象键顺序没有意义。

这不是“格式美观”问题，而是决定 Report 重试是否会被误判成“结果冲突”。误判后 Worker 会记录失败，Server 还可能等待 Reaper，最终造成一次本可成功的执行被重复恢复。

## 七、旧 Worker 为什么不能影响新 Attempt

Instance 的重试是创建新的 Attempt，而不是复用旧 Attempt：

```text
Attempt 1 / Token A 过期
  ↓
Reaper 结束 Attempt 1
  ↓
Instance 进入 PENDING
  ↓
Acquire 创建 Attempt 2 / Token B
```

此时来自 Token A 的续租和首次结果写入都应被拒绝；已经被 Server 接受过的完全相同 Report 仍允许幂等确认：

- Renew：Attempt 1 已不是 RUNNING，或 lease 已过期。
- Report：如果 Attempt 1 是被 Reaper 终结的，旧 Worker 的执行结果不能覆盖恢复结果；如果是 Server 之前已接受的相同报告重放，则只返回幂等成功，不修改任何状态。

Token B 的新结果只能由 Attempt 2 写入。不要用“同一个 Instance”作为放宽条件，否则旧 Worker 可以跨 Attempt 越权。

## 八、建议的编码顺序

1. 先修复上一节开头的退避 panic、总时限、Scheduler 快照、非法 task type 返回、续租错误记录和 Reaper 批量上限。
2. 在 `CompleteSuccess` 的幂等分支中，只基于同一 Attempt 的已保存结果判断重复；替换原始 JSON 字节比较。
3. 在首次成功/失败写终态前检查当前时间与 `LeaseExpireAt`，过期返回状态冲突；幂等分支仍放在租约检查之前。
4. 检查失败 Report 的重试排队和最终终态分支，确保旧 Attempt 不能修改已经进入下一 Attempt 的 Instance。
5. 逐条核对 Report、Renew、Reaper 的锁顺序、状态条件和槽位释放路径。
6. 完成真实手工验收：重复成功 Report、重复失败 Report、旧 token、租约过期边界、Report 与 Reaper 同时发生、Worker 槽位计数。       

## 九、手工验收场景

建议至少执行以下场景：

| 场景 | 预期 |
|---|---|
| 成功 Report 第一次请求后响应丢失，第二次重发相同结果 | 第二次返回成功，槽位只减一次 |
| 同一 Attempt 重发不同成功结果 | 返回状态冲突，不覆盖原结果 |
| 失败 Report 后 Instance 已排队重试，再重发旧失败结果 | 旧 Attempt 幂等成功，不改变新 Instance 状态 |
| 租约过期后旧 Worker 首次上报 | 被拒绝，不能写终态 |
| Attempt 1 过期，Attempt 2 已领取，Attempt 1 续租 | 被拒绝，Attempt 2 不受影响 |
| Report 与 Reaper 同时处理同一 Attempt | 只有一个路径首次终结并释放槽位 |
| Worker.current_running 已为 0 时重复处理 | 不发生负数或重复扣减 |

## 本节完成标准

- 首次终态 Report 只接受仍持有有效租约的 Attempt。
- 同一个 Attempt 的完全相同结果重放返回幂等成功。
- 不同结果、旧 token、旧 Attempt 都不能修改当前运行状态。
- Report、Renew、Reaper 并发时状态最终收敛，槽位只释放一次。
- 成功 JSON 比较遵循 JSON 语义且不损失大整数精度。
- 完成真实 Server/MySQL/Worker 手工验收，并记录结果。
