# 阶段 9：DAG 工作流基础

## 从零理解 DAG

如果你之前没有接触过 DAG，可以先不要把它理解成复杂算法。它本质上是在描述一件事：**多个任务之间存在先后依赖，系统要根据依赖自动决定下一步执行谁。**

### 1. 普通任务和工作流的区别

你现在已经实现的普通任务是这样的：

```text
定时到点
  ↓
创建一个 TaskInstance
  ↓
Worker 执行它
  ↓
SUCCESS / FAILED / TIMEOUT / CANCELED
```

它只描述一个任务自己的生命周期。比如“每天 10 点发送报表”。系统只需要知道什么时候执行、由哪个 Worker 执行、失败是否重试。

但真实业务经常不是一个动作，而是一串有依赖关系的动作。例如每天生成销售报表：

```text
1. 从订单库读取昨天的订单
2. 清洗无效订单
3. 计算销售总额
4. 生成 Excel 文件
5. 发送邮件
```

这里不能简单地把五个任务都设置成 10 点执行：

- 清洗必须等读取完成。
- 计算必须等清洗完成。
- 生成文件必须等计算完成。
- 发邮件必须等文件生成完成。

因此需要一个新的对象来表达“任务之间的依赖关系”，这就是工作流；工作流中的依赖结构如果没有环，就是 DAG。

### 2. DAG 这个词分别是什么意思

DAG 是 `Directed Acyclic Graph` 的缩写，中文是“有向无环图”。可以拆成三个词理解。

#### Graph：图

这里的“图”不是柱状图，而是由“点”和“线”组成的结构：

```text
点：任务节点
线：节点之间的关系
```

在 FlowCron 中：

```text
点 = 一个工作流节点，例如 fetch、clean、notify
线 = 一个依赖关系，例如 fetch → clean
```

#### Directed：有向

每条线都有方向。`fetch → clean` 表示 clean 依赖 fetch，不能反过来理解成“它们互相依赖”。

方向决定执行顺序：

```text
fetch 完成
  ↓
clean 才有资格开始
```

#### Acyclic：无环

不能出现沿着依赖一直走，最后又回到原节点的情况：

```text
A → B → C → A
```

这个流程没有合法的第一步：A 要等 C，C 要等 B，B 又要等 A。如果允许发布，运行时会永久等待，所以发布时必须拒绝有环图。

### 3. 节点和边到底表达什么

看下面这张图：

```text
拉取订单 ──→ 清洗订单 ──→ 计算金额 ──→ 发送报表
```

四个方框是节点，三个箭头是边：

```text
节点：拉取订单、清洗订单、计算金额、发送报表
边：拉取订单 → 清洗订单
    清洗订单 → 计算金额
    计算金额 → 发送报表
```

边不代表“前一个任务调用后一个任务的 HTTP 接口”，它只代表调度规则：后一个节点必须等前一个节点满足条件。真正执行仍然交给已有的 TaskInstance、Worker 和 Executor。

### 4. 入口、出口、分支和汇聚

这些词描述的是图的形状。

入口节点：没有任何前置节点的节点。它是工作流开始时第一个可以执行的节点。

出口节点：没有后继节点的节点。它完成后，工作流可能就结束了。

分支：一个节点有多个后继节点。

```text
          ┌── 清洗订单 ──┐
拉取订单 ──┤              ├── 发送报表
          └── 生成统计 ──┘
```

拉取订单是分支点，清洗订单和生成统计可以并行。

汇聚：一个节点有多个前置节点。

```text
清洗订单 ──┐
           ├── 发送报表
生成统计 ──┘
```

发送报表是汇聚节点。它必须等待清洗订单和生成统计都成功，不能只等其中一个。

## 三、一个完整的实际运行例子

假设你要做“每日销售报表”工作流，节点如下：

```text
A fetch_orders：拉取订单
B clean_orders：清洗订单
C aggregate_sales：汇总销售额
D build_report：生成报表文件
E send_email：发送邮件
```

依赖边如下：

```text
A → B
B → C
C → D
D → E
```

一次真实运行的时间线是：

