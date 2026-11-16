# 手写 runOne 审阅与过期扫描入口

2026-10-20 已核对源码，`go build ./...` 通过。本轮只修改 Markdown，以下代码由用户手写到 Go 文件。

## 已写对的部分

每个 runOne 创建自己的 5 秒 ticker；请求复用只读结构体，InstanceID 和 LeaseToken 都来自同一次 Acquire；Execute 与续租并发运行；请求有 2 秒超时；ticker 有 Stop。多个任务有各自的请求和 ticker，不存在互相覆盖 token 的问题。

## 本轮需要补的三个位置

文件：`internal/workerclient/execute.go`。保留现有 Executor 查找和不支持类型分支。

1. 创建 taskCtx 后加 `defer cancelTask()`；创建 `renewDone := make(chan struct{})`，续租 goroutine 开头加 `defer close(renewDone)`。
2. 续租请求继承 taskCtx，使用 `context.WithTimeout(taskCtx, 2*time.Second)`，让取消任务也取消正在发送的 HTTP 请求。
3. Execute 返回后执行 `cancelTask()`、`<-renewDone`，再 buildReport/Report。空错误分支至少记录错误。

核心片段如下，保留当前 req 和 ticker 的初始化：

```go
taskCtx, cancelTask := context.WithTimeout(
    processCtx, time.Duration(item.TimeoutSeconds)*time.Second,
)
defer cancelTask()

renewDone := make(chan struct{})
go func() {
    defer close(renewDone)
    for {
        select {
        case <-taskCtx.Done():
            return
        case <-renewAttemptTicker.C:
            if taskCtx.Err() != nil {
                return
            }
            renewCtx, cancel := context.WithTimeout(taskCtx, 2*time.Second)
            _, err := client.RenewAttempt(renewCtx, item.AttemptID, req)
            cancel()
            if err != nil && taskCtx.Err() == nil {
                log.Printf("attempt renewal failed: attempt_id=%d error=%v",
                    item.AttemptID, err)
            }
        }
    }
}()

result, executeErr := selected.Execute(taskCtx, executor.Input{Payload: item.Payload})
cancelTask()
<-renewDone
// 接现有 buildReport 和独立 reportCtx。
```

使用上面的日志示例需导入标准库 `log`。当前 runOne 没有传入项目的 zap logger，先用标准库日志实现可观察性；不要在日志中输出 LeaseToken。单次网络错误暂时继续执行，这是过渡策略，尚未实现明确失租约时取消任务。

为什么需要等待：任务在第 10.1 秒完成，第 10 秒触发的续租请求可能仍在网络中。cancel 是发通知，等待通道才证明该 goroutine 真正退出。close 无数据通道可用于一次性完成通知，不需要加互斥锁。

最终 Report 继续使用 processCtx 派生 Context，因为 taskCtx 此时已经取消；否则刚刚结束的任务将无法上报。

## 下一步：查找需要恢复的候选

真实情景：A 在第 5 秒续租到第 20 秒，第 8 秒宕机；第 21 秒 Server 扫描到过期 RUNNING Attempt。扫描代码运行在 Server，通过 Repository 查询 MySQL，与 Worker 内部的续租 ticker 是两个不同生命周期。

在 `internal/repository/work_repository.go` 增加一个只读查询方法：

```go
func (r *WorkRepository) FindExpiredAttempts(
    ctx context.Context,
    limit int,
) ([]model.TaskAttempt, error) {
    if limit < 1 || limit > 1000 {
        return nil, fmt.Errorf("扫描数量必须在 1 到 1000 之间")
    }
    var attempts []model.TaskAttempt
    err := r.db.WithContext(ctx).
        Where("status = ? AND lease_expire_at <= ?",
            model.TaskAttemptStatusRunning, time.Now().UTC()).
        Order("lease_expire_at ASC, id ASC").
        Limit(limit).
        Find(&attempts).Error
    if err != nil {
        return nil, fmt.Errorf("查询过期 Attempt 失败: %w", err)
    }
    return attempts, nil
}
```

Find 支持零条或多条结果，没有结果是正常状态；WHERE 同时要求 RUNNING 和已过期，成功/失败记录不进入候选；Limit 限制单轮处理数量，优先处理最早过期的任务。

本方法只返回候选，不加锁、不更新状态。查询完成后 Worker 可能刚续租，因此恢复事务还须重新判定。不要直接循环把候选改为 FAILED。

## 下一轮接入恢复事务的约束

- 候选查询在事务外；处理单条候选时在事务内按 Worker → Instance → Attempt 加锁，与已有 Report 锁顺序一致。
- 拿到锁后读取最新状态、重新获取当前时间，确认 Attempt 仍 RUNNING 且已过期，Instance 仍 RUNNING；不满足则跳过。
- 在同一事务内结束旧 Attempt、释放一次 Worker 槽位，并根据 MaxRetry 决定 Instance 终结还是重新等待领取。旧 Attempt 保留为历史，不删除。
- Acquire 需支持下一 AttemptNo 和重试上限，不能只把 Instance 放回 PENDING，留下已有 Attempt 就报错的旧逻辑。
- 成功/失败上报先保留已接受报告的幂等判断，再对仍 RUNNING 的 Attempt 检查有效租约。过期但还没被 Reaper 扫描的 Attempt 也不能提交新结果。新 token 不能替代此校验。
- 当前周期续租不能证明业务有进展：只要续租 goroutine 活着，卡住的 Executor 仍可能被续租；任务超时和 Executor 配合 Context 负责限制执行时间。

## 验证

用户完成上述 Go 修改后执行：

```powershell
gofmt -w internal/workerclient/execute.go internal/repository/work_repository.go
go build ./...
```

真实手工验证先观察 sleep 20 的 heartbeat_at/lease_expire_at，确认 Report 前续租退出；宕机接管验收等恢复事务和后台循环接齐后再执行。
