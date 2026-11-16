# 结果上报第四步：接入失败与超时 Service/HTTP

日期：2026-10-13。本文供你手工编写 Go 代码；导师只修改 Markdown。

## 一、这节的位置

`CompleteFailure` 已经能在数据库事务中完成收尾，但 Worker 还无法调用它。现在要把它接到 Service 和 HTTP，形成三条统一路径：

```text
Executor 成功 → ReportSuccess → CompleteSuccess
Executor 普通错误 → ReportFailure(FAILED) → CompleteFailure
Context 超时 → ReportFailure(TIMEOUT) → CompleteFailure
```

Handler 负责 HTTP，Service 负责协议约束，Repository 负责事务。三层职责不能互相越界。

## 二、先修两个小问题

Acquire 中必须保持以下顺序：

```go
checkTime := time.Now().UTC()
heartbeatCutoff = heartbeatCutoff.Add(checkTime.Sub(now))
now = checkTime
```

在成功上报 Handler 解析路径 ID 后增加 `attemptID == 0` 判断。`CompleteSuccess` 的 Attempt 条件更新未命中时建议返回 `ErrAttemptStateConflict`，这样状态冲突不会被错误包装成凭证错误。

## 三、Service 输入和 Repository 接口

在 `WorkerRepository` 接口增加：

```go
CompleteFailure(ctx context.Context, input *repository.CompleteFailureInput) error
```

在 Service 输入结构附近增加：

```go
type ReportFailureInput struct {
    WorkerID     string
    InstanceID   uint64
    AttemptID    uint64
    LeaseToken   string
    Status       model.TaskAttemptStatus
    ErrorCode    string
    ErrorMessage string
}
```

Service 方法完整代码：

```go
func (s *WorkerService) ReportFailure(
    ctx context.Context,
    input *ReportFailureInput,
) error {
    if input == nil {
        return apperror.InvalidParams("失败上报输入不能为空")
    }
    workerID := strings.TrimSpace(input.WorkerID)
    token := strings.TrimSpace(input.LeaseToken)
    if workerID == "" || len(workerID) > 128 ||
        input.InstanceID == 0 || input.AttemptID == 0 || token == "" {
        return apperror.InvalidParams("失败上报标识或租约凭证无效")
    }
    if input.Status != model.TaskAttemptStatusFailed &&
        input.Status != model.TaskAttemptStatusTimeout {
        return apperror.InvalidParams("失败上报状态必须是 FAILED 或 TIMEOUT")
    }
    errorCode := strings.TrimSpace(input.ErrorCode)
    if errorCode == "" || len(errorCode) > 64 {
        return apperror.InvalidParams("失败错误码必须为 1 到 64 字节")
    }
    if len(input.ErrorMessage) > 4096 {
        return apperror.InvalidParams("失败错误信息不能超过 4096 字节")
    }

    err := s.workerRepository.CompleteFailure(ctx, &repository.CompleteFailureInput{
        WorkerID: workerID, InstanceID: input.InstanceID, AttemptID: input.AttemptID,
        LeaseToken: token, Status: input.Status,
        ErrorCode: errorCode, ErrorMessage: input.ErrorMessage,
    })
    if err != nil {
        switch {
        case errors.Is(err, repository.ErrAttemptReportRejected):
            return apperror.InvalidParams("上报归属或租约凭证无效")
        case errors.Is(err, repository.ErrAttemptStateConflict):
            return apperror.TaskStateConflict("执行尝试当前状态不允许失败上报")
        default:
            return apperror.Internal(fmt.Errorf("失败上报失败: %w", err))
        }
    }
    return nil
}
```

这里使用局部变量 errorCode，避免 Service 改写调用者传入的 input 对象。

## 四、统一 HTTP 协议：Request 应该怎么设计

你的问题答案是：**不能只写 `status`**。`status` 只是告诉 Server“后面的字段应该按哪种结果解释”，它不能替代结果本身。

统一入口可以使用一个请求结构，但结构应包含两类字段：

```text
公共字段：每次上报都需要
  worker_id、instance_id、lease_token

成功字段：status=SUCCESS 时需要
  summary、result

失败字段：status=FAILED/TIMEOUT 时需要
  error_code、error_message
```