```text
10:00  创建 WorkflowInstance #100
10:00  A 没有前置节点，状态为 READY
10:00  创建 A 对应的 TaskInstance #1001
10:01  A 成功，A 变成 SUCCESS
10:01  B 的所有前置节点都成功，B 变成 READY
10:01  创建 B 对应的 TaskInstance #1002
10:03  B 成功，C 变成 READY
10:03  C 执行成功，D 变成 READY
10:05  D 生成文件成功，E 变成 READY
10:06  E 发送邮件成功
10:06  所有节点成功，WorkflowInstance #100 变成 SUCCESS
```

注意这里有三种不同的“对象”：

```text
工作流定义：每日销售报表这个流程是什么
工作流实例：今天 10:00 运行的这一次流程
TaskInstance：其中某一个具体节点实际生成的执行任务
```

如果 B 失败：

```text
B 对应的 TaskAttempt 失败
如果还有重试，复用 B 的 TaskInstance 重试
如果最终失败，B 的 NodeInstance 变成 FAILED
WorkflowInstance 变成 FAILED
C、D、E 不再创建 TaskInstance
```

这就是为什么 DAG 层不能替代现有执行层：节点失败、重试、租约过期等底层问题仍由 TaskInstance/Attempt 处理；DAG 只根据最终节点结果决定依赖推进。

## 四、为什么不能直接用一张 workflow 表

你可能会想：把节点和边直接放在 `workflow_definitions` 的 JSON 字段里不就行了？学习阶段可以临时这么做，但项目需要可靠运行时，拆分对象更清楚。

### Definition 和 Version 为什么分开

假设周一发布 v1：

```text
A → B → C
```

周二用户想在 B 后面增加一个 D：

```text
A → B → D → C
```

如果直接修改原工作流，周一已经运行但尚未结束的实例会遇到问题：它到底按旧结构还是新结构继续？

有版本后：

```text
WorkflowDefinition：每日销售报表
    ├── Version 1：A → B → C
    └── Version 2：A → B → D → C
```

周一的 WorkflowInstance 绑定 v1，周二启动的新实例绑定 v2，互不影响。这就是不可变版本的实际价值。

### Node 和 NodeInstance 为什么分开

`clean_orders` 这个节点定义可以被执行一万次，但每次运行的状态不同：

```text
Node 定义：clean_orders
今天实例：SUCCESS
昨天实例：FAILED
明天实例：WAITING
```

所以定义描述“应该怎么做”，实例描述“这一次做到了什么状态”。这是所有调度系统都会区分的概念。

### NodeInstance 和 TaskInstance 为什么都需要

NodeInstance 关心工作流：前置是否完成、后继是否就绪、工作流是否终止。

TaskInstance 关心执行：由哪个 Worker 领取、Attempt 是多少、租约是否续期、失败是否重试。

一个节点可能经历多个 Attempt，但仍然只是一个 NodeInstance：

```text
NodeInstance clean_orders
    └── TaskInstance #1002
            ├── Attempt 1：租约过期
            └── Attempt 2：成功
```

如果把这些概念混在一张表里，工作流依赖状态和 Worker 执行状态会互相覆盖，重试也会变得混乱。

## 五、为什么根节点先 READY，其他节点 WAITING

启动工作流时，系统必须知道谁现在可以执行。最简单的方法是计算每个节点的入度：

```text
入度 = 指向这个节点的边数量
```

例如：

```text
A → B
A → C
B → D
C → D
```

入度是：

```text
A = 0
B = 1
C = 1
D = 2
```

因此：

```text
A → READY
B、C、D → WAITING
```

A 成功后，B 和 C 的前置全部满足，所以它们都可以 READY；D 仍然 WAITING，因为它还有两个前置节点。

这比“每隔几秒扫描所有节点，看起来差不多就执行”更可靠，因为 READY 的条件是明确的、可计算的、可以在事务里判断的。

## 六、拓扑排序为什么能发现环

拓扑排序不是在决定最终的执行顺序，而是在发布时证明依赖关系可以被满足。

以：

