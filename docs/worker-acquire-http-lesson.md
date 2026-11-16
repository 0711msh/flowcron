# Worker 领取：心跳新鲜度与 HTTP 接线

本节仍是手把手指导，不修改 Go 源码。开始前你已经完成了 Service 领取方法，但 Repository 还需要收尾；请按下面顺序修改和自检。

## 一、先理解这次要解决的窗口

系统里有两个时间机制：

```text
Worker 心跳 → workers.last_heartbeat_at
Monitor 周期扫描 → 把过期 ONLINE 改成 OFFLINE
Acquire 领取 → 检查 Worker 是否允许占用并发槽位
```

如果超时时间是 30 秒，Monitor 每 10 秒扫描，那么 Worker 过期后的 0～10 秒内，数据库状态可能仍是 ONLINE。只依赖 Monitor，领取请求就可能把任务分配给实际上已经失联的 Worker。

所以 Acquire 必须在已经 `FOR UPDATE` 锁住 Worker 行之后再次判断：

```text
last_heartbeat_at >= now - heartbeat_timeout
```

检查必须放在锁内。这样当前领取事务与心跳更新、离线扫描会通过同一行锁协调；不能先在事务外查询 Worker，再慢慢领取。超时时间必须来自同一份配置，不能在 Repository 里写死 30 秒，否则 Monitor 与 Acquire 的判断标准会漂移。

这不是租约过期恢复。它只保护“谁可以领取新任务”；Attempt 的续租、过期回收和重试仍属于后续阶段。

## 二、先修 Repository 当前三个问题

文件：`internal/repository/work_repository.go`。

### 1. 区分“不存在”和真正的数据库错误

当前代码是：

```go
if err != nil {
    return ErrWorkerNotFound
}
```

这会把连接断开、SQL 语法错误、上下文取消都伪装成“不存在”。改成：

```go
if errors.Is(err, gorm.ErrRecordNotFound) {
    return ErrWorkerNotFound
}
if err != nil {
    return fmt.Errorf("查询 Worker 失败: %w", err)
}
```

你已经导入 `errors`，并已定义哨兵错误；这里要用 `errors.Is`，不要用 `err ==`。

### 2. 容量满是正常空结果

把：

```go
if worker.CurrentRunning >= worker.MaxConcurrency {
    return fmt.Errorf("Worker 容量不足")
}
```

改成：

```go
if worker.CurrentRunning >= worker.MaxConcurrency {
    return nil
}
```

容量暂时没有可用槽位不是服务器故障。Service 会得到空切片，Worker 按自己的轮询间隔稍后再试。

### 3. 使用 Attempt 作为成功标记

事务结束后的判断改为：

```go
if attempt == nil {
    return []*AcquireTaskResult{}, nil
}
```

并把实例状态更新的判断改成 `result.RowsAffected != 1`。数据库更新的正确性要求是“恰好更新一行”，不是“至少更新一行”。

实例查询的 NotFound 分支也统一为：

```go
if errors.Is(err, gorm.ErrRecordNotFound) {
    return nil
}
```

## 三、把心跳超时传进领取事务

推荐让 Repository 接收一个已经计算好的截止时间，而不是接收 `time.Duration` 后在数据库层自行取当前时间。这样一次请求只使用一个时间基准，容易推理和手工复现。

把接口和实现签名从：

```go
Acquire(ctx context.Context, workerID string, limit int, now time.Time)
```

改成：

```go
Acquire(
    ctx context.Context,
    workerID string,
    limit int,
    now time.Time,
    heartbeatCutoff time.Time,
) ([]*repository.AcquireTaskResult, error)
```

Repository 接口和 `WorkRepository.Acquire` 必须同时修改，Service 调用处也必须同步修改。截止时间由 Service 计算：

```go
now := time.Now().UTC()
heartbeatCutoff := now.Add(-s.heartbeatTimeout)
results, err := s.workerRepository.Acquire(
    ctx, workerID, 1, now, heartbeatCutoff,
)
```

因此 `WorkerService` 增加字段：

```go
heartbeatTimeout time.Duration
```

构造函数改为接收该值，并在 `main` 中用已有配置的 `config.Scheduler.HeartbeatTimeout()` 传入。这样 Monitor 和 Acquire 使用同一配置来源。

在 Repository 锁定并确认 Worker 查询无错误、状态为 ONLINE 后，增加：

