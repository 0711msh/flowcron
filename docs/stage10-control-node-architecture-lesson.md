# 阶段 10：可扩展控制节点架构

## 本次遗留问题

- 当前 `WorkflowNode` 已开始区分 `TASK` 和 `IFELSE`，但这种命名会把架构绑死在一种分支实现上。
- 当前 `WorkflowEdge` 使用 `TRUE`、`FALSE`、`ELSE` 枚举，无法自然表达循环节点的 `body`、`done` 等出口。
- 当前任务节点字段全部是必填，控制节点没有 TaskDefinition，却无法合法保存。
- 当前成功 Report 中仍然直接推进后继任务；如果继续在这里增加 `IFELSE`、循环等分支，会形成越来越大的 `switch`。

本轮确定采用“大厂常见的可扩展控制节点”方案：数据库保存通用节点记录，Go 使用接口和注册表分发不同节点类型，Report 只负责触发工作流推进，不直接认识每一种控制节点。

## 一、不要在数据库里为每种节点造一张表

你说的“分支节点单独做成一个类”，在 Go 中不对应 Java/C# 那种数据库继承类。正确拆分是：

```text
数据库层：一个 WorkflowNode 表，使用 node_type + config 区分节点
Go 代码层：每种控制节点一个 Handler 结构体，实现同一个接口
运行时：Registry 根据 node_type 找到对应 Handler
```

例如：

```text
WorkflowNode(node_type = TASK)
WorkflowNode(node_type = BRANCH)
WorkflowNode(node_type = LOOP)
```

代码中分别有：

```text
TaskRuntime
BranchRuntime
LoopRuntime
```

它们都实现统一的控制节点协议。这样以后增加 `PARALLEL`、`APPROVAL`、`SUB_WORKFLOW`，只需新增 Handler 和注册，不需要把整个 Report 改成一条更长的条件分支。

## 二、模型应该怎样抽象

### 1. WorkflowNode 是节点的通用外壳

建议保留这些通用字段：

- `id`
- `workflow_version_id`
- `node_key`
- `name`
- `node_type`
- `config`
- `created_at`、`updated_at`

其中：

- `node_type` 是稳定的运行时类型键，例如 `TASK`、`BRANCH`、`LOOP`；
- `config` 是该类型自己的 JSON 配置；
- 服务端按照 `node_type` 找到对应 Handler，并由 Handler 校验 `config`。

### 2. TASK 节点的任务字段

`TaskDefinitionID`、任务类型快照、Payload 快照、超时和重试配置只属于 TASK 节点。

因此它们不应该继续对所有节点强制 `not null`。控制节点没有 TaskDefinition，也不会创建 TaskInstance。

快速实现时可以把这些列改成可空；更清晰的长期方案是拆成：

```text
workflow_nodes                 通用字段
workflow_task_node_configs     TASK 专属配置
workflow_control_node_configs  控制节点配置
```

本项目当前以快速完成为主，建议先使用“通用节点 + JSON config + TASK 字段可空”，不要现在就引入多张配置表。

### 3. WorkflowEdge 只表达图结构和出口

边不应该保存 `amount >= 1000` 这种业务条件。条件属于控制节点的配置，边只表达：

```text
from_node_key
to_node_key
from_port
sort_order
```

`from_port` 使用普通字符串，而不是固定的 TRUE/FALSE/ELSE 枚举：

```text
BRANCH：true、false、else
LOOP：body、done
PARALLEL：branch_1、branch_2
```

这就是为什么不能把 `WorkflowEdgePort` 固定成三个值。出口名称由具体 Handler 定义，图模型只保存字符串。

当前的 `Condition` 字段可以暂时保留以兼容已经写过的代码，但新的设计不再使用它；后续整图保存和发布校验稳定后再删除该字段。

## 三、Go 代码层应该使用接口，而不是到处 switch

Go 没有 class 继承体系，适合使用接口：

```text
ControlNodeHandler
├── Type() string
├── ValidateConfig(config JSON) error
└── Evaluate(input) (Decision, error)
```

每个控制节点实现自己的 Handler：

```text
BranchHandler
LoopHandler
```

Registry 维护：

```text
node_type -> handler
```

运行时流程：

```text
读取 WorkflowNode.NodeType
    ↓
Registry.Get(node_type)
    ↓
调用对应 Handler
    ↓
得到 Decision
    ↓
工作流引擎根据 Decision 更新节点和边
```

`TASK` 也可以作为一个 Handler，但它的特殊点是：输出不是立即由服务器产生，而是创建 TaskInstance，等待 Worker Report。

## 四、不同节点的统一运行协议

所有节点都应该能被工作流引擎抽象成：

```text
输入：当前 WorkflowNode、上游节点输出、当前 WorkflowInstance
输出：节点执行结果和要走的出口
```

