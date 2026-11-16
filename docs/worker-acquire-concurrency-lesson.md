# Worker 入口修正、Acquire 与并发执行池

本节仍属于规划阶段 6。先把 Worker 入口修到“确实能启动”，再理解下一段流程：Worker 如何主动领取任务、限制并发、执行并上报。

本轮只修改 Markdown；Go 源码需要你自己修改。

## 一、先看本次核对结果

你已经写了 cmd/worker/main.go，也补上了 buildReport 的空结果保护。但当前入口不能直接运行，原因有两个：

1. Go 的可执行程序入口目录必须使用 package main，你的文件现在是 package worker。
2. NewClient 返回 (client, err)，你拿到 err 后没有马上判断，就继续构造 Runner。

go build ./... 能通过并不矛盾：Go 可以把 package worker 当成普通包编译；但 go run ./cmd/worker 需要该目录提供 package main 和 func main()。

## 二、重点知识：package main 与 func main

Go 包名表示这一组文件属于什么包，不是目录名的简单别名。

- 普通包可以被别的包导入，提供函数和类型。
- package main 表示一个可执行程序。
- package main 中必须有 func main()，它是进程入口。

因此 cmd/server 和 cmd/worker 都应该是独立的 package main。它们虽然都拥有 func main()，但位于不同目录、属于不同命令，不会冲突。

把 cmd/worker/main.go 第一行改成：

~~~go
package main
~~~

然后修正 Client 错误分支。现在代码类似：

~~~go
client, err := workerclient.NewClient(*serverURL, nil)
registration := workerclient.RegisterRequest{ /* 保留已有字段 */ }
~~~

应该是：

~~~go
client, err := workerclient.NewClient(*serverURL, nil)
if err != nil {
    return fmt.Errorf("初始化 Worker Client 失败: %w", err)
}

registration := workerclient.RegisterRequest{
    // 保留你已经写好的字段
}
~~~

这里的 %w 会包装原始错误，同时保留错误链，调用方以后可以用 errors.Is 或 errors.As 判断原因。错误处理的原则是“在错误产生的地方尽早返回”，不要让一个可能为 nil 的 Client 继续向下流动。

NewRunner 本身也会拒绝 nil Client，但那是最后一道防线；入口应该报告更准确的“初始化 Client 失败”，而不是让错误延迟到 Runner 构造处。

先完成这两个修改，再执行：

~~~powershell
gofmt -w cmd/worker/main.go internal/workerclient/execute.go
go build ./...
go run ./cmd/worker -server http://127.0.0.1:8080
~~~

如果 Server 没启动，Worker 会得到连接错误，这是预期的；这时至少应看到它以明确错误退出，而不是 panic。

## 三、Acquire 到 Report 的实际流程

有一个待执行的 echo 实例时，完整链路如下：

~~~text
Worker 本地有空闲槽位
    ↓
POST /internal/v1/workers/acquire
    ↓
Server 事务锁 Worker 和 PENDING 实例
    ↓
创建 RUNNING Attempt + lease_token，增加 current_running
    ↓
Worker 得到 instance_id、attempt_id、payload、timeout、token
    ↓
启动一个 goroutine 调用 runOne
    ↓
Executor 执行，结果转换成 SUCCESS/FAILED/TIMEOUT
    ↓
POST .../attempts/:id/report
    ↓
Server 校验 Worker、Instance、Attempt、lease_token，保存结果并释放槽位
~~~

当前 Server 的 Acquire 一次只返回一个任务，并且 Worker 当前只声明支持 BUILTIN，因此先实现一次领取一个任务。

## 四、重点知识：为什么要做本地并发限制

Server 已经有 current_running < max_concurrency 的事务条件，但 Worker 仍然要有本地限制：

- 防止网络延迟或轮询逻辑导致短时间领取多个任务。
- 防止服务器配置和本地实际执行能力不一致时把进程压垮。
- 停止时可以明确知道还有几个任务正在运行。

最容易理解的实现是 buffered channel，把它当作信号量：

