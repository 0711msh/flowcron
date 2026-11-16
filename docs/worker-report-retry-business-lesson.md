# Worker 结果上报失败后的有限重试

本节目标：任务已经执行完之后，如果 Worker 上报结果遇到网络故障，安全地重复发送同一份 Report；不能因此重新执行任务，也不能重复释放 Server 侧的 Worker 槽位。

## 开始本节前：检查上一轮改动与遗留问题

### 上一轮新增代码审阅

上一轮 `internal/service/task_service.go` 增加了手动运行任务、查询 Instance 和查询 Attempt 的 Service 能力。手动 Run 的主要业务路径已经形成：按 `TaskID + UserID` 找到任务定义，复制 Payload 快照，创建一个 `PENDING` 的手动触发 Instance。这个方向与项目现有的“任务定义描述长期配置、Instance 描述一次运行”模型一致。

开始写下一块 Worker 逻辑前，先修正这些已发现的问题：

1. 手动 Run 创建 Instance 时还没有复制 `TaskDefinition.RetryIntervalSeconds`。新增的 Instance 会拿到模型默认值，可能和用户配置的重试间隔不同。Instance 创建时要把本次运行会用到的配置快照完整，不能之后再依赖可变的 TaskDefinition。
2. `validatePayload` 最外层 `default` 调用了 `apperror.InvalidParams(...)`，但没有 `return`，因此非法 `task_type` 会继续走到函数末尾并被当作校验成功。应返回这个错误；错误文案也要准确表达支持的类型是 HTTP 和 BUILTIN。
3. Scheduler 创建 Instance 的路径也要检查并快照 `RetryIntervalSeconds`。只修手动 Run 会让手动任务与定时任务采用不同重试策略。

这几项不是结果上报重试的新逻辑，但会影响上一块“任务失败后延迟重试”的正确性，先修它们能避免新业务建立在不一致的 Instance 数据上。

### 阶段 8 还未收尾的问题

在开始本块编码前，也要记住这些可靠性遗留项：

1. `CompleteSuccess` 和 `CompleteFailure` 首次写入终态前必须确认 `LeaseExpireAt` 非空且晚于 Server 当前时间；已经接受的同一 Attempt、同一结果重放则应在租约检查之前走幂等成功。
2. 成功 Report 的结果比较不能直接使用 JSON 原始字节相等；空白和对象键顺序不影响 JSON 语义，并且比较不能把大整数解析成 `float64` 而损失精度。
3. `runOne` 的续租错误分支目前为空。非预期续租错误应记录；任务结束或 Worker 停止导致的 Context 取消不能误记成续租故障。
4. Reaper 的候选查询尚需加入固定批量上限，避免单轮把大量过期 Attempt 全部读入内存。
5. 仍需用真实 Server、MySQL 和 Worker 做手工验收：租约续期、租约过期恢复、重试排队、旧 token 被拒绝、相同 Report 幂等，以及槽位只释放一次。

这些问题已经先列在新业务教学文档前面，明天可以先按这里逐项修复。不要因为 `go build ./...` 通过就认为状态机和租约语义一定正确，编译器无法判断重试次数、租约边界或重复扣减槽位是否符合业务规则。

## 一、先用一个真实故障场景理解本业务

假设 FlowCron 有个任务：调用支付系统为订单扣款。Worker A 领取任务后，支付系统已经成功扣款，Executor 返回成功。接下来 A 向 Server 发送 Report，Server 收到请求、提交了数据库事务，但响应包在网络中丢失。

此时 A 看到的是“请求超时”，但现实有两种可能：

```text
可能一：Report 根本没到 Server，数据库还显示 RUNNING。
可能二：Server 已经提交成功，只是响应没有回到 A。
```

Worker 没有办法仅凭超时区分这两种情况。若它重新执行扣款任务，可能造成第二次扣款；若它直接放弃，Server 可能暂时不知道任务已经成功。

本业务的做法是：保留第一次执行生成的最终 Report，在短时间内原样重发。Server 用 Attempt 身份和幂等规则处理：第一次没提交就正常写入；第一次已提交就识别为相同结果并返回成功。Worker 不重新调用 Executor。

