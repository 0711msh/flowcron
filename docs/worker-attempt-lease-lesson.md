# Attempt 租约：先让 Server 知道“这次执行还能不能被信任”

本节进入规划中的阶段 8。当前 Worker 已经能注册、心跳、领取任务、执行和上报，但 Server 还缺一个重要信息：**某个具体 Attempt 的租约什么时候失效**。

本轮只做第一小步：补齐 `TaskAttempt.LeaseExpireAt` 字段，并修正 `fail` 默认提示。暂时不写续租 HTTP 接口，也不改 Runner。先把“为什么需要这个字段”想明白，后面每一段代码才有位置可放。

## 一、用真实事故理解租约

假设：

```text
任务：sleep 60 秒
Worker A：领取成功，Attempt=RUNNING
Worker A：执行到第 8 秒时进程崩溃
```

如果数据库只有：

```text
Attempt.Status = RUNNING
Worker.Status = OFFLINE
```

Server 只能知道“这个 Worker 的心跳断了”，但不知道这个 Attempt 应该等多久。它可能永远卡在 `RUNNING`，后面的 Worker 也无法接手。

所以领取时要同时保存一个截止时间：

```text
Attempt.HeartbeatAt  = 10:00:00
Attempt.LeaseExpireAt = 10:00:15
```

含义是：在 10:00:15 之前，Server 暂时相信这个 Attempt 仍归 Worker A；超过这个时间还没有续租，就允许恢复流程接管。

真实时间线如下：

```text
10:00:00  Worker A 领取任务，租约到 10:00:15
10:00:05  Worker A 续租，租约推到 10:00:20
10:00:10  Worker A 续租，租约推到 10:00:25
10:00:12  Worker A 崩溃
10:00:25  最后一次租约到期，Server 才能判定 Attempt 失联
10:00:26  恢复器可以按重试策略安排下一次 Attempt
```

注意：Worker 的节点心跳和 Attempt 的租约不是一回事。

- Worker 心跳回答：“这个进程还活着吗？”
- Attempt 租约回答：“这次具体任务还由原 Worker 持有吗？”

例如 Worker 进程还活着，但某个执行 goroutine 卡死了；节点心跳仍然正常，Attempt 租约却可能不再更新。反过来，Worker 进程崩溃时，节点心跳和 Attempt 续租都会停止。

## 二、为什么不能只使用 `HeartbeatAt`

`HeartbeatAt` 是“上一次发生续租的时间”，而 `LeaseExpireAt` 是“再等到什么时候就不能信任”。两者用途不同：

```text
HeartbeatAt    = 10:00:10
LeaseExpireAt  = 10:00:25
当前时间       = 10:00:26
```

恢复器最容易执行的判断是：

```sql
status = 'RUNNING' AND lease_expire_at < NOW()
```

如果只保存 `HeartbeatAt`，每个扫描器都要自己记住“允许间隔是多少”，配置变化、时钟处理和查询条件都会更绕。把截止时间直接保存下来，数据库事实更清楚。

## 三、本轮先做的代码修改

### 1. 修正 Builtin 默认错误提示

文件：`internal/service/task_service.go`

你已经增加了 `case "fail"`，但 `default` 分支仍然写着旧提示：

```go
return apperror.InvalidParams("BUILTIN action 只支持 echo 或 sleep")
```

改为：

```go
return apperror.InvalidParams("BUILTIN action 只支持 echo、sleep 或 fail")
```

这不会改变业务逻辑，但会让 API 的错误提示和真实能力一致。用户输入不支持的 `action` 时，提示应该告诉他完整的允许集合。

### 2. 给 TaskAttempt 增加租约截止时间

文件：`internal/model/task_attempt.go`

在 `HeartbeatAt` 附近增加：

```go
HeartbeatAt   *time.Time `json:"heartbeat_at"`
LeaseExpireAt *time.Time `json:"lease_expire_at"`
FinishedAt    *time.Time `json:"finished_at"`
```

为什么先用 `*time.Time`？因为历史数据、尚未领取的旧记录或迁移过程中可能暂时没有值。指针可以区分：

```text
nil       = 当前没有保存租约截止时间
有时间值  = Server 可以按这个时间判断租约
```

不要把它写成 `time.Time` 后再用零时间表示“没有租约”。零时间会混进业务比较、JSON 输出和数据库查询，后面很容易忘记特殊处理。

## 四、领取时这个字段应该是什么值

本轮先理解规则，不要求你现在改 Repository：

```text
now = 当前 UTC 时间
leaseDuration = 15 秒
HeartbeatAt = now
LeaseExpireAt = now + leaseDuration
```

也就是说，未来 `Acquire` 创建 Attempt 时，两个时间应同时写入。之后每次续租：

```text
HeartbeatAt = now
LeaseExpireAt = now + leaseDuration
```

不要让 Worker 自己提交一个“我认为租约到什么时候”，否则客户端时钟不一致会影响 Server 判断。租约截止时间必须由 Server 计算，Worker 只请求续租并携带自己的身份和 `lease_token`。

## 五、一个重要知识点：租约不是任务超时

继续用上面的例子：

```text
任务 timeout_seconds = 60
Attempt lease = 15 秒，每 5 秒续一次
```

它们解决不同问题：

- 任务超时：这次任务最多执行 60 秒，属于业务执行限制。
- 租约过期：Server 最多相信 Worker 15 秒没有续租，属于故障恢复限制。

任务可能执行了 10 秒后 Worker 崩溃：任务超时还没到，但租约先过期，Server 仍然需要恢复它。反过来，Worker 可以一直续租，但任务执行超过 60 秒，Worker 最终仍应按任务超时上报 `TIMEOUT`。

## 六、本轮完成标准

你现在只需要完成：

1. 把 `task_service.go` 的默认提示改成包含 `fail`。
2. 给 `TaskAttempt` 增加 `LeaseExpireAt *time.Time`。
3. 执行：

```powershell
gofmt -w internal/service/task_service.go internal/model/task_attempt.go
go build ./...
```

暂时不要自己猜着改 `Acquire`、Handler 或 Runner。下一轮我会先检查这两个字段是否写对，然后用同一个 `sleep 60 秒` 的例子，带你实现 Repository 的“续租一次”方法：它会检查 Worker、Instance、Attempt 和 `lease_token`，只有匹配时才把过期时间往后推。

## 七、当前还没有完成的事情

这一小步完成后，系统仍然没有自动续租能力。也就是说：

- 数据库有了保存租约截止时间的位置；
- 但 Acquire 还没有写入它；
- Worker 还不会发送 Attempt 心跳；
- Server 还没有扫描过期租约；
- 旧 Worker 的迟到上报仍要等后续状态和 Token 约束完善。

所以本轮不要把“增加字段”理解成“故障恢复已经完成”。它只是把恢复所需要的事实先放进数据模型。
