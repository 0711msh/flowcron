# Runner 接入 Acquire 与固定并发执行池

本节是规划阶段 6 的下一小步。目标不是一次做完所有可靠性，而是让 Worker 在已经注册并心跳的基础上，能够：

```text
定时 Acquire → 占用本地执行槽 → goroutine 执行 runOne
→ 上报结果 → 释放槽位 → 停止时等待已有任务结束
```

本轮只修改 Markdown；下面的 Go 代码由你自己写入。

## 一、先确认上一节进展，修正入口包名

### 1. Worker 必须是可执行入口

`cmd/worker/main.go` 第一行改成：

```go
package main
```

`cmd/server` 和 `cmd/worker` 都是独立命令，虽然都可以有 `func main()`，但目录不同，不会冲突。普通的 `package worker` 可以被编译成库，却不能被 `go run ./cmd/worker` 当作可执行程序启动。

### 2. Client 错误处理已经完成

本次检查已经看到你写好了下面的分支，保留即可，不需要重复修改：

```go
client, err := workerclient.NewClient(*serverURL, nil)
if err != nil {
    return fmt.Errorf("初始化 Worker Client 失败: %w", err)
}
```

这里的 `%w` 会保留错误链。`NewRunner` 对 nil Client 的检查是最后防线，不应替代入口处的错误处理。

先执行：

```powershell
gofmt -w cmd/worker/main.go
go build ./...
```

如果没有 Server，`go run ./cmd/worker` 应该以明确的注册连接错误结束，而不再出现 `not a main package`。

## 二、先理解控制循环和任务循环的边界

现在的 Runner 只有一条控制循环：

```text
注册成功
  ↓
select 等待 ctx.Done 或 heartbeat ticker
```

接入 Acquire 后，仍然只需要一条“控制循环”，但它同时等待三个事件：

```text
ctx.Done       → 停止领取，等待已有任务
heartbeat.C    → 发送心跳
acquire.C      → 尝试领取一个任务
```

`runOne` 不能直接在这个控制循环里调用。因为 sleep 任务可能持续几十秒；如果同步执行，心跳和 Acquire 都会被阻塞，Server 会误判 Worker 离线。正确做法是控制循环只负责安排任务，具体任务放入 goroutine。

## 三、重点知识：channel 如何充当信号量

在 `Run` 注册成功后创建：

```go
registry := executor.NewRegistry()
slots := make(chan struct{}, r.registration.MaxConcurrency)
var running sync.WaitGroup
```

把 channel 想成固定数量的通行证。容量为 2 时，同时最多有两个任务持有通行证。

在发 Acquire 请求前先尝试占用一个槽位：

```go
select {
case slots <- struct{}{}:
    // 成功预留一个本地执行名额
default:
    // 本地已满，本轮不请求 Server
    continue
}
```

这里的 `default` 让 select 立即返回，而不是阻塞等待任务结束。没有空槽时不调用 Acquire，避免已经没有本地能力却继续领取远端任务。

如果 Acquire 失败或返回空列表，必须归还刚才预留的槽位：

```go
<-slots
```

只有真正启动任务 goroutine 后，才把归还动作交给 goroutine 内的 `defer`。

## 四、Acquire 的单次流程

当前 Server 和 Client 约定每次最多返回一个 Item，所以控制循环中的 Acquire 分支可以按这个顺序写：

```go
acquireCtx, cancelAcquire := context.WithTimeout(ctx, 2*time.Second)
response, err := r.client.Acquire(acquireCtx, r.registration.WorkerID)
cancelAcquire()

if err != nil {
    <-slots
    if ctx.Err() != nil {
        // 完整版本由统一的 defer 负责等待收尾和继续心跳。
        return nil
    }
    r.logger.Warn("worker acquire failed", zap.Error(err))
    continue
}

if response == nil || len(response.Items) == 0 {
    <-slots
    continue
}

item := response.Items[0]
```

为什么 Acquire 请求也要有自己的 Context？因为 `http.Client` 的总体超时和单次业务请求超时是两层保护。Acquire 只应该影响这一轮轮询；如果 Server 暂时慢，下一轮还可以继续尝试。本段只展示正常的空列表和单条响应；第七节的完整代码还检查了非法响应，停止时统一进入收尾。

当前 Server 限制一次只返回一个任务，因此这里读取 `Items[0]` 是符合协议的。以后改成批量领取时，必须重新设计槽位预留，不能把整批任务拿到手后才发现本地没有容量。