## 二、先区分两种“重试”

项目中有两种完全不同的重试，虽然名字相近，业务后果却不同：

| 名称 | 重试的对象 | 是否再次执行 Executor | 是否创建新 Attempt |
|---|---|---:|---:|
| 任务执行重试 | 任务本身失败或租约过期后的再次执行 | 是 | 是，AttemptNo 增加并使用新 LeaseToken |
| 结果上报重试 | 一次执行的最终结果没能可靠送到 Server | 否 | 否，仍然是同一个 Attempt |

例子：第一次执行失败，Instance 按重试策略进入 `PENDING`，到期后 Acquire 创建 `AttemptNo=2`，这是任务执行重试。Attempt 2 执行成功后，Report 遇到网络断开，再发送同一个成功结果，这是结果上报重试。

要牢记：上报失败不等于任务执行失败。它只代表 Worker 当前不知道 Server 有没有收到结果。

## 三、Worker 从执行完成到上报结束的完整流程

```text
Acquire 得到 Attempt 和 LeaseToken
  ↓
runOne 启动任务 Context 与续租循环
  ↓
Executor 执行一次并返回结果
  ↓
取消任务 Context，等待续租 goroutine 退出
  ↓
把执行结果构造成一份最终 Report
  ↓
使用独立的 reportCtx 发送 Report
  ├─ Server 接受或确认幂等 → runOne 返回
  ├─ 明确业务拒绝 → 停止重试并记录错误
  └─ 临时网络/Server 错误 → 等待后重发同一 Report
          ├─ 在限制内成功 → runOne 返回
          └─ 次数或总时间耗尽 → 记录最终失败，runOne 返回
  ↓
Runner 的 defer 释放 Worker 本地并发槽位
```

续租 goroutine 必须在 Report 之前结束。执行结束后若仍继续续租，Server 会认为 Attempt 仍由 Worker 正常持有，影响租约恢复；而且同一个任务执行已结束，不该让续租逻辑和终态上报并行争抢状态。

## 四、Report 为什么必须是一份固定结果

重试开始前，Worker 已经得到一份结果。之后所有 HTTP 请求必须代表同一个事实：

```text
AttemptID
InstanceID
LeaseToken
Status
Summary / Result
ErrorCode / ErrorMessage
```

这意味着：

- 不重新执行 Executor。
- 不获取新的 Attempt 或 LeaseToken。
- 不把 SUCCESS 改成 FAILED，只因为 HTTP 请求失败。
- 不改变结果、错误码或错误信息。
- 不在每次重试前重新构造另一份业务结果。

可以把 Report 看作已经封好的快递包裹。网络失败时重新投递的是这个包裹，不是重新生产一件商品。否则扣款、发邮件、创建外部订单等副作用可能重复发生。

## 五、为什么 Report 要使用独立 Context

`taskCtx` 是任务执行和租约续期的生命周期：任务超时、Executor 返回或 Worker 停止时，它会被取消。Report 恰好发生在 Executor 返回之后，所以不能用已经取消的 `taskCtx` 做重试。

应从仍可用于收尾的 `processCtx` 派生 `reportCtx`，给上报设置自己的总时限：

```text
taskCtx：控制 Executor，任务结束就取消。
renew 请求 Context：每次续租的短超时，父级是 taskCtx。
reportCtx：控制最终结果上报，父级是 processCtx，并有独立总超时。
```

真实场景是收到系统关闭信号：Worker 不再领取新任务，但对已经领取的任务仍要完成收尾。`processCtx` 在 Runner 的优雅退出流程中仍可用于上报；`taskCtx` 则早已因 Executor 完成而取消。

Context 负责生命周期和取消，不负责表达业务成功或失败。Report 被 Context 取消时，不能据此把任务结果改成 FAILED。

## 六、有限次数、退避与总时限

第一版使用简单固定策略即可：最多发送 5 次，发送失败后分别等待 1 秒、2 秒、4 秒、8 秒；整个上报过程再受 30 秒总时限限制。

