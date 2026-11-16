# Attempt 续租：先完成一条能保护真实任务的 Server 链路

本节目标是让一个长任务在执行期间持续证明“我还活着，而且我仍然拥有这次 Attempt”。我们先完成 Server 侧的续租接口，并把领取时的租约截止时间写入数据库；下一节再把 Worker Runner 接上定时续租。

为了快速完成主线，本节暂时使用固定的 15 秒租约。等完整执行闭环跑通后，再把它提取到配置中。现在先关注真实故障能不能被正确处理。

## 一、先看实际场景：`sleep 60` 会发生什么

假设 Worker A 使用 `concurrency=1`，领取了一个 60 秒的 Builtin 任务：

```json
{
  "action": "sleep",
  "seconds": 60
}
```

如果没有 Attempt 租约，A 执行到第 8 秒时崩溃，Server 只能看到 Attempt 一直是 `RUNNING`。现在我们规定：租约 15 秒，Worker 每 5 秒续一次。

```text
10:00:00  Acquire 成功：HeartbeatAt=10:00:00，LeaseExpireAt=10:00:15
10:00:05  续租成功：HeartbeatAt=10:00:05，LeaseExpireAt=10:00:20
10:00:10  续租成功：HeartbeatAt=10:00:10，LeaseExpireAt=10:00:25
10:00:12  Worker A 崩溃
10:00:25  最后一份租约失效，后续 Reaper 才能接管
```

续租请求必须带四个事实：`AttemptID`、`InstanceID`、`WorkerID` 和 `LeaseToken`。只带 `AttemptID` 不够；`LeaseToken` 证明当前请求仍持有这次 Attempt 的执行权。

## 二、先修正一个不会被编译器发现的 bug

文件：`internal/service/task_service.go`。

当前 `validatePayload` 的最外层 `default` 应该是：

```go
default:
    return apperror.InvalidParams("task_type 只支持 HTTP 或 BUILTIN")
```

如果只调用 `apperror.InvalidParams(...)` 而不 `return`，函数会创建错误但丢掉它，随后继续执行并返回 `nil`。这是逻辑错误，`go build` 不会提醒。

## 三、让领取时写入租约截止时间

文件：`internal/repository/work_repository.go`。

在文件顶部常量区域增加：

```go
const attemptLeaseDuration = 15 * time.Second
```

在 `Acquire` 创建 `TaskAttempt` 前计算：

```go
leaseExpireAt := now.Add(attemptLeaseDuration)
```

然后在 `TaskAttempt` 初始化中补上：

```go
HeartbeatAt:   &now,
LeaseExpireAt: &leaseExpireAt,
```

这样每次真正领取任务时，数据库会同时保存上次续租时间和租约截止时间。`AutoMigrate` 启动时会为新字段补列。

## 四、Repository：实现一次安全续租

文件：`internal/repository/work_repository.go`。

增加输入结构：

```go
type RenewAttemptInput struct {
    WorkerID   string
    InstanceID uint64
    AttemptID  uint64
    LeaseToken string
}
```

增加错误变量：

```go
ErrAttemptLeaseRejected = errors.New("执行尝试不存在、状态不允许或租约凭证无效")
```

增加方法：

```go
func (r *WorkRepository) RenewAttempt(
    ctx context.Context,
    input *RenewAttemptInput,
) (*model.TaskAttempt, error) {
    if input == nil ||
        strings.TrimSpace(input.WorkerID) == "" ||
        input.InstanceID == 0 ||
        input.AttemptID == 0 ||
        strings.TrimSpace(input.LeaseToken) == "" {
        return nil, ErrAttemptLeaseRejected
    }

    now := time.Now().UTC()
    nextExpireAt := now.Add(attemptLeaseDuration)
    result := r.db.WithContext(ctx).
        Model(&model.TaskAttempt{}).
        Where(
            "id = ? AND task_instance_id = ? AND worker_id = ? AND lease_token = ? AND status = ? AND lease_expire_at > ?",
            input.AttemptID,
            input.InstanceID,
            input.WorkerID,
            input.LeaseToken,
            model.TaskAttemptStatusRunning,
            now,
        ).
        Updates(map[string]any{
            "heartbeat_at":    now,
            "lease_expire_at": nextExpireAt,
        })
    if result.Error != nil {
        return nil, fmt.Errorf("更新 Attempt 租约失败: %w", result.Error)
    }
    if result.RowsAffected != 1 {
        return nil, ErrAttemptLeaseRejected
    }

    return &model.TaskAttempt{
        ID:             input.AttemptID,
        TaskInstanceID: input.InstanceID,
        WorkerID:       input.WorkerID,
        Status:         model.TaskAttemptStatusRunning,
        HeartbeatAt:    &now,
        LeaseExpireAt:  &nextExpireAt,
    }, nil
}
```