## 五、重点知识：WaitGroup 的正确顺序

拿到 Item 后，必须先 `Add(1)`，再启动 goroutine：

```go
running.Add(1)
go func(item AcquireItem) {
    defer running.Done()
    defer func() { <-slots }()

    if err := runOne(executionCtx, r.client, registry,
        r.registration.WorkerID, item); err != nil {
        r.logger.Warn("worker task finished with report error",
            zap.Uint64("attempt_id", item.AttemptID),
            zap.Error(err),
        )
    }
}(item)
```

这里把 `item` 显式作为参数传入 goroutine，让每次执行处理哪个任务一目了然。需要准确理解：你这段代码在循环体内通过 `item := ...` 声明局部变量，本来就是每轮独立的；并不是所有闭包都会产生“多个 goroutine 看到同一个变量”的问题。真正危险的是反复修改同一个外层变量，再让多个 goroutine 引用它。

结构体参数是浅拷贝。Payload 是字节切片，底层数据仍然共享；当前执行器只读取它，这没有问题，不要在启动任务后修改这份 Payload。

`Add(1)` 放在 goroutine 外，是因为 `Wait()` 可能很快开始；如果 goroutine 还没 Add，停止分支就可能误以为没有任务。

注意这里的 runOne 返回前还会发送 Report，所以槽位覆盖的是“执行加上报”的整个过程。任务本身结束，不代表这个槽位已经释放。

两个 `defer` 都必须存在：一个减少 WaitGroup 计数，一个释放本地槽位。无论执行成功、失败还是上报失败，它们都会执行。

## 六、重点知识：停止时为什么不直接用已取消的 ctx 执行任务

如果停止分支直接取消的 `ctx` 同时传给 `runOne`，任务 Context 会立刻取消；而当前 `runOne` 的 Report Context 也是从传入 Context 派生，结果上报可能也会被取消。

本节先采用“停止新领取，但让已有任务按自己的 timeout 收尾”的模型。注册成功后创建一个不会被进程停止信号自动取消的执行根 Context：

```go
executionCtx := context.WithoutCancel(ctx)
```

`context.WithoutCancel` 保留 Context 的值，但不继承取消、截止时间和 Done 通知。于是：

- 控制循环使用原始 `ctx`，Ctrl+C 后进入收尾，不再开始新的 Acquire。
- 已领取任务使用 `executionCtx`，继续执行，直到自己的 `timeout_seconds` 到期或完成。
- `runOne` 创建的 report Context 不会因为 Worker 停止而立刻取消。

如果退出时直接 `running.Wait()`，同一个控制循环就无法继续发送心跳，长任务还没结束就可能被标记离线。因此完整代码把等待计数归零放进一个辅助 goroutine，并通过 `done` channel 通知；当前 goroutine 在等待期间继续发送 Worker 心跳。

这是一个有意识的阶段性取舍：已有任务继续执行到完成或自身超时，然后最多再花 5 秒上报。若任务超时配置为 300 秒，不能承诺 300 秒内一定退出；还要算上上报等收尾时间，且执行器必须配合 Context。后续再增加“优雅停止宽限期 + 强制取消”。

`context.WithoutCancel` 是 Go 1.21 引入的 API，你的 `go.mod` 是 Go 1.26，可以使用它。

## 七、把 Runner 的主体逐段接起来

保留 `Runner` 结构体和 `NewRunner`，把 runner.go 的 import 替换为：

```go
import (
    "context"
    "fmt"
    "sync"
    "time"

    "Flowcron/internal/executor"
    "Flowcron/internal/model"

    "go.uber.org/zap"
)
```

接着用下面的完整 `Run` 替换你原来的 `Run`，并在它后面添加 `heartbeat` 方法。分四段阅读：启动注册、准备并发资源、设置统一收尾、事件循环。不要把它们贴进旧循环内部。

