# 独立 Worker 入口与 Context 控制流程

本节对应规划阶段 6。先让你写好的注册/心跳 Runner 真正运行起来，再进入任务领取与并发；本节结束不代表 Worker 已经能执行任务。

本轮只修改 Markdown，下面 Go 代码需要你亲自写入项目。

## 一、本次开发究竟在做什么

Server 和 Worker 是两个独立进程。Server 连接 MySQL，保存业务状态；Worker 通过 HTTP 联系 Server，不直接连接数据库。

`Client` 负责如何发送请求，`Runner` 负责什么时候注册、什么时候发心跳。现在缺少的入口负责把配置、日志、Client 和 Runner 组装起来，并接收退出信号。

实际过程是：先启动 Server，再启动 `worker-local-01`。Worker 注册成功后每 5 秒发一次心跳。按 Ctrl+C 时，入口取消进程 Context，Runner 结束，入口释放资源后返回。

例如已经有一个待执行的 echo 任务，本节 Worker 启动后它仍然不会执行：Runner 还没有调用 Acquire 和 runOne。这是明确的中间状态，不是任务领取出了故障。

## 二、重点：Context 取消，不是把 ctx 变成 nil

你在 `runner.go` 里问：为什么还要判断 `ctx.Err()`，ctx 为 nil 不就停止了吗？

要区分三个东西：

- `ctx`：传入的 Context 对象，取消后它仍然存在，不会自动变成 nil。
- `ctx.Err()`：未取消时返回 nil；取消后返回 `context.Canceled`，到期后返回 `context.DeadlineExceeded`。
- `ctx.Done()`：一个通知 channel；取消时被关闭，等待 `<-ctx.Done()` 的代码因此可以继续执行。

不要把“Err 返回 nil”理解成“ctx 是 nil”。也不要给需要 Context 的函数传 nil，通常从 `context.Background()` 开始。

Context 是协作式取消：它发出通知，不会强行杀死 goroutine。你的 select、HTTP 请求或执行器必须观察通知并返回，退出才能真正发生。

### 为什么 ticker 分支仍然检查 Err

考虑这个瞬间：5 秒心跳时间到了，你又恰好按下 Ctrl+C。此时 ticker 分支和 ctx.Done 分支可能同时就绪。

`select` 不按代码从上到下确定优先级；多个分支同时可执行时，会伪随机选择一个。因此，即使把退出分支写在前面，也可能先进入 ticker 分支。

```go
case <-ticker.C:
    if ctx.Err() != nil {
        return nil
    }
```

这一检查让我们发现“进程已经取消”后尽快返回，不再主动开始一次心跳。

它不是原子保证：检查通过后仍可能发生取消。不过后面的 `heartbeatCtx` 派生自 ctx，HTTP 请求也绑定该 Context，所以取消仍然能够传递到请求。

### 为什么心跳报错后又检查外层 ctx.Err

这里有两个不同的生命周期：整个进程的 ctx，和单次请求的 heartbeatCtx。

场景 A：Server 响应太慢，3 秒心跳超时，但你没有退出 Worker。此时 heartbeatCtx 已超时，外层 ctx 仍正常，应该记录警告并等待下一次心跳。

场景 B：请求期间你按下 Ctrl+C。外层 ctx 取消，子 Context 也取消，HTTP 请求报错。此时是正常停止，应该退出，而不是继续重试。

所以不能把任何心跳 error 都当成整个 Worker 必须退出，也不能把所有 error 都忽略。

## 三、重点：错误分支为什么需要 continue

你现在的 `Client.Heartbeat` 在请求失败时返回 `nil, err`。

```go
current, err := r.client.Heartbeat(heartbeatCtx, r.registration.WorkerID)
cancelHeartbeat()
if err != nil {
    if ctx.Err() != nil {
        return nil
    }
    r.logger.Warn("worker heartbeat failed", zap.Error(err))
    continue
}
if current.WorkerID != r.registration.WorkerID {
    return fmt.Errorf("Worker 心跳身份不一致")
}
```

