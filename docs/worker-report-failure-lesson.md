# 结果上报第三步：失败与超时的 Repository 事务

日期：2026-10-13。本文供你手工编写 Go 代码；导师只修改 Markdown。

## 一、先核对上一节

你已经接好成功上报的 Repository、Service、Handler 和路由，并修正了空输入、完成时间和 Worker 不存在的错误语义。本轮 `go test ./...`、`go vet ./...` 均通过，各包无测试文件，所以仅确认编译与静态检查。

真实 MySQL 成功上报和重复上报的验收结果尚未记录。下面指出的问题不是编译能发现的：

### 1. 领取时间的赋值顺序

你目前先赋值 `now = checkTime`，再计算 `checkTime.Sub(now)`，后者恒为零。因此等待 Worker 行锁时过去的时间没有被加进截止时间。

把这几行整理为以下顺序，不要保留另一处旧的 `now = checkTime`：

```go
checkTime := time.Now().UTC()
heartbeatCutoff = heartbeatCutoff.Add(checkTime.Sub(now))
now = checkTime
if worker.LastHeartbeatAt.Before(heartbeatCutoff) {
    return ErrWorkerUnavailable
}
```

第一步计算“锁后时刻与锁前时刻的差”；第二步平移截止时间；第三步更新后续落库时间。先更新 now 就失去了旧时间，自然算不出等待时长。

### 2. 两个小的一致性修正

在 ReportSuccess Handler 的路径解析处使用：

```go
if err != nil || attemptID == 0 {
    response.Error(c, h.logger, apperror.InvalidParams("Attempt ID 无效"))
    return
}
```

目前 Service 已拒绝零 ID，不是能绕过校验的问题；这里让 Handler 更早拒绝无效路径。

在 CompleteSuccess 的 Attempt 更新之后，如果 `RowsAffected != 1`，建议返回 `ErrAttemptStateConflict`，与“预期 RUNNING 状态更新失败”一致。凭证不匹配已经在锁定 Attempt 时处理，不必再次归为凭证拒绝。

## 二、这节究竟解决什么问题

执行器不仅会返回成功结果，也会返回错误：Payload 不合法、HTTP 调用失败、任务超时等。

目前完整成功路径是：

```text
Acquire → 创建 RUNNING Attempt → Executor 成功
→ ReportSuccess → Attempt 和 Instance 成功 → 释放 Worker 槽位
```

但如果执行失败只打印日志，数据库仍是 RUNNING，运行数也不会减少。长此以往 Worker 会认为自己永远满负荷，不能再领任务。

本节增加失败与超时的数据库收尾，下一节接 Service 和 HTTP，再开始写 Worker 客户端及 Runner。每次只推进一层，不要求你自己拼凑缺少的代码。

## 三、先理解状态、错误和重试

### Attempt 与 Instance 各表示什么

Attempt 是某个 Worker 的一次执行，Instance 是这次任务运行的整体过程。成功时两者都成功；支持重试之后，Attempt 失败不一定等于 Instance 最终失败，因为 Instance 可能等待下一次尝试。

当前尚未实现重试，先采用明确的临时规则：

| 发生的事 | Attempt 终态 | Instance 终态 |
| --- | --- | --- |
| 执行器返回普通错误 | FAILED | FAILED |
| 任务执行 Context 超时 | TIMEOUT | TIMEOUT |

两种结果都释放一个 Worker 槽位。

虽然实例已有 MaxRetry 字段，但目前 Acquire 只创建 AttemptNo=1，并且拒绝已有 Attempt 的实例。因此本节不根据 MaxRetry 自动重试；这是尚未实现的规划能力，不是字段失效。不要把失败实例改回 PENDING，否则下次领取会因已有 Attempt 被拒绝。开发验收先使用 MaxRetry=0 的任务，避免误以为已经支持重试。

### 状态与错误原因不是一回事

Status 用于状态机；ErrorCode 用于机器分类；ErrorMessage 用于排查。

例如超时可以记录：

```text
Status       = TIMEOUT
ErrorCode    = DEADLINE_EXCEEDED
ErrorMessage = 任务执行超过 timeout_seconds
```

普通失败可以记录 EXECUTION_FAILED。不要用“ErrorMessage 包含 timeout”来识别超时，错误文本会变化。未来 Runner 使用 `errors.Is(err, context.DeadlineExceeded)` 判断。

Worker 进程停止导致的 `context.Canceled` 不等于用户取消。停止、任务超时、用户取消有不同含义，本节不新增 CANCELED 上报，也不让 Runner 在本节启动。

### 为什么也要幂等

Server 可能已经提交失败结果，却没把响应送回 Worker。Worker 会重发。重复同一种终态应返回成功，不能再次扣减运行数，也不能覆盖第一次的错误信息。

FAILED 重发 FAILED：接受；TIMEOUT 重发 TIMEOUT：接受。FAILED 再报 TIMEOUT、SUCCESS 再报 FAILED：冲突。这里采用第一次合法终态获胜，不比较重复请求正文是否完全相同。

