# Runner 第一小步：注册、心跳和停止

本轮只修改 Markdown，以下代码由用户手工编写。这里提供完整文件，不启动领取任务或并发执行，不要求新增测试。

## 先检查上一步：修正报告中的实例 ID

你已经完成 `execute.go`，整体执行流程与指导一致，本轮 `go build ./...` 通过。但是这行需要先手动修正：

```go
InstanceID: item.AttemptID,
```

应该是：

```go
InstanceID: item.InstanceID,
```

假设 Server 分配的任务是：

```text
instance_id = 501
attempt_id  = 801
```

正确的报告是：

```http
POST /internal/v1/workers/attempts/801/report
```

```json
{
  "worker_id": "worker-demo-01",
  "instance_id": 501,
  "lease_token": "server-issued-token",
  "status": "SUCCESS",
  "result": {"message":"hello"}
}
```

路径定位 Attempt 801，请求体声明它属于 Instance 501。Server 会同时检查 Attempt 与 Instance 的关联，不会因为你传了 801 就替你纠正请求体。错误映射通常会造成报告被拒绝；若某些 ID 恰巧相同，还可能在早期手测中掩盖问题。

这不是类型错误：InstanceID 和 AttemptID 都是 uint64，所以编译器能通过。业务字段来源必须由我们检查。

同时在 `buildReport` 的开头、创建 report 之前，加上：

```go
if executeErr == nil && result == nil {
    executeErr = fmt.Errorf("执行器未返回执行结果")
}
```

已有 imports 包含 fmt，不需要新增包。这让 `Execute` 意外返回 `nil, nil` 时生成 FAILED 报告，而不是在读取 `result.Summary` 时 panic。

## 这一节在做什么：让 Worker 能持续活着

之前所有函数都是“有人调用我，我才工作”。`Client.Register` 不会自动注册，`Client.Heartbeat` 不会自动定时运行，`runOne` 也不会自己找到任务。

Runner 把它们安排起来。本节先只接启动注册和定时心跳：

```text
未来 cmd/worker/main.go
  → NewClient：准备 HTTP 通信对象
  → NewRunner：保存 Worker 的登记信息和 Client
  → Runner.Run(ctx)：开始运行
       → Register：注册一次
       → 每 5 秒 Heartbeat：保持在线
       → ctx 取消：停止循环并返回
```

“创建对象”与“开始运行”是两件不同的事。NewRunner 不会发网络请求，它只检查配置并保存依赖；Run 才产生网络行为。

本节没有 cmd/worker 入口，不能单靠 registry.go 或 runner.go 自动启动 Worker。下一步接领取和独立入口后才实际运行和手测。

## 用时间轴理解为什么要有循环

以 Server 默认 30 秒心跳超时为例：

```text
0 秒   Register → Server 记为 ONLINE，并记录心跳时间
5 秒   Heartbeat → Server 更新 last_heartbeat_at
10 秒  Heartbeat → 再更新心跳时间
15 秒  Heartbeat → 再更新心跳时间
...
按下 Ctrl+C → 未来 main 取消 ctx → Runner 停止循环
停止后超过配置的心跳时限 → Monitor 后续扫描把 Worker 标记 OFFLINE
```

注意：退出不会立即写 OFFLINE，因为当前没有主动离线 API。实际标记时刻还受到 Monitor 扫描间隔影响，不是最后心跳后正好第 30 秒。

若不写持续循环，注册一次后函数返回、进程退出，Server 仍会短暂显示 ONLINE，随后判为离线。注册只是“到岗”，心跳才表示“仍然在岗”。

Worker 心跳表示进程在线，不表示每个 Attempt 都正常执行。Attempt 续租属于之后的可靠性部分；不能用 Worker 心跳代替任务租约心跳。

## 本节用到的两个 Go 知识点

### time.Ticker

`time.NewTicker(5 * time.Second)` 创建定时事件源，它的 `C` 是一个 channel。时间到时，可以从这个 channel 收到事件。