因此在 `worker_handler.go` 中，把原来的空结构体替换为：

```go
type ReportRequest struct {
    WorkerID    string                    `json:"worker_id"`
    InstanceID  uint64                    `json:"instance_id"`
    LeaseToken  string                    `json:"lease_token"`
    Status      model.TaskAttemptStatus   `json:"status"`
    Summary     string                    `json:"summary"`
    Result      json.RawMessage           `json:"result"`
    ErrorCode   string                    `json:"error_code"`
    ErrorMessage string                   `json:"error_message"`
}
```

这里不是要求每个请求同时填写所有字段，而是一个“联合请求体”：

| status | 必须字段 | 忽略/不需要的字段 |
| --- | --- | --- |
| `SUCCESS` | 公共字段、`status`、合法且非空的 JSON `result`；`summary` 可空但限长 | `error_code`、`error_message` |
| `FAILED` | 公共字段、`status`、非空 `error_code`；`error_message` 可空但限长 | `summary`、`result` |
| `TIMEOUT` | 公共字段、`status`、非空 `error_code`；`error_message` 可空但限长 | `summary`、`result` |

`status` 是分派字段，不是唯一字段。Handler 先解析完整 JSON，再根据 status 把同一个请求映射为不同的 Service 输入。不要把整个 `ReportRequest` 直接传入 Repository，因为 Repository 不应该知道 HTTP DTO。

### 为什么不拆成两个接口

也可以设计 `/report-success` 和 `/report-failure`，但当前规划希望一个 Attempt 有一个结果上报入口。统一入口的好处是：Worker 只保存一个 URL，服务端统一做路径 ID、Body 大小和公共身份字段校验。

统一入口不代表把所有逻辑揉成一个 Repository 方法。Handler 分发到 `ReportSuccess` 或 `ReportFailure`，两个 Service 再调用各自的事务方法，状态边界仍然清晰。

### status 要不要允许为空

推荐现在要求显式发送 `status`，不再把空值当 SUCCESS。你已经开始改统一协议，直接使用明确协议更容易理解，也避免“忘写 status 却意外成功”。旧的成功手测请求需要补上：`"status": "SUCCESS"`。

Service 分派规则：

```go
switch request.Status {
case model.TaskAttemptStatusSuccess:
    // 调用 ReportSuccess
case model.TaskAttemptStatusFailed, model.TaskAttemptStatusTimeout:
    // 调用 ReportFailure
default:
    // 400：不支持的状态
}
```

不要把未知字符串直接转换后交给 Repository。强类型字段只是编译期提示，JSON 仍然可以传入任意字符串。

请求示例：

成功请求：

```json
{
  "worker_id": "worker-1",
  "instance_id": 3,
  "lease_token": "领取返回的真实Token",
  "status": "SUCCESS",
  "summary": "echo 执行成功",
  "result": {"message": "hello"}
}
```

失败请求：

```json
{
  "worker_id": "worker-1",
  "instance_id": 3,
  "lease_token": "领取返回的真实Token",
  "status": "TIMEOUT",
  "error_code": "DEADLINE_EXCEEDED",
  "error_message": "任务执行超过 timeout_seconds"
}
```

HTTP 仍从路径读取 Attempt ID；请求体不重复传 Attempt ID。继续使用 `http.MaxBytesReader`，并在 Service 限制错误字段。

`json:"result"` 只指定 JSON 名称，并不要求每种请求都传 result。缺少字符串字段时 Go 得到空字符串，缺少 RawMessage 时得到 nil。FAILED/TIMEOUT 缺少 result 没问题，因为失败 Service 不使用它；SUCCESS 缺少 result 则由成功 Service 拒绝。不要给 result 或 error_code 加无条件的 `binding:"required"`，那会误伤另一种合法请求。`omitempty` 控制编码时是否省略零值，也不能代替接收时的业务校验。

当前 RawMessage 配合 json.Valid 也接受显式 JSON null（它是合法 JSON 值），和缺少 result 得到 nil 不同。Builtin 实际返回的是对象；本节无需新增对象类型限制。

## 五、状态码与幂等

