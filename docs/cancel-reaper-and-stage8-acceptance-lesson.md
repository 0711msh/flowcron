# 取消兜底、竞态收敛与阶段 8 完整验收

本节开始前，先列出上一节遗留的问题。这些问题不是编译问题，而是会在真实故障中造成错误状态或错误重试，必须在阶段 8 完整验收前处理：

1. `RecoveryExpired` 目前把所有租约过期 Attempt 都按失败恢复；如果 Instance 已有 `cancel_requested_at`，应该直接收敛为 CANCELED，不得重新排队。
2. `CompleteFailure` 目前没有处理取消请求与 FAILED/TIMEOUT Report 的竞态。取消意图已经存在时，Attempt 可以保留真实失败结果，但 Instance 不能重新进入 PENDING。
3. `CompleteCanceled` 开头缺少 `input == nil`、标识、租约凭证等输入校验。
4. `CompleteCanceled` 当前没有保存取消报告的错误码和错误信息；第一版可以用固定状态完成，但需要明确是否保留 Worker 的取消原因。
5. 仍缺少真实 Server、MySQL、Worker 的手工验收，尤其是 Worker 取消后立即宕机的场景。
6. 之前暂缓的低风险技术债仍未消失：Report 的可空租约边界、成功结果 JSON 语义比较、续租错误记录、Unsupported task type 的 Report 时限、Reaper 批量上限。

前两项直接影响业务正确性，第三项影响接口健壮性，第四项属于可解释性，最后一项属于验收和后续治理。先完成前两项，才能宣称取消链路已经闭环。

## 一、本节要解决的真实故障

设想一个实际任务：用户运行一个 60 秒的 HTTP 或 `sleep` 任务，Worker A 已经领取并开始执行。

```text
10:00:00  Attempt 1 进入 RUNNING，Worker A 占用一个槽位
10:00:05  用户点击取消，Instance 只记录 cancel_requested_at
10:00:10  Worker A 还没有上报，进程突然宕机
10:00:15  lease_expire_at 到期
10:00:20  Reaper 扫描到这个 Attempt
```

此时系统不能把它当成普通失败重新执行，因为用户已经明确说“不再执行”。正确结果是：

```text
Attempt 1  → CANCELED
Instance   → CANCELED
Worker 槽位 → 释放一次
不创建 Attempt 2
```

另一个场景是取消和失败几乎同时发生：Worker 收到取消前，外部接口已经返回 500。这里应保存 Attempt 的真实失败信息，便于诊断，但由于用户已经取消，逻辑 Instance 仍然结束为 CANCELED，不能进入重试队列。

## 二、先统一三个概念

### 1. 取消请求不是取消终态

`cancel_requested_at` 表示用户意图，`CANCELED` 表示平台已经结束本次执行。两者不能混为一谈：

```text
RUNNING + cancel_requested_at = NULL
    ↓ 用户点击取消
RUNNING + cancel_requested_at != NULL
    ↓ Worker Report 或 Reaper
CANCELED
```

在中间状态里 Attempt 仍然是 RUNNING，Worker 槽位仍然占用，不能提前释放。否则 Worker 还在运行时，Server 可能又把容量分给其他任务，造成并发数失真。

### 2. Attempt 是物理执行事实，Instance 是逻辑运行结论

Attempt 可以记录“这次实际返回了 FAILED/TIMEOUT”，而 Instance 可以根据用户取消意图最终变成 CANCELED。这样既不丢诊断信息，也不违背用户取消后的调度规则。

### 3. Reaper 是无人上报时的最后收敛者

Worker 正常时由 Report 收敛状态；Worker 消失时没有 Report，Reaper 必须完成同样的数据库状态收敛。不能只依赖 Worker 的优雅退出。

## 三、Reaper 的完整分支

Reaper 不是简单地把租约过期行改成 FAILED。它的事务流程应该是：

1. 扫描出候选过期 Attempt。候选查询只是提示，不代表已经获得处理权。
2. 在事务中按既定顺序锁定 Worker、Instance、Attempt。
3. 重新读取当前状态和 `lease_expire_at`。
4. 如果 Attempt 已不是 RUNNING，说明 Report 或另一个 Reaper 已处理，直接幂等返回。
5. 如果重新检查发现租约已经续期，说明候选过时，直接返回。
6. 确认仍然过期后，读取 Instance 的 `cancel_requested_at` 并选择分支。

