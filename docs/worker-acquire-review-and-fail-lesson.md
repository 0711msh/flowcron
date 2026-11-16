# Runner 并发复盘与失败任务演示

本节对应阶段 6 到阶段 8 的过渡。你的 Runner 代码已经能编译，下一步不是继续增加复杂并发，而是先理解它在运行时的行为，再增加一个可控失败的 Builtin 任务，让“失败执行 → FAILED Report → Server 释放槽位”这条链路可以手工观察。

本轮只修改 Markdown；Go 源码由你自己修改。

## 本轮核对结果

你已经完成了本节最重要的两处 Go 修改：创建校验允许 `fail`，执行器也会返回失败错误，并且 `go build ./...` 已通过。现在只需要补一个提示文字：`validatePayload` 的 `default` 分支仍然写着“只支持 echo 或 sleep”，应改成：

```go
return apperror.InvalidParams("BUILTIN action 只支持 echo、sleep 或 fail")
```

这不是为了让程序“能跑”才改，而是为了让程序的对外说明和真实能力一致。比如用户输入：

```json
{"action":"send_email"}
```

程序应该明确告诉他支持哪些动作。如果实际支持三个动作，错误消息却只列两个，排查时就会误导使用者。这个小问题改完后执行：

```powershell
gofmt -w internal/service/task_service.go
go build ./...
```

## 一、当前完整流程

启动 Worker 后，Runner 的流程现在是：

```text
注册成功
  ↓
建立 heartbeatTicker、acquireTicker、slots、WaitGroup
  ↓
主循环等待：停止 / 心跳 / Acquire
  ↓
Acquire 前尝试占用一个本地槽位
  ↓
Server 事务创建 RUNNING Attempt
  ↓
启动任务 goroutine
  ↓
runOne 选择 Executor、执行、构造 Report、调用 Server
  ↓
goroutine Done + 释放 slots
```

如果 Ctrl+C：主循环停止新的 Acquire，已领取的任务使用自己的执行超时继续收尾；Runner 通过 `done` channel 等待所有任务结束，等待期间继续心跳。

这已经是一个“能工作的第一版控制面”，但还不是完整可靠的分布式执行系统：没有租约续期、报告重试、断线恢复和自动重新注册。

## 一、先用一个真实班次理解它：A、B、C 三个任务

不要先把 `slots`、`WaitGroup` 当成抽象 API。把 Worker 想象成一个只有两个工位的小车间：

```text
Worker max_concurrency = 2
任务 A：sleep 10 秒
任务 B：sleep 10 秒
任务 C：sleep 10 秒
```

启动后，可以按下面的时间线理解日志和数据库状态：

| 时间 | Worker 正在做什么 | 本地 slots | 本地 running | Server 侧预期 |
|---|---|---:|---:|---|
| 0 秒 | 注册成功，两个工位都空闲 | 0/2 | 0 | Worker ONLINE |
| 1 秒 | 领取 A，启动 A 的 goroutine | 1/2 | 1 | A 的 Attempt=RUNNING |
| 2 秒 | 领取 B，启动 B 的 goroutine | 2/2 | 2 | B 的 Attempt=RUNNING |
| 3~9 秒 | 继续轮询，但没有空工位 | 2/2 | 2 | C 仍是待领取状态 |
| 11 秒 | A 完成并上报 SUCCESS，释放一个工位 | 1/2 | 1 | A 完成，Worker 运行数减 1 |
| 下一次轮询 | 领取 C，启动 C | 2/2 | 2 | C 的 Attempt=RUNNING |
| 12 秒左右 | B 完成并释放工位 | 1/2 | 1 | B 完成 |
| 21 秒左右 | C 完成并释放工位 | 0/2 | 0 | C 完成，Worker 空闲 |
```

这里有三个容易混淆的数字：

- `slots` 代表“现在有几个名额已经被占用”。领取前先向 `slots` 写入一个空结构体，写不进去就说明两个工位都有人使用。
- `running` 代表“已经启动、但还没有退出的本地任务 goroutine”。成功、失败、超时、Report 请求失败，都会让它最终减一。
- Server 的 `current_running` 代表数据库认为这个 Worker 有几次 Attempt 正在运行。正常收尾时，Report 事务会把它减一；本地释放 `slots` 不会代替 Server 更新数据库。

因此，`slots` 解决的是“本地不要超载”，`WaitGroup` 解决的是“退出前等本地 goroutine 结束”，数据库事务解决的是“Server 如何记录任务归属和最终状态”。它们不是同一个计数器，也不能互相替代。

### 为什么 C 不能先被领取？

因为当前实现每次 Acquire 前先尝试：

```go
select {
case slots <- struct{}{}:
    // 预留一个本地工位，再请求 Server
default:
    // 没有工位，跳过本轮 Acquire
    continue
}
```

当 A、B 都在运行时，第三次写入 `slots` 会走 `default`，所以 Worker 根本不会向 Server 请求 C。这样做很实际：如果先从 Server 领取 C，再发现本地没有工位，就会出现“Server 已经把任务交给我，但我没有地方执行”的尴尬状态。

### Ctrl+C 发生在 5 秒时会怎样？

假设 A、B 已经运行，C 还没领取，此时按 Ctrl+C：

```text
Ctrl+C
  ↓
