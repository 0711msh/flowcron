# 结果上报第一步：成功收尾事务

日期：2026-10-12。本文供你手工编写 Go 代码；导师只修改 Markdown。

## 一、先确认上一节

你已经实现 Executor 接口和 Builtin echo/sleep，并通过编译与静态检查。执行器目前没有连接 Worker，所以“代码能编译”不等于“任务已经能跑完”。

领取中的心跳修正也是有效的：

```go
checkTime := time.Now().UTC()
heartbeatCutoff = heartbeatCutoff.Add(checkTime.Sub(now))
```

假设旧 cutoff = 旧 now - timeout，平移后就是 checkTime - timeout。因此不用重写你这段实现。只需要在平移语句后、心跳判断前补一行：

```go
now = checkTime
```

这样后续 Attempt.StartedAt、HeartbeatAt、实例 StartedAt 和 Worker UpdatedAt 都使用锁后的时间。必须先平移，再赋值，否则 `checkTime.Sub(now)` 变成零。

可选：在 `builtin.go` 的 BuiltinExecutor 定义后加编译期接口检查：

```go
var _ Executor = (*BuiltinExecutor)(nil)
```

它不是运行任务，而是在编译时确认方法签名匹配；目前缺少这一行不代表你写错了接口。

## 二、这节到底在做什么

Executor 只知道“执行成功，得到结果”。数据库还不知道这件事。Worker 需要把结果交给 Server，由 Server 确认是谁执行了哪次尝试，再保存结果、结束实例、释放并发槽位。

完整链路：

```text
领取实例 → 创建 RUNNING Attempt → Worker 执行
→ Worker 携带身份字段和 lease_token 上报
→ Server 校验输入 → 事务验证归属和状态
→ Attempt 结束 + Instance 结束 + Worker 运行数减一
→ 提交后返回成功
```

本节只实现最后这段数据库事务，先支持 SUCCESS。后续接口会使用规划中的 `POST /internal/v1/workers/attempts/:id/report`；本节不添加 Handler、路由或 Worker Runner。

### 三份记录分别表示什么

| 记录 | 意义 | 成功时的变化 |
| --- | --- | --- |
| TaskAttempt | 某个 Worker 的一次执行尝试 | RUNNING → SUCCESS，保存完整 JSON 结果 |
| TaskInstance | 这次任务运行的整体结果 | RUNNING → SUCCESS，保存摘要 |
| Worker | 执行节点的容量账本 | current_running 减一 |

为什么三份都要改？只改 Attempt，实例会一直显示运行中；只改实例，看不到执行结果；不减运行数，Worker 的容量会耗尽。

这三项必须同一事务提交。任何一步失败都回滚，不能出现“任务成功了但容量没释放”。事务只覆盖数据库写入，不覆盖 Executor 执行；执行 sleep 时绝不能一直持有数据库行锁。

### 凭什么接受这次上报

请求至少要携带 WorkerID、InstanceID、AttemptID、LeaseToken、Summary 和 Result。

前三个标识定位归属；LeaseToken 必须与领取时生成的值一致。不能仅按实例 ID 把状态改为 SUCCESS，否则任意请求都可能结束别人的任务。

Token 校验不等于 Worker 身份认证。当前内部接口仍未认证，只能在可信本地环境验收。现在也没有租约过期与恢复机制，因此不能声称已阻止所有迟到 Worker；后续还需要过期时间、续租和恢复状态约束。

### 重复上报为什么重要

Server 可能提交成功，却在返回响应时断网。Worker 不知道是否成功，会重发。

本节约定：同一 Worker、实例、Attempt、Token 的重复 SUCCESS 上报返回成功，但不重复减运行数，也不覆盖第一次保存的结果。这叫幂等，不是“禁止请求重复”。即使重发正文不同，也以第一次成功结果为准；后续若要拒绝不同正文，可以额外设计结果摘要校验。