控制节点的 Decision 可以包含：

- `status`：成功、失败；
- `output`：控制节点产生的结构化输出；
- `selected_ports`：本次选择的出口；
- `error_message`：控制节点执行失败原因。

例如 Branch：

```json
{
  "selected_ports": ["true"],
  "output": {"matched_rule": 0}
}
```

例如 Loop：

```json
{
  "selected_ports": ["body"],
  "output": {"iteration": 3}
}
```

工作流引擎不需要知道“为什么选了 true”，只需要根据 `selected_ports` 推进边。

## 五、Report 应该如何和控制节点解耦

正确的调用关系：

```text
Worker Report
    ↓
CompleteSuccess / CompleteFailure
    ↓
保存 TaskAttempt、TaskInstance
    ↓
调用 WorkflowRuntime.AdvanceTaskNode
    ↓
WorkflowRuntime 读取后继节点类型
    ├── TASK：创建 TaskInstance，等待 Worker
    ├── BRANCH：调用 BranchHandler，立即得到 Decision
    ├── LOOP：调用 LoopHandler，立即得到 Decision
    └── 未注册类型：工作流节点失败
```

重点是：`CompleteSuccess` 不应该写：

```text
if node.Type == IFELSE { ... }
else if node.Type == LOOP { ... }
```

否则以后每增加一种控制节点，都要修改 Report 核心流程，风险很大。

Report 只负责“任务节点完成后，请工作流引擎继续推进”。

## 六、控制节点是否需要 TaskInstance

不需要。

`TaskInstance` 的职责是让 Worker 执行任务，因此只有 TASK 节点创建它。

控制节点的运行记录放在 `WorkflowNodeInstance`：

```text
Task 节点：WorkflowNodeInstance + TaskInstance + TaskAttempt
控制节点：WorkflowNodeInstance
```

控制节点仍然可以有：

- `Status = RUNNING/SUCCESS/FAILED`
- `StartedAt`
- `FinishedAt`
- `Output`
- `SelectedPort`
- `ErrorMessage`

这样前端可以展示“这个分支节点判断出了 true”，审计也能还原当时选择了哪条路。

## 七、循环节点不要直接把外层 DAG 改成任意环

这是后续设计中很重要的一点。

当前系统的发布校验依赖 DAG 无环。如果为了支持 LOOP，直接允许：

```text
A → LOOP → B → LOOP
```

原来的拓扑排序、入度推进和完成判断都可能无限循环。

更稳妥的做法是：

- 外层 Workflow 仍保持 DAG；
- LOOP 节点配置循环体、迭代变量和最大次数；
- Handler 内部维护迭代状态；
- `body` 和 `done` 是控制出口，不把数据库图整体变成任意环。

这样循环是受控结构，而不是让整个调度器面对不可证明的无限图。

## 八、推荐的实现顺序

### 第一步：只改模型抽象

先完成以下决策：

1. 将 `WorkFlowNodeType` 改名为 `WorkflowNodeType`，保持 Go 命名一致。
2. 节点类型至少保留 `TASK`、`BRANCH`、`LOOP`，不要只命名成 `IFELSE`。
3. 给 `WorkflowNode` 增加通用 `Config` JSON。
4. 将 TASK 专属字段改为控制节点可为空，或暂时保留但由 Service 拒绝控制节点提交任务字段。
5. 将 Edge 的出口改为通用字符串 `FromPort`，不要固定 TRUE/FALSE/ELSE。
6. 暂时保留 `SKIPPED`，并给节点实例增加 `Output` 和可选的 `SelectedPort`。

### 第二步：定义 Handler 协议和 Registry

先不接 Report，只实现：

- Handler 接口；
- Registry；
- Branch Handler 的配置校验；
- 未注册节点类型的错误。

### 第三步：接入 Draft 和 Publish

- Draft 保存时根据 `node_type` 找 Handler；
- Handler 校验 `config`；
- Publish 再做图级校验，例如出口是否完整、是否存在孤立分支。

### 第四步：接入 WorkflowRuntime

WorkflowRuntime 负责读取节点类型并分发，不让 Report 认识具体控制节点。

### 第五步：最后改 Report

Report 只在任务节点成功或失败后调用 WorkflowRuntime，控制节点由 Runtime 自己推进。

## 九、本轮你应该先做什么

你现在先不要改 `CompleteSuccess`，也不要实现 IFELSE 的具体判断。

先把模型改成“通用节点外壳 + 类型配置”的方向，并重点处理：

- `NodeType` 命名；
- `Config` 字段；
- TASK 字段与控制节点的可空关系；
- Edge 的通用出口字段；
- NodeInstance 的控制节点输出记录。

改完把模型文件发来，我会先逐字段帮你检查设计是否一致，然后带你定义 Handler 接口和 Registry。只有这两层稳定后，才进入 Report 接入。