ctx 被取消
  ↓
控制循环停止新的 Acquire
  ↓
A、B 使用各自的任务超时继续执行
  ↓
A、B 分别 Report
  ↓
WaitGroup 归零
  ↓
Worker 进程退出
```

这里 `WithoutCancel(ctx)` 的作用可以用一句话记住：**取消“接新活”，不立即取消“已经接手的活”**。如果没有它，Ctrl+C 会沿着 Context 传到 `sleep`，任务可能半途停止，甚至来不及把结果上报给 Server。

但它不是无限等待。每个任务仍然有 `TimeoutSeconds`；如果任务设置了 10 分钟，优雅停止就可能等待接近 10 分钟。后续要增加停止宽限期，宽限期到了再强制取消，这是可靠性阶段的工作。

## 二、重点知识：WaitGroup 到底是什么

`sync.WaitGroup` 是一个并发计数器，不是任务队列，也不是锁。

```go
var running sync.WaitGroup

running.Add(1) // 又有一个任务进入运行集合
go func() {
    defer running.Done() // 这个任务离开运行集合
    // 执行任务并上报
}()

running.Wait() // 等计数归零
```

把它映射到你的 Worker：

- `Add(1)`：Server 已经成功返回一个 AcquireItem，Worker 需要对它负责。
- `Done()`：`runOne` 返回，无论执行成功、失败还是 Report 失败，都说明本地 goroutine 已结束。
- `Wait()`：停止流程确认所有已经领取的任务都已经走完本地代码。

`WaitGroup` 不会替你取消任务，也不会保证 Report 成功。它只回答一个问题：还有没有本地任务 goroutine 没结束？

最重要的顺序是 `Add(1)` 必须发生在 `go` 之前。否则停止分支可能先执行 `Wait()`，看到计数为 0 返回，随后才启动一个没有被等待的任务。

另外，`Done()` 必须用 `defer`，这样 `runOne` 早退、错误返回或后续增加新分支时也不会漏掉。

## 三、重点知识：`context.WithoutCancel` 为什么出现在这里

原始 `ctx` 表示 Worker 进程生命周期。Ctrl+C 后它会被取消。

如果任务也直接使用这个 ctx：

```text
Ctrl+C
  ↓
ctx 取消
  ↓
taskCtx 取消
  ↓
sleep 任务提前停止
  ↓
