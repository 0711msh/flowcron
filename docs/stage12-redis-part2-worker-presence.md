# 阶段 12 第 2 小节：Worker 在线状态短期缓存

## 这一节要解决什么

Worker 会周期性发送心跳。MySQL 已经保存了 `last_heartbeat_at` 和 `status`，它是最终业务事实；但如果以后有管理页、调度器或监控接口频繁查询“某个 Worker 最近是否在线”，每次都查 MySQL 会增加数据库压力。

因此 Redis 只保存一个短期提示：

```text
flowcron:worker:presence:<worker_id> = online
```

这个 Key 带 TTL。只要 Worker 持续心跳，TTL 就被刷新；Worker 停止心跳后，Key 会自动过期。

Redis 不是状态真相：Redis 重启、Key 过期或 Redis 暂时不可用，都不能改变 MySQL 中的 Worker 状态，也不能让任务领取逻辑错误地认为 Worker 不可用。

## 完整流程

### 注册

```text
Worker 注册请求
  -> MySQL 写入/更新 Worker
  -> MySQL 成功后刷新 Redis presence Key
  -> Redis 失败只记录告警，注册仍以 MySQL 结果为准
```

### 心跳

```text
Worker 心跳请求
  -> MySQL 更新 last_heartbeat_at
  -> 更新成功后刷新 Redis TTL
  -> 返回 Worker 当前信息
```

顺序必须是先 MySQL、后 Redis。否则可能出现 Redis 显示在线，但 MySQL 心跳并没有成功写入的情况。

### 离线

当前 Worker Monitor 仍然按 MySQL 的 `last_heartbeat_at` 判断离线。Redis Key 依靠 TTL 自动过期，不把 Redis 过期事件当作业务状态变更。

## 代码职责

`internal/cache/worker_presence.go` 只负责 Redis Key、TTL 和 Redis 命令；它不知道 Worker 表和业务状态。

`WorkerService` 负责业务顺序：先调用 `WorkerRepository` 更新 MySQL，再调用 `WorkerPresenceStore` 刷新缓存。缓存失败不会让心跳接口失败，因为缓存只是加速层。

缓存写入单独限制为 250 毫秒，避免 Redis 故障时把 Worker 的注册或心跳请求长时间拖住。

`main` 创建 Redis 客户端和 `WorkerPresenceStore`，通过构造函数注入 `WorkerService`，不使用全局变量。

## TTL 怎么理解

当前 TTL 使用 Worker 的心跳超时时间再加 5 秒余量。假设心跳超时是 30 秒，Worker 每 10 秒心跳一次，那么每次心跳都会把 Key 的剩余时间重新设置为 35 秒。Worker 停止后，最多约 35 秒 Key 会消失。

因此这个 Key 适合回答“最近是否有心跳”，不适合回答“业务上是否已经被标记为 OFFLINE”。后一个问题必须查询 MySQL。

## 手测场景

1. Redis 正常、Worker 注册成功：Redis 中出现对应 Key。
2. Worker 持续心跳：Key 一直存在，TTL 会被反复刷新。
3. 停止 Worker 心跳：等待超过 TTL，Key 自动消失；MySQL Monitor 仍负责把 Worker 标记为 OFFLINE。
4. 暂停 Redis：Worker 注册或心跳的 MySQL 业务仍能成功，只在服务日志中出现缓存刷新告警。
5. Redis 恢复：下一次注册或心跳会重新创建 Key。

## 本节暂不做的事

- 不把任务领取改成只查 Redis。
- 不因为 Redis Key 缺失就直接修改 Worker 的 MySQL 状态。
- 不在本节加入 Redis 分布式锁、限流或幂等键。

下一节可以在这个连接和注入方式之上做 Redis 限流或短期幂等键；仍然要先明确它是否允许降级，以及 MySQL 是否需要保留最终事实。

## 对照源码：本节实际写了什么

下面代码与当前项目中的实现保持一致。阅读顺序建议是：先看缓存组件，再看 Service 如何决定调用时机，最后看 `main` 如何组装依赖。

### 1. `internal/cache/worker_presence.go`

这个文件只知道 Redis，不知道 Worker 表。`RefreshOnline` 用 `SET` 写入值并设置 TTL；`IsOnline` 只用于以后读取缓存，不负责做最终业务判断。

```go
package cache

import (
    "context"
    "fmt"
    "strings"
    "time"

    "github.com/redis/go-redis/v9"
)

const workerPresenceKeyPrefix = "flowcron:worker:presence:"

// WorkerPresenceStore 保存 Worker 最近仍有心跳的短期缓存标记。
// MySQL 中的 Worker 状态仍然是最终事实。
type WorkerPresenceStore struct {
    client *redis.Client
}

func NewWorkerPresenceStore(client *redis.Client) *WorkerPresenceStore {
    return &WorkerPresenceStore{client: client}
}

// RefreshOnline 刷新 Worker 在线标记，并通过 TTL 自动清理停止心跳的 Worker。
func (s *WorkerPresenceStore) RefreshOnline(
    ctx context.Context,
    workerID string,
    ttl time.Duration,
) error {
    workerID = strings.TrimSpace(workerID)
    if workerID == "" {
        return fmt.Errorf("Worker ID 不能为空")
    }
    if ttl <= 0 {
        return fmt.Errorf("Worker 在线缓存 TTL 必须大于 0")
    }
    if s == nil || s.client == nil {
        return fmt.Errorf("Redis Worker 在线缓存未初始化")
    }

    key := workerPresenceKeyPrefix + workerID
    if err := s.client.Set(ctx, key, "online", ttl).Err(); err != nil {
        return fmt.Errorf("刷新 Worker 在线缓存失败: %w", err)
    }
    return nil
}

// IsOnline 读取短期在线标记；未命中只代表缓存已过期或缺失，
// 不能取代 MySQL 状态判断。
func (s *WorkerPresenceStore) IsOnline(
    ctx context.Context,
    workerID string,
) (bool, error) {
    workerID = strings.TrimSpace(workerID)
    if workerID == "" {
        return false, fmt.Errorf("Worker ID 不能为空")
    }
    if s == nil || s.client == nil {
        return false, fmt.Errorf("Redis Worker 在线缓存未初始化")
    }

    count, err := s.client.Exists(
        ctx,
        workerPresenceKeyPrefix+workerID,
    ).Result()
    if err != nil {
        return false, fmt.Errorf("读取 Worker 在线缓存失败: %w", err)
    }
    return count > 0, nil
}
```

