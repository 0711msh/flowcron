# 在 runOne 中接入租约 ticker：一个任务一条续租链路

是的，你下一步就应该在 `runOne` 中使用 ticker 控制定时续租。

但要记住一句话：

> `Client.RenewAttempt` 只负责续租一次；`runOne` 负责决定什么时候续租、什么时候停止。

## 一、真实任务时间线

假设 Server 端租约为 15 秒，Worker 每 5 秒续租：

```text
10:00:00  runOne 开始执行 sleep 60
10:00:00  启动 leaseTicker
10:00:05  RenewAttempt(42) 第一次
10:00:10  RenewAttempt(42) 第二次
10:00:15  原始租约时间到了，但第二次续租已把截止时间推后
10:00:20  RenewAttempt(42) 第三次
10:01:00  sleep 完成
10:01:00  停止 ticker，等待续租 goroutine 退出
10:01:00  Report SUCCESS
```

如果任务 2 秒就完成，ticker 还没到第一次触发时间，直接停止即可，不需要续租。续租是长任务的保护措施，不是每个任务必须至少发送一次的固定流程。

## 二、为什么必须在 runOne，而不是 Runner 主循环

Runner 主循环知道 Worker 整体何时心跳、何时 Acquire，但它不直接拥有每个任务的 `AttemptID`、`InstanceID`、`LeaseToken`。

`runOne` 同时拥有：

```text
任务开始时间
任务 Context
AttemptID
InstanceID
LeaseToken
任务最终执行结果
```

所以它最适合绑定 Attempt 的生命周期。并发数为 2 时，两个 `runOne` 会分别有自己的 ticker：

```text
runOne(A, Attempt 42, Token A) → ticker A
runOne(B, Attempt 43, Token B) → ticker B
```

不能让 A、B 共用 token，也不能让一个全局 ticker 不加区分地续租所有任务。

## 三、runOne 的正确顺序

当前顺序大致是：

```text
查找 Executor
→ 创建 taskCtx
→ Execute
→ buildReport
→ Report
```

接入续租后应变成：

```text
查找 Executor
→ 创建 taskCtx
→ 创建 leaseTicker
→ 启动 leaseRenewLoop
→ Execute
→ cancelTask
→ 等待 leaseRenewLoop 退出
→ buildReport
→ Report
```

注意：续租 goroutine 必须在最终 Report 之前退出。否则可能出现任务已经 SUCCESS，但后台 goroutine 又发出一次 heartbeat 的竞态。

## 四、建议的最小实现结构

你可以直接在 `internal/workerclient/execute.go` 的 `runOne` 中实现，也可以额外抽一个私有辅助函数。先用最容易理解的方式：`runOne` 启动一个 goroutine。

### 1. 创建任务 Context

保留现有逻辑，但建议改成带 `defer` 的形式，避免中途返回时忘记取消：

```go
taskCtx, cancelTask := context.WithTimeout(
    processCtx,
    time.Duration(item.TimeoutSeconds)*time.Second,
)
defer cancelTask()
```

### 2. 创建 ticker 和完成信号

```go
leaseTicker := time.NewTicker(5 * time.Second)
defer leaseTicker.Stop()

leaseDone := make(chan struct{})
```

`leaseDone` 不是用来传结果的，它只表示“续租 goroutine 已经退出”。

### 3. 启动续租 goroutine

核心结构：

```go
go func() {
    defer close(leaseDone)

    for {
        select {
        case <-taskCtx.Done():
            return

        case <-leaseTicker.C:
            renewCtx, cancelRenew := context.WithTimeout(
                taskCtx,
                3*time.Second,
            )

            _, err := client.RenewAttempt(
                renewCtx,
                item.AttemptID,
                &RenewAttemptRequest{
                    WorkerID:   workerID,
                    InstanceID: item.InstanceID,
                    LeaseToken: item.LeaseToken,
                },
            )
            cancelRenew()

            if err != nil {
                // 第一版先记录错误，让任务继续执行。
                // 后续 Reaper 会处理最终失去租约的 Attempt。
                continue
            }
        }
    }
}()
```

这里每次续租都创建一个 3 秒请求 Context，防止 Server 卡住导致续租 goroutine 永久阻塞。

## 五、执行完成后必须做的两步

执行器返回后：

```go
result, executeErr := selected.Execute(
    taskCtx,
    executor.Input{Payload: item.Payload},
)

cancelTask()
<-leaseDone
```

顺序不能反过来：

- `cancelTask()`：通知续租 goroutine 停止。
- `<-leaseDone`：等待它真的停止。

只调用 `leaseTicker.Stop()` 不够，因为 Stop 只停止计时事件，不会自动结束 goroutine。

## 六、续租失败第一版怎么处理

本项目当前目标是尽快完成完整闭环，所以第一版采用：

```text
单次续租失败 → 记录日志 → 任务继续执行
```

原因是网络可能只是瞬时抖动。不能因为一次 HTTP 超时，就立即取消一个本来应该成功的任务。

如果连续续租都失败，租约最终会过期；此时最终 Report 可能被 Server 拒绝，之后由 Reaper 判断是否恢复或重试。

后续增强版可以加入连续失败计数，例如连续 3 次失败才取消执行，但这不是现在的第一优先级。

## 七、一个容易忽略的边界：不支持的任务类型

当前 `runOne` 在找不到 Executor 时会直接 Report，不会进入长时间执行。因此这条分支不需要启动 lease ticker。

续租只应该围绕真正的 Executor 执行阶段启动：

```text
找不到 Executor → 直接失败上报
找到 Executor → 启动 ticker → 执行 → 停止 ticker → 上报
```

## 八、完成后怎么手工观察

先不用自动化测试，完成代码后：

```powershell
gofmt -w internal/workerclient/execute.go
go build ./...
```

真实运行一个 `sleep 20` 或 `sleep 60` 任务，观察：

1. Acquire 返回 Attempt ID、Instance ID 和 LeaseToken。
2. 数据库中的 `heartbeat_at` 每隔约 5 秒变化。
3. `lease_expire_at` 持续向后推迟。
4. 任务结束后不再出现新的续租请求。
5. 最后出现一次 Report。

## 九、本节完成标准

只有下面顺序全部成立，才算 runOne 续租接入完成：

```text
Execute 开始
→ 周期 RenewAttempt
→ Execute 返回
→ 停止并等待续租 goroutine
→ Report 最终结果
```

完成后下一节再进入 Reaper。那时我们会修改 Acquire 对已有 Attempt 的处理，并实现租约过期后的恢复事务。
