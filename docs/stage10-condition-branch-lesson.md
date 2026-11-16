# 阶段 10：条件分支与跳过策略

## 本节开始前的遗留问题

阶段 9 的 DAG 基础能力已经完成：工作流可以发布、启动，根节点可以执行，成功节点可以推进后继节点，并且支持并行、汇聚、失败、重试、取消和租约过期兜底。

阶段 9 为了尽快形成最小完整闭环，暂时采用了一个简单规则：

    前置节点成功
    -> 找到所有后继节点
    -> 满足依赖的后继节点继续执行

真实业务中并不是所有后继节点都会执行。例如订单金额不同，可能走人工审核或自动发货。没有条件分支，DAG 只能表达固定流程，不能表达实际业务决策。

本节先解决条件分支，以及未命中分支的跳过。不扩展子工作流、人工审批、事件等待和复杂表达式引擎。

---

## 一、用真实例子理解需求

订单处理工作流：

    拉取订单
        |
        +-- 金额 > 1000  -> 人工审核
        |
        +-- 金额 <= 1000 -> 自动发货

拉取订单可能返回：

    {
      "order_id": "O1001",
      "amount": 2500,
      "vip": true
    }

两条边分别配置为：

    拉取订单 -> 人工审核，条件：amount > 1000
    拉取订单 -> 自动发货，条件：amount <= 1000

金额为 2500 时，人工审核应该执行，自动发货不应该执行。

如果自动发货一直保持 WAITING，系统无法区分“还没执行”和“本来就不应该执行”，工作流最终会永久卡住。因此未命中的节点必须有明确终态：SKIPPED。

本次运行的结果应当类似：

    拉取订单 = SUCCESS
    人工审核 = RUNNING 或 SUCCESS
    自动发货 = SKIPPED

核心原则：

> 条件决定路径是否被激活；跳过状态记录没有被激活的路径已经完成决议。

---

## 二、节点、边和节点实例的职责

### 1. WorkflowNode：做什么

节点是一个动作，例如拉取订单、人工审核、自动发货、发送通知。节点保存执行配置和任务快照，回答：

    如果走到这里，要执行哪个任务？

节点不应该保存出口选择逻辑，因为同一个节点可以有多条出口。

### 2. WorkflowEdge：从哪里到哪里，以及什么时候走

边表示路径：

    A -> B

条件描述的是是否沿着这条路径继续，所以应该放在边上：

    A -> B，条件：amount > 1000
    A -> C，条件：amount <= 1000

一个节点可以有多个不同条件的出口。节点负责执行，边负责选择路径，这就是职责分离。

现有 WorkflowEdge 只有 FromNodeKey 和 ToNodeKey。后续至少需要增加一个条件配置字段，例如 ConditionExpression。发布后的版本必须固定边条件，运行过程中不能读取正在编辑的草稿。

### 3. WorkflowNodeInstance：这次运行发生了什么

WorkflowNode 是定义，WorkflowNodeInstance 是某一次工作流运行的实际状态。

同一个“自动发货”节点，今天可能因为金额大而跳过，明天可能因为金额小而成功。定义相同，但运行实例不同。因此 SKIPPED 必须放在 WorkflowNodeInstance 上。

---

## 三、为什么必须增加 SKIPPED

当前节点状态有：

    WAITING
    READY
    RUNNING
    SUCCESS
    FAILED
    CANCELED

需要增加：

    SKIPPED

SKIPPED 表示：这个节点在本次工作流运行中已经被判断为不需要执行。

它不是失败，也不是取消：

| 状态 | 含义 |
|---|---|
| FAILED | 节点执行了，但最终失败 |
| CANCELED | 节点被用户或系统取消 |
| SKIPPED | 节点没有执行，因为条件没有命中 |
| WAITING | 仍未得出结论，正在等待前置节点 |

如果没有 SKIPPED，未命中节点只能错误地停在 WAITING，或错误地标记为 SUCCESS。前者让工作流永远不结束，后者伪造了执行成功事实。

跳过时至少持久化：

    Status     = SKIPPED
    FinishedAt = now

通常不创建 TaskInstance，因为这个节点根本没有执行任务。

---

## 四、条件数据从哪里来

当前项目中，Worker 成功上报后，执行结果会保存到当前 TaskAttempt.Result。因此第一版数据链路是：

    Worker 执行任务
        -> 上报结构化 Result
        -> TaskAttempt.Result
        -> 工作流推进事务读取 Result
        -> 对后继边求值
        -> 决定执行还是跳过

例如上游结果：

    {
      "order_id": "O1001",
      "amount": 2500,
      "approved": false
    }