它不会替你调用 Heartbeat，也不是自动创建“执行心跳业务”的 goroutine。你在循环里接收事件，然后自己调用方法。

我们用 `defer ticker.Stop()` 在 Run 退出时释放这个定时器。这里的 Stop 不会关闭 ticker.C，因此不能指望读取 channel 自动结束；循环退出由 ctx.Done 决定。

### select + ctx.Done

`ctx.Done()` 是取消时可以接收到信号的 channel。select 等待多个事件中的一个：定时到了就发心跳，取消了就退出。

```go
select {
case <-ctx.Done():
    return nil
case <-ticker.C:
    // 发一次心跳
}
```

阻塞等待不等于浪费 CPU 忙转。没有事件时，这个 goroutine 等待，不会不停执行空循环。

## 新建 internal/workerclient/runner.go

完整第一版如下。沿用项目已有的 zap 日志，不另引入日志框架。

```go
package workerclient

import (
    "context"
    "fmt"
    "time"

    "Flowcron/internal/model"

    "go.uber.org/zap"
)

type Runner struct {
    client         *Client
    registration   RegisterRequest
    heartbeatEvery time.Duration
    logger         *zap.Logger
}

func NewRunner(
    client *Client,
    registration RegisterRequest,
    logger *zap.Logger,
) (*Runner, error) {
    if client == nil || logger == nil {
        return nil, fmt.Errorf("Runner 的 Client 和 Logger 不能为空")
    }
    if registration.WorkerID == "" || registration.MaxConcurrency < 1 {
        return nil, fmt.Errorf("Worker ID 不能为空，并发数必须大于 0")
    }
    return &Runner{
        client:         client,
        registration:   registration,
        heartbeatEvery: 5 * time.Second,
        logger:         logger,
    }, nil
}

func (r *Runner) Run(ctx context.Context) error {
    registerCtx, cancelRegister := context.WithTimeout(ctx, 5*time.Second)
    info, err := r.client.Register(registerCtx, r.registration)
    cancelRegister()
    if err != nil {
        if ctx.Err() != nil {
            return nil
        }
        return fmt.Errorf("Worker 启动注册失败: %w", err)
    }
    if info.WorkerID != r.registration.WorkerID ||
        info.MaxConcurrency != r.registration.MaxConcurrency ||
        info.Status != model.WorkerStatusOnline {
        return fmt.Errorf("Worker 注册响应与本地配置或在线状态不一致")
    }

    r.logger.Info("worker registered",
        zap.String("worker_id", info.WorkerID),
        zap.Int("max_concurrency", info.MaxConcurrency),
    )

    ticker := time.NewTicker(r.heartbeatEvery)
    defer ticker.Stop()

    for {
        select {
        case <-ctx.Done():
            r.logger.Info("worker stopped",
                zap.String("worker_id", r.registration.WorkerID))
            return nil

        case <-ticker.C:
            // select 在多个分支同时就绪时不保证取消优先，再确认一次。
            if ctx.Err() != nil {
                return nil
            }
            heartbeatCtx, cancelHeartbeat := context.WithTimeout(ctx, 3*time.Second)
            current, err := r.client.Heartbeat(heartbeatCtx, r.registration.WorkerID)
            cancelHeartbeat()
            if err != nil {
                if ctx.Err() != nil {
                    return nil
                }
                r.logger.Warn("worker heartbeat failed",
                    zap.String("worker_id", r.registration.WorkerID),
                    zap.Error(err),
                )
                continue
            }
            if current.WorkerID != r.registration.WorkerID ||
                (current.Status != model.WorkerStatusOnline &&
                    current.Status != model.WorkerStatusDraining) {
                return fmt.Errorf("Worker 心跳响应的身份或状态无效")
            }
        }
    }
}
```

## 为什么代码这样安排

### registration 为什么存在 Runner 中

它保存“这个 Worker 是谁，以及启动时怎么登记”。Server 地址和 JSON/HTTP 细节由 Client 管理；Runner 不重复保存地址或拼 URL。

