# 阶段 12 第 3 小节：Redis API 限流开发文档

## 本节目标

上一节解决了 Worker 在线状态缓存。本节解决另一个真实问题：某些 HTTP 接口如果被客户端误调用、脚本重试或恶意请求持续冲击，会占满数据库连接和业务 goroutine。

本节给 API 增加一个短期、分布式、自动过期的请求限流器。它只决定“这一次请求是否允许进入 Handler”，不修改任务、用户、Worker 或工作流的最终数据。

## 先用一个实际场景理解

假设登录接口限制为：

```text
同一个 IP：60 秒最多 10 次
```

第 1 次请求到达时，Redis 计数为 1，放行；第 10 次仍放行；第 11 次在同一个 60 秒窗口内到达时，直接返回 429，不再访问登录 Service 和 MySQL。

窗口结束后计数 Key 自动过期，下一次请求从 1 重新开始。

Redis 重启只会让计数丢失，表现为短时间内限流变宽；不会改变登录结果、任务状态或任何历史事实。这正是限流适合放 Redis 的原因。

## 为什么第一版选固定窗口

规划中提到令牌桶和滑动窗口，但当前项目的主目标是快速形成完整可用闭环。固定窗口的优点是：

- 规则容易解释：`window_seconds` 内最多 `limit` 次。
- Key 会自动过期，不需要清理任务。
- 只需要一个 Redis 计数器，内存和实现复杂度低。
- 可以先覆盖所有 HTTP 接口，后续再替换算法，不影响 Handler 和业务 Service。

固定窗口的边界问题是：窗口切换瞬间可能出现短时突发，例如前一个窗口末尾 10 次、下一个窗口开头 10 次。对于当前开发阶段的保护接口，这个问题可以接受；真正需要平滑流量时再升级滑动窗口或令牌桶。

## 关键一致性问题：不能把 `INCR` 和 `EXPIRE` 拆开

最直观的写法是：

```text
INCR key
如果结果是 1，再 EXPIRE key 60
```

这两条命令之间如果进程崩溃，Key 可能永不过期，形成永久限流。多个请求并发时也容易产生竞态。因此本节使用 Redis Lua 脚本，把“递增、首次设置过期时间、判断是否超限”放在 Redis 内部原子执行。

## 限流请求的完整流程

```text
HTTP 请求
  -> Gin 限流中间件提取规则和客户端身份
  -> 生成 Redis Key
  -> Lua 原子执行 INCR + 首次 EXPIRE + 判断上限
  -> 未超限：继续 JWT/Handler/Service
  -> 超限：立即返回 HTTP 429
```

限流应该尽量放在业务 Handler 之前，尤其是登录、注册和 Worker 拉取。这样被拒绝的请求不会占用数据库连接和业务事务。

## 限流维度和 Key 设计

第一版统一使用以下格式：

```text
flowcron:ratelimit:<rule>:<identity>:<window_id>
```

例如：

```text
flowcron:ratelimit:login:ip:192.168.1.10:29384720
flowcron:ratelimit:worker-acquire:worker:worker-a:29384720
```

字段含义：

- `rule`：接口规则名，不直接使用完整 URL，避免路径变化导致规则难维护。
- `identity`：被限制的主体，例如 IP、Worker ID、用户 ID。
- `window_id`：`Unix / window_seconds`，让同一窗口内的请求命中同一个 Key。

身份选择建议：

| 接口 | 第一版身份 | 原因 |
|---|---|---|
| 登录 | IP | 请求还没有登录身份 |
| 注册 | IP | 注册前没有用户身份 |
| 手动触发 | 用户 ID，未鉴权时再结合 IP | 防止单个用户制造大量实例 |
| Worker 拉取 | Worker ID | 每个 Worker 应独立控制领取频率 |
| Webhook | 来源 IP 或签名主体 | 先防止单一来源打爆接口 |

不要把密码、JWT、LeaseToken 或完整请求体放进 Key。Key 要短、稳定，不能包含敏感信息。

## 建议的第一版规则

先做四条，足够覆盖当前项目：

```text
login          10 次 / 60 秒 / IP
register       5 次 / 60 秒 / IP
manual-run     30 次 / 60 秒 / user_id
worker-acquire 120 次 / 60 秒 / worker_id
```

数值不是永久产品配置，后续应移动到配置文件；本节先让规则和执行链路跑通。

## 建议新增的代码结构

本节准备新增以下文件和职责：