如果直接删掉 continue，打印警告后会继续向下执行，读取 `current.WorkerID`。此时 current 是 nil，会发生空指针 panic。

`continue` 的含义是跳过本轮剩余代码，开始下一轮 for，再次等待退出或 ticker。它不会立即发送下一次心跳。

`return` 则会退出整个 Run 函数，这会把临时心跳失败变成进程退出。

并不是必须使用 continue 这个关键字；用 else 把成功分支包起来也可以。必须保证的是：失败后不能落入依赖成功结果的代码。

不要机械背诵“有 err 就 continue”：启动注册失败时你用了 return，因为尚未注册的 Worker 不应该进入正常心跳循环。错误处理取决于当前操作失败后能否继续工作。

## 四、先补一个小保护

在 `execute.go` 的 `buildReport` 函数开头、构造 report 之前加入：

```go
if executeErr == nil && result == nil {
    executeErr = fmt.Errorf("执行器未返回执行结果")
}
```

不需要增加 import，文件已经导入 fmt。

为什么需要：`(*Result, error)` 的函数签名允许实现返回 `(nil, nil)`，编译器不会替我们保证“没有 error 就一定有结果”。这里把违反执行器约定的返回值转成 FAILED，而不是在 `result.Summary` 处 panic。

此处修改 executeErr 只是修改函数内的形参，不会改变调用者手里的 error 变量。它影响的是本次 buildReport 后续的 switch。

## 五、亲手创建 cmd/worker/main.go

下面是这个新文件的完整内容。它复用已有组件，不另写一套注册和心跳。

```go
package main

import (
    "context"
    "flag"
    "fmt"
    "log"
    "os"
    "os/signal"
    "strings"

    "Flowcron/internal/config"
    "Flowcron/internal/logger"
    "Flowcron/internal/model"
    "Flowcron/internal/workerclient"
)

func main() {
    if err := run(); err != nil {
        log.Print(err)
        os.Exit(1)
    }
}

func run() error {
    serverURL := flag.String("server", "http://127.0.0.1:8080", "Server 地址")
    workerID := flag.String("worker-id", "worker-local-01", "Worker 唯一标识")
    concurrency := flag.Int("concurrency", 2, "Worker 最大并发数")
    flag.Parse()

    id := strings.TrimSpace(*workerID)
    if id == "" {
        return fmt.Errorf("worker-id 不能为空")
    }
    if *concurrency < 1 || *concurrency > 1000 {
        return fmt.Errorf("concurrency 必须在 1 到 1000 之间")
    }
    hostname, err := os.Hostname()
    if err != nil {
        return fmt.Errorf("读取主机名失败: %w", err)
    }

    appLogger, err := logger.New(config.LogConfig{
        Level: "info",
        Format: "console",
    })
    if err != nil {
        return fmt.Errorf("初始化 Worker 日志失败: %w", err)
    }
    defer func() {
        _ = appLogger.Sync()
    }()

    client, err := workerclient.NewClient(*serverURL, nil)
    if err != nil {
        return fmt.Errorf("初始化 Worker Client 失败: %w", err)
    }

    registration := workerclient.RegisterRequest{
        WorkerID: id,
        Hostname: hostname,
        IP: "127.0.0.1",
        Labels: map[string]string{"env": "local"},
        SupportedTaskTypes: []model.TaskType{model.TaskTypeBuiltin},
        MaxConcurrency: *concurrency,
        Version: "dev",
    }
    runner, err := workerclient.NewRunner(client, registration, appLogger)
    if err != nil {
        return fmt.Errorf("初始化 Worker Runner 失败: %w", err)
    }

    ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
    defer stop()

    return runner.Run(ctx)
}
```

这是同机开发版本，所以 IP 固定为回环地址，标签为 local；部署到不同机器时要改成可配置的实际地址。不要把两个同时运行的进程配置成同一个 WorkerID。

这里只声明 BUILTIN，因为当前只有 BuiltinExecutor。声明支持 HTTP 不会自动让 HTTP 执行器出现，反而可能导致 Server 分配无法执行的任务。

MaxConcurrency 本节只是注册信息；必须等后续实现执行池后，才能验证本地并发限制生效。