## 四、完整流程与边界

```text
输入校验（只允许 FAILED/TIMEOUT）
→ 事务锁 Worker
→ 事务锁 Instance
→ 按 AttemptID/InstanceID/WorkerID/Token 锁 Attempt
→ 已经是同一种终态：直接返回成功
→ 否则要求 Attempt 和 Instance 都是 RUNNING
→ 更新 Attempt 状态、完成时间和错误字段
→ 更新 Instance 状态和完成时间
→ Worker current_running 减一
→ 提交
```

锁顺序和成功上报一样：Worker → Instance → Attempt。不要加 SKIP LOCKED：这里只处理一个确定的 Attempt，应该等正在进行的收尾完成后重新判断，而不是跳过它。

Worker 可以是 DRAINING/OFFLINE。在线状态用于控制新领取；只要已有 Attempt 的状态和 Token 仍有效，就允许收尾。将来恢复器撤销旧 Attempt 后，再靠状态和租约约束拒绝迟到上报。当前没有过期租约机制，不能声称已完成故障恢复。

## 五、第一步：添加输入结构

编辑 `internal/repository/work_repository.go`，放在 CompleteSuccessInput 附近：

```go
type CompleteFailureInput struct {
    WorkerID     string
    InstanceID   uint64
    AttemptID    uint64
    LeaseToken   string
    Status       model.TaskAttemptStatus
    ErrorCode    string
    ErrorMessage string
}
```

Status 是强类型字符串，但它仍能装入任意字符串，所以方法必须明确限制 FAILED/TIMEOUT。

本节用现有 ErrAttemptReportRejected 和 ErrAttemptStateConflict。后者的文字目前写“成功上报”，你可以改为通用说明，变量名不变：

```go
ErrAttemptStateConflict = errors.New("执行尝试状态不允许本次上报")
```

## 六、第二步：添加完整方法

当前文件已经有下面代码需要的 import，不需要新增第三方包。先读完锁定和状态判断，再依次手写三个更新块。

```go
func (r *WorkRepository) CompleteFailure(
    ctx context.Context,
    input *CompleteFailureInput,
) error {
    if input == nil {
        return fmt.Errorf("失败上报输入不能为空")
    }
    if strings.TrimSpace(input.WorkerID) == "" ||
        input.InstanceID == 0 || input.AttemptID == 0 ||
        strings.TrimSpace(input.LeaseToken) == "" {
        return fmt.Errorf("失败上报缺少必要标识或凭证")
    }

    var instanceStatus model.TaskInstanceStatus
    switch input.Status {
    case model.TaskAttemptStatusFailed:
        instanceStatus = model.TaskInstanceStatusFailed
    case model.TaskAttemptStatusTimeout:
        instanceStatus = model.TaskInstanceStatusTimeout
    default:
        return fmt.Errorf("失败上报只支持 FAILED 或 TIMEOUT")
    }
    if strings.TrimSpace(input.ErrorCode) == "" || len(input.ErrorCode) > 64 {
        return fmt.Errorf("ErrorCode 必须非空且不超过 64 字节")
    }
    if len(input.ErrorMessage) > 4096 {
        return fmt.Errorf("ErrorMessage 不能超过 4096 字节")
    }

    err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
        var worker model.Worker
        err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
            Where("worker_id = ?", input.WorkerID).
            First(&worker).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return ErrAttemptReportRejected
        }
        if err != nil {
            return fmt.Errorf("锁定失败上报 Worker 失败: %w", err)
        }

        var instance model.TaskInstance
        err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
            Where("id = ?", input.InstanceID).
            First(&instance).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return ErrAttemptReportRejected
        }
        if err != nil {
            return fmt.Errorf("锁定失败上报实例失败: %w", err)
        }

        var attempt model.TaskAttempt
        err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
            Where(
                "id = ? AND task_instance_id = ? AND worker_id = ? AND lease_token = ?",
                input.AttemptID, input.InstanceID, input.WorkerID, input.LeaseToken,
            ).First(&attempt).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return ErrAttemptReportRejected
        }
        if err != nil {
            return fmt.Errorf("锁定失败上报 Attempt 失败: %w", err)
        }

        if attempt.Status == input.Status && instance.Status == instanceStatus {
            return nil
        }
        if attempt.Status != model.TaskAttemptStatusRunning ||
            instance.Status != model.TaskInstanceStatusRunning {
            return ErrAttemptStateConflict
        }

        now := time.Now().UTC()
        result := tx.Model(&model.TaskAttempt{}).
            Where(
                "id = ? AND status = ? AND lease_token = ?",
                attempt.ID, model.TaskAttemptStatusRunning, input.LeaseToken,
            ).Updates(map[string]any{
                "status":        input.Status,
                "finished_at":   now,
                "error_code":    input.ErrorCode,
                "error_message": input.ErrorMessage,
            })
        if result.Error != nil {
            return fmt.Errorf("保存 Attempt 失败结果失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return ErrAttemptStateConflict
        }

        result = tx.Model(&model.TaskInstance{}).
            Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusRunning).
            Updates(map[string]any{
                "status":      instanceStatus,
                "finished_at": now,
            })
        if result.Error != nil {
            return fmt.Errorf("保存实例失败结果失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return ErrAttemptStateConflict
        }

        result = tx.Model(&model.Worker{}).
            Where("worker_id = ? AND current_running > 0", worker.WorkerID).
            Updates(map[string]any{
                "current_running": gorm.Expr("current_running - ?", 1),
                "updated_at":      now,
            })
        if result.Error != nil {
            return fmt.Errorf("释放失败任务 Worker 槽位失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return fmt.Errorf("Worker 运行计数异常，不能释放槽位")
        }
        return nil
    })
    if err != nil {
        return fmt.Errorf("失败上报事务失败: %w", err)
    }
    return nil
}
```