`WHERE` 中的状态、token 和过期时间共同构成保护：已经成功/失败的 Attempt 不能复活，已经过期的旧 Worker 不能把租约重新延长。

## 五、Service：把数据库错误翻译成业务错误

文件：`internal/service/work_service.go`。

在 `WorkerRepository` 接口中增加：

```go
RenewAttempt(
    ctx context.Context,
    input *repository.RenewAttemptInput,
) (*model.TaskAttempt, error)
```

增加输入：

```go
type RenewAttemptInput struct {
    WorkerID   string
    InstanceID uint64
    AttemptID  uint64
    LeaseToken string
}
```

增加方法：

```go
func (s *WorkerService) RenewAttempt(
    ctx context.Context,
    input *RenewAttemptInput,
) (*model.TaskAttempt, error) {
    if input == nil ||
        strings.TrimSpace(input.WorkerID) == "" ||
        input.InstanceID == 0 ||
        input.AttemptID == 0 ||
        strings.TrimSpace(input.LeaseToken) == "" {
        return nil, apperror.InvalidParams("续租标识或租约凭证无效")
    }

    attempt, err := s.workerRepository.RenewAttempt(ctx, &repository.RenewAttemptInput{
        WorkerID: input.WorkerID, InstanceID: input.InstanceID,
        AttemptID: input.AttemptID, LeaseToken: input.LeaseToken,
    })
    if err != nil {
        if errors.Is(err, repository.ErrAttemptLeaseRejected) {
            return nil, apperror.TaskStateConflict("Attempt 租约无效或已经过期")
        }
        return nil, apperror.Internal(fmt.Errorf("Attempt 续租失败: %w", err))
    }
    return attempt, nil
}
```

Service 不接受 Worker 自己提交的截止时间。截止时间必须由 Server 计算，避免客户端时钟不一致。

## 六、Handler 和路由：让 Worker 真正能调用

文件：`internal/api/handler/worker_handler.go`。

在 `WorkerRegistrationService` 中增加：

```go
RenewAttempt(
    ctx context.Context,
    input *service.RenewAttemptInput,
) (*model.TaskAttempt, error)
```

增加请求结构：

```go
type RenewAttemptRequest struct {
    WorkerID   string `json:"worker_id"`
    InstanceID uint64 `json:"instance_id"`
    LeaseToken string `json:"lease_token"`
}
```

增加 `RenewAttempt` Handler：解析路径中的 Attempt ID，绑定请求体，调用 Service，并返回新的 `lease_expire_at`。核心调用如下：

```go
attempt, err := h.service.RenewAttempt(c.Request.Context(), &service.RenewAttemptInput{
    WorkerID: request.WorkerID,
    InstanceID: request.InstanceID,
    AttemptID: attemptID,
    LeaseToken: request.LeaseToken,
})
```

成功时返回：

```go
response.Success(c, http.StatusOK, gin.H{
    "attempt_id":      attempt.ID,
    "heartbeat_at":    attempt.HeartbeatAt,
    "lease_expire_at": attempt.LeaseExpireAt,
})
```

在 `internal/api/router.go` 注册：

```go
internalV1.POST(
    "/workers/attempts/:id/heartbeat",
    workerHandler.RenewAttempt,
)
```

请求示例：

```http
POST /internal/v1/workers/attempts/42/heartbeat
Content-Type: application/json

{
  "worker_id": "worker-a",
  "instance_id": 7,
  "lease_token": "领取时 Server 返回的真实 token"
}
```

## 七、本节怎么验收

不写自动化测试，先执行：

```powershell
gofmt -w internal/service/task_service.go internal/model/task_attempt.go internal/repository/work_repository.go internal/service/work_service.go internal/api/handler/worker_handler.go internal/api/router.go
go build ./...
```

然后启动 Server，让 `AutoMigrate` 增加 `lease_expire_at` 列。手工流程：

1. 创建并手动运行一个 `sleep` 任务。
2. 调用 Acquire，记录 `attempt_id`、`instance_id` 和 `lease_token`。
3. 查询数据库，确认 `status=RUNNING`、`heartbeat_at` 有值、`lease_expire_at` 大约比当前时间晚 15 秒。
4. 在 15 秒内调用 Attempt heartbeat，确认 `lease_expire_at` 被推迟。
5. 使用错误 token 调用一次，确认返回冲突，数据库截止时间没有变化。
6. 等租约过期后再调用一次，确认仍被拒绝。

本节完成后，Server 具备接受一次合法续租的能力，但 Worker Runner 还没有自动发送续租；下一节再把 Client 和 `runOne` 接起来。