```go
func (r *Runner) Run(ctx context.Context) error {
    // 1. 启动注册。
    registerCtx, cancelRegister := context.WithTimeout(ctx, 5*time.Second)
    info, err := r.client.Register(registerCtx, r.registration)
    cancelRegister()
    if err != nil {
        if ctx.Err() != nil {
            return nil
        }
        return fmt.Errorf("Worker 启动注册失败: %w", err)
    }
    if info == nil || info.WorkerID != r.registration.WorkerID ||
        info.MaxConcurrency != r.registration.MaxConcurrency ||
        info.Status != model.WorkerStatusOnline {
        return fmt.Errorf("Worker 注册响应与本地配置或在线状态不一致")
    }
    r.logger.Info("worker registered",
        zap.String("worker_id", info.WorkerID))

    // 2. 准备本地并发资源。
    heartbeatTicker := time.NewTicker(r.heartbeatEvery)
    defer heartbeatTicker.Stop()
    acquireTicker := time.NewTicker(time.Second)
    defer acquireTicker.Stop()

    registry := executor.NewRegistry()
    slots := make(chan struct{}, r.registration.MaxConcurrency)
    var running sync.WaitGroup
    executionCtx := context.WithoutCancel(ctx)
    accepting := true // 只由控制循环读写，不需要锁。

    // 3. 任意返回路径都先等待已有任务，等待期间继续心跳。
    defer func() {
        r.logger.Info("worker stopping")
        done := make(chan struct{})
        go func() {
            running.Wait()
            close(done)
        }()
        for {
            select {
            case <-done:
                r.logger.Info("worker stopped")
                return
            case <-heartbeatTicker.C:
                if _, err := r.heartbeat(executionCtx); err != nil {
                    r.logger.Warn("worker draining heartbeat failed", zap.Error(err))
                }
            }
        }
    }()

    // 4. 控制循环只安排任务，不同步执行任务。
    for {
        if ctx.Err() != nil {
            return nil
        }
        select {
        case <-ctx.Done():
            return nil

        case <-heartbeatTicker.C:
            if ctx.Err() != nil {
                return nil
            }
            current, err := r.heartbeat(ctx)
            if err != nil {
                if ctx.Err() != nil {
                    return nil
                }
                accepting = false
                r.logger.Warn("worker heartbeat failed", zap.Error(err))
                continue
            }
            // DRAINING 继续心跳，但不再主动领取。
            accepting = current.Status == model.WorkerStatusOnline

        case <-acquireTicker.C:
            if ctx.Err() != nil {
                return nil
            }
            if !accepting {
                continue
            }
            select {
            case slots <- struct{}{}:
            default:
                continue
            }

            acquireCtx, cancelAcquire := context.WithTimeout(ctx, 2*time.Second)
            response, err := r.client.Acquire(acquireCtx, r.registration.WorkerID)
            cancelAcquire()
            if err != nil {
                <-slots
                if ctx.Err() != nil {
                    return nil
                }
                r.logger.Warn("worker acquire failed", zap.Error(err))
                continue
            }
            if response == nil {
                <-slots
                return fmt.Errorf("Acquire 返回空响应")
            }
            if len(response.Items) == 0 {
                <-slots
                continue
            }
            if len(response.Items) != 1 {
                <-slots
                return fmt.Errorf("当前 Acquire 协议要求每次最多返回一个任务")
            }

            // 成功领取的任务即使恰逢 Ctrl+C，也要负责执行和上报。
            item := response.Items[0]
            running.Add(1)
            go func(item AcquireItem) {
                defer running.Done()
                defer func() { <-slots }()

                r.logger.Info("worker task started",
                    zap.Uint64("attempt_id", item.AttemptID))
                if err := runOne(executionCtx, r.client, registry,
                    r.registration.WorkerID, item); err != nil {
                    r.logger.Warn("worker task report failed",
                        zap.Uint64("attempt_id", item.AttemptID), zap.Error(err))
                    return
                }
                r.logger.Info("worker task report accepted",
                    zap.Uint64("attempt_id", item.AttemptID))
            }(item)
        }
    }
}

// 正常运行和停止等待期间复用同一套心跳请求与校验。
func (r *Runner) heartbeat(ctx context.Context) (*WorkerInfo, error) {
    heartbeatCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
    defer cancel()
    current, err := r.client.Heartbeat(heartbeatCtx, r.registration.WorkerID)
    if err != nil {
        return nil, err
    }
    if current == nil || current.WorkerID != r.registration.WorkerID ||
        (current.Status != model.WorkerStatusOnline &&
            current.Status != model.WorkerStatusDraining) {
        return nil, fmt.Errorf("Worker 心跳响应的身份或状态无效")
    }
    return current, nil
}
```

这段代码的一个重要边界是：当前控制循环只有一个 goroutine，所以 `running.Add` 和停止分支的 `running.Wait` 不会在同一条控制循环中同时发生。以后如果把领取拆到其他 goroutine，必须重新设计 Add/Wait 的并发关系。

### 重点：done channel 为什么要关闭，slots 为什么不关闭

