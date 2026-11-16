# Worker Client 续租：先封装一次 HTTP 调用

本节只做一件事：让 Worker Client 能调用 Server 的 Attempt 续租接口。

真实场景是 Worker A 领取了一个 `sleep 60` 任务。Server 给它 15 秒租约，Worker 每 5 秒发送一次续租请求，Server 每次把租约再延长 15 秒。这样长任务不会因为最初的 15 秒到了就被误判失联。

## 一、先修上一轮发现的两个问题

### 1. 删除重复路由

`internal/api/router.go` 中下面的路由只能保留一份：

```go
internalV1.POST(
    "/workers/attempts/:id/heartbeat",
    workerHandler.RenewAttempt,
)
```

重复注册可能导致 Gin 在启动时 panic。

### 2. 修复 task_type 的 default

`internal/service/task_service.go` 的最外层 `default` 应该是：

```go
default:
    return apperror.InvalidParams("task_type 只支持 HTTP 或 BUILTIN")
```

这里校验的是外层 `task_type`，不能写成 BUILTIN action 的错误提示。

## 二、Client 请求和响应结构

文件：`internal/workerclient/types.go`

新增：

```go
type RenewAttemptRequest struct {
    WorkerID   string `json:"worker_id"`
    InstanceID uint64 `json:"instance_id"`
    LeaseToken string `json:"lease_token"`
}

type RenewAttemptResponse struct {
    AttemptID     uint64     `json:"attempt_id"`
    HeartbeatAt   *time.Time `json:"heartbeat_at"`
    LeaseExpireAt *time.Time `json:"lease_expire_at"`
}
```

因此需要给 `types.go` 增加 `time` 包。

两个时间的用途不同：`heartbeat_at` 表示 Server 什么时候收到续租；`lease_expire_at` 表示 Server 最多信任这个 Worker 到什么时候，后续 Reaper 会依靠它判断是否接管任务。

## 三、Client 方法

文件：`internal/workerclient/client.go`

新增方法：

```go
func (c *Client) RenewAttempt(
    ctx context.Context,
    attemptID uint64,
    input RenewAttemptRequest,
) (*RenewAttemptResponse, error)
```

实现步骤：

1. `attemptID == 0` 时立即返回参数错误。
2. 创建 `RenewAttemptResponse` 变量。
3. 调用已有的 `c.doJSON`。
4. 使用 `POST` 方法。
5. 路径为：

```go
"/internal/v1/workers/attempts/" +
    strconv.FormatUint(attemptID, 10) + "/heartbeat"
```

6. 请求体传入 `input`，响应体传入 `&output`。
7. 返回 `&output`。

核心代码形状如下：

```go
if attemptID == 0 {
    return nil, fmt.Errorf("Attempt ID 必须大于 0")
}

var output RenewAttemptResponse
if err := c.doJSON(
    ctx,
    http.MethodPost,
    "/internal/v1/workers/attempts/"+
        strconv.FormatUint(attemptID, 10)+"/heartbeat",
    input,
    &output,
); err != nil {
    return nil, err
}
return &output, nil
```

## 四、重要知识点：薄 Client 和公共 HTTP 流程

`Register`、`Heartbeat`、`Acquire`、`Report`、`RenewAttempt` 的业务数据不同，但 HTTP 流程相同：

```text
准备请求数据 → doJSON 编码 → 发请求 → 检查 code → 解包 data
```

所以公共流程放在 `doJSON`，每个方法只说明接口路径和数据。这叫薄 Client：Client 负责协议转换，不负责判断租约是否合法，最终裁判永远是 Server。

## 五、为什么不能复用 Worker 心跳

Worker 心跳证明“Worker 进程还活着”，更新的是 Worker 的 `last_heartbeat_at`。

Attempt 续租证明“这个 Worker 仍持有某个具体任务的执行权”，更新的是 Attempt 的 `heartbeat_at` 和 `lease_expire_at`。

例如 Worker 进程还活着，但执行任务的 goroutine 已经卡死。此时 Worker 心跳可以成功，但不能因此延长这个任务的租约。

## 六、本节完成标准

完成后执行：

```powershell
gofmt -w internal/service/task_service.go internal/api/router.go internal/workerclient/types.go internal/workerclient/client.go
go build ./...
```

本节只要求 Client 编译通过，暂时不接 Runner。下一节再把续租 ticker 放进每个任务的执行生命周期：任务开始时启动，每 5 秒续租，任务结束时停止，最后统一 Report。