Report 也可能立即被取消
```

当前阶段选择的是“停止接新任务，但尽量让已经领取的任务完成”：

```go
executionCtx := context.WithoutCancel(ctx)
```

它保留 Context 的值，但不继承取消、截止时间和 Done 通知。之后 `runOne` 又从它派生每个任务的 `taskCtx`，所以任务仍然受自己的 `timeout_seconds` 控制。

这是一种明确的优雅停止策略，不是永远正确的答案。它的代价是：如果已有任务的超时配置很大，Worker 退出可能等待很久。后续可靠性阶段要加“停止宽限期”，超时后再强制取消。

不要把 `WithoutCancel` 用在控制循环上。控制循环必须使用原始 `ctx`，否则 Ctrl+C 后它不会停止 Acquire 和心跳。

## 四、重点知识：1 秒 ticker 和 2 秒请求超时矛盾吗

不矛盾，它们限制的是不同东西：

- `acquireTicker = 1 秒`：多久“尝试触发一次轮询事件”。
- `context.WithTimeout(..., 2 秒)`：单次 Acquire HTTP 请求最多允许执行多久。

例子：

```text
t=1s：ticker 触发，开始 Acquire
t=2s：ticker 又到点，但控制循环还在等待第一次 HTTP 返回
t=3s：第一次请求超时/返回，控制循环才处理下一次 ticker 事件
```

因为当前只有一个控制 goroutine，不会同时发两个 Acquire 请求。Ticker 不保证每个节拍都被业务代码处理；接收方太慢时会调整间隔或丢弃节拍，不会为每次到点无限排队，更不会自动启动 goroutine。你的 Go 版本也不应依赖 ticker channel 的缓冲容量来推断行为。请求返回后，下一次接收可能很快发生，不保证再额外等待完整的 1 秒。

这保证了“同一个 Worker 不会在本地控制循环中重叠领取”，但也意味着慢 Acquire 会延迟心跳。将来可以把控制面拆成独立的心跳 goroutine 和领取 goroutine，或者使用一个统一的调度循环加更短的请求超时；现在先保持模型简单。

## 五、复盘当前代码中的两个取舍

### 1. 为什么没有把 Acquire 放到单独 goroutine

当前单 goroutine 控制循环的优点是容易保证：

- 不会同时修改 `accepting`。
- `slots` 预留和 Acquire 请求顺序清楚。
- `WaitGroup.Add` 不会和 `Wait` 在多个控制 goroutine 中竞争。

缺点是单次 Acquire 期间心跳可能延迟。这个缺点已经记录为后续优化，不要为了追求并行而马上引入更多共享状态。

### 2. 为什么心跳失败后设置 `accepting = false`

如果 Server 连接异常，继续领取只会增加 Server 侧处于 RUNNING、但 Worker 不确定是否拿到的风险。暂停领取是保守策略；后续心跳成功时重新变成 Online，才恢复领取。

如果 Server 已经把 Worker 标记为 OFFLINE，当前心跳接口不会自动恢复状态，Runner 仍需要重新注册能力。这是阶段 8 的恢复工作，不在本节伪装成已完成。

## 六、下一步：增加 Builtin `fail` 动作

现在任务创建校验和 Worker 执行器都只支持 `echo`、`sleep`。为了验证失败上报，需要两处保持一致：

```text
TaskService.validatePayload：允许 action=fail
BuiltinExecutor.Execute：返回普通错误
```

如果只改一处，会出现两种不一致：

- 创建阶段拒绝 fail，Worker 永远拿不到它。
- 创建阶段允许 fail，但执行器返回“不支持的 action”。

### 1. 修改任务创建校验

在 `internal/service/task_service.go` 的 BUILTIN action 分支中加入：

```go
case "fail":
    if strings.TrimSpace(payload.Message) == "" {
        return apperror.InvalidParams("fail 任务必须填写 message")
    }
```

同时把默认错误提示从：

```text
BUILTIN action 只支持 echo 或 sleep
```

改成包含 fail 的提示。

### 2. 修改 Worker 的 BuiltinExecutor

在 `internal/executor/builtin.go` 的 `switch payload.Action` 中加入：

```go
case "fail":
    message := strings.TrimSpace(payload.Message)
    if message == "" {
        return nil, fmt.Errorf("fail action 需要 message 参数")
    }
    return nil, fmt.Errorf("builtin fail: %s", message)
```

为什么这是“普通错误”而不是 `context.DeadlineExceeded`？因为 fail 是任务主动失败，不是超时。`buildReport` 会把它映射为：

```text
status = FAILED
error_code = EXECUTION_FAILED
```

以后如果增加错误类型，可以用自定义错误或错误码区分执行失败、参数失败、系统失败；现在先保持简单。

## 七、把两个“失败”分开：任务失败 vs. 上报失败

用同一个例子看最清楚。任务 payload 是：

```json
{
  "action": "fail",
  "message": "下游库存服务返回错误"
}
```

### 情况 1：任务本身失败，但 Report 成功

执行路径是：

```text
BuiltinExecutor.Execute
  ↓ 返回 error("builtin fail: 下游库存服务返回错误")