失败和超时先不要塞进这段代码。Attempt 失败后，Instance 可能进入等待重试，而非立即最终失败；这与 SUCCESS 的收尾规则不同。

## 三、先在脑中走一遍事务

```text
校验输入
→ 锁 Worker
→ 锁 Instance
→ 锁匹配归属和 Token 的 Attempt
→ 若两者已经 SUCCESS，直接成功返回
→ 否则要求两者都 RUNNING
→ 写 Attempt SUCCESS 与结果
→ 写 Instance SUCCESS 与摘要
→ Worker current_running - 1
→ 提交
```

锁顺序采用 Worker → Instance → Attempt，沿用领取的 Worker → Instance 顺序。后续恢复器也需要遵守一致的锁顺序，避免两条事务各持一把锁等待对方。

这里不使用 SKIP LOCKED：上报针对一个确定的 Attempt，正在被处理时应等待并重新判断，不能跳过后假装它不存在。

这里也不要求 Worker 仍是 ONLINE。OFFLINE 表示心跳超时，DRAINING 表示停止领取；只要已有 Attempt 的归属、Token 和 RUNNING 状态仍有效，就允许收尾。节点不能领取新工作，不等于它已失去所有现有任务的归属。将来恢复器撤销 Attempt 后，状态检查就会拒绝其迟到上报。

## 四、由你编写 Repository

文件：`internal/repository/work_repository.go`。不需要新增 Repository 对象；跨 Worker/Instance/Attempt 的事务继续放在已有 WorkRepository。

### 1. 补充 import 与错误

现有 import 中已经有 context、encoding/json、errors、fmt、time、gorm 和 clause。增加：

```go
"strings"
"gorm.io/datatypes"
```

在现有 `var (...)` 哨兵错误块中增加：

```go
ErrAttemptReportRejected = errors.New("执行尝试不存在、归属不匹配或凭证无效")
ErrAttemptStateConflict  = errors.New("执行尝试状态不允许成功上报")
```

哨兵错误让下一节 Service 用 errors.Is 区分业务错误与数据库错误；不要靠判断错误字符串处理分支，也不要把 Token 拼进日志。

### 2. 添加输入结构

放在 AcquireTaskResult 附近。这是 Repository 输入，不是 HTTP 请求 DTO，因此不添加 JSON 标签。

```go
type CompleteSuccessInput struct {
    WorkerID   string
    InstanceID uint64
    AttemptID  uint64
    LeaseToken string
    Summary    string
    Result     json.RawMessage
}
```

Result 与 Executor.Result.Output 对应，Summary 与 Executor.Result.Summary 对应。RawMessage 表示原始 JSON，不能再 Marshal 成带引号的 JSON 字符串。

### 3. 添加完整方法

先读完，再按下面三个更新步骤手工输入。限制摘要 4096 字节、结果 64 KiB 是本节的暂定协议，后续 Service/HTTP 也要统一限制；HTTP 请求体限制另做。