```go
if worker.LastHeartbeatAt.Before(heartbeatCutoff) {
    return ErrWorkerUnavailable
}
```

边界含义是：恰好等于 cutoff 仍算新鲜；早于 cutoff 才算过期。这里不更新 Worker 状态，因为状态转换由 Monitor 负责，Acquire 只拒绝本次领取。

Service 构造函数的调用点只有 `cmd/server/main.go`；这是正常的依赖注入变化。

2026-10-12 修正：Service 提前计算的截止时间可能在等待 Worker 行锁时变旧，需在获取锁之后刷新时间再检查，局部修改见 `builtin-executor-lesson.md`。此前“Repository 不能取当前时间”的指导过于绝对；后续可注入时钟，但判断必须使用实际拿到锁之后的时间。

## 四、接 Handler：通信协议和分层边界

文件：`internal/api/handler/worker_handler.go`。

当前 `WorkerRegistrationService` 只有 Register 和 Heartbeat。增加 Acquire：

```go
Acquire(
    ctx context.Context,
    input *service.AcquireTaskInput,
) (*service.AcquireTaskOutput, error)
```

增加请求结构：

```go
type AcquireWorkerRequest struct {
    WorkerID string `json:"worker_id"`
}
```

增加 Handler 方法：

```go
func (h *WorkerHandler) Acquire(c *gin.Context) {
    var request AcquireWorkerRequest
    if err := c.ShouldBindJSON(&request); err != nil {
        response.Error(c, h.logger,
            apperror.InvalidParams("请求 JSON 格式不正确"))
        return
    }

    output, err := h.service.Acquire(
        c.Request.Context(),
        &service.AcquireTaskInput{WorkerID: request.WorkerID},
    )
    if err != nil {
        response.Error(c, h.logger, err)
        return
    }
    response.Success(c, http.StatusOK, output)
}
```

Handler 只负责 JSON 绑定、调用 Service 和统一响应；不能在 Handler 里查数据库、检查 Worker 状态或生成租约凭证。

## 五、接路由和启动依赖

文件：`internal/api/router.go`。在已有 Worker 路由旁增加：

```go
internalV1.POST("/workers/acquire", workerHandler.Acquire)
```

文件：`cmd/server/main.go`。将：

```go
workService := service.NewWorkerService(workRepository)
```

改为：

```go
workService := service.NewWorkerService(
    workRepository,
    config.Scheduler.HeartbeatTimeout(),
)
```

这体现依赖注入：Service 不读取全局配置，也不自己加载 YAML；启动层负责把配置传给业务对象。

## 六、手工验收流程

先执行 `gofmt`，再执行 `go test ./...` 和 `go vet ./...`。之后用真实 MySQL 手测，不把编译通过当成事务验收。

建议按下面顺序观察数据库：

1. 注册 `worker-a`，支持 `BUILTIN`，`max_concurrency=1`。
2. 创建并运行一个 BUILTIN 任务实例，确认实例为 `PENDING`。
3. 调用 `POST /internal/v1/workers/acquire`，响应应为 `items` 数组，包含 `instance_id`、`attempt_id`、`payload` 和非空 `lease_token`。
4. 查询数据库：实例变为 `RUNNING`，新增一条 `RUNNING` Attempt，`workers.current_running` 从 0 变 1。
5. 再次领取：响应为 `{"items":[]}`，不会新增 Attempt。
6. 把 Worker 的 `last_heartbeat_at` 改成超时以前但状态仍保持 ONLINE，再领取：应返回 Worker 不可领取的业务错误，不会创建 Attempt；过期不是容量满。
7. 把 Worker 改成 `OFFLINE` 再领取：应返回业务错误，不应创建 Attempt。
8. 用不支持的任务类型创建 PENDING 实例，再让只支持 BUILTIN 的 Worker 领取：应为空数组，实例保持 PENDING。

同时检查：历史 `GET /api/v1/task-instances/:id/attempts` 的响应不应出现 `lease_token`。领取接口是唯一暂时暴露凭证的接口。

## 七、当前边界

本节完成后，阶段 6 的“主动拉取与基本分配”才形成可手测闭环，但仍未完成：Worker 内部认证、真正执行器、结果上报、续租、租约过期恢复、重试和幂等。`/internal` 不是安全边界，开发环境之外不要直接暴露。

