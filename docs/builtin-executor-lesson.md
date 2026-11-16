# 第一个执行器：Builtin echo 与 sleep

日期：2026-10-12。本文供你手工编写 Go 代码，导师只修改 Markdown。

## 先理解概念和完整流程

目前 API 能把 PENDING 实例分配给 Worker：创建 Attempt、实例进入 RUNNING、Worker 运行数加一。但这些只是分配事实，尚未执行 Payload。

接下来完整的业务流程是：

```text
Worker 领取 → 根据 task_type 选择 Executor
→ 创建带任务超时的 Context → 执行 Payload
→ 上报结果 → 服务端校验归属、凭证和状态
→ 事务更新 Attempt/Instance 并释放 Worker 槽位
```

本节只实现 Executor，先用不依赖外部服务的 echo/sleep 掌握接口和取消机制。下一步做结果上报事务，再连接 Worker 进程，避免启动轮询后只会占用容量却无法释放。

Executor 负责输入、执行、输出；Worker Runner 负责领取、选择执行器、超时和上报；Server 负责数据库状态。Executor 不更新 MySQL、不处理 lease_token、不增减 current_running。

echo 返回 message；sleep 等待指定秒数后返回，如果 Context 取消或超时则提前退出。

## 第一步：补领取时间的一处遗漏

你已经完成上一节主要修正。仍有一个时间问题：Service 提前计算 now/cutoff，然后可能等待 Worker 行锁。虽然比较语句在锁后执行，时间却仍然是锁前的。

例如：超时 30 秒，12:00:00 请求领取，最近心跳 11:59:45。本来新鲜，但等待锁 20 秒后才查到 Worker，此时心跳已过期，使用旧 cutoff 会错误放行。

为减少当前改动，保留现有 Acquire 签名，从两个时间参数还原超时长度，锁后重新取时间。以后可整理参数并注入时钟。

在 `internal/repository/work_repository.go` 的 Acquire 开头，`now = now.UTC()` 后添加：

```go
heartbeatTimeout := now.Sub(heartbeatCutoff)
if heartbeatTimeout <= 0 {
    return nil, fmt.Errorf("Worker 心跳超时配置必须大于 0")
}
```

锁 Worker 查询成功、两个查询错误分支之后，替换原来的心跳比较：

```go
// 已获得 Worker 行锁，按此刻时间检查心跳。
now = time.Now().UTC()
if worker.LastHeartbeatAt.Before(now.Add(-heartbeatTimeout)) {
    return ErrWorkerUnavailable
}
```

后续 Attempt、实例、Worker 更新仍用这个 now，不要每个字段分别取时间。这里检查的是拿到 Worker 锁时的新鲜度；后续还会完善请求/事务超时，限制异常长事务。

实例查询中的 `err == gorm.ErrRecordNotFound` 也建议统一为 `errors.Is(err, gorm.ErrRecordNotFound)`。

上一份手测清单已纠正：过期 Worker 返回业务错误，容量满和无任务才返回成功空列表。

## 第二步：建立接口

由你创建 `internal/executor/executor.go`：

```go
package executor

import (
    "context"
    "encoding/json"
)

type Input struct {
    Payload json.RawMessage
}

type Result struct {
    Summary string
    Output  json.RawMessage
}

type Executor interface {
    Execute(ctx context.Context, input Input) (*Result, error)
}
```

Go 接口描述行为：只要方法签名匹配，就实现了接口，不需要 implements。后续 HTTPExecutor 也使用同一个 Execute 方法，Runner 因而不需要了解每种任务的执行细节。

Input 暂时只放 Payload。Result.Summary 将来写入实例 ResultSummary，Output 将来写入 Attempt.Result。执行失败走 error，不要伪装成成功结果。

Context 由调用方传入。Worker 停止和任务超时都会通知执行器，但 Go 不强制杀死 goroutine；执行器必须主动观察取消。

## 第三步：实现 Builtin

由你创建 `internal/executor/builtin.go`。整体顺序：检查取消 → 解析 JSON → 校验 action 参数 → 执行 → 编码结果。