边条件可以读取：

    $.amount > 1000
    $.approved == true

不要使用 ResultSummary 判断条件。摘要是给人看的文本，不适合机器稳定解析；条件应使用结构化 JSON 结果。

第一版只允许当前节点的输出作为条件输入。不要一开始允许条件访问数据库、环境变量或外部服务，否则条件求值会带来不可控副作用。

---

## 五、条件表达式第一版应保持简单

第一版只支持常见业务判断：

    $.approved == true
    $.amount > 1000
    $.status == "VIP"
    $.amount >= 100 && $.country == "CN"
    ($.status == "VIP") || ($.amount > 1000)

允许：

    JSON 字段读取
    数字、字符串、布尔比较
    &&
    ||
    括号

禁止：

    任意 Go、JavaScript 或 Lua 代码
    文件访问、网络访问、数据库写入
    反射、Shell、任意函数调用

条件来自用户配置，并会在服务器上自动执行。把它当作任意代码执行，会产生严重安全问题。以后可以使用 CEL 等受限表达式引擎，但仍要限制变量、函数和执行时间。本节先把业务语义做对。

---

## 六、成功 Report 到条件分支的完整流程

假设 fetch_order 成功上报。

### 第 1 步：确认当前 Attempt

继续沿用阶段 9 规则：

    Attempt 存在
    LeaseToken 匹配
    Attempt 仍是 RUNNING，或是同一结果的幂等重放
    租约没有失效

旧 Worker 的迟到报告不能覆盖新 Attempt 的结果。

### 第 2 步：保存当前成功结果

在同一个事务中完成：

    Attempt -> SUCCESS，并保存结构化 Result
    TaskInstance -> SUCCESS
    当前 WorkflowNodeInstance -> SUCCESS

条件判断应该在结果确定后、同一个事务内进行，避免节点已经成功但后继读不到结果。

### 第 3 步：读取本次运行固定的图

根据 WorkflowInstance.WorkflowVersionID 查询本次运行的全部 WorkflowNode 和 WorkflowEdge。不能读取正在编辑的草稿，也不能只按 WorkflowDefinitionID 查询，否则可能混入其他版本。

### 第 4 步：找到当前节点的所有出口边

例如：

    fetch_order -> manual_review
    fetch_order -> auto_ship

必须逐条处理，不能只取一条后继。

### 第 5 步：逐条求值

把当前成功 Attempt.Result 作为输入：

    边 1：$.amount > 1000  -> true
    边 2：$.amount <= 1000 -> false

此时形成路径决议：

    manual_review：被激活
    auto_ship：没有被这条路径激活

### 第 6 步：处理命中的后继

命中只表示这条边允许继续。如果后继还有其他前置节点，仍要结合全部前置边判断。

例如：

    A -> D
    B -> D

即使 A 的边条件命中 D，只要 B 尚未完成，D 仍不能运行。

### 第 7 步：处理没有命中的后继

不能看到一条 false 边就马上跳过后继，因为后继可能有另一条入口：

    A -> D，条件 false
    B -> D，条件 true

D 仍可能通过 B 被激活。

只有当：

    后继的所有前置边都已经得到决议
    且没有任何一条前置边被激活

才能把后继标记为 SKIPPED。

### 第 8 步：判断工作流整体状态

每次成功、失败或跳过后，都重新判断：

    所有节点都是 SUCCESS 或 SKIPPED -> WorkflowInstance SUCCESS
    存在最终 FAILED -> WorkflowInstance FAILED
    存在 CANCELED -> WorkflowInstance CANCELED
    仍有 WAITING 或 RUNNING -> 继续运行

SKIPPED 是已决议状态，不能让它阻止工作流结束。

---

## 七、汇聚节点规则

图示：

        +-> B -+
    A --|      |-> D
        +-> C -+

如果 B、C 是条件分支，D 是汇聚节点，建议 MVP 采用以下规则：

1. 所有前置路径都必须已经有结论。
2. 有结论包括 SUCCESS 和 SKIPPED。
3. 至少一条前置路径被激活并成功完成，后继节点才能执行。
4. 所有前置路径都是 SKIPPED，后继节点也 SKIPPED。
5. 前置节点 FAILED 时，先沿用阶段 9 的失败即终止规则，本节不混入失败策略扩展。

例子：

    B = SUCCESS，C = SKIPPED -> D 执行
    B = SKIPPED，C = SUCCESS -> D 执行
    B = SKIPPED，C = SKIPPED -> D = SKIPPED

这样既不会只等待 SUCCESS 而永久卡住，也不会看到一个 SUCCESS 就在其他依赖尚未决议时提前执行。

---