```text
第 1 次发送失败 → 等 1 秒
第 2 次发送失败 → 等 2 秒
第 3 次发送失败 → 等 4 秒
第 4 次发送失败 → 等 8 秒
第 5 次发送失败 → 停止
```

为什么不每 10 毫秒重发？Server 故障时大量 Worker 高频重试会继续压垮 Server。退避让间隔逐渐变长，给服务恢复时间。

为什么还要总时限？因为某次 HTTP 请求和每次退避都占用 Worker goroutine 与本地并发槽位。即使配置了次数，也应该有上限保证这段逻辑不会意外卡很久。每次 HTTP 请求本身也要受 `reportCtx` 控制；退避等待要可被 Context 取消，避免 Worker 关闭时还睡满等待时间。

这里的“第几次发送”是本地 HTTP 请求次数，不是数据库的 `AttemptNo`。例如 AttemptNo=2 的成功结果可以发送 5 次 Report；它仍然只是一轮业务执行。

## 七、错误分类：同一个请求重发有没有机会成功

重试的判断标准是：短暂等待后再次发送同一个请求，结果是否可能改变。

| 错误情况 | 建议处理 | 原因 |
|---|---|---|
| DNS 或连接暂时失败、连接重置 | 重试 | 网络状态可能恢复，请求也可能未到达 Server |
| 请求或响应读取超时 | 重试 | Server 可能没处理，也可能已提交；固定请求可安全重放 |
| HTTP 500、502、503、504 | 重试 | 通常代表临时 Server 或代理故障 |
| HTTP 400 参数错误 | 不重试 | 同一份错误参数不会自行变正确 |
| HTTP 401、403 身份或权限错误 | 不重试 | 反复发同一请求不会恢复权限 |
| HTTP 404、409 Attempt 不存在或状态冲突 | 通常不重试 | 需要结合 Server 的稳定错误码；旧 Attempt/结果冲突不会靠等待解决 |
| LeaseToken 无效或已过期 | 不重试 | 同一个旧凭证不能获得新租约 |
| Worker 关闭导致 `context.Canceled` | 结束本轮 | 这是主动取消，不是可以靠立即重试修复的网络故障 |

当前 `Client.doJSON` 将 API 错误包装成 `APIError`，可通过 `errors.As` 检查状态码和业务错误码；网络错误则保留了底层错误链，可用 `errors.Is` 或 `net.Error` 判断。实现时不要简单地“任何 error 都重试”，也不要只看所有非 2xx 都重试。

特别注意：HTTP 409 有时表示永久状态冲突，有时也可能被 API 用于其他业务语义。应根据本项目返回的 API 业务错误码区分“旧租约/结果冲突”和确实可以恢复的情况；第一版将其作为不可重试错误是合理的保守策略。

## 八、Server 幂等是 Worker 重试的前提

结果重试只有在 Server 能安全接受重复请求时才安全。Server 对每次 Report 需要区分“首次终态写入”和“重复请求”：

```text
校验 Worker、Instance、Attempt 与 LeaseToken
  ↓
锁定并读取最新状态
  ↓
同一个 Attempt 已经接受了完全相同的终态结果？
  ├─ 是：返回幂等成功，不改数据，不释放第二次槽位
  └─ 否：继续判断首次写入条件
          ↓
       Attempt 仍 RUNNING 且 LeaseExpireAt > Server 当前时间？
          ├─ 否：拒绝
          └─ 是：首次写终态，并在同一事务中释放一次 Server 槽位
```

先做幂等判断、再检查租约有效性有重要原因：成功 Report 可能已提交，只是响应丢失。Worker 几秒后重发时，原租约也许已经到期。如果先查租约就拒绝了一个早已被接受的相同结果，Worker 会把“成功但响应丢失”误判为失败。

但幂等不等于“这个 Attempt 结束了就都返回成功”。必须确认 Attempt 身份、token 和已保存结果都与本次请求相符。旧 Worker 携带旧 token 上报新 Attempt 的结果不能成功。

对于 JSON Result，相同 JSON 可能有不同空格或对象键顺序，所以不能用原始字节比较；同时不能把 JSON 数字转成 `float64` 再比较，否则超过安全整数范围的大整数可能被改变。应选择能保留 JSON 数字精度的语义比较规则。此项仍是开始本块之前需要修复的 Server 端前置问题。