```text
internal/ratelimit/limiter.go
    限流器接口、规则、Redis Lua 执行和结果

internal/api/middleware/rate_limit.go
    Gin 中间件，提取身份、调用限流器、返回 429
```

现有 `main.go` 负责创建 Redis 限流器；现有 `router.go` 负责把不同规则挂到不同路由；Handler、Service、Repository 不需要知道限流细节。

## 限流器接口设计

建议业务层只看到下面这样的小接口：

```go
type Rule struct {
    Name          string
    Limit         int64
    Window        time.Duration
    FailOpen      bool
}

type Result struct {
    Allowed    bool
    Count      int64
    Limit      int64
    RetryAfter time.Duration
}

type Limiter interface {
    Allow(ctx context.Context, rule Rule, identity string) (Result, error)
}
```

`FailOpen` 表示 Redis 不可用时是否放行：

- 登录、注册这类容易被滥用的入口，生产环境可以选择 `false`，Redis 故障时返回服务暂不可用，保护系统。
- 当前开发阶段为了不阻塞核心功能，可以先选择 `true`，记录警告并放行。
- 手动触发和 Worker 拉取也要明确选择，不能让每个调用处自行猜测。

这不是“限流器自己决定业务状态”，而是每条规则明确自己的故障策略。

## Lua 脚本的业务逻辑

脚本输入：一个 Key、窗口秒数、最大次数。脚本执行：

```text
count = INCR key
if count == 1:
    EXPIRE key window_seconds
if count <= limit:
    return [1, count, TTL key]
return [0, count, TTL key]
```

Go 侧把返回值解析成 `Result`：

- `Allowed = true`：中间件继续执行。
- `Allowed = false`：返回 429，并把剩余 TTL 转成 `Retry-After` 秒。

脚本必须只操作传入的 Key，不要在脚本中读取或修改 MySQL，也不要在 Redis 中保存用户或任务最终状态。

## Gin 中间件的责任

中间件只做四件事：

1. 从请求提取 identity。
2. 调用 `Limiter.Allow`。
3. 未超限时 `c.Next()`。
4. 超限时返回 429 并终止请求。

建议响应格式继续使用项目已有的统一 `code/message/data` 结构，消息可以是“请求过于频繁，请稍后重试”。同时设置：

```http
Retry-After: 23
```

不要在限流中间件中执行登录、创建实例或查询任务；它只负责门卫判断。

## 路由接入顺序

建议先接入这些路由：

```text
POST /api/v1/auth/login       -> IP 限流 -> Handler
POST /api/v1/auth/register    -> IP 限流 -> Handler
POST /api/v1/tasks/:id/run    -> 用户限流 -> JWT -> Handler
POST /internal/v1/workers/acquire -> Worker ID 限流 -> Handler
```

对于需要 JWT 的路由，限流身份可以放在鉴权之后读取用户 ID；登录和注册则只能使用 IP。中间件顺序要按身份来源安排：需要用户 ID 的规则放在 JWT 鉴权之后，需要 IP 的规则可以放在鉴权之前。

## Redis 故障降级

限流失败不能修改 MySQL 数据。根据 `FailOpen`：

```text
FailOpen = true  -> 记录告警，放行请求
FailOpen = false -> 返回 503，不进入业务 Handler
```

当前建议第一版先对登录、注册、Worker 拉取采用 `FailOpen = true`，保证你在本地 Redis 不稳定时仍能推进项目；但必须有日志，知道限流保护暂时失效。后续生产配置再改为按接口区分。

## 手测验收

1. 对登录接口连续发送 10 次请求，第 11 次返回 429。
2. 查看 Redis，确认计数 Key 带 TTL。
3. 等待窗口结束，下一次请求重新从计数 1 开始。
4. 两个不同 IP 的请求互不影响。
5. 两个不同 Worker ID 的拉取请求互不影响。
6. 停止 Redis：确认 `FailOpen = true` 时业务仍可调用，同时日志出现限流降级告警。
7. 恢复 Redis：下一次请求重新开始正常计数。
8. 确认被限流的请求没有进入 Handler、Service 或 MySQL 事务。

## 本节完成标准

- Redis Lua 原子计数和 TTL 已封装在独立访问层。
- Gin 中间件可以按规则阻止请求并返回 429。
- 不同接口使用明确的限流身份和窗口。
- Redis 故障时按规则降级，不改变任何最终业务数据。
- 构建通过，并完成至少一次真实 Redis 限流手测。

本节先不做滑动窗口、令牌桶、用户自定义配额和管理后台配置。先完成固定窗口闭环，后续再替换算法或增加配置，不影响业务 Handler。
