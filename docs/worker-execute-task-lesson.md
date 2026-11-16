# 单个任务：从 AcquireItem 到 ReportRequest

本轮只修改 Markdown，代码由用户手工编写。不要求写测试；本节代码在下一步接 Runner 前先接受编译检查。

## 本轮整体在 Worker 流程中的位置

前置部分已经有：

- Client 可以把 Acquire HTTP 响应解析为 `AcquireItem`。
- Executor 注册表可以按 `model.TaskType` 找到 `executor.Executor`。
- `Executor.Execute` 接收 Payload 和任务 Context，返回 `Result` 或 error。
- Client 提供统一 Report HTTP 方法。

缺少中间的“单任务处理”这一层。它负责把前后两端接起来：

```text
AcquireItem
  → 建立任务超时 Context
  → 按 TaskType 查注册表
  → 执行器运行 Payload
  → 把 Result/error 转成 ReportRequest
  → 用独立的报告 Context 调 Client.Report
```

这层可以先实现为一个普通函数 `runOne`，不启动 goroutine、不轮询、不管理并发池。这样一次只理解一项任务的生命周期。

## 先厘清三个结果：执行结果、报告请求、报告发送

它们不是同一件事：

1. 执行结果：Executor 返回 `result, err`。
2. 报告请求：Worker 把执行结果映射成 `ReportRequest`。
3. 报告发送：Client 调 HTTP，Server 验证租约并持久化。

例如 echo 成功：

```text
Executor.Execute → Result{Summary: "...", Output: {"message":"hello"}}, nil
→ ReportRequest{status: SUCCESS, result: {"message":"hello"}}
→ Client.Report HTTP 请求
```

例如 sleep 超时：

```text
Executor.Execute → nil, context.DeadlineExceeded
→ ReportRequest{status: TIMEOUT, error_code: TASK_TIMEOUT}
→ Client.Report HTTP 请求
```

如果最后 HTTP 请求失败，任务仍然是“执行超时，但没有成功送达报告”。不要把“报告失败”误记成“执行失败”。目前服务端的 Report 幂等允许后续重试同一份报告，但 Runner 的可靠重试策略留待之后实现。

## ReportRequest 字段从哪来

AcquireItem 给出了 Server 之前创建的事实：

```go
item.AttemptID
item.InstanceID
item.LeaseToken
```

Worker 启动配置给出：

```go
workerID
```

执行器给出：

```go
result.Summary
result.Output
```

当前函数根据执行结果决定：

```text
成功：status=SUCCESS，填 Summary 和 Result
失败：status=FAILED，填 EXECUTION_FAILED 和错误信息
超时：status=TIMEOUT，填 TASK_TIMEOUT 和错误信息
```

公共的 Worker/Instance/Lease 字段无论成功还是失败都必须填写。否则 Server 无法知道由谁为哪个 Attempt 报告，也不能校验 token。

## 新建 internal/workerclient/execute.go

在 `workerclient` 包中加入以下 imports 和函数。它只依赖已有接口，不创建 Runner 类型：

```go
package workerclient

import (
    "context"
    "errors"
    "fmt"
    "time"

    "Flowcron/internal/executor"
    "Flowcron/internal/model"
)

func buildReport(
    workerID string,
    item AcquireItem,
    result *executor.Result,
    executeErr error,
) ReportRequest {
    if executeErr == nil && result == nil {
        executeErr = fmt.Errorf("执行器未返回执行结果")
    }
    report := ReportRequest{
        WorkerID:   workerID,
        InstanceID: item.InstanceID,
        LeaseToken: item.LeaseToken,
    }

    switch {
    case executeErr == nil:
        report.Status = model.TaskAttemptStatusSuccess
        report.Summary = result.Summary
        report.Result = result.Output

    case errors.Is(executeErr, context.DeadlineExceeded):
        report.Status = model.TaskAttemptStatusTimeout
        report.ErrorCode = "TASK_TIMEOUT"
        report.ErrorMessage = executeErr.Error()

    default:
        report.Status = model.TaskAttemptStatusFailed
        report.ErrorCode = "EXECUTION_FAILED"
        report.ErrorMessage = executeErr.Error()
    }

    return report
}

func runOne(
    processCtx context.Context,
    client *Client,
    registry *executor.Registry,
    workerID string,
    item AcquireItem,
) error {
    selected, ok := registry.Get(item.TaskType)
    if !ok {
        // 任务已经被 Server 领取，不能静默丢弃；必须报告成可解释的失败。
        report := buildReport(workerID, item, nil,
            fmt.Errorf("不支持的任务类型: %s", item.TaskType))
        report.ErrorCode = "UNSUPPORTED_TASK_TYPE"

        reportCtx, cancel := context.WithTimeout(processCtx, 5*time.Second)
        defer cancel()
        return client.Report(reportCtx, report, item.AttemptID)
    }

    taskCtx, cancelTask := context.WithTimeout(
        processCtx,
        time.Duration(item.TimeoutSeconds)*time.Second,
    )
    result, executeErr := selected.Execute(
        taskCtx,
        executor.Input{Payload: item.Payload},
    )
    cancelTask()

    report := buildReport(workerID, item, result, executeErr)

    // 不能沿用 taskCtx：任务一旦超时，这个 Context 已经取消，
    // 用它发送 TIMEOUT 报告会在发请求之前就失败。
    reportCtx, cancelReport := context.WithTimeout(processCtx, 5*time.Second)
    defer cancelReport()

    return client.Report(reportCtx, report, item.AttemptID)
}
```

