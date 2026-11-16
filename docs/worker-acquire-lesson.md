# Worker 单任务领取：修正当前事务草稿

更新日期：2026-10-09。以下代码供学习后手工修改 Go 文件，不代表实现已经验收。

## 先理解本节流程

Worker 的一条领取请求必须同时改变三个事实：Instance 进入 RUNNING、产生一条 RUNNING Attempt、Worker 占用一个并发槽位。这三件事在同一个 MySQL 事务中完成；任何一步失败都回滚。

锁顺序固定为 Worker -> Instance。同一个 Worker 的多个请求通过 Worker 行锁串行检查容量；不同 Worker 通过实例 SKIP LOCKED 跳过其他事务占用的任务。

本节保留现有 Acquire 方法名和参数，limit 只接受 1。没有任务、没有容量或 Worker 没有声明任何支持类型时返回空切片和 nil error。只有 ONLINE 可以领取；未知 Worker、状态冲突和数据库错误分开表达。

## 为什么原代码不能工作

1. 多行函数调用最后一个参数后需要逗号：`func(tx *gorm.DB) error { ... },`。更简单的形式是直接以 `})` 结束 Transaction 调用。
2. `err` 和 `result` 在同一作用域已经声明后，后续赋值要使用 `=`。`:=` 至少需要引入一个新的变量。
3. `attempt := ...` 位于回调内部，回调外不能访问。用回调外声明的结果切片接收成功结果。
4. Go 没有 `math.RandString`。租约凭证用 `crypto/rand` 生成随机字节，再用 hex 编码。
5. 构造结构体只是创建内存对象，必须调用 `tx.Create(attempt)` 才会插入数据库。这里使用 tx，避免绕过事务。
6. 没有候选实例时应返回空切片，不能在外层返回 ID 为 0 的 Instance。
7. 传入 now 后不要在回调内重新声明同名时间；统一使用本次调用时间。

## 修改 Repository

在 `internal/repository/work_repository.go` 中增加导入（已有导入不要重复）：

```go
"crypto/rand"
"encoding/hex"
"encoding/json"
"errors"
```

在文件的类型定义附近增加错误值。后续 Service 用 errors.Is 识别，数据库层不需要依赖 HTTP 错误包：

```go
var (
    ErrWorkerNotFound = errors.New("Worker 不存在")
    ErrWorkerUnavailable = errors.New("Worker 当前状态不允许领取任务")
)
```

将当前 Acquire 方法整理为下面的版本。先逐段理解，再复制到 Go 文件：