## 七、逐段理解，不只复制代码

### 状态映射

TaskAttemptStatus 和 TaskInstanceStatus 是不同的 Go 类型，即使内部都是字符串，也不要在各处直接强制转换。switch 明确表达“这个业务操作只支持这两种状态”，未来加入重试时也能在这里改变实例处理规则。

### 输入校验

Repository 防御直接调用，Service 下节还会在协议入口校验，避免无效输入变成 500。ErrorCode 采用 64 字节限制，和模型 varchar(64) 对齐；ErrorMessage 暂定 4096 字节，防止任意长错误占用存储。这里拒绝过长消息，不自动截断；以后 Runner 上报前会负责安全截断，不能直接按字节切坏 UTF-8 汉字。

### 凭证查询与幂等顺序

先按四个标识查到合法 Attempt，再判断重复终态。否则别人知道一个已失败实例 ID，就可能冒充合法上报。凭证查询失败统一返回拒绝错误，不暴露到底哪个字段不匹配。

重复上报直接 return nil，不能继续往下减运行数。这个判断必须在任何写入之前，第一次保存的错误和完成时间也保持不变。

### 状态冲突

只有 RUNNING → FAILED/TIMEOUT 被允许。SUCCESS 已是成功结果，不能被之后的失败请求覆盖。FAILED 与 TIMEOUT 互相改也不是重复请求，要拒绝。

### 更新与回滚

GORM 用 map 更新会写入空字符串；结构体 Updates 默认跳过零值，空 ErrorMessage 就可能写不进去。所有更新同时检查 Error 和 RowsAffected。

Worker 减一用 gorm.Expr 由数据库计算，并用 current_running > 0 防止负数。不要遇到异常计数就手工归零；返回错误会把前两个状态更新也回滚，避免账本和任务状态分裂。

Transaction 回调返回 nil 表示可以提交；外层仍要检查提交是否成功。不要在回调中提前返回 HTTP 成功响应。事务只负责数据库收尾，绝不能在里面运行执行器或 sleep。

### 结果记录

失败原因保存在 Attempt 的错误字段。当前实例 ResultSummary 只用于成功摘要，本方法不填入错误堆栈，也不创建伪造成功 JSON；排查失败时查询 Attempt 记录即可。

本节两个收尾方法确实有相似代码。先分开写，是为了保留成功和失败的不同协议，方便你理解状态机。实现重试之前不要急着抽一个“任意状态更新”方法，否则容易丢掉各路径的约束。

## 八、下一步整体链路与 Context 知识

Runner 将来按执行结果选择成功或失败上报。但有一条重要区别：执行 Context 到期后，不能继续用已经取消的 taskCtx 发送上报，否则 HTTP 请求一开始就失败。上报需要独立的、有时间上限的请求 Context；进程停止时的收尾策略也要单独定义。

本节只写 Repository，不启动 Runner，也不在 server main 里跑执行器。失败上报下一节会接到现有 `/workers/attempts/:id/report`：增加受控 status 字段，缺省仍按 SUCCESS 处理以兼容当前请求，FAILED/TIMEOUT 分派到新事务。暂不额外加 `/fail` 路由，保持规划中的统一上报入口。

内部接口当前没有认证，lease_token 只是 Attempt 的归属凭证，不是 Worker 身份认证。仅在可信本地环境验收；SQL 日志也不要输出 Token。

## 九、本轮由你完成的内容

1. 修正 Acquire 时间赋值顺序，以及本节开头两个小的一致性问题。
2. 添加 CompleteFailureInput 和完整 CompleteFailure 方法。
3. Service/Handler/路由暂时不新增失败处理；下节我先检查本方法再接接口。

手工运行：

```powershell
gofmt -w internal/repository/work_repository.go internal/api/handler/worker_handler.go
go test ./...
go vet ./...
```

不要求你写单元测试，也不需要临时测试 main。当前仅确认新增方法能编译；等接口接好后统一手测 FAILED/TIMEOUT、重复上报、错误 Token 和成功后再报失败的冲突，不用手工改库伪造状态。

当前限制：MaxRetry 未启用，Worker Runner 未接，租约过期/恢复未实现。完成这个 Repository 不代表已经能自动执行失败任务。
