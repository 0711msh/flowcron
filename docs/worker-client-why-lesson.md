# 从一个 echo 任务理解 Worker Client

日期：2026-10-14。本节只修改 Markdown，不修改 Go 源码。

## 先把人物和工作分清楚

把系统想成一个派单中心和一个远程工作者：

- Server 是派单中心：保存任务、决定哪个 Worker 可以领取、记录执行结果。
- Worker Client 是通信员：把 Go 结构翻译成 HTTP/JSON 发给 Server，再把 Server 回信翻译回 Go 结构。
- Runner 是班长：启动时登记 Worker，定时心跳、领取任务、安排本机执行，最后把结果交给 Client 上报。
- Executor 是真正干活的人：例如执行 `BUILTIN echo`，或者之后执行 HTTP 请求。

所以 Client 不做任务本身。它只负责把两边说的话翻译准确、把网络问题说清楚。

## 实际例子：让一个 Worker 执行 echo

假设你在 Web API 创建了一个 Builtin echo 任务，Payload 是：

```json
{
  "action": "echo",
  "message": "hello"
}
```

调度器把到期任务变成一个 `PENDING` 的 TaskInstance。Worker `worker-demo-01` 启动后，整个业务过程是：

```text
启动进程
  → 注册 Worker
  → 定时心跳
  → 请求领取任务
  → Server 建立 Attempt 并把任务交给 Worker
  → Runner 让 BuiltinExecutor 执行 Payload
  → Client 上报 SUCCESS 或 FAILED/TIMEOUT
  → Server 更新 Attempt、Instance 和 Worker 槽位
```

下面只看 Client 参与的通信；执行任务和安排并发是 Runner/Executor 的职责。

## 第一步：注册时，为什么要有 RegisterRequest

Worker 启动时需要告诉 Server“我是谁、我能做什么、同时能做几个任务”。HTTP 请求大致是：

```http
POST /internal/v1/workers/register
Content-Type: application/json
```

```json
{
  "worker_id": "worker-demo-01",
  "hostname": "dev-pc",
  "ip": "127.0.0.1",
  "labels": {"env": "local"},
  "supported_task_types": ["BUILTIN"],
  "max_concurrency": 2,
  "version": "dev"
}
```

`RegisterRequest` 就是这张固定格式的登记表。它不是多余的结构體：

- 字段和 JSON 名称放在一起，拼错 `worker_id` 这类名称的机会更少。
- 调用方传一个明确的类型，编译器能检查字段名和字段类型。
- Runner 不用自己拼 JSON 字符串；JSON 由 `json.Marshal` 处理转义和格式。
- 以后协议变化时，可以在 DTO 里显式调整，而不是在各个调用点找散落的 JSON。

Server 回信不是单独的 Worker，而是统一信封：

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "worker_id": "worker-demo-01",
    "max_concurrency": 2,
    "status": "ONLINE"
  }
}
```

这就是为什么需要 `WorkerInfo`：Client 先检查外层信封，再把 `data` 解析成 WorkerInfo。若只把整段 JSON 直接解析成 WorkerInfo，字段层级对不上，结果就不是想要的对象。

## 第二步：心跳为什么也是一个 Client 方法

Worker 每隔一段时间发送：

```http
POST /internal/v1/workers/heartbeat
Content-Type: application/json
```

```json
{"worker_id":"worker-demo-01"}
```

心跳告诉 Server：“这个 Worker 进程还活着。”它和领取任务是不同的业务动作，但 HTTP 细节相同：构造请求、带 JSON、发请求、处理统一回信。因此 Client 对外提供 `Heartbeat(...)`，底下仍调用同一个 `doJSON(...)`。

如果每个业务方法各自写一套 HTTP 代码，很快会出现不一致：注册检查了 HTTP 500，心跳忘了检查；领取解析了 `code`，上报只看 200；某处忘了设置超时。统一底层方法的价值，就是把这些共通的网络规则只维护一份。

## 第三步：领取为什么返回 AcquireItem，而不是只返回 status

Runner 发出领取请求：

```http
POST /internal/v1/workers/acquire
Content-Type: application/json
```

```json
{"worker_id":"worker-demo-01"}
```

若有任务，Server 不只是告诉 Worker “状态是 RUNNING”，而是必须给出 Worker 执行和之后上报所需的信息，例如：

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "items": [{
      "instance_id": 501,
      "attempt_id": 801,
      "attempt_no": 1,
      "task_type": "BUILTIN",
      "payload": {"action":"echo","message":"hello"},
      "timeout_seconds": 30,
      "lease_token": "server-issued-token"
    }]
  }
}
```

`AcquireItem` 里的字段各有用途：