分支 A：存在取消请求。

```text
Attempt   → CANCELED
Instance  → CANCELED
finished_at → now
next_attempt_at → NULL
Worker.current_running → -1
```

这里绝对不能检查 `MaxRetry` 再排队。取消是用户的终止决定，不是一次可重试的技术失败。

分支 B：没有取消请求。

```text
Attempt → FAILED，error_code = LEASE_EXPIRED
```

然后按照已有的 `AttemptNo <= MaxRetry` 规则：

- 还有重试机会：Instance → PENDING，`finished_at = NULL`，设置 `next_attempt_at`。
- 已经耗尽：Instance → FAILED，写 `finished_at`，清理 `next_attempt_at`。

两条分支都必须在同一事务中释放 Worker 槽位，并通过 `RowsAffected` 保证只释放一次。

## 四、CompleteFailure 遇到取消竞态怎么定规则

假设时序如下：

```text
T1  用户写入 cancel_requested_at
T2  Worker 上报 FAILED
```

推荐规则是：

```text
Attempt 保留 FAILED/TIMEOUT 的真实结果
Instance 直接 CANCELED
不设置 next_attempt_at
不创建下一 Attempt
释放 Worker 槽位一次
```

为什么不把 Attempt 也改成 CANCELED？因为 Attempt 是“发生了什么”的记录，Worker 确实返回了失败；如果覆盖成 CANCELED，排障时会误以为 Executor 是被协作式取消的。Instance 则是“这次逻辑任务最终如何处理”，用户取消后不应再重试。

这条规则要求 `CompleteFailure` 在锁住 Instance 后检查 `CancelRequestedAt`：

```text
如果已有取消请求：
    Attempt 写入本次 FAILED/TIMEOUT
    Instance 写 CANCELED
否则：
    按普通失败逻辑判断是否 PENDING 重试或最终 FAILED/TIMEOUT
```

先完成 Attempt 的事实记录，再决定 Instance 的逻辑终态；两个修改和槽位释放必须在同一个事务里。

如果 `CompleteFailure` 先成功提交，之后用户才点击取消，那么取消接口看到的就是 FAILED/TIMEOUT 终态，应返回状态冲突。这是合理的：取消只能影响尚未确定终态的执行，不能改写已经提交的历史结果。

## 五、CANCELED Report 和 Reaper 如何配合

两条路径可能同时处理同一个 Attempt：Worker 正在发送 CANCELED Report，Reaper 同时发现租约过期。解决方法不是增加进程内全局锁，而是依赖数据库事务和统一锁顺序：

1. 谁先锁住并把 Attempt 从 RUNNING 改成 CANCELED，谁完成首次收敛。
2. 另一个事务拿到锁后重新读取 Attempt 状态，发现已经是 CANCELED，就幂等返回。
3. Worker 槽位只在首次状态转换时减一。

如果 Worker 的 CANCELED Report 到达时租约已经失效，首次 Report 应被拒绝，交给 Reaper 处理；不能因为 Instance 有取消请求就允许一个失去租约的旧 Worker 写入数据库。

## 六、为什么槽位必须只释放一次

`current_running` 是 Server 对 Worker 并发容量的账本。一个 Attempt 领取时加一，最终只允许减一：

```text
Acquire       +1
Success       -1
Failure       -1
Canceled      -1
Reaper        -1
```

Report 可能重试，Reaper 可能和 Report 竞争，旧 Worker 也可能重复上报。因此不能把“收到请求”当作释放条件，只能把“Attempt 从 RUNNING 首次转换到终态”当作释放条件。

幂等判断必须在减槽位之前：

```text
Attempt 已是目标终态且内容相同 → 直接成功，不减槽位
Attempt 仍是 RUNNING          → 才允许修改并减槽位
Attempt 已是其他终态          → 状态冲突
```

## 七、你自己编码时的顺序

### 第一步：完善 Reaper

在 `RecoveryExpired` 已经完成“锁定三张表、重新检查租约”的位置，读取 `instance.CancelRequestedAt`。把“结束 Attempt 为 FAILED”之前拆成取消分支和普通过期分支。取消分支不创建下一次 Attempt，不设置 `next_attempt_at`；普通分支保持现有重试逻辑。

### 第二步：完善 CompleteFailure