## 八、为什么必须在同一个事务中处理

一次成功 Report 可能同时修改：

    当前 Attempt 成功
    当前 TaskInstance 成功
    当前 NodeInstance 成功
    后继 NodeInstance 变成 RUNNING 或 SKIPPED
    可能创建后继 TaskInstance
    可能完成 WorkflowInstance

如果分成多个事务，程序可能在中间崩溃，留下“当前节点成功但后继任务没有创建”的半完成状态。

因此本节继续使用阶段 9 原则：

> 当前结果落库、条件求值、节点状态推进、后继任务创建属于同一个数据库事务。

条件求值本身应是纯计算，不访问数据库、不发送网络请求、不修改外部状态。这样重试事务时结果稳定。

---

## 九、状态转换

命中的节点：

    WAITING
        -> 依赖全部满足
    READY
        -> 创建 TaskInstance
    RUNNING
        -> Worker 成功上报
    SUCCESS

未命中的节点：

    WAITING
        -> 所有前置边已决议，且没有激活路径
    SKIPPED

Worker 不需要知道 DAG，也不需要判断条件。它只会执行真正被创建并分发的 TaskInstance。跳过节点不会创建 TaskInstance。

---

## 十、准备修改的位置

### 模型层

WorkflowEdge 增加条件配置，例如：

    ConditionExpression string

WorkflowNodeInstanceStatus 增加：

    WorkflowNodeInstanceStatusSkipped = "SKIPPED"

以后需要审计时再考虑：

    ConditionResult
    ConditionEvaluatedAt

MVP 先保证状态和结果正确，不要一次增加太多字段。

### 发布校验层

发布版本时需要检查：

    条件表达式语法正确
    只使用允许的语法
    边引用的节点属于同一版本
    同一版本发布后不可随意修改

### Report 推进层

CompleteSuccess 从“找到后继就启动”变为：

    读取当前 Result
    -> 找到出口边
    -> 求值每条边
    -> 记录激活和未激活路径
    -> 判断后继全部入边是否已决议
    -> 启动、等待或跳过后继
    -> 判断工作流是否完成

这部分继续放在工作流报告收敛的 Repository 事务中。Handler 只接收请求、做基础字段校验并调用 Service。

---

## 十一、建议实现顺序

1. 增加 SKIPPED 状态。
2. 给边增加最简单的条件字符串字段。
3. 写只支持字段读取、比较、&&、|| 的受限求值器。
4. 发布流程验证条件格式。
5. 成功 Report 读取当前 Attempt 的结构化 Result。
6. 对当前节点每条出口边求值。
7. 命中路径沿用现有依赖判断和 TaskInstance 创建。
8. 所有前置边已决议且没有激活路径时，标记 SKIPPED。
9. 接入 SUCCESS/SKIPPED 汇聚规则。
10. 判断工作流整体完成。

不要在这一轮同时加入 CEL、子工作流、审批、输入模板和对象存储。

---

## 十二、手测场景

### 场景 A：命中人工审核

    A -> B，条件 amount > 1000
    A -> C，条件 amount <= 1000
    A 返回 amount = 2000

预期：

    B 创建 TaskInstance 并执行
    C = SKIPPED

### 场景 B：命中自动发货

    A 返回 amount = 500

预期：

    B = SKIPPED
    C 创建 TaskInstance 并执行

### 场景 C：并行后汇聚

    A -> B，条件 true
    A -> C，条件 false
    B -> D
    C -> D

预期：

    B = SUCCESS
    C = SKIPPED
    D 可以执行

### 场景 D：所有入口都没有命中

    B = SKIPPED
    C = SKIPPED

预期：

    D = SKIPPED
    工作流不会永久停在 RUNNING

---

## 十三、关键知识点

1. 边是路径，节点是动作。条件描述这条路是否走，所以放在边上。
2. 未执行不等于未完成。SKIPPED 表示节点已经得到“不需要执行”的结论。
3. 条件命中不等于立即执行。还要结合后继节点的全部入边。
4. FAILED、CANCELED、SKIPPED 代表不同事实，不能混成一个状态。
5. 条件求值是纯计算；任务创建和状态更新是事务副作用。

---

## 本节完成标准

系统能够表达：

    一个节点成功
    -> 根据 JSON 输出选择不同后继路径
    -> 没命中的分支明确变为 SKIPPED
    -> 汇聚节点不会提前执行，也不会永久等待
    -> 所有节点 SUCCESS 或 SKIPPED 后，工作流成功结束

下一步先检查你当前 WorkflowEdge、WorkflowNodeInstance 和 CompleteSuccess 的实际代码，再确定最小模型修改方案。

