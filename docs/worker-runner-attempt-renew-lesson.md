# Runner 接入 Attempt 续租：让长任务真正保持在线

本节把上一节的“一次续租请求”接入任务执行过程。

真实场景：Worker 领取 `sleep 60`，Server 租约 15 秒，Worker 每 5 秒续租一次。任务执行结束后，续租必须停止，然后再发送最终 Report。

## 一、先明确三个不同的 ticker

当前 Runner 里已经有两个 ticker：

| ticker | 作用 | 影响对象 |
|---|---|---|
| `heartbeatTicker` | 证明 Worker 进程还活着 | Worker 记录 |
| `acquireTicker` | 定时尝试领取新任务 | 待执行 Instance |
| 本节的 `leaseTicker` | 证明某个具体任务仍由本 Worker 执行 | 某个 TaskAttempt |

第三个 ticker 必须属于单个任务 goroutine。假设并发数是 2，A 和 B 同时执行两个任务，那么必须有两条独立的 Attempt 续租链路：A 的 token 不能给 B 使用。

## 二、先把 Client 方法改成“一次请求”

你现在的 `RenewAttempt` 在方法内部创建了 5 秒 ticker，并且请求路径写成了 `/report`。这两个问题要先修正。

Client 方法应该只发送一次 HTTP 请求，建议形状如下：

```go
func (c *Client) RenewAttempt(
    ctx context.Context,
    attemptID uint64,
    input *RenewAttemptRequest,
) (*RenewAttemptResponse, error) {
    if attemptID == 0 {
        return nil, fmt.Errorf("Attempt ID 必须大于 0")
    }
    if input == nil {
        return nil, fmt.Errorf("续租请求不能为空")
    }

    var output RenewAttemptResponse
    err := c.doJSON(
        ctx,
        http.MethodPost,
        "/internal/v1/workers/attempts/"+
            strconv.FormatUint(attemptID, 10)+"/heartbeat",
        input,
        &output,
    )
    if err != nil {
        return nil, err
    }
    return &output, nil
}
```

为什么 ticker 不应该放在 Client？因为 Client 不知道任务什么时候结束。它如果自己启动 ticker，就会把“什么时候续租”的业务生命周期藏起来，任务完成后也难以准确停止。Runner 才知道任务开始和结束，所以定时器应该由 Runner 管理。

## 三、Runner 中每个任务的生命周期

当前 `runner.go` 中领取成功后启动了：

```go
go func(item AcquireItem) {
    defer running.Done()
    defer func() { <-slots }()
    runOne(...)
}(item)
```

本节的目标是让 `runOne` 内部变成：

```text
创建任务超时 Context
→ 创建 leaseTicker
→ 启动续租 goroutine
→ 执行真正的 Executor
→ 停止 leaseTicker，等待续租 goroutine 退出
→ 生成最终 Report
```

续租 goroutine 每次使用同一个 `AttemptID`、`InstanceID`、`LeaseToken`。这三个值来自同一次 Acquire，不能重新生成，也不能只传 WorkerID。

## 四、建议先实现的最小版本

文件：`internal/workerclient/execute.go`

在 `runOne` 中，创建 `taskCtx` 后启动 ticker。伪代码结构如下：

```go
taskCtx, cancelTask := context.WithTimeout(
    processCtx,
    time.Duration(item.TimeoutSeconds)*time.Second,
)
defer cancelTask()

leaseTicker := time.NewTicker(5 * time.Second)
defer leaseTicker.Stop()

leaseDone := make(chan struct{})
go func() {
    defer close(leaseDone)

    for {
        select {
        case <-taskCtx.Done():
            return
        case <-leaseTicker.C:
            renewCtx, cancel := context.WithTimeout(taskCtx, 3*time.Second)
            _, err := client.RenewAttempt(
                renewCtx,
                item.AttemptID,
                &RenewAttemptRequest{
                    WorkerID:   workerID,
                    InstanceID: item.InstanceID,
                    LeaseToken: item.LeaseToken,
                },
            )
            cancel()
            if err != nil {
                // 先记录错误，让当前任务完成；后续加入 Reaper 后再完善失租约处理。
                // 这里不要让续租 goroutine 直接 return 后无人观察。
                continue
            }
        }
    }
}()

result, executeErr := selected.Execute(
    taskCtx,
    executor.Input{Payload: item.Payload},
)

cancelTask()
<-leaseDone
```

这里先选择“续租失败记录并继续执行”的最小策略，是为了尽快跑通完整闭环。后面有了 Reaper 后，再决定连续续租失败时是否立刻取消任务；否则一次短暂网络抖动就会把任务提前打断。

## 五、关键的并发知识点：关闭和等待

`cancelTask()` 的作用是通知续租 goroutine：任务已经结束，可以退出。

`<-leaseDone` 的作用是等待续租 goroutine 确实退出，然后再生成最终 Report。这样可以避免下面的竞态：

```text
任务已经完成
主 goroutine 准备 Report
续租 goroutine 同时又发出一次 heartbeat
```

任务结束后继续续租没有意义，甚至可能把已完成 Attempt 的状态更新请求打到 Server。

`defer leaseTicker.Stop()` 只停止 ticker 的时间事件，不会自动杀掉 goroutine；所以仍然需要 `taskCtx` 和 `leaseDone`。

## 六、为什么不能共用 Runner 的 heartbeatTicker

Runner 的 `heartbeatTicker` 只有一条，而且它服务于整个 Worker。它不知道当前有几个任务，也不知道每个任务的 AttemptID 和 LeaseToken。

如果用它给所有任务续租，就会出现：

```text
Worker heartbeat 到点
→ 遍历所有任务
→ 给每个任务续租
```

这会把 Worker 生命周期和任务生命周期强行耦合，任务增多后还要维护共享任务表和锁。现在项目为了快速完成，采用“每个任务一个小 ticker”，结构最清楚；将来任务数量很大时再考虑集中式 lease manager。

## 七、本节先不要做的事情

暂时不要在续租失败时直接调用 Report，也不要在续租 goroutine 中修改 Attempt 状态。续租失败只是 Server 拒绝或网络失败，最终状态仍由执行结果、Report 和后续 Reaper 协同决定。

## 八、完成标准

完成后执行：

```powershell
gofmt -w internal/workerclient/client.go internal/workerclient/execute.go
go build ./...
```

手工运行时观察：

```text
Acquire 成功
任务开始
每 5 秒出现一次续租请求
任务结束
续租请求停止
最后发送一次 Report
```

下一步再做租约过期扫描和 Worker 崩溃恢复：没有续租的 RUNNING Attempt 才允许被 Reaper 接管。