## 九、两个槽位分别由谁释放

Worker 本地槽位由 Runner 管。Runner 在启动 `runOne` 前占用一个容量槽，goroutine 返回时通过 `defer` 释放。因此即使 Report 最终失败，本地槽位也会在 `runOne` 返回时释放。

Server 数据库中的 `Worker.current_running` 是另一件事：

```text
首次有效 Report：事务内将 Attempt 终结并减一。
Report 从未成功到达 Server：租约到期后 Reaper 终结 Attempt 并减一。
重复 Report：只确认之前结果，不再次减一。
```

Report 重试期间 `runOne` 尚未返回，本地槽位继续占用。这能防止 Worker 在 Server 不可用时不停领取任务。Report 重试耗尽以后，Worker 本地槽位可以释放，但不能偷偷直接改 Server 状态；Server 的可信恢复路径是租约过期后由 Reaper 完成。

Server 侧的事务、状态条件更新和锁顺序必须保证 Report 与 Reaper 并发时只有一个路径能首次终结 Attempt 并释放槽位。不能让两个路径都基于旧读到的 RUNNING 状态各自减一。

## 十、上报耗尽后为什么不能重新执行任务

上报五次仍失败，只能证明 Worker 没能确认 Server 是否收到结果，不能证明 Executor 没有完成。

```text
Executor 已完成一次
→ Report 临时失败并有限重试
→ 最终仍失败：记录 AttemptID、发送次数和错误后返回
→ Runner 释放本地槽位
→ Server 租约到期后由 Reaper 恢复
→ 是否创建新 Attempt 由 MaxRetry 和 AttemptNo 决定
```

不能在 Report 失败分支再调用 Executor。对支付、邮件、订单等任务，这会造成重复副作用。系统整体仍是至少一次执行语义：如果 Server 最终确认不了结果并重新执行，业务任务仍应通过业务幂等键防重复；本节保证的是 Worker 不会把“上报不确定”直接错误地当作“执行失败并当场再跑”。

## 十一、这一整块的实现边界与推进顺序

按以下顺序实现，便于定位问题：

1. 先修复本文开头列出的 Instance 配置快照、非法 task_type 返回、Report 租约校验、JSON 语义比较和 Reaper 批量上限等遗留项。
2. 确认 `Client.Report` 仍然只发送一次请求；它不应该偷偷循环重试，因为它不知道 Worker 的总时限、错误分类和关闭策略。
3. 增加 Worker 侧有限重试流程：输入一份固定的 `ReportRequest`，按同一请求多次调用 `Client.Report`，执行错误分类、退避和总时限。
4. `runOne` 在 Executor 返回并停止续租后构造 Report，所有执行结果（成功、失败、超时、Unsupported task type）都走统一的有限上报路径。
5. 上报耗尽时向 Runner 返回错误并写清日志；不要改写 Report，也不要重新执行 Executor。Runner 已有的 `defer` 负责释放本地槽位。
6. 用手工方式验收请求重放、服务端已提交但响应丢失、临时 HTTP 5xx、不可重试的租约/状态冲突、总时限和 Reaper 兜底。

实现完这一块，阶段 8 的关键 Worker 结果上报闭环就完整了：执行一次、固定结果、有限重发、Server 幂等、最终超时恢复。之后再继续处理项目规划中的取消、运维观测和工作流阶段，不在这里扩展成消息队列或 Outbox 重构。

## 本节完成标准

- Worker 的 HTTP Report 失败时，按有限次数和总时限重试。
- 所有重试发送完全相同的 Attempt、token 和结果。
- 网络临时错误与明确业务拒绝被区分处理。
- Report 使用独立 Context，任务 Context 结束不会直接取消结果上报。
- Server 对相同已接受结果返回幂等成功，不重复修改状态或减槽位。
- 上报耗尽不会重新执行 Executor；本地槽位正常释放，Server 最终由 Reaper 恢复。
- `gofmt`、`go build ./...` 通过，并完成真实 Server/MySQL/Worker 手工验收。