```text
A → B
A → C
B → D
C → D
```

为例：

1. 找到入度为 0 的 A，放入队列。
2. 取出 A，删除 A 发出的两条边，B 和 C 入度都减为 0。
3. 取出 B，D 入度从 2 减为 1。
4. 取出 C，D 入度从 1 减为 0。
5. 取出 D。
6. 一共处理 4 个节点，等于节点总数，说明无环。

如果是：

```text
A → B
B → C
C → A
```

三个节点初始入度都是 1，没有节点可以放入队列，处理数量是 0，小于总数 3，因此有环。

为什么发布时校验，而不是运行时才发现？因为发布时拒绝非法流程，用户能立刻修正；运行时才发现会产生一个已经创建但永远无法完成的 WorkflowInstance。

## 七、状态为什么要拆成 WAITING、READY、RUNNING

这三个状态看起来相似，但代表三个不同阶段：

```text
WAITING：依赖还没满足
READY：依赖已满足，但还没创建或领取执行任务
RUNNING：已经创建 TaskInstance，正在执行或等待 Worker
```

例如汇聚节点 D：

```text
B 成功，C 未完成       → D = WAITING
B、C 都成功            → D = READY
已创建 D 的 TaskInstance → D = RUNNING
```

如果没有 READY，系统很难区分“依赖尚未满足”和“已经满足但派发动作正在进行”。这种区分对事务重试和故障恢复很重要。

## 八、一次节点推进为什么需要事务

当节点 B 成功时，系统至少要做三件事：

```text
1. B 改为 SUCCESS
2. 找到并判断后继节点 D
3. D 就绪后创建 TaskInstance
```

如果第 1 步成功、第 3 步前进程崩溃，就可能出现 B 已成功，但 D 永远 WAITING。把这些动作放在同一事务里，可以保证：

```text
全部成功提交
或全部回滚
```

以后即使引入 MQ，也要用 Outbox 解决“数据库状态提交了但消息没发出去”的问题；阶段 9 先用同一个 MySQL 事务把逻辑闭环。

## 九、阶段 9 第一版的范围

第一版只实现：

```text
固定节点
固定有向边
无环校验
根节点启动
全部前置成功后推进
节点失败/取消结束工作流
节点结果重复上报幂等
```

暂时不实现：

```text
条件边
忽略失败和继续策略
子工作流
人工审批
复杂输入输出映射
暂停、恢复、补跑
MQ、Outbox、对象存储
```

先把固定 DAG 跑通，是因为后续所有高级能力都建立在“节点依赖和终态推进正确”之上。

## 开始前的已知问题

阶段 8 还有真实 MySQL/Worker 手工验收，以及成功结果 JSON 比较、续租错误记录、Reaper 批量上限等小技术债。这些暂时不阻塞 DAG 主线，但不能把阶段 8 视为生产级验收完成。阶段 9 会复用现有的 TaskInstance、Attempt、Worker、租约、重试、取消和 Report。

## 为什么 WorkflowInstance 暂时没有 WorkflowAttempt

这不是漏设计，而是因为当前阶段的执行重试粒度是“节点”，不是“整张工作流”。

一个工作流实例表示一次逻辑运行：

```text
WorkflowInstance #100
    ├── NodeInstance A
    ├── NodeInstance B
    └── NodeInstance C
```

真正占用 Worker、拥有租约、需要续租和上报的是节点对应的 TaskInstance：

```text
NodeInstance B
    └── TaskInstance #200
            ├── Attempt 1：租约过期
            └── Attempt 2：执行成功
```

这里 B 失败后重试，只需要增加 TaskAttempt，不应该把整个 WorkflowInstance 重新创建一遍。A 已经成功的结果也不需要重新执行，C 仍然等待 B 成功即可。

如果增加 WorkflowAttempt，就必须先回答很多更复杂的问题：

```text
工作流整体重试时，已经成功的 A 要不要重新执行？
B 已经执行了一半的外部副作用怎么办？
C 的旧 TaskInstance 是否要取消？
新一轮执行是否复制所有 NodeInstance？
两轮工作流是否可以并发运行？
```