这里有三个值得记住的 Go/Redis 知识点：

- `context.Context` 让 Redis 请求可以被取消或超时，不能把 Redis 调用写成没有超时的后台阻塞。
- `time.Duration` 比直接传整数秒更不容易把单位弄错，调用方明确写 `5*time.Second`。
- `SET key value ttl` 是一次命令，写值和设置过期时间不会被拆成两个容易失配的步骤。

### 2. `internal/service/work_service.go` 的接口和字段

Service 不直接依赖具体的 `*redis.Client`，而依赖一个小接口。这样业务层只表达“刷新在线状态”，不会被 Redis 命令细节污染。

```go
type WorkerPresenceStore interface {
    RefreshOnline(
        ctx context.Context,
        workerID string,
        ttl time.Duration,
    ) error
}

type WorkerService struct {
    workerRepository WorkerRepository
    heartbeatTimeout time.Duration
    presenceStore    WorkerPresenceStore
    logger           *zap.Logger
}

func NewWorkerService(
    repository WorkerRepository,
    heartbeatTimeout time.Duration,
    presenceStore WorkerPresenceStore,
    logger *zap.Logger,
) *WorkerService {
    return &WorkerService{
        workerRepository: repository,
        heartbeatTimeout: heartbeatTimeout,
        presenceStore:    presenceStore,
        logger:           logger,
    }
}
```

### 3. Service 中的降级刷新方法

这段代码体现了本节最重要的业务顺序：先写 MySQL，再尝试写 Redis；Redis 的调用单独限制为 250 毫秒，失败只告警。

```go
func (s *WorkerService) refreshPresence(
    ctx context.Context,
    workerID string,
) {
    if s.presenceStore == nil {
        return
    }

    // 比 MySQL 的离线窗口多 5 秒，给网络抖动留余量。
    presenceTTL := s.heartbeatTimeout + 5*time.Second

    cacheCtx, cancel := context.WithTimeout(
        ctx,
        250*time.Millisecond,
    )
    defer cancel()

    if err := s.presenceStore.RefreshOnline(
        cacheCtx,
        workerID,
        presenceTTL,
    ); err != nil {
        if s.logger != nil {
            s.logger.Warn(
                "刷新 Worker 在线缓存失败，继续以 MySQL 心跳状态为准",
                zap.String("worker_id", workerID),
                zap.Error(err),
            )
        }
    }
}
```

### 4. 注册和心跳中的调用位置

注册时，必须在仓储写入成功之后调用：

```go
if err := s.workerRepository.Register(ctx, worker); err != nil {
    return nil, apperror.Internal(
        fmt.Errorf("注册 Worker 失败: %w", err),
    )
}
s.refreshPresence(ctx, workerID)
return worker, nil
```

心跳时，必须在 MySQL 更新成功且 `RowsAffected == 1` 之后调用：

```go
result, err := s.workerRepository.Heartbeat(ctx, workerID, now)
if err != nil {
    return nil, apperror.Internal(err)
}
if !result {
    return nil, apperror.InvalidParams(
        "Worker 不存在或当前状态不允许心跳",
    )
}

s.refreshPresence(ctx, workerID)
worker, err := s.workerRepository.FindWorkerByID(ctx, workerID)
```

不要把 `refreshPresence` 放到仓储调用之前，也不要因为 Redis 失败返回 HTTP 错误；否则缓存这个辅助能力会反过来阻塞核心 Worker 心跳。

### 5. `cmd/server/main.go` 的依赖组装

Redis 客户端由启动流程创建，在线缓存组件由它构造，再注入 Worker Service：

```go
workRepository := repository.NewWorkRepository(db)
workerPresenceStore := cache.NewWorkerPresenceStore(redisClient)
workService := service.NewWorkerService(
    workRepository,
    config.Scheduler.HeartbeatTimeout(),
    workerPresenceStore,
    logger,
)
```

这样做的意义是依赖关系清楚：`main` 负责组装，`Service` 负责业务顺序，`cache` 包负责 Redis 访问。没有全局 Redis 客户端，也没有在 Handler 中偷偷创建连接。

### 6. 为什么没有在 `MarkOffline` 中删除 Redis Key

当前实现让 Key 自然过期，而不是由 Monitor 主动删除。原因是：Monitor 根据 MySQL 批量更新离线状态时，并不需要为了正确性再依赖 Redis；即使删除动作失败，MySQL 的离线状态仍然正确，Key 也会在 TTL 到期后自动消失。这是让缓存可重建、可丢失的关键。