buildReport
  ↓ status=FAILED
  ↓ error_code=EXECUTION_FAILED
client.Report
  ↓ HTTP 成功，Server 事务提交
```

最后应看到：

- Attempt 的状态是 `FAILED`；
- 错误码是 `EXECUTION_FAILED`；
- Instance 按当前规则进入失败终态；
- Worker 的本地 `slots` 和 Server 的 `current_running` 都释放一个位置。

这里 `runOne` 返回 `nil` 的含义只是“Report 请求被 Server 接受”，**不是“任务执行成功”**。任务成功与否看 Report 里的 `status`，不能只看 Go 函数的返回值。

### 情况 2：任务执行完了，但 Report HTTP 失败

例如 fail 已经发生，Worker 正要上报时 Server 被关掉：

```text
BuiltinExecutor.Execute 返回失败
  ↓ 本地已经知道任务 FAILED
buildReport 得到 FAILED 报告
  ↓ client.Report 连接失败或超时
runOne 返回 error
  ↓ Runner 打印 "worker task report failed"
  ↓ 本地 goroutine 结束，释放 slots
```

这时 Server 可能仍把 Attempt 留在 `RUNNING`，因为它根本没有收到报告。当前代码只记录日志、释放本地工位，**没有报告重试和租约恢复**，所以不能把这种情况误认为已经可靠处理。后续阶段要增加 Report 重试、Attempt 租约过期和恢复扫描。

这也是为什么“任务失败”和“上报失败”必须是两个错误维度：

| 维度 | 说明 | 当前 Report 表达 |
|---|---|---|
| 执行结果 | 任务代码本身成功、失败或超时 | `SUCCESS` / `FAILED` / `TIMEOUT` |
| 传输结果 | Server 是否收到并接受这份结果 | `client.Report` 返回的 Go `error` |

不要因为 Report HTTP 失败就把任务重新执行一次。任务可能已经执行过，直接重跑会造成重复副作用；先把“报告可靠投递”和“任务重试策略”分开设计。

## 八、手工验收顺序

不需要新增自动化测试，按下面顺序手测：

1. `gofmt -w cmd/worker/main.go internal/workerclient/runner.go internal/workerclient/execute.go internal/executor/builtin.go internal/service/task_service.go`。
2. `go build ./...`。
3. 启动已有 Server 和 MySQL，再启动 `cmd/worker`，确认注册成功和心跳持续。
4. 创建一个 BUILTIN echo 任务并手动运行，确认 Worker 领取、执行、SUCCESS 上报，Server 的 Worker `current_running` 回到 0。
5. 创建一个 BUILTIN fail 任务，例如：

```json
{
  "action": "fail",
  "message": "演示一次可预期失败"
}
```

确认 Attempt 为 FAILED，错误码为 `EXECUTION_FAILED`，并且 Worker 槽位释放。

6. 创建两个或三个 sleep 任务，Worker 使用 `-concurrency 2`，观察同时运行数不超过 2；第三个任务应等前面任务释放槽位。
7. 任务运行中按 Ctrl+C，确认 Worker 不再开始新的 Acquire，已有任务继续收尾并上报，最后退出；如果取消恰逢正在进行的 Acquire 成功返回，仍需负责这一个已经领取的任务。

如果某一步失败，先记录具体状态：Worker 日志、HTTP 错误、Attempt 状态、Worker `current_running`，不要先修改多个模块。

## 九、本节结束标准和后续

本节完成意味着：

- Worker 入口可执行。
- Acquire 和本地固定并发代码能编译。
- echo、fail、sleep 三种 Builtin 行为在代码语义上闭环。

仍未完成的可靠性包括：Attempt 租约续期、报告重试、断线恢复、失败重试策略和内部接口认证。下一节根据你提供的手工结果定位问题，并继续实现 Attempt 心跳/租约续期；没有真实运行记录的部分会继续标注未验收，不把手测或自动化测试作为每轮学习的强制门槛。