- JSON 语法、状态值、错误码、长度错误：400。
- Token/归属不匹配：400，避免泄露 Attempt 存在性。
- 已完成或状态不兼容：409。
- 数据库或事务失败：500。
- 同一种失败重复上报：200，Repository 幂等返回 nil。

`context.DeadlineExceeded` 只在 Worker Runner 中映射成 TIMEOUT；HTTP 客户端不应自行把任意错误标成 TIMEOUT。当前内部接口没有认证，LeaseToken 也不是 Worker 身份认证。

## 六、本节完成标准

由你完成：

1. 修正 Acquire 时间顺序、成功 Handler 的零 Attempt ID 和成功更新错误语义。
2. 接入 `WorkerRepository.CompleteFailure`。
3. 增加 `ReportFailure` Service。
4. 扩展统一 report 请求并分派 SUCCESS/FAILED/TIMEOUT。
5. 执行 `gofmt`、`go test ./...`、`go vet ./...`。

这次暂不写 Worker Runner。先手测失败/超时上报：同一终态重复请求不重复减槽位，错误 Token 不改三张表，成功后再报失败返回冲突。

## 七、Handler 分发的手写模板

你可以按下面顺序实现 `Report`，不要把它和已有的 `ReportSuccess` 混在一起：

```go
func (h *WorkerHandler) Report(c *gin.Context) {
    attemptID, err := strconv.ParseUint(c.Param("id"), 10, 64)
    if err != nil || attemptID == 0 {
        response.Error(c, h.logger, apperror.InvalidParams("Attempt ID 无效"))
        return
    }

    c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512*1024)
    var request ReportRequest
    if err := c.ShouldBindJSON(&request); err != nil {
        response.Error(c, h.logger, apperror.InvalidParams("请求 JSON 格式不正确"))
        return
    }

    var serviceErr error
    switch request.Status {
    case model.TaskAttemptStatusSuccess:
        serviceErr = h.service.ReportSuccess(c.Request.Context(), &service.ReportSuccessInput{
            WorkerID: request.WorkerID,
            InstanceID: request.InstanceID,
            AttemptID: attemptID,
            LeaseToken: request.LeaseToken,
            Summary: request.Summary,
            Result: request.Result,
        })
    case model.TaskAttemptStatusFailed, model.TaskAttemptStatusTimeout:
        serviceErr = h.service.ReportFailure(c.Request.Context(), &service.ReportFailureInput{
            WorkerID: request.WorkerID,
            InstanceID: request.InstanceID,
            AttemptID: attemptID,
            LeaseToken: request.LeaseToken,
            Status: request.Status,
            ErrorCode: request.ErrorCode,
            ErrorMessage: request.ErrorMessage,
        })
    default:
        response.Error(c, h.logger, apperror.InvalidParams("status 必须是 SUCCESS、FAILED 或 TIMEOUT"))
        return
    }

    if serviceErr != nil {
        response.Error(c, h.logger, serviceErr)
        return
    }
    response.Success(c, http.StatusOK, gin.H{"accepted": true})
}
```

这个模板需要你在 Handler 接口增加 `ReportFailure`，并在路由把原来的 `workerHandler.ReportSuccess` 改成 `workerHandler.Report`。旧的 `ReportSuccess` 方法可以暂时保留用于对照，但路由不能同时注册同一路径两次。

路由最终是：

```go
internalV1.POST("/workers/attempts/:id/report", workerHandler.Report)
```

Report 中不要转调 `h.ReportSuccess(c)`：请求体是读过一次就消耗的流，旧 Handler 会再次 ShouldBindJSON，通常读到 EOF。统一 Handler 只解析一次，然后直接调用两个 Service 方法，这也是 HTTP DTO 和 Service DTO 分开的理由。

Service 接口只是两个明确方法：

```go
ReportSuccess(ctx context.Context, input *service.ReportSuccessInput) error
ReportFailure(ctx context.Context, input *service.ReportFailureInput) error
```

最后，成功请求里的 `status` 必须显式写 `SUCCESS`。不要把失败字段塞到成功事务，也不要把 `result` 当字符串传递；`result` 应该是 JSON 对象、数组、数字或字符串等合法 JSON 值。
