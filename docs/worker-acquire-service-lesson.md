# Worker 领取：事务收尾与 Service

本节只提供手工实现指导，不修改 Go 源码。上一节参考全文仍在 worker-acquire-lesson.md；这里按你当前代码提供局部修改，不要求重写整个 Repository。

## 1. 先理解我们在做什么

Scheduler 负责产生 PENDING 实例，Repository 负责把一个实例分配给 Worker，Service 负责检查请求、翻译错误，并组装 Worker 真正需要的响应。领取成功不代表执行成功，也不是让服务端在这里直接调用 HTTP 任务。

完整流程是：请求 worker_id → Service 校验 → Repository 锁 Worker → 检查状态和容量 → 按支持类型锁一个实例 → 创建 Attempt → 更新 Instance → 增加运行计数 → 提交事务 → Service 返回执行所需字段。

Instance 是一次逻辑运行；Attempt 是本次执行尝试；lease_token 是将来续租和上报时使用的凭证。Worker 需要实例 ID、Attempt ID、任务类型、Payload、超时时间和凭证。后续上报必须核对 Worker 身份、Attempt 状态和凭证；现在还没有完成这些校验，也没有过期回收。

本节区分三类结果：

- 没有任务、容量已满、支持类型为空：正常返回空列表，Worker 稍后再拉取。
- Worker 不存在或状态不允许：请求不符合业务条件，返回业务错误。
- SQL 查询、插入、更新或提交失败：内部错误，不向客户端暴露数据库细节。

事务回调返回 nil 代表提交，不一定代表领到了任务；返回 error 代表回滚。外层必须先检查事务错误，再判断是否有领取结果。

## 2. 先修 Repository 的两个问题

文件：internal/repository/work_repository.go。

### Count 的错误必须立即检查

你现在保存了 Count 的 Error，却直接检查 attemptCount。数据库查询失败时，数量可能仍是默认值 0；0 不证明查询成功。

紧接在 `Count(&attemptCount).Error` 后面添加：

```go
if err != nil {
    return fmt.Errorf("检查已有 Attempt 失败: %w", err)
}
```

然后才保留 `if attemptCount != 0`。这里从事务回调返回错误，会回滚，不继续创建 Attempt。

### 不要靠查询对象是否为 nil 判断领取成功

`First(&instance)` 传入的是二级指针，GORM 可能先分配结构体，再执行查询。因此没有找到记录时，instance 也可能不是 nil，但 ID 是 0。

你当前的 attempt 只在找到实例后才构造，且外层已经先处理事务错误。因此把事务之后的空结果判断改成：

```go
if attempt == nil {
    return []*AcquireTaskResult{}, nil
}
```

如果 Attempt 创建失败或后续更新/提交失败，前面的 err 分支会先返回，不会把失败结果发送给 Worker。

实例更新的 `result.RowsAffected == 0` 也建议改为 `result.RowsAffected != 1`，精确表达“必须更新一行”。这是约束表达上的加强，不是当前最主要的错误。

## 3. 让错误可以被 Service 识别

Repository 不应该依赖 HTTP 错误包；Service 也不应该比较错误字符串。错误文本可能变化，而且你已经用 `%w` 包装了它。

在 Repository 导入中增加 `"errors"`，在文件顶层添加：

```go
var (
    ErrWorkerNotFound = errors.New("Worker 不存在")
    ErrWorkerUnavailable = errors.New("Worker 当前状态不允许领取任务")
)
```

这叫哨兵错误：固定的错误值，供上层识别。Worker 查询之后、当前的 `if err != nil` 之前添加：

```go
if errors.Is(err, gorm.ErrRecordNotFound) {
    return ErrWorkerNotFound
}
```

把非 ONLINE 分支改为 `return ErrWorkerUnavailable`。把容量已满分支改为 `return nil`，让它走外层空列表分支。实例查询中的 `err == gorm.ErrRecordNotFound` 也改为 `errors.Is(err, gorm.ErrRecordNotFound)`。

`fmt.Errorf("领取任务失败: %w", err)` 保留原错误链，Service 通过 errors.Is 仍然能识别它；使用 `%v` 则只保留文字，不保留错误链。

## 4. 定义专用的领取响应

文件：internal/service/work_service.go。保留 AcquireTaskInput，替换现有 AcquireTaskOutput，并增加 AcquireTaskItem；导入 `"encoding/json"` 已存在，不要重复添加。