```go
func (r *WorkRepository) CompleteSuccess(
    ctx context.Context,
    input CompleteSuccessInput,
) error {
    if strings.TrimSpace(input.WorkerID) == "" ||
        input.InstanceID == 0 || input.AttemptID == 0 ||
        strings.TrimSpace(input.LeaseToken) == "" {
        return fmt.Errorf("成功上报缺少必要标识或凭证")
    }
    if len(input.Summary) > 4096 {
        return fmt.Errorf("结果摘要不能超过 4096 字节")
    }
    if len(input.Result) == 0 || len(input.Result) > 64*1024 ||
        !json.Valid(input.Result) {
        return fmt.Errorf("执行结果必须是非空且不超过 64 KiB 的合法 JSON")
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
            return fmt.Errorf("锁定上报 Worker 失败: %w", err)
        }

        var instance model.TaskInstance
        err = tx.Clauses(clause.Locking{Strength: "UPDATE           "}).
            Where("id = ?", input.InstanceID).
            First(&instance).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return ErrAttemptReportRejected
        }
        if err != nil {
            return fmt.Errorf("锁定上报实例失败: %w", err)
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
            return fmt.Errorf("锁定上报 Attempt 失败: %w", err)
        }

        if attempt.Status == model.TaskAttemptStatusSuccess &&
            instance.Status == model.TaskInstanceStatusSuccess {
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
                "status":        model.TaskAttemptStatusSuccess,
                "finished_at":   now,
                "result":        datatypes.JSON(input.Result),
                "error_code":    "",
                "error_message": "",
            })
        if result.Error != nil {
            return fmt.Errorf("保存 Attempt 成功结果失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return ErrAttemptStateConflict
        }

        result = tx.Model(&model.TaskInstance{}).
            Where("id = ? AND status = ?", instance.ID, model.TaskInstanceStatusRunning).
            Updates(map[string]any{
                "status":         model.TaskInstanceStatusSuccess,
                "finished_at":    now,
                "result_summary": input.Summary,
            })
        if result.Error != nil {
            return fmt.Errorf("保存实例成功结果失败: %w", result.Error)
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
            return fmt.Errorf("释放 Worker 槽位失败: %w", result.Error)
        }
        if result.RowsAffected != 1 {
            return fmt.Errorf("Worker 运行计数异常，不能释放槽位")
        }
        return nil
    })
    if err != nil {
        return fmt.Errorf("成功上报事务失败: %w", err)
    }
    return nil
}
```

## 五、关键代码为什么这样写

`WithContext(ctx)` 把请求取消和超时传给数据库操作。Transaction 回调返回 nil 才提交；返回 error 就回滚。提交本身也可能失败，因此必须检查 Transaction 返回的 err，不能在回调里直接向客户端响应成功。

查询同时匹配四个字段：Attempt ID、实例 ID、Worker ID 和 Token。错误凭证统一返回拒绝错误，不对外告诉调用者到底哪个字段猜错。

幂等判断在凭证匹配后执行。否则任意 Worker 知道一个成功实例 ID，就能冒充合法上报。幂等返回也必须在运行计数检查之前：合法重复请求时槽位早已释放，运行数为零完全正常。

`Updates(map[string]any{...})` 可以明确写入空字符串。GORM 用结构体 Updates 时默认跳过零值，清理 error_code/error_message 就可能不生效。

行锁之外仍加 RUNNING 条件，是为了把状态转换约束写到 SQL 中。每一步检查 RowsAffected，不把“SQL 没报错但实际没更新”当作成功。这里状态确实变化，正常更新应影响一行。

`gorm.Expr("current_running - ?", 1)` 在数据库里做减法，配合 `current_running > 0` 防止负数。若计数异常，不要悄悄归零；返回错误使整个事务回滚，保留问题供排查。

`%w` 保留错误链，即便外层加了上下文说明，Service 仍能用 errors.Is 找到哨兵错误。

注意 GORM 数据库日志可能包含查询参数。后续必须检查日志配置，避免 SQL 日志输出 lease_token；不要在业务日志中打印整个 input。

## 六、本节完成标准

本轮由你完成：补 `now = checkTime`，添加两个错误、输入结构和 CompleteSuccess 方法。不需要改 Service 接口、Handler、路由或 main，也不要另建临时执行入口。

手工运行：

```powershell
gofmt -w internal/repository/work_repository.go
go test ./...
go vet ./...
```

这些只检查编译与静态问题，不要求你写单元测试。下一节接 Service 和上报接口后再手测 MySQL：成功三项同步变化、重复上报不重复扣槽位、错误 Token 不改状态、计数异常时全部回滚。

这一节结束仍不是完整执行闭环：失败/超时尚未处理，Worker Runner 尚未连接，租约过期和恢复尚未实现。不要直接把 RUNNING 实例改回 PENDING 或把运行数手工清零来代替上报。