这些问题不是简单地给 WorkflowInstance 加一列 `attempt_no` 就能解决的。整张工作流重新执行可能重复扣款、重复发邮件、重复写入数据，所以必须有明确的补跑、幂等和副作用策略，属于阶段 10 以后能力。

当前阶段如果用户想“再运行一次整个工作流”，正确做法是创建新的 WorkflowInstance，并绑定同一个已发布版本：

```text
WorkflowInstance #100：第一次运行，最终 FAILED
WorkflowInstance #101：用户重新启动，重新运行同一版本
```

这叫“重新运行”或“补跑”，不是同一个实例内部的 Attempt 重试。

因此当前层次是：

```text
WorkflowInstance：一次逻辑工作流运行
WorkflowNodeInstance：这次运行中的一个节点
TaskInstance：节点对应的一次执行任务
TaskAttempt：该执行任务的第几次物理尝试
```

以后确实可能增加 `WorkflowRun`、`WorkflowRerun` 或 `WorkflowAttempt`，用于暂停恢复、从失败节点继续、整条流程补跑、失败策略和人工审批。但那时需要同时定义节点复用规则、版本绑定、幂等键和副作用处理，不能现在先加一个没有明确语义的字段。

## TaskDefinition 会不会被 DAG 替代

不会。DAG 的单位是“一个工作流”，但工作流里的每个节点仍然是一个具体任务。更准确的关系是：

```text
Workflow = 一张任务依赖图
Node     = 图中的一个任务节点
TaskDefinition = 这个任务具体要怎么执行
```

例如“每日数据处理”是 Workflow，里面有：

```text
fetch_orders  →  clean_orders  →  build_report
```

这三个节点仍然需要知道：

```text
使用 BUILTIN 还是 HTTP
payload 是什么
超时时间是多少
失败允许重试几次
重试间隔是多少
```

这些正是 TaskDefinition 的价值。DAG 只决定“什么时候允许它执行”，不负责替代它的执行配置。

当前 `TaskDefinition` 还包含 `ScheduleType`、`CronExpr`、`ExecuteTime` 和 `NextRunTime`。这些字段只适用于“独立任务模式”：

```text
TaskDefinition.Enabled + CronExpr
    ↓ Scheduler
生成 TaskInstance(trigger_type = SCHEDULED)
```

当同一个 TaskDefinition 被工作流节点使用时，节点的执行顺序由 DAG 决定：

```text
WorkflowNode READY
    ↓
生成 TaskInstance(trigger_type = WORKFLOW)
```

此时不应该再读取这个任务的 `CronExpr` 来决定节点何时运行，否则就会发生两个调度器同时控制同一个节点的问题。工作流的启动时间由工作流触发方式决定，节点的启动时间由前置节点是否成功决定。

因此当前阶段采用下面的简单规则：

| 使用方式 | 谁决定什么时候执行 | 使用 TaskDefinition 的哪些内容 |
|---|---|---|
| 独立任务 | `ScheduleType`、Cron、Once 时间 | 类型、Payload、超时、重试、调度配置 |
| 工作流节点 | DAG 依赖和工作流启动 | 类型、Payload、超时、重试；忽略独立调度字段 |

发布工作流版本时，应该把 TaskDefinition 的执行配置复制到 WorkflowNode 快照中：

```text
task_type
payload
timeout_seconds
max_retry
retry_interval_seconds
```

不应该在节点每次运行时重新读取最新 TaskDefinition。否则用户修改任务后，已经发布的工作流版本会悄悄改变行为。

从长期设计看，可以把当前模型进一步拆成：

```text
TaskDefinition：只描述执行内容
TaskTrigger：描述 Cron、Once、手动触发
Workflow：描述多个任务的依赖关系
```

但为了快速完成当前项目，暂时不需要大规模重构。只要在服务层明确：独立任务读取调度字段，工作流节点忽略调度字段，就不会冲突。后续进入企业级重构时，再把调度触发器从 TaskDefinition 中拆出来。

## 一、完成阶段 9 后是不是最小完整形态

