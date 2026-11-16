# 结果上报第二步：Service 与 HTTP 接口

日期：2026-10-12。本文供你手工编写 Go 代码；导师只修改 Markdown。

## 一、先整体理解这次开发

上一节的 Repository 已经负责数据库事务：确认 Worker、Instance、Attempt 和 `lease_token` 的归属，成功时同时更新三张表。

这一节把它接到 HTTP，但仍然不接 Worker Runner。完整边界是：

```text
HTTP JSON
→ Handler 只负责解析请求和返回响应
→ Service 校验协议、限制大小、映射业务错误
→ Repository 事务负责锁和状态转换
→ 返回统一响应
```

不要让 Handler 直接调用 GORM，也不要让 Repository 读取 Gin Context。这样以后除了 HTTP，还可以让真正的 Worker 客户端、消息消费者或后台恢复器复用 Service。

## 二、先修上一节遗留问题

在 `Acquire` 的心跳比较中，平移截止时间后补：

```go
now = checkTime
```

在 `CompleteSuccess` 一开始补 nil 保护，否则空指针会让 HTTP 请求触发 panic：

```go
if input == nil {
    return fmt.Errorf("成功上报输入不能为空")
}
```

锁 Worker 查不到时返回统一的 `ErrAttemptReportRejected`，不要让它变成“Worker 不存在”分支；上报请求的安全语义是“归属或凭证不匹配”，不向调用者泄露具体差异：

```go
if errors.Is(err, gorm.ErrRecordNotFound) {
    return ErrAttemptReportRejected
}
```

`TaskAttempt` 模型没有 `UpdatedAt` 字段，删除 Attempt 更新 map 中的：

```go
"updated_at": now,
```

成功完成时间必须写入已有的 `finished_at`：

```go
"finished_at": now,
```

这一步很重要：GORM 对不存在的列会生成 SQL 错误；不修的话真实上报事务会回滚。

## 三、设计 Service 输入

在 `internal/service/work_service.go` 中，增加 Repository 接口方法：

```go
CompleteSuccess(ctx context.Context, input *repository.CompleteSuccessInput) error
```

这里可以继续复用 `WorkerRepository` 接口，因为已有 `WorkerService` 管理 Worker 相关用例。虽然名字略宽，当前项目规模下不必为了一个方法马上拆接口。

增加 Service 输入：

```go
type ReportSuccessInput struct {
    WorkerID   string
    InstanceID uint64
    AttemptID  uint64
    LeaseToken string
    Summary    string
    Result     json.RawMessage
}
```

Service 方法：

```go
func (s *WorkerService) ReportSuccess(
    ctx context.Context,
    input *ReportSuccessInput,
) error {
    if input == nil {
        return apperror.InvalidParams("上报输入不能为空")
    }

    workerID := strings.TrimSpace(input.WorkerID)
    token := strings.TrimSpace(input.LeaseToken)
    if workerID == "" || len(workerID) > 128 ||
        input.InstanceID == 0 || input.AttemptID == 0 || token == "" {
        return apperror.InvalidParams("上报标识或租约凭证无效")
    }
    if len(input.Summary) > 4096 {
        return apperror.InvalidParams("结果摘要不能超过 4096 字节")
    }
    if len(input.Result) == 0 || len(input.Result) > 64*1024 ||
        !json.Valid(input.Result) {
        return apperror.InvalidParams("执行结果必须是合法 JSON 且不超过 64 KiB")
    }

    err := s.workerRepository.CompleteSuccess(ctx, &repository.CompleteSuccessInput{
        WorkerID: workerID, InstanceID: input.InstanceID, AttemptID: input.AttemptID,
        LeaseToken: token, Summary: input.Summary, Result: input.Result,
    })
    if err != nil {
        switch {
        case errors.Is(err, repository.ErrAttemptReportRejected):
            return apperror.InvalidParams("上报归属或租约凭证无效")
        case errors.Is(err, repository.ErrAttemptStateConflict):
            return apperror.TaskStateConflict("执行尝试当前状态不允许成功上报")
        default:
            return apperror.Internal(fmt.Errorf("成功上报失败: %w", err))
        }
    }
    return nil
}
```

这里再次校验长度和 JSON 是有意的：Repository 是防线，Service 是协议入口。两层规则暂时相同，后续应抽成共享常量，避免限制漂移。

## 四、设计 HTTP 请求

在 `worker_handler.go` 增加 Handler 接口方法：