- `instance_id`：这是哪一次逻辑运行，报告结果时要关联它。
- `attempt_id` 和 `attempt_no`：这是第几次实际尝试；报告 URL 使用 attempt_id。
- `task_type`：Runner 用它找到对应的 Executor。
- `payload`：Executor 真正要处理的任务参数。
- `timeout_seconds`：Runner 用它限制任务执行时间，不是 HTTP 请求超时时间。
- `lease_token`：证明这次 Attempt 是 Server 分配给该 Worker 的；报告时要原样带回。

这里的 `status` 并不能替代这些信息。Worker 知道一个 Instance 是 RUNNING，却不知道做什么、由谁做、结果该报给哪一个 Attempt，也没有证明自己持有该任务的凭证。

`payload` 使用 `json.RawMessage`，是因为 Payload 是用户定义的 JSON。Client 负责把它从 HTTP 信封中取出来，但不应该擅自把它转换成某种固定业务结构；具体 Executor 再按自己的任务类型解析。

如果暂时没有任务，Server 应返回空 `items`，Runner 之后再轮询。Client 只把回信解析好，不决定什么时候再次领取。

## 第四步：为什么上报请求同时有公共字段和结果字段

echo 成功后，Executor 的结果可以是：

```json
{"message":"hello"}
```

上报请求大致是：

```http
POST /internal/v1/workers/attempts/801/report
Content-Type: application/json
```

```json
{
  "worker_id": "worker-demo-01",
  "instance_id": 501,
  "lease_token": "server-issued-token",
  "status": "SUCCESS",
  "summary": "echo completed",
  "result": {"message":"hello"}
}
```

请求中的两类字段回答不同问题：

- `worker_id`、`instance_id`、`lease_token`：是谁在报告哪一个实例，以及它是否持有有效 Attempt 凭证。
- `status` 加 `summary/result` 或 `error_code/error_message`：执行到了什么结果、要保存什么内容。

所以你之前问“统一 report 的 Request 只写 status 够不够”，答案是不够。`status` 只是分支选择器：SUCCESS 时 Server 还要结果；FAILED/TIMEOUT 时 Server 还要错误原因；所有终态都要知道报告归属和租约凭证。

Attempt ID 放在 URL 路径，而不是重复放入 JSON，是因为 Server 路由已经用它定位 Attempt。让同一个 ID 同时从路径和请求体传入，会制造“两处 ID 不一致时听谁的”这个没有收益的问题。Client 的 `Report` 因此接收 `attemptID` 参数来构造 URL，`ReportRequest` 放请求体字段。

Server 回信里的 `accepted: true` 也要检查。HTTP 200 表示 HTTP 请求成功送达；外层 `code: 0` 表示 API 操作成功；`accepted: true` 则满足这个 Report 接口的具体响应约定。它们是不同层次的信号。

## 为什么要分 DTO、Client、Runner 和 Executor

如果把所有事情塞到一个 Runner 函数，领取循环里就会同时出现：拼 URL、JSON 编码、网络超时、服务端错误码、任务分发、执行器调用、任务超时、结果映射和上报。这会让一个网络问题看起来像任务失败，也会让改一个 JSON 字段影响调度流程。

按职责拆开之后，流程是：

```text
Runner 决定“现在该做哪一步”
  → Client 负责“怎样和 Server 正确通信”
  → Executor 负责“怎样执行这个任务类型”
  → Client 负责“怎样把结果送回 Server”
```

拆分不是为了文件数量，而是为了每一层只回答一个问题。Client 的主要收益是把 HTTP 协议细节集中管理，让之后的 Runner 可以读起来像业务流程。

## Context 和两种不同的超时

有两个容易混淆的时限：

- HTTP 请求超时，例如 5 秒：限制“向 Server 发一次请求最多等多久”。它保护网络调用不永久卡住。
- 任务超时，例如 30 秒：限制“Executor 执行这份 Payload 最多多久”。它保护任务执行不永久占用 Worker 槽位。

领取请求超时不代表任务执行超时。任务执行超时也不代表 HTTP 报告请求应该立刻被取消；Worker 还需要短暂时间把 TIMEOUT 报告给 Server。

Client 接收 `context.Context`，而不是内部自己创建 `context.Background()`，是因为 Runner 才知道进程是否正在关闭、这次网络请求是否应该取消。Client 执行网络操作，但把生命周期决定权留给调用者。

## 你现在要记住的最小模型

先只记住这四句话：

1. DTO 是一张有字段类型的协议表，不是业务执行逻辑。
2. Client 把 DTO 和 HTTP/JSON 互相转换，并统一处理网络及响应错误。
3. Runner 编排注册、心跳、领取、执行、上报的顺序。
4. Executor 才解析 Payload 并真正执行任务。

眼下你的 `internal/workerclient/types.go` 和 `client.go` 还是空文件，所以不用回头重写任何实现。下一小步只填 `types.go` 的四组 DTO：注册请求/Worker 回应、领取请求/领取任务项、领取回应、统一上报请求。等这些字段写好后，再写 `Client` 和 `doJSON`；先不用同时想 Runner 的并发与停止细节。