如果“最小完整形态”指可实际使用的调度编排平台，那么是的。完成阶段 9 基础 DAG 后，系统能完成：

```text
任务定义 → 定时/手动实例 → Worker 执行 → 租约/重试/取消
        → 多任务依赖编排 → 工作流成功或失败
```

但这不是最终企业级版本。条件分支、复杂失败策略、可观测性、Redis、MQ、Outbox、高可用、安全和 Agent 仍属于后续阶段。

## 二、用实际场景理解 DAG

每日数据流程可能是：

```text
A：拉取原始数据
    ↓
B：清洗数据
    ↓
C：写入数据库
```

也可能是：

```text
          ┌── B：清洗数据 ──┐
A：拉取 ──┤                  ├── D：发送通知
          └── C：生成报表 ──┘
```

第一版规则：A 成功后 B、C 才能开始；B、C 都成功后 D 才能开始；任意节点失败，工作流失败；任意节点取消，工作流取消。条件分支、忽略失败、子工作流和审批放到阶段 10。

## 三、六类核心对象

### WorkflowDefinition：工作流身份

表示“哪个工作流”，例如“每日数据处理流程”。它属于用户，长期存在，不表示某次运行。

```text
id, user_id, name, description, status, created_at, updated_at
```

### WorkflowVersion：不可变配置版本

表示某个工作流的具体版本。发布后不能修改，修改流程必须创建新版本。

```text
id, workflow_definition_id, version_no
status(DRAFT/PUBLISHED/ARCHIVED), published_at, created_at
```

WorkflowInstance 必须绑定版本，而不是只绑定定义。否则用户修改流程后，历史运行会失去准确解释。

### WorkflowNode：版本中的节点定义

节点表示“要执行什么”。可以引用已有 TaskDefinition，并在发布时复制快照：

```text
node_key, name, task_definition_id
task_type_snapshot, payload_snapshot
timeout_seconds, max_retry, retry_interval_seconds
```

`task_definition_id` 用于追溯，快照用于保证版本行为不被后续任务修改影响。依赖关系使用稳定的 `node_key`，例如 `fetch`、`clean`、`notify`。

### WorkflowEdge：有向依赖边

保存：

```text
from_node_key → to_node_key
```

第一版不保存条件表达式和分支规则。

### WorkflowInstance：一次工作流运行

用户在某个时间启动一次工作流，就是一个 WorkflowInstance。

```text
PENDING → RUNNING → SUCCESS
                   → FAILED
                   → CANCELED
```

### WorkflowNodeInstance：某次运行中的节点

它表示“这一次运行里的 fetch 节点”，不是节点定义本身。

```text
WAITING → READY → RUNNING → SUCCESS
                         → FAILED
                         → CANCELED
```

它需要关联 `workflow_instance_id`、节点定义和 `task_instance_id`。`task_instance_id` 是它连接现有 Worker 执行系统的桥梁。

## 四、发布前的 DAG 校验

发布版本前必须检查：

1. `node_key` 非空且在版本内唯一。
2. 边的起点和终点都存在。
3. 不允许自环，例如 `A → A`。
4. 不允许重复边，例如两次 `A → B`。
5. 至少一个入口节点，至少一个出口节点。
6. 节点数和边数不超过限制。
7. 拓扑排序确认无环。

拓扑排序维护每个节点的入度。先把入度为 0 的节点放入队列，取出后给后继节点入度减一。最后：

```text
处理数量 == 节点总数 → 无环
处理数量 < 节点总数  → 有环
```

这是 O(V+E) 算法，普通 Go 的 map、slice 和队列就够用。

## 五、创建和发布版本

流程是：

```text
创建 WorkflowDefinition
→ 创建 DRAFT Version
→ 保存节点和边
→ 校验节点、边、入口、出口和环
→ DRAFT → PUBLISHED
```