~~~go
slots := make(chan struct{}, maxConcurrency)
~~~

容量为 2 就像有 2 张通行证。开始任务前发送一个空结构体取得通行证，任务结束时接收一个归还：

~~~go
select {
case slots <- struct{}{}:
    // 获得一个执行名额
case <-processCtx.Done():
    // 停止后不再领取/启动任务
    return
}

go func() {
    defer func() { <-slots }()
    _ = runOne(taskCtx, client, registry, workerID, item)
}()
~~~

struct{} 不携带业务数据，几乎不占空间；channel 的长度负责表示已占用多少槽位。

注意：只能在 goroutine 确实启动后用 defer 归还槽位。如果拿到槽位后某个分支没有启动任务，必须手动归还，否则 Worker 会永久少一个名额。

## 五、重点知识：goroutine 不是自动可靠任务队列

go runOne(...) 只代表异步开始，不代表它一定完成。主 goroutine 如果直接返回，进程会结束，所有仍在运行的 goroutine 都会被一起终止。

所以需要 sync.WaitGroup 记录运行中的任务：

~~~go
var running sync.WaitGroup

running.Add(1)
go func() {
    defer running.Done()
    defer func() { <-slots }()
    _ = runOne(processCtx, client, registry, workerID, item)
}()
~~~

Add(1) 必须发生在启动 goroutine 之前；goroutine 内部用 Done() 对称归还。Wait() 会阻塞直到计数回到 0。

这不是为了让 Go 变成同步，而是为了在退出时拥有一个明确的等待点。后续要把 Report 错误记录出来，不能把错误吞掉并误认为成功。

## 六、三个 Context 必须分工

~~~text
processCtx：整个 Worker 生命周期，Ctrl+C 时取消
  ├─ acquireCtx：单次领取 HTTP 请求的短超时
  └─ taskCtx：某个任务自己的 timeout_seconds
~~~

单个任务超时，只应让该任务得到 TIMEOUT，不应让整个 Worker 停止。领取请求超时，也只代表这一次轮询失败，下一次仍可重试。

但停止时 processCtx 会取消所有从它派生的 Context。Runner 应先停止新的 Acquire，再等待旧任务收尾；否则一边退出一边继续领取，会产生新的 RUNNING Attempt。

上报不能继续使用已经超时的 taskCtx：任务超时后它已经取消，使用它发 Report 会让请求立刻失败。runOne 当前已创建独立的 report Context，这是正确方向。

## 七、下一步 Runner 的小目标

先不要把所有循环代码一次写成大函数。先在 Runner 中明确这些字段和动作：

~~~go
registry := executor.NewRegistry()
slots := make(chan struct{}, r.registration.MaxConcurrency)
var running sync.WaitGroup
~~~

注册成功后进入控制循环：

1. ctx.Done() 到来：停止 Acquire，等待 running.Wait()，然后返回。
2. 心跳到期：执行一次 Heartbeat。
3. Acquire 轮询到期：如果有空闲槽位，请求 Acquire；没有任务就等待下一轮。
4. 领取到 Item：占用槽位，running.Add(1)，启动 goroutine 调用 runOne。

这里有一个设计决策：心跳和 Acquire 不能因为某个 sleep 任务阻塞，所以不要在同一个 goroutine 里直接执行 runOne。任务必须放入 goroutine；控制循环只负责管理任务生命周期。

第一版可以使用两个 ticker：心跳 5 秒、Acquire 1 秒。更进一步可以用“有空槽才 Acquire”的 select，避免没有容量时反复请求 Server。

## 八、本节验收标准

完成入口修正后，先只验收：

- go build ./... 通过。
- go run ./cmd/worker 能作为可执行入口启动，而不是 not a main package。
- Server 未启动时，Worker 返回清楚的连接或注册错误，不 panic。
- Server 启动时，Worker 注册并持续心跳。

本节讲清并发模型，但不要把理解设计记成任务执行闭环已完成。下一次核对入口修正后，再逐段实现 Runner 的 Acquire 轮询、槽位和 WaitGroup 停止流程。