调用方应在运行期间把注册配置视为只读。结构体中的 Labels map 和 SupportedTaskTypes slice 是共享底层数据的类型；按值传结构体不代表深拷贝。当前入口会在启动时构造好它们，运行期间不修改；不在这一节引入动态配置。

NewRunner 这里只做最低限度校验，其余注册字段仍由 Server 的 Register Service 校验。下一步写 main 时会给出完整登记信息，并只声明当前真正可执行的 BUILTIN。

### 为什么 Register 在 for 外面

它是启动动作，不是周期动作。Register 失败则返回错误，不进入工作循环；不能把“没有成功注册”的 Worker 当作健康 Worker 来领取任务。

也不应该每次 ticker 事件都 Register。反复注册会触碰能力声明和启动时间等登记语义；心跳已经有自己的轻量接口。

### 为什么每次请求后立即 cancel

请求完成后取消本次 Context，释放计时器等资源。在长期循环里，不要每次迭代都 defer cancel，把大量清理延后到整个 Run 返回时才执行。

Cancel 本次 heartbeatCtx 不会取消父 ctx，也不会让下一次心跳失败。

### 为什么心跳失败后 continue

一次网络抖动不必立刻退出 Worker。这一版记录错误，等下一次 ticker 再发起新的请求，没有紧密的无限重试循环。

但这里有明确限制：心跳连续失败时 Server 可能标记 OFFLINE，且当前 OFFLINE 不会被 Heartbeat 自动恢复。此时继续重发心跳不能让它重新 ONLINE，需要后续设计辨识错误和受控重新注册。不要为了恢复在线就无条件重新注册，因为进程运行计数和旧 Attempt 所有权也必须解释清楚。

这一版不领取任何任务；接入领取前必须加入“身份/状态异常时不再取新任务”的保护，并让心跳与长任务执行并行，否则同步执行长任务会阻塞心跳。

### 为什么没有 goroutine

本节只有注册和心跳，一个循环就够用。将来同时领取和执行任务时，才拆开相应活动。先观察真正需要并发的地方，而不是为每个方法都启动 goroutine。

### ctx 取消就退出，和任务优雅停止冲突吗

本节没有正在执行的任务，所以可以直接退出。以后接任务时，需要区分“停止领取”与“取消执行”，让关闭信号先停领取，再给已领取任务有限的收尾时间，同时保持心跳。

不能简单把被 Ctrl+C 立即取消的同一个 ctx 传给所有执行和报告操作，再声称能够等待任务完成。任务 Context 和 drain 生命周期会在并发循环一节明确设计。

### 为什么心跳固定 5 秒

先对应现有 Server 默认 30 秒超时，留出多次网络抖动的余量。若实际 `heartbeat_timeout_seconds` 已改小，就不能不检查时限地使用这份默认值。后续把 Worker 配置独立出来再参数化，当前不修改 Server 配置。

## 本节手工顺序

1. 修正 execute.go 中 InstanceID 的来源。
2. 在 buildReport 开头添加 nil Result 保护。
3. 创建 runner.go，输入完整注册/心跳版 Runner。
4. `gofmt -w internal/workerclient/execute.go internal/workerclient/runner.go`。
5. `go build ./...`。

本轮不修改 Server main，不写测试，也不把注册/心跳版 Runner 误记成完整执行闭环。下一轮检查你的代码后，再把领取、runOne、并发容量和独立 Worker 入口接起来。

## 仍需补的单任务边界

在真正接入执行前，还要补上异常 TimeoutSeconds 校验、成功结果的合法 JSON/64 KiB 校验、摘要/错误信息的 4096 字节限制，以及任务超时和进程取消的区分。目前 Server 已有对应输出大小限制，Worker 输出过大可能导致报告被拒绝；不能靠循环领取掩盖这些问题。

这些是之后的接入检查，不是当前已经实现的能力。上报失败、领取响应丢失和 Worker 宕机仍可能使 Attempt 卡在 RUNNING，需要后续租约回收与恢复策略。