```go
package executor

import (
    "context"
    "encoding/json"
    "fmt"
    "strings"
    "time"
)

type BuiltinExecutor struct{}

var _ Executor = (*BuiltinExecutor)(nil)

type builtinPayload struct {
    Action  string `json:"action"`
    Message string `json:"message"`
    Seconds int    `json:"seconds"`
}

func (e *BuiltinExecutor) Execute(
    ctx context.Context,
    input Input,
) (*Result, error) {
    if err := ctx.Err(); err != nil {
        return nil, err
    }
    var payload builtinPayload
    if err := json.Unmarshal(input.Payload, &payload); err != nil {
        return nil, fmt.Errorf("解析 Builtin Payload 失败: %w", err)
    }

    switch payload.Action {
    case "echo":
        if strings.TrimSpace(payload.Message) == "" {
            return nil, fmt.Errorf("echo message 不能为空")
        }
        output, err := json.Marshal(map[string]string{
            "message": payload.Message,
        })
        if err != nil {
            return nil, fmt.Errorf("编码 echo 结果失败: %w", err)
        }
        if err := ctx.Err(); err != nil {
            return nil, err
        }
        return &Result{Summary: "echo 执行成功", Output: output}, nil

    case "sleep":
        if payload.Seconds < 1 || payload.Seconds > 300 {
            return nil, fmt.Errorf("sleep seconds 必须在 1 到 300 之间")
        }
        timer := time.NewTimer(time.Duration(payload.Seconds) * time.Second)
        defer timer.Stop()
        select {
        case <-ctx.Done():
            return nil, ctx.Err()
        case <-timer.C:
        }
        if err := ctx.Err(); err != nil {
            return nil, err
        }
        output, err := json.Marshal(map[string]int{
            "slept_seconds": payload.Seconds,
        })
        if err != nil {
            return nil, fmt.Errorf("编码 sleep 结果失败: %w", err)
        }
        return &Result{Summary: "sleep 执行成功", Output: output}, nil

    default:
        return nil, fmt.Errorf("不支持的 Builtin action: %q", payload.Action)
    }
}
```

`var _ Executor = (*BuiltinExecutor)(nil)` 让编译器确认方法签名匹配，不会创建对象或执行任务。

Service 已经校验，为什么这里还校验？创建时防止保存非法任务；执行时保护历史快照、人工改库或协议变化带来的不合法输入。当前规则与已有 Service 一致，不新增 action。

为什么不用 time.Sleep？它不能响应 Context。Timer 配合 select 可以同时等待“时间到”和“取消”，defer Stop 在提前退出时释放资源。

多个 select 分支同时就绪时，不保证先选取消，所以计时结束后再检查 ctx.Err()。这也不是绝对的取消优先：取消仍可能发生在最后一次检查之后，最终状态需要 Runner 与上报协议协调。

## 第四步：理解调用方设置超时

下面是未来 Runner 的调用片段，仅解释用法，本轮不放进 Server main：

```go
taskCtx, cancel := context.WithTimeout(
    workerCtx,
    time.Duration(item.TimeoutSeconds)*time.Second,
)
defer cancel()

result, err := (&executor.BuiltinExecutor{}).Execute(
    taskCtx,
    executor.Input{Payload: item.Payload},
)
```

workerCtx 是进程生命周期，taskCtx 是某个任务生命周期。父 Context 取消会取消子 Context；单个任务超时不会取消整个 Worker。

cancel 及时释放超时资源。以后任务循环中应放在单任务函数里，避免 defer 堆积到整个 Worker 退出。

调用方用 errors.Is(err, context.DeadlineExceeded) 识别超时，用 errors.Is(err, context.Canceled) 识别取消。但 Worker 停止不等于用户取消任务，具体上报策略后续明确。

## 本轮完成标准

先修领取时间，再创建两个 executor 文件。之后手动运行：

```powershell
gofmt -w internal/repository/work_repository.go internal/executor/executor.go internal/executor/builtin.go
go test ./...
go vet ./...
```

不要求写单元测试或临时测试入口。执行器尚未接入运行链路；下一轮检查后，先做结果上报事务，再接 Worker 并统一手测 echo/sleep。

当前领取后 current_running 不会自动减少。不要单独把它改成 0，也不要随意把 RUNNING 实例改回 PENDING，那会破坏三者一致性。下一节通过完成事务正常释放槽位。