### 重点：flag 返回指针，但不是“会自动变化的配置”

`flag.String` 返回 `*string`，`flag.Int` 返回 `*int`。`flag.Parse()` 读取命令行，把值写入这些指针指向的位置；用 `*serverURL`、`*concurrency` 取出值。

例如命令行使用 `-concurrency 3`，解析后的 `*concurrency` 就是整数 3。这里是启动配置，不是运行期间热更新。

### 重点：为什么不加载 Server 的完整配置

入口复用了 `config.LogConfig` 这个类型，但没有调用 `config.Load()`。Server 的完整配置还包含 MySQL、JWT 等校验；Worker 不直连数据库，也不应为了发送 HTTP 心跳而持有数据库密码。

`cmd/server` 与 `cmd/worker` 可以复用 internal 中的包，但各自组装自己需要的依赖。目录不同，所以两个 package main 不会冲突。

### 重点：NotifyContext、stop 和 defer

`signal.NotifyContext` 将 Ctrl+C 对应的中断信号转换成 Context 取消。它返回的 stop 用于释放信号通知资源，并且也能取消该 Context；`defer stop()` 保证 Run 返回后清理。

本例针对你当前 Windows 终端使用 os.Interrupt；将来容器部署时，还要像 Server 入口一样处理 SIGTERM。

`defer` 在当前函数返回时执行，而不是在某个 if 或循环块结束时执行。不要在无限心跳循环中不断 `defer cancelHeartbeat()`；那会积累到 Run 退出才调用。你现在每次请求后立即 cancelHeartbeat 是合适的。

入口中的 `defer appLogger.Sync()` 只有一个，生命周期与 run 函数相同，适合放在 defer 中。

为什么分成 main 和 run？`os.Exit` 不执行 defer。这里先让 run 返回、执行它的清理，再由 main 根据 error 决定退出码。不要在 run 中改成 logger.Fatal，否则可能跳过这些清理。

## 六、手工验收，不加单元测试

先格式化你手工修改的两个 Go 文件，再编译：

```powershell
gofmt -w internal/workerclient/execute.go cmd/worker/main.go
go build ./...
```

在第一个终端启动 Server；如果已经启动，不需要再开一个：

```powershell
go run ./cmd/server
```

Server 仍需要你原有的 MySQL 和配置。第二个终端运行 Worker；示例配置的 HTTP 端口是 8080，如果你的实际端口不同，要改为实际端口：

```powershell
go run ./cmd/worker -server http://127.0.0.1:8080 -worker-id worker-local-01 -concurrency 2
```

检查以下现象：

1. Worker 出现注册成功日志；沿用你当前的日志文字会显示 `worker registed`。
2. 让进程运行十几秒。当前 Runner 没有打印每次成功心跳，可观察 Server 的心跳请求日志，或只读查看 workers 表中 last_heartbeat_at 是否持续更新，不能单凭“没有报错”判定心跳已验收。
3. 按 Ctrl+C，Worker 结束；若在 select 的退出分支会打印 worker stopped，在请求错误分支或 ticker 检查处退出则不一定打印，所以不要把这一行日志作为唯一退出标准。
4. 本节没有主动注销接口，退出不意味着数据库立即变成 OFFLINE。只有 Server 的 Worker Monitor 正在运行且超过配置的心跳超时后，才会标记离线；当前 Monitor 随 scheduler.enabled 开启。

如果 `go run` 包装进程影响 Windows 下 Ctrl+C 的观察，可改为先构建 `go build -o flowcron-worker.exe ./cmd/worker`，再直接运行 `./flowcron-worker.exe` 并传入相同参数。

暂时不要把“断网后自动恢复”当成本节已完成能力：心跳超过超时被 Server 标记 OFFLINE 后，当前 Runner 只会重试心跳，不会自动重新注册。内部接口也尚未认证，只应在可信本地环境使用。

下一节在这套已能启动的生命周期上接 Acquire；开始并发前，先讲清 goroutine、并发数与心跳为什么不能被 sleep 任务阻塞，再带你接执行池。