发布应使用条件更新：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED', published_at = ?
WHERE id = ? AND status = 'DRAFT'
```

影响行数不是 1 就返回状态冲突。发布后的节点和边不能修改。

## 六、启动工作流实例

启动已发布版本时，在一个事务中完成：

1. 锁定并读取 PUBLISHED 版本。
2. 创建 WorkflowInstance，并绑定 `workflow_version_id`。
3. 为每个节点创建 WorkflowNodeInstance。
4. 入度为 0 的节点设为 READY，其他节点设为 WAITING。
5. 工作流改为 RUNNING。
6. 为根节点创建 TaskInstance，建立关联。
7. 根节点从 READY 改为 RUNNING。

这样不会出现工作流已经 RUNNING，但根节点任务没有生成的半完成状态。

建议增加：

```go
TriggerTypeWorkflow TriggerType = "WORKFLOW"
```

已有 Acquire、Attempt、Renew、Report、Retry、Cancel、Reaper 都继续复用。

## 七、节点成功后的推进

假设 `clean` 成功，必须在事务中：

1. `clean`：RUNNING → SUCCESS。
2. 查询所有后继节点。
3. 对每个后继节点查询全部前置节点。
4. 只有所有前置节点 SUCCESS，后继节点才 WAITING → READY。
5. READY 节点创建 TaskInstance，并转为 RUNNING。
6. 检查是否所有节点成功；如果是，WorkflowInstance → SUCCESS。

对于 `B → D`、`C → D`，B 成功时 D 仍 WAITING；C 也成功后 D 才 READY。汇聚节点绝不能因为任意一个前置成功就提前执行。

## 八、失败、取消和重复上报

第一版规则：

- 节点 FAILED：NodeInstance → FAILED，WorkflowInstance → FAILED，未启动节点不再派发。
- 节点 CANCELED：NodeInstance → CANCELED，WorkflowInstance → CANCELED，不再派发下游。
- 节点重试：复用已有 TaskInstance/Attempt，不重复创建 NodeInstance。
- 重复节点成功：NodeInstance 已 SUCCESS 时，相同事件幂等返回，不能重复创建下游任务。

建议约束：

```text
(workflow_instance_id, workflow_node_id) 唯一
一个 NodeInstance 只能建立一次 TaskInstance 关联
WAITING → READY 只能成功一次
```

## 九、DAG 与现有执行系统的边界

```text
WorkflowNodeInstance
        ↓ 创建
TaskInstance(trigger_type = WORKFLOW)
        ↓ 复用
Acquire → Attempt → Renew → Report → Retry/Cancel/Reaper
```

Worker 不需要知道 DAG。Worker 只执行 TaskInstance；Server 在任务完成事务中根据工作流关联推进 NodeInstance。阶段 9 可以在同一个 MySQL 事务中推进，之后再用 Outbox 可靠投递节点完成事件。

## 十、开发顺序

1. 定义六类模型和状态常量，建立迁移。
2. 实现 WorkflowDefinition 和 DRAFT Version 创建。
3. 实现节点、边保存和发布前 DAG 校验。
4. 实现发布不可变版本。
5. 实现启动 WorkflowInstance 和根节点 TaskInstance。
6. 实现节点成功后的依赖检查和下游派发。
7. 实现节点失败/取消导致工作流终态。
8. 将 Report 成功、失败、取消接入 NodeInstance 推进。
9. 手工验收串行、并行、汇聚、有环和重复上报。

第一节编码先做第 1～3 步：模型、迁移和 DAG 校验。不要一开始写节点推进，因为没有不可变版本和合法 DAG，运行时状态没有稳定基础。

## 十一、阶段 9 完成标准

```text
可以创建工作流定义和草稿版本
节点和边引用合法
自环、重复边和有环图无法发布
已发布版本不可修改
WorkflowInstance 固定绑定一个版本
根节点能够创建并执行 TaskInstance
串行节点按依赖顺序执行
并行分支可以同时进入 READY/RUNNING
汇聚节点等待全部前置成功
节点失败或取消能结束工作流
重复节点完成事件不会重复推进下游
```

达到这些标准后，项目就具备“任务调度平台 + 基础工作流编排”的最小完整形态。阶段 10 以后是在这个核心模型上增加表达能力和生产化能力。