```go
ReportSuccess(ctx context.Context, input *service.ReportSuccessInput) error
```

增加请求结构：

```go
type ReportSuccessRequest struct {
    WorkerID   string          `json:"worker_id"`
    InstanceID uint64          `json:"instance_id"`
    LeaseToken string          `json:"lease_token"`
    Summary    string          `json:"summary"`
    Result     json.RawMessage `json:"result"`
}
```

记得在 Handler import 增加 `encoding/json` 和 `strconv`。AttemptID 只从路径读取，请求体不再重复携带。

增加方法：

```go
func (h *WorkerHandler) ReportSuccess(c *gin.Context) {
    attemptID, err := strconv.ParseUint(c.Param("id"), 10, 64)
    if err != nil || attemptID == 0 {
        response.Error(c, h.logger, apperror.InvalidParams("Attempt ID 无效"))
        return
    }
    // 结果本身限 64 KiB，整个 JSON 请求预留转义和其他字段空间。
    c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512*1024)
    var request ReportSuccessRequest
    if err := c.ShouldBindJSON(&request); err != nil {
        response.Error(c, h.logger,
            apperror.InvalidParams("请求 JSON 格式不正确"))
        return
    }

    err = h.service.ReportSuccess(c.Request.Context(), &service.ReportSuccessInput{
        WorkerID: request.WorkerID, InstanceID: request.InstanceID,
        AttemptID: attemptID, LeaseToken: request.LeaseToken,
        Summary: request.Summary, Result: request.Result,
    })
    if err != nil {
        response.Error(c, h.logger, err)
        return
    }
    response.Success(c, http.StatusOK, gin.H{"accepted": true})
}
```

返回 `accepted: true` 而不是把三张表重新查询后返回，避免增加事务外读造成新的竞态。Worker 只需要知道 Server 接受了结果。

## 五、接入路由

在 `internal/api/router.go` 的内部 Worker 路由组中增加：

```go
internalV1.POST(
    "/workers/attempts/:id/report",
    workerHandler.ReportSuccess,
)
```

上面的 Handler 已经把路径 ID 作为唯一来源，避免客户端在路径和正文中提交两个不同 ID。本版 report 只接受成功结果；失败/超时协议下一节设计，Worker Runner 尚未启用，不要用它上报失败任务。

假设领取返回 AttemptID=7，请求 `POST /internal/v1/workers/attempts/7/report`，正文为（标识和 Token 用实际领取结果替换）：

```json
{
  "worker_id": "worker-1",
  "instance_id": 3,
  "lease_token": "这里填领取返回的真实Token",
  "summary": "echo 执行成功",
  "result": {"message": "hello"}
}
```

`result` 是 JSON 对象，不是包含 JSON 文本的字符串。手工提交这个请求只验收上报事务，不能证明执行器实际执行过任务。

## 六、状态码和安全边界

- JSON 格式错误、ID 缺失、JSON 结果非法：400。
- Token/归属不匹配：当前统一按 400 处理，避免暴露 Attempt 是否存在；以后可改成 401/403，但必须统一安全语义。
- Attempt 或 Instance 已经进入不兼容状态：409。
- 数据库故障、事务失败：500，客户端不看到底层 SQL 和 Token。

当前 `/internal` 仍没有认证。`lease_token` 是执行归属凭证，不是 Worker 注册认证。上线前必须增加 Worker 身份认证或 mTLS，否则知道 Token 的请求方仍可调用内部接口。

## 七、本节完成标准

你完成代码后运行：

```powershell
gofmt -w internal/repository/work_repository.go internal/service/work_service.go internal/api/handler/worker_handler.go internal/api/router.go
go test ./...
go vet ./...
```

仍然不要求单元测试。之后用真实 MySQL 手测：

1. 领取一个实例，使用返回的四个标识上报成功，确认 Attempt/Instance 都是 SUCCESS，Worker 运行数减一。
2. 原样重复请求，确认仍成功且运行数不再减少。
3. 修改 Token，确认返回错误且三张表不变。
4. 使用非法路径 ID、缺少结果或超长摘要，确认返回参数错误。其他终态冲突等失败/超时流程接好后再验收，不要求手工改库造状态。

下一步才是把 Worker Runner 接上：轮询 Acquire、按 TaskType 选择 Executor、创建任务超时 Context、执行并调用 ReportSuccess。失败、超时、租约续期和重试还会单独设计，不能在本节假装已经完成。
