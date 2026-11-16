# 用 echo 任务学习执行器注册表

本轮只修改 Markdown；以下代码由用户手工填写。先修 Client 的一处类型错误，再做一个小功能，不在本节写完整 Runner。

## 本轮检查和手动修正

`types.go` 已填写注册、Worker 信息、领取和统一上报 DTO。`client.go` 已填写统一 HTTP 方法及四个业务方法。

本次 `go build ./...` 失败于 `APIError.Code`。你的代码是：

```go
type APIError struct {
    HTTPStatus int
    Code       string
    Message    string
}
```

请把 Code 改成 int，完整结构为：

```go
type APIError struct {
    HTTPStatus int
    Code       int
    Message    string
}
```

Server 的 `response.Body.Code` 是 int，JSON 发出的也是数字。`envelope.Code` 刻意用 `*int` 区分“字段缺失”与“code 为 0”，解引用后仍然是 int。不能直接给 string 字段赋整数，Go 不会自动转换它。原来的 `%d` 格式化保持不变。

这里的业务错误码与 ReportRequest.ErrorCode 是不同协议字段：后者的 EXECUTION_FAILED 等任务错误码本来就是字符串，不需要修改它。

修改后运行 `go build ./...` 即可先确认编译，不要求编写测试。Client 尚未做真实 HTTP 验收，源码存在不等于协议已经验证。

## 注册表解决什么问题

Client 领取到的任务大致是：

```json
{
  "instance_id": 501,
  "attempt_id": 801,
  "task_type": "BUILTIN",
  "payload": {"action":"echo","message":"hello"},
  "timeout_seconds": 30,
  "lease_token": "server-issued-token"
}
```

Client 已能把 JSON 解析成 AcquireItem。但解析完成没有执行任务。Runner 接下来要回答：这个 `BUILTIN` 类型应交给谁执行？

执行器注册表就是一份查找表，当前只有一行：

```text
BUILTIN → BuiltinExecutor
```

未来实现 HTTPExecutor 后可以加一行：

```text
HTTP → HTTPExecutor
```

注册表本身不发 HTTP 请求、不读数据库、不创建 Attempt。它只是一个保存在 Worker 内存中的 Go 对象。它与 Client.Register 完全不同：Client.Register 是向 Server 登记 Worker；这里的注册表是在本地建立“任务类型 → 执行器”对应关系。

## 两次选择分别发生在哪里

Runner 先根据 `task_type=BUILTIN` 选择 BuiltinExecutor。BuiltinExecutor 再根据 Payload 的 `action=echo` 选择 echo 动作。

```text
task_type=BUILTIN
  → 查注册表得到 BuiltinExecutor
  → BuiltinExecutor.Execute 解析 Payload
  → action=echo，执行 echo 分支
  → 返回 Result{Summary, Output}
```

如果 action 是 sleep，仍然找同一个 BuiltinExecutor，再走它的 sleep 分支。因此注册表不要放 `echo` 和 `sleep` 两个键；这两个值属于 BuiltinExecutor 内部动作，而不是 model.TaskType。

## 先看懂 map 和接口

我们需要的字段类型是：

```go
map[model.TaskType]Executor
```

左边是键：BUILTIN/HTTP 等任务类型。右边是值：实现了 Executor 接口的对象。

你的接口已经定义了：

```go
type Executor interface {
    Execute(ctx context.Context, input Input) (*Result, error)
}
```

`BuiltinExecutor` 有相同签名的 Execute 方法，因此 `*BuiltinExecutor` 自动实现 Executor。Go 不需要写 implements，也不需要继承接口。

为什么放接口而不是 `*BuiltinExecutor`？因为以后同一个 map 需要保存 HTTPExecutor 等不同具体类型；只要都实现 Execute，Runner 就能用相同的方法调用它们。

一个 switch 也能实现分发。这里选 map 是为了把“支持哪些类型”的配置集中在启动阶段，让执行过程只做一次查找；它不是唯一合法写法。

## 手工新建 internal/executor/registry.go

完整文件如下。因为它属于 executor 包，引用 Executor 接口时直接写 Executor；不要在包内部反过来 import 自己。

```go
package executor

import "Flowcron/internal/model"

// Registry 保存任务类型与执行器的对应关系。
// 启动时构造，运行期间只读，不支持动态修改。
type Registry struct {
    executors map[model.TaskType]Executor
}

func NewRegistry() *Registry {
    return &Registry{
        executors: map[model.TaskType]Executor{
            model.TaskTypeBuiltin: &BuiltinExecutor{},
        },
    }
}

func (r *Registry) Get(taskType model.TaskType) (Executor, bool) {
    if r == nil {
        return nil, false
    }
    selected, ok := r.executors[taskType]
    return selected, ok
}
```

只登记目前已经实现的 BuiltinExecutor。模型包含 HTTP 常量，不代表 HTTPExecutor 已经完成。

## 逐段理解代码

`NewRegistry` 建立 map，返回 Registry 的指针。这一步不会执行 echo，只把可以调用的对象保存下来。

`&BuiltinExecutor{}` 创建执行器对象并取地址。你的 Execute 接收者是 `*BuiltinExecutor`，所以 map 里放这个指针。

`Get` 中的这行：

```go
selected, ok := r.executors[taskType]
```

是 Go 的 map 双返回值查询。找到 BUILTIN 时，selected 是对应执行器，ok 为 true。没找到 HTTP 时，selected 为 nil，ok 为 false。

不能忽略 ok 后直接调用 selected.Execute：如果找不到执行器，调用 nil 接口会 panic。之后 Runner 应把“不支持的任务类型”转换成 FAILED 报告，而不是让已经领取的 Attempt 一直停在 RUNNING。

`r == nil` 的检查只是让误用返回“未找到”，正常流程仍然先调用 NewRegistry。通过 `var registry Registry` 创建的零值对象没有 Builtin 映射；需要初始化才能得到默认配置。

## 放进流程后会怎样

下面只是未来 Runner 内部的示意，不要在文件顶层直接粘贴这些语句：

```go
selected, ok := registry.Get(item.TaskType)
if !ok {
    // 后续构造 FAILED 报告，error_code=UNSUPPORTED_TASK_TYPE。
    // 本节只写查找表，完整上报逻辑留到 runOne。
    return
}

result, err := selected.Execute(taskCtx, Input{Payload: item.Payload})
```

这里 Get 负责选人，Execute 才真正干活。Runner 再把 Result.Output 放入 ReportRequest.Result，或把执行错误转换成失败/超时报告。

## 为什么现在不用锁

注册表只在启动时构造，启动任务后永远不改 map。Go map 可以被多个 goroutine 同时读取，但并发读写需要同步。

如果将来支持运行中添加或移除执行器，就需要另行设计加锁或配置替换；这一版不提供动态注册方法，避免引入这个需求。

共享执行器对象也有前提：它不能把不同任务的可变状态存在自己的共享字段里。当前 BuiltinExecutor 没有字段，Payload、timer 等变量都在每次 Execute 调用内部，因此不同任务不会共享这些局部变量。

## 本节完成边界

1. 将 client.go 中 APIError.Code 改为 int。
2. 手工填写 internal/executor/registry.go。
3. 使用 `gofmt -w internal/executor/registry.go` 整理新文件，再用 `go build ./...` 确认编译。

不新增单元测试。本节只完成本地执行器查找，还没有启动 Worker、领取任务或上报结果。下一节先写“单个任务如何执行并生成报告”的 runOne，再接注册、心跳和领取循环。