## 逐段解释

### 为什么 `buildReport` 单独存在

执行函数不应该边执行边拼一堆 JSON 字段。把转换集中到 `buildReport`，成功/失败/超时三条路径都共用公共字段，减少漏掉 lease token 等关键字段的机会。

它不是 HTTP 请求，只是创建一个 Go 结构体。只有 `client.Report` 才会把结构体 Marshal 并发给 Server。

### 为什么 `errors.Is` 判断 DeadlineExceeded

不能把所有 error 都判成 TIMEOUT。Payload 格式错、action 不支持、缺少 echo message 都是 FAILED。

`context.DeadlineExceeded` 表示任务 Context 的截止时间到达，所以在这份简化实现中归到 TIMEOUT。其他错误归到 FAILED。

本轮先使用清晰规则。进程主动停止造成 `context.Canceled` 应如何上报，需要结合稍后的优雅停止和任务取消语义再设计；不能不加区分地把它也叫 TIMEOUT。

### 为什么不支持类型也要上报

Server 已经把 Attempt 变为 RUNNING 并占用了 Worker 槽位。若 Worker 遇到不认识的 TaskType 直接 return，Server 永远不知道它没执行，槽位可能一直占着。

因此“不支持”也是执行链上的终态错误，要变为 FAILED 报告。这个状态最终还依赖 Server 对应的幂等、租约和过期回收能力；目前只有有限的报告幂等，不能误认为完整恢复已完成。

### 为什么有两种 Context

- `taskCtx`：限制 Executor 的执行时间，期限来自 `item.TimeoutSeconds`。
- `reportCtx`：给 HTTP 报告单独 5 秒钟，不受任务超时取消影响。

两者从 `processCtx` 派生。进程停止时都能取消；只有 taskCtx 自己到期时，不会连带取消 reportCtx。

上面的函数假设 `TimeoutSeconds` 是正数。Server 的任务创建校验目前限制 1 到 3600 秒；Worker 仍应在更完整的 Runner 中对异常 Acquire 响应做防御校验，避免 0 或负数被 `WithTimeout` 立即超时。

### 为什么检查 result 是否为 nil

目前 BuiltinExecutor 的契约是：成功返回非 nil Result，失败返回 error。但接口签名在 Go 类型层面并没有强制这个约束。

`buildReport` 开头检查“nil error + nil result”并转换成 FAILED，避免解引用 nil。当前 BuiltinExecutor 的成功分支会返回非 nil Result，但接口没有在类型层面保证这一点；集中保护能让之后新增执行器时不至于直接 panic。

## 手工实现顺序

1. 新建 `internal/workerclient/execute.go`，先写 `buildReport`。
2. 给它手动代入三种例子，读懂 status 和分支字段如何对应；不必新增测试。
3. 再写 `runOne`，从注册表取 Executor，创建 taskCtx，执行后用 reportCtx 上报。
4. `gofmt -w internal/workerclient/execute.go`。
5. `go build ./...` 检查类型和包依赖。

本节不启动轮询，不创建 goroutine，也不改 main。下一步才把 runOne 放进 Worker 的启动/领取生命周期中。