`done` 用来广播“已有任务全部结束”。辅助 goroutine 先 `running.Wait()`，再 `close(done)`；等待方收到关闭通知后退出。因此主 goroutine 可以一边等待，一边继续处理心跳。

`slots` 表示占用量，不是完成通知。本节不关闭它：还有任务使用它时，关闭会破坏“发送占用、接收释放”的规则。channel 不需要通过 close 来释放内存；没有引用后会由 GC 回收。

这里的两个任务 defer 按后进先出执行：先释放 slots，再 running.Done。统一收尾的 defer 又先于两个 ticker.Stop 执行，所以等待期间心跳 ticker 仍然工作。不要随意调换这些生命周期安排。

### 重点：停止与领取成功同时发生怎么办

检查 ctx.Err 只能避免明知已取消还开始新请求；无法把远端事务提交和本地 Ctrl+C 变成原子操作。如果请求已经返回成功 Item，Server 已经把它记成 RUNNING，不能看到 ctx 取消就丢弃它。本节会把这一个已领取任务交给 executionCtx 执行并上报，然后进入等待，不再领取下一个。

如果 Server 已提交领取，但 HTTP 响应丢失，Worker 根本不知道 Item 的内容，这是当前不能靠本地 WaitGroup 解决的故障。后续需要租约过期恢复扫描来处理，不能保证当前版本自动恢复。

### 重点：runOne 返回 nil 不代表任务一定成功

当前 runOne 会把执行失败或超时转换成报告；只要 Server 接受报告，它也会返回 nil。所以日志使用 report accepted，而不是 task succeeded。任务究竟是 SUCCESS、FAILED 还是 TIMEOUT，要看报告和 Server 保存的状态。

## 八、当前版本的限制

本节完成后仍然不能宣称完整可靠：

- 心跳和 Acquire 共用一条控制循环，单次 Acquire 超时期间心跳可能稍有延迟。
- Worker 停止时等待已有任务自己的超时，尚无强制取消宽限期。
- Attempt 心跳、租约过期扫描尚未实现，目前不能声称已有自动过期回收；Worker 宕机或报告丢失时，实例可能卡在 RUNNING。
- 心跳错误后暂停领取，成功心跳后才可能恢复；若 Server 已把 Worker 标记 OFFLINE，当前没有自动重新注册能力。
- 上报失败会释放本地槽位，但不会凭空释放 Server 的 current_running；不能直接重执行任务，否则可能重复产生副作用，后续需报告重试与租约恢复。
- Acquire 失败只记录警告，尚无指数退避。
- `runOne` 的成功/失败上报依赖现有 Server 协议，尚未做真实 MySQL 验收。

这些限制要记录为后续可靠性工作，不能因为 `go build` 通过就视为最终完成。

## 九、本节手工验收

完成入口修正和 Runner 主体后执行：

```powershell
gofmt -w cmd/worker/main.go internal/workerclient/runner.go
go build ./...
go run ./cmd/worker -server http://127.0.0.1:8080 -worker-id worker-local-01 -concurrency 2
```

Server 正常运行时观察：

1. Worker 注册成功。
2. 没有 PENDING 任务时，每秒 Acquire 返回空列表，Worker 不产生 goroutine。
3. 创建一个 BUILTIN echo 任务并手动运行后，Worker 领取它，Server 中 Attempt 进入 RUNNING，随后得到 SUCCESS 报告并释放 Worker 槽位。
4. 创建 sleep 任务，观察任务执行期间心跳仍能继续发送。
5. Ctrl+C 后进入 stopping，不再领取新任务；已有任务继续执行或超时并上报，期间继续心跳，最后出现 stopped。恰好已经成功领取的任务仍须收尾。

并发可用三个 10 秒 sleep 实例验证：配置 concurrency=2 时，前两个任务可同时运行，第三个必须等到有空槽才开始。使用已有的任务创建和手动运行接口即可，保持它们的 timeout_seconds 大于 10 秒。echo 结束太快，通常不适合肉眼观察并发上限。

Windows 下如果 go run 的包装进程影响 Ctrl+C，先执行 `go build -o flowcron-worker.exe ./cmd/worker`，再直接运行 `./flowcron-worker.exe -server http://127.0.0.1:8080 -concurrency 2`。

本节目标是让你真正理解控制循环、信号量、goroutine 和 WaitGroup 的关系。下一次先根据你实际写出的代码检查编译和行为，再处理 Acquire 失败退避、报告错误和 Attempt 租约续期。
