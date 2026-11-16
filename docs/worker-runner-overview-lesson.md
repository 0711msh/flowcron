# Worker Runner 第一节：先设计执行进程

日期：2026-10-13。本文供你手工编写 Go 代码；导师只修改 Markdown。

## 一、先确认你刚完成的统一上报

当前 HTTP 上报协议已经形成一个清晰的联合请求：

```text
公共字段：worker_id、instance_id、lease_token
status=SUCCESS：summary、result
status=FAILED/TIMEOUT：error_code、error_message
```

Handler 只解析一次 JSON，按 `status` 分派到两个 Service。这样 Worker Runner 只需要维护一个 report URL。

接下来才把 Worker 真正跑起来。Runner 不是一个“在 server main 里起 goroutine”的小函数，而是一个独立进程中的生命周期组件，负责：

```text
启动注册 → 周期心跳 → 轮询 Acquire
→ 把任务放入本地并发池
→ 选择 Executor → 创建任务超时 Context
→ 执行 → 统一 Report
→ 停止领取 → 等待正在运行的任务收尾 → 退出
```

Server 负责事实和状态；Worker 负责本地调度和执行。Worker 不直接写 MySQL。

## 二、为什么先做 Runner 设计，不马上写代码

这里至少有四个并发活动同时存在：

1. 心跳 goroutine：证明 Worker 还活着。
2. 领取循环：不断请求新任务。
3. 执行 goroutine：每个任务独立运行。
4. 停止流程：取消领取，等待执行中的任务释放槽位并上报。

如果没有明确所有权，很容易出现：停止时还在领取、并发数超过服务端容量、Context 取消后无法上报、主进程提前退出导致任务状态卡在 RUNNING。

## 三、推荐的 Runner 结构

新建目录 `internal/workerclient`（它和 Server 里的 `internal/worker` 不同；后者目前是 Worker Monitor）。本阶段只设计结构，下一节再写 HTTP Client。

```go
type Runner struct {
    workerID       string
    serverBaseURL  string
    maxConcurrency int
    acquireEvery   time.Duration
    heartbeatEvery time.Duration
    client         *http.Client
    executors      map[model.TaskType]executor.Executor
}
```

正式实现建议拆成三个依赖接口，便于手工替换和后续测试，但本项目暂时不要求写测试：

```go
type ControlPlane interface {
    Register(ctx context.Context) error
    Heartbeat(ctx context.Context) error
    Acquire(ctx context.Context) ([]AcquireItem, error)
    Report(ctx context.Context, input ReportInput) error
}

type ExecutorRegistry interface {
    Get(taskType model.TaskType) (executor.Executor, bool)
}
```

Runner 不应该在执行函数中自己拼 URL、组 JSON 或判断 HTTP 状态；这些属于 ControlPlane Client。Runner 只做流程编排。

## 四、并发模型：固定池 + 信号量

服务端已经根据 Worker 的 `max_concurrency/current_running` 做了一次容量保护，客户端还需要本地保护：

```text
本地空闲槽位 → Acquire → 任务进入执行 goroutine
本地没有槽位 → 暂停 Acquire
```

最简单的模型是 buffered channel：

```go
slots := make(chan struct{}, maxConcurrency)

// 启动任务前占用槽位
slots <- struct{}{}
go func() {
    defer func() { <-slots }()
    runOneTask(ctx, item)
}()
```

但停止时发送到 `slots` 可能阻塞，所以要结合 Context：

```go
select {
case slots <- struct{}{}:
    // 获得本地执行槽位
case <-ctx.Done():
    return
}
```

服务端一次 Acquire 当前只返回一个 Item；未来批量领取时必须逐个尝试占用本地槽位，不能把一批任务全拿到手后才发现本地没有容量。

## 五、三个 Context 的层次

```text
processCtx：整个 Worker 进程生命周期
  ├── controlCtx：注册/心跳/领取/上报请求生命周期
  └── taskCtx：某一个任务的 timeout_seconds 生命周期
```

任务 Context 必须由 processCtx 派生：

```go
taskCtx, cancel := context.WithTimeout(
    processCtx,
    time.Duration(item.TimeoutSeconds)*time.Second,
)
defer cancel()
```

当进程停止，processCtx 取消，所有 taskCtx 都会取消。单个任务超时只取消该任务，不应停止整个 Worker。

上报有一个常见坑：taskCtx 超时后已经是 `context.DeadlineExceeded`，不能继续使用它发送 HTTP 上报，否则上报请求会立即被取消。执行结束后要使用新的、短超时的 reportCtx：

```go
reportCtx, cancel := context.WithTimeout(
    context.Background(),
    5*time.Second,
)
defer cancel()
```

生产实现还要把进程停止信号传给上报策略；本节先理解“执行 Context”和“控制面请求 Context”不是同一个 Context。

## 六、执行结果如何分派

Runner 得到 `result, err` 后按错误语义转换：

```go
switch {
case err == nil:
    // status SUCCESS，Summary/Output 写入 report
case errors.Is(err, context.DeadlineExceeded):
    // status TIMEOUT，ErrorCode=DEADLINE_EXCEEDED
default:
    // status FAILED，ErrorCode=EXECUTION_FAILED
}
```

不要把所有 error 都算 TIMEOUT。HTTP 连接失败、Payload 校验失败和 Executor 不支持动作都是 FAILED；只有 Context 截止时间导致的错误才是 TIMEOUT。

当前 Builtin Executor 的 `sleep` 会观察 Context，`echo` 也会在编码前后检查取消。HTTP Executor 下一阶段再实现。

## 七、停止顺序必须反过来

优雅停止的正确顺序：

```text
1. 取消领取 Context，停止 Acquire ticker
2. 停止发送新的任务
3. 保留心跳一小段时间，或明确进入 DRAINING
4. 等待执行 goroutine 完成/超时并上报
5. 最后发送进程退出前的状态或停止心跳
```

如果先取消所有 Context，正在执行的任务会被当作失败/取消；如果先关闭 HTTP Client，结果又无法上报。停止策略要明确“等待多久”，不能无限等待：通常由任务 timeout 和 shutdown grace period 共同限制。

本项目当前 Server 只有 ONLINE/DRAINING/OFFLINE，没有 Worker 客户端主动切换 DRAINING 的接口。Runner 第一版可以先停止 Acquire，再等待已有任务；下一节增加 Client，并讨论是否新增 drain API。

## 八、Runner 与 Server 容量的关系

`maxConcurrency` 有两个来源：

- Worker 注册时告诉 Server 的 `max_concurrency`，服务端作为最终容量账本。
- Runner 本地配置的并发数，客户端作为自我保护。

二者必须相等或本地更小。若本地更大，Server 仍会拒绝多余领取，但 Runner 可能制造无效请求；若本地更小，容量利用率下降但正确性不受影响。注册响应最好返回服务端接受的值，Runner 保存后作为本地池容量。

## 九、下一步文件计划

下一节创建：

```text
internal/workerclient/client.go   // HTTP 控制面客户端
internal/workerclient/types.go    // Acquire/Report DTO
internal/workerclient/runner.go   // 生命周期和并发池
```

但当前约束是“导师只改 Markdown”，所以这一节你先不要创建 Go 文件。先用文字确认你理解：

- Server 不执行 Executor。
- Runner 不写数据库。
- 一个进程 Context，多个任务 Context。
- 上报使用独立短超时 Context。
- 先停止领取，再等待执行和上报。

本轮不要求测试。下一次检查你的理解和当前代码状态后，我们先写 Client DTO 与 HTTP 请求方法，再写 Runner 主循环。