在锁定 Attempt 和 Instance 后、决定 Instance 是 PENDING 还是最终失败之前，先判断 `instance.CancelRequestedAt != nil`。该判断成立时，Attempt 仍写入输入的 FAILED/TIMEOUT，Instance 改成 CANCELED 并清理重试时间。

### 第三步：补 CompleteCanceled 输入校验

保持它和 `CompleteSuccess`、`CompleteFailure` 一致：先检查空输入，再检查 WorkerID、InstanceID、AttemptID、LeaseToken 和状态。即使 Handler 已校验，仓储方法也不能假设所有调用方都经过 Handler。

### 第四步：明确取消原因

如果暂时不扩展请求结构，至少把当前设计写清楚：CANCELED 只表达取消终态，详细原因通过日志记录。若要保存，给 `CompleteCanceled` 增加受控的 `ErrorCode`/`ErrorMessage`，并限制长度，避免把任意 Worker 文本写入数据库。

## 八、阶段 8 完整手工验收清单

建议用真实 HTTP、MySQL 和 Worker 验收，直接查询数据库核对状态。

### 场景 1：正常成功和重复上报

1. 创建 `echo` 任务并运行。
2. 确认 Instance、Attempt、Worker 槽位变为 RUNNING。
3. 等 Worker 上报 SUCCESS。
4. 重复发送完全相同的 SUCCESS Report。
5. 确认第二次返回幂等成功，槽位没有再次减少。

### 场景 2：超时和重试

1. 创建 `sleep` 任务，执行超时设置为 2 秒，MaxRetry 设置为 1。
2. 第一次 Attempt 变为 TIMEOUT，Instance 进入 PENDING 并设置 `next_attempt_at`。
3. 在到期前调用 Acquire，确认拿不到它。
4. 到期后再次 Acquire，确认生成 AttemptNo=2。
5. 第二次再超时后，Instance 进入 TIMEOUT 终态，不再产生 AttemptNo=3。

### 场景 3：取消后 Worker 正常退出

1. 创建 `sleep` 60 秒任务并运行。
2. RUNNING 后调用取消接口。
3. 确认数据库仍是 RUNNING，但已有 `cancel_requested_at`，槽位未释放。
4. 等下一次 heartbeat 返回 `cancel_requested=true`。
5. 确认 Worker 停止 Executor 并上报 CANCELED。
6. 确认 Attempt 和 Instance 都是 CANCELED，槽位只减一次。
7. 重复发送同一 CANCELED Report，确认幂等成功。

### 场景 4：取消后 Worker 宕机

1. 启动长任务并确认已写入取消请求。
2. 在 Worker 发送 CANCELED Report 前直接结束 Worker 进程。
3. 等待租约过期和 Reaper 扫描。
4. 确认 Reaper 将 Attempt/Instance 收敛为 CANCELED，不创建新的 Attempt。

### 场景 5：取消与失败竞态

1. 使用一个会返回失败的任务。
2. 在 Worker 上报前写入取消请求。
3. 让 FAILED/TIMEOUT Report 到达 Server。
4. 确认 Attempt 保留 FAILED/TIMEOUT 事实，Instance 为 CANCELED，且没有 `next_attempt_at`。

### 场景 6：旧租约 fencing

1. 让 Attempt 过期并由 Reaper 或下一次 Acquire 处理。
2. 使用旧 Worker、旧 AttemptID/LeaseToken 发送 SUCCESS、FAILED、CANCELED 或 heartbeat。
3. 确认旧请求不能覆盖新 Attempt 或 Instance 状态。

## 九、阶段 8 完成标准与下一阶段

阶段 8 至少要满足：

```text
成功、失败、超时、取消都有明确状态语义
普通失败和租约过期按 MaxRetry 正确重试
取消请求不会触发重试
Worker 续租、Report、Reaper 并发时最终状态唯一
旧租约不能写入新事实
重复 Report 不重复释放槽位
Worker 消失后 Reaper 能收敛
真实 Server + MySQL + Worker 手工场景可重复演示
```

完成这些后，才进入阶段 9 DAG。DAG 节点会复用当前的 TaskInstance、TaskAttempt、Acquire、Report、Retry、Cancel 语义；如果阶段 8 的终态还不稳定，DAG 只会把同一个问题复制到多个节点，后面更难排查。

本节的学习重点不是增加更多抽象，而是掌握可靠执行系统的核心：每个状态转换都要有唯一事实来源、明确的并发获胜规则和可恢复的兜底路径。