```go
type AcquireTaskOutput struct {
    Items []*AcquireTaskItem `json:"items"`
}

type AcquireTaskItem struct {
    InstanceID     uint64          `json:"instance_id"`
    AttemptID      uint64          `json:"attempt_id"`
    AttemptNo      int             `json:"attempt_no"`
    TaskType       model.TaskType  `json:"task_type"`
    Payload        json.RawMessage `json:"payload"`
    TimeoutSeconds int             `json:"timeout_seconds"`
    LeaseToken     string          `json:"lease_token"`
}
```

为什么不直接返回数据库模型？数据库模型描述存储结构，响应描述通信协议；Worker 不需要 UserID、调度防重键等字段。显式字段也避免以后模型新增字段时意外暴露。

TaskAttempt.LeaseToken 的 `json:"-"` 保持不变。只有本次领取响应显式暴露 token；不能为了领取接口把历史查询也变成凭证出口。token 不要写入日志。

json.RawMessage 让 Payload 作为 JSON 对象/数组写出，而不是转成带转义引号的字符串。数据库中的快照已是 JSON，这里不必再次 Marshal。

即使现在只领取一个任务，响应仍用 items 数组。未来支持批量时不必改变最外层结构；当前 limit 仍固定为 1，不能因此声称支持批量。

## 5. 编写 Service 方法

在 Service 导入中增加 `"errors"`。在文件底部 acquire 区域添加以下完整方法；Repository 与 Service 接口的 Acquire 签名本节保持不变。

```go
func (s *WorkerService) Acquire(
    ctx context.Context,
    input *AcquireTaskInput,
) (*AcquireTaskOutput, error) {
    if input == nil {
        return nil, apperror.InvalidParams("输入为空")
    }
    workerID := strings.TrimSpace(input.WorkerID)
    if workerID == "" || len(workerID) > 128 {
        return nil, apperror.InvalidParams("Worker ID 长度必须为 1 到 128 字节")
    }

    results, err := s.workerRepository.Acquire(
        ctx, workerID, 1, time.Now().UTC(),
    )
    if err != nil {
        switch {
        case errors.Is(err, repository.ErrWorkerNotFound):
            return nil, apperror.InvalidParams("Worker 不存在，请先注册")
        case errors.Is(err, repository.ErrWorkerUnavailable):
            return nil, apperror.InvalidParams("Worker 当前状态不允许领取任务")
        default:
            return nil, apperror.Internal(err)
        }
    }

    output := &AcquireTaskOutput{
        Items: make([]*AcquireTaskItem, 0, len(results)),
    }
    for _, result := range results {
        if result == nil || result.Instance == nil || result.Attempt == nil {
            return nil, apperror.Internal(fmt.Errorf("领取结果缺少实例或 Attempt"))
        }
        output.Items = append(output.Items, &AcquireTaskItem{
            InstanceID: result.Instance.ID,
            AttemptID: result.Attempt.ID,
            AttemptNo: result.Attempt.AttemptNo,
            TaskType: result.Instance.TaskType,
            Payload: json.RawMessage(result.Instance.PayloadSnapshot),
            TimeoutSeconds: result.Instance.TimeoutSeconds,
            LeaseToken: result.Attempt.LeaseToken,
        })
    }
    return output, nil
}
```

这里暂时复用项目现有 InvalidParams 表达 Worker 请求条件不满足；后续需要细分 HTTP 404/409 时，再新增 Worker 专用应用错误，不要复用用户或任务的错误码。

`make(..., 0, len(results))` 同时保证空结果序列化为 `[]` 而不是 `null`，并预留容量。防御性检查不能撤销已提交的事务，只负责暴露 Repository 的返回契约异常，所以必须先修 Repository，不要靠 Service 掩盖空实例。

## 6. 完成标准和下一节

这次按顺序写：Count 错误 → 空结果判断 → 哨兵错误及容量语义 → 响应 DTO → Service 方法。

可以自行运行 gofmt、`go test ./...` 和 `go vet ./...` 检查手写代码；本节不要求编写单元测试。它们通过不能证明 MySQL 抢占行为正确。

本节暂不加路由。下一节在锁 Worker 的事务内增加心跳新鲜度检查，并把现有配置的 HeartbeatTimeout 传入领取链路，再接 Handler 与手工验收。

为什么还要检查心跳？Monitor 周期扫描，心跳已经过期而状态尚为 ONLINE 的时间窗口确实存在。只在 Service 事务外查一次也不够，检查与领取之间状态可能变化。因此需要在持有 Worker 行锁时检查时间，并与 Monitor 使用同一超时配置，不能临时硬编码一个不同的超时值。

领取接口未认证，不能对不可信网络开放。Worker ID 是标识，不是凭证；lease_token 也不能替代 Worker 身份认证。