```go
func (r *WorkRepository) Acquire(
    ctx context.Context,
    workerID string,
    limit int,
    now time.Time,
) ([]*AcquireTaskResult, error) {
    if limit != 1 {
        return nil, fmt.Errorf("当前仅支持每次领取一个任务")
    }
    now = now.UTC()
    items := make([]*AcquireTaskResult, 0)

    err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
        var worker model.Worker
        err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
            Where("worker_id = ?", workerID).
            First(&worker).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return ErrWorkerNotFound
        }
        if err != nil {
            return fmt.Errorf("查询 Worker 失败: %w", err)
        }
        if worker.Status != model.WorkerStatusOnline {
            return ErrWorkerUnavailable
        }
        if worker.CurrentRunning >= worker.MaxConcurrency {
            return nil
        }

        var taskTypes []model.TaskType
        if err := json.Unmarshal(worker.SupportedTaskTypes, &taskTypes); err != nil {
            return fmt.Errorf("解析 Worker 支持类型失败: %w", err)
        }
        if len(taskTypes) == 0 {
            return nil
        }

        var instance model.TaskInstance
        err = tx.Clauses(clause.Locking{
            Strength: "UPDATE",
            Options: "SKIP LOCKED",
        }).Where("status = ? AND task_type IN ?",
            model.TaskInstanceStatusPending, taskTypes).
            Order("scheduled_at ASC, id ASC").
            First(&instance).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return nil
        }
        if err != nil {
            return fmt.Errorf("查询待领取实例失败: %w", err)
        }

        // 第一版不做重试恢复，遇到已有 Attempt 的 PENDING 实例先拒绝。
        var attemptCount int64
        if err := tx.Model(&model.TaskAttempt{}).
            Where("task_instance_id = ?", instance.ID).
            Count(&attemptCount).Error; err != nil {
            return fmt.Errorf("检查已有 Attempt 失败: %w", err)
        }
        if attemptCount != 0 {
            return fmt.Errorf("实例 %d 已有 Attempt，当前尚未支持重试领取", instance.ID)
        }

        tokenBytes := make([]byte, 32)
        if _, err := rand.Read(tokenBytes); err != nil {
            return fmt.Errorf("生成租约凭证失败: %w", err)
        }
        attempt := &model.TaskAttempt{
            TaskInstanceID: instance.ID,
            AttemptNo: 1,
            WorkerID: worker.WorkerID,
            LeaseToken: hex.EncodeToString(tokenBytes),
            Status: model.TaskAttemptStatusRunning,
            StartedAt: &now,
            HeartbeatAt: &now,
        }
        if err := tx.Create(attempt).Error; err != nil {
            return fmt.Errorf("创建 Attempt 失败: %w", err)
        }

        result := tx.Model(&model.TaskInstance{}).
            Where("id = ? AND status = ?",
                instance.ID, model.TaskInstanceStatusPending).
            Updates(map[string]any{
                "status": model.TaskInstanceStatusRunning,
                "started_at": now,
            })
        if result.Error != nil {
            return fmt.Errorf("更新实例状态失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return fmt.Errorf("实例状态发生冲突")
        }

        result = tx.Model(&model.Worker{}).
            Where("worker_id = ? AND status = ? AND current_running < max_concurrency",
                worker.WorkerID, model.WorkerStatusOnline).
            Updates(map[string]any{
                "current_running": gorm.Expr("current_running + ?", 1),
                "updated_at": now,
            })
        if result.Error != nil {
            return fmt.Errorf("更新 Worker 并发数失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return fmt.Errorf("Worker 并发容量发生冲突")
        }

        instance.Status = model.TaskInstanceStatusRunning
        instance.StartedAt = &now
        items = append(items, &AcquireTaskResult{
            Instance: &instance,
            Attempt: attempt,
        })
        return nil
    })
    if err != nil {
        return nil, fmt.Errorf("领取任务失败: %w", err)
    }
    return items, nil
}
```

## 返回值与租约

items 在事务外声明，所以回调可以填充它，提交成功后再返回。如果事务提交失败，外层先检查 err 并返回 nil，不能把未成功提交的结果交给 Worker。

现有 TaskAttempt.LeaseToken 的 json 标签为 `-`，因此直接将 Attempt 序列化不会把 token 返回给 Worker。下一节需要独立的领取响应 DTO，显式包含 lease_token；历史 Attempt 查询继续隐藏它。

目前 token 是执行尝试的凭证，还没有实现过期时间、续租、回收和结果校验，因此本节不能宣称已经完成租约系统。

## 本轮边界与下一步

保持 Service 中现有 Acquire 接口声明与 Repository 签名一致。本轮先修好 Repository，不新增 HTTP 路由。

下一节会在锁住 Worker 后检查 last_heartbeat_at 的新鲜度，避免 Monitor 尚未扫描时过期 ONLINE Worker 领取任务，并编写 Service 错误转换、响应 DTO 和 HTTP 路由。

ScheduledAt 当前标签前导空格合法，不是编译错误；如需索引可整理为 `gorm:"index" json:"scheduled_at"`，该索引属于查询优化，不是本轮编译修复的前置条件。

完成代码后，可对手工修改的 Go 文件执行 gofmt，然后运行 `go test ./...` 和 `go vet ./...`。这些是编译/静态检查；实际 MySQL 事务和并发行为仍待后续手工验收。
