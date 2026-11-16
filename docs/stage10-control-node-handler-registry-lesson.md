# 阶段 10：控制节点 Handler 与 Registry

## 本次遗留问题

- `WorkflowNode` 已经具备通用 `node_type + config`，但还没有统一的运行时接口。
- `WorkflowEdge` 仍残留旧的 `WorkflowEdgePort` 类型和 TRUE/FALSE/ELSE 常量，需要清理，只保留通用的 `FromPort string`。
- `WorkflowNodeInstance` 当前使用单个 `SelectedPort`，无法表达 PARALLEL 同时选择多个出口；应改为 `SelectedPorts` JSON。
- 当前成功 Report 仍然直接包含工作流推进逻辑，后续需要抽出 WorkflowRuntime，避免 Report 认识每种控制节点。

## 一、为什么需要 Handler

工作流节点有两种完全不同的运行方式：

```text
TASK 节点
    → 创建 TaskInstance
    → 交给 Worker
    → 等待 Report

控制节点
    → 读取上游数据
    → 服务器内部计算
    → 立即返回出口决策
```

如果把所有逻辑直接写在 `CompleteSuccess` 中，代码会逐渐变成：

```text
if branch { ... }
else if loop { ... }
else if parallel { ... }
else if approval { ... }
```

每增加一种节点，都要修改成功 Report 的核心事务。正确做法是让 Report 只调用工作流运行时，运行时再根据 `NodeType` 找对应 Handler。

## 二、Handler 的职责边界

Handler 只负责一种节点类型的纯业务计算：

1. 校验该节点的 `Config`；
2. 接收当前节点需要的输入；
3. 计算本次应该选择哪些出口；
4. 返回结构化输出；
5. 返回可解释的错误。

Handler 不负责：

- 查询数据库；
- 创建 TaskInstance；
- 修改 WorkflowNodeInstance；
- 提交事务；
- 发送 HTTP 请求；
- 直接调用 Worker。

这些属于上层 WorkflowRuntime 或 Repository。这样 Handler 可以保持小、纯、可复用。

## 三、统一输入和输出

### 输入

```text
Node：当前节点定义
Inputs：上游节点 NodeKey → Output JSON
```

使用 `Inputs map[string]json.RawMessage`，是因为未来一个控制节点可能有多个前置节点。

### 输出

```text
SelectedPorts：本次选择的出口列表
Output：控制节点产生的结构化结果
```

为什么是列表而不是单个字符串？

- BRANCH 通常选择一个出口；
- PARALLEL 可能同时选择多个出口；
- LOOP 可能选择 `body` 或 `done`；
- 某些审批节点未来可能选择多个通知出口。

因此 `WorkflowNodeInstance` 应保存：

```go
SelectedPorts datatypes.JSON `gorm:"type:json" json:"selected_ports"`
```

不要让数据库模型提前假设所有控制节点只有一个出口。

## 四、接口设计

建议新建 `internal/workflow/control.go`，定义：

```text
ControlNodeInput
ControlNodeDecision
ControlNodeHandler
```

接口概念如下：

```text
Type() model.WorkflowNodeType
ValidateConfig(config json.RawMessage) error
Evaluate(ctx context.Context, input ControlNodeInput) (*ControlNodeDecision, error)
```

`Type()` 返回 `BRANCH`、`LOOP` 等稳定类型键。

`ValidateConfig` 在保存 Draft 或发布时调用；`Evaluate` 在运行时调用。两者分开是因为：

- 配置不合法属于编辑/发布错误；
- 配置合法但运行输入缺少字段属于运行时错误。

## 五、Registry 设计

Registry 就是一个类型到 Handler 的映射：

```text
TASK     → 不走控制 Handler，由 WorkflowRuntime 特殊处理
BRANCH   → BranchHandler
LOOP     → LoopHandler
PARALLEL → ParallelHandler
```

Registry 需要提供：

- `Register(handler)`：启动时注册 Handler；
- `Get(nodeType)`：运行时查找 Handler；
- 重复注册时报错；
- 查找不到时报错。

启动时统一组装：

```text
registry.Register(NewBranchHandler())
registry.Register(NewLoopHandler())
```

不要在业务请求第一次到来时临时注册，这会让配置错误延迟到生产运行期间才暴露。

## 六、为什么 Handler 不直接使用数据库事务

`Evaluate` 是计算，不是持久化。正确的事务顺序是：

```text
Repository 开启事务
    ↓
锁定当前 WorkflowNodeInstance
    ↓
读取上游 Output
    ↓
调用 Handler.Evaluate
    ↓
保存 SelectedPorts 和 Output
    ↓
根据出口更新后继节点
    ↓
提交事务
```

Handler 本身不感知事务，这样不会出现 Handler 自己开启新事务、导致外层事务无法统一回滚的问题。

## 七、TASK 节点为什么不注册成普通控制 Handler

TASK 的执行是异步的：

```text
创建 TaskInstance → Worker 领取 → 执行 → Report
```

而控制节点是同步计算：

```text
读取输入 → Evaluate → 选择出口
```

它们虽然都叫“节点”，但运行协议不同。WorkflowRuntime 可以统一调度两者，但不要强行让 TASK 实现 `Evaluate`。

## 八、本阶段只实现什么

本阶段不要实现完整 Branch 规则，也不要修改 Report。只完成：

1. 收口模型字段：删除旧 Port 类型，`SelectedPort` 改成 `SelectedPorts` JSON；
2. 新建控制节点包；
3. 定义输入、决策和 Handler 接口；
4. 实现 Registry；
5. 写一个暂时返回“未实现”的占位 Handler，确认注册和查找流程能工作。

下一阶段再实现 `BranchHandler`：

- 读取一个上游 Output；
- 按 Config 中的规则比较；
- 返回一个或多个出口；
- 不访问数据库。

## 九、重要知识点

### 接口是能力，不是对象继承

`ControlNodeHandler` 表示“任何能处理控制节点的类型都必须提供这些能力”，不是说所有节点共享同一份实现。

### Registry 是依赖倒置

WorkflowRuntime 依赖稳定的 Handler 接口，不依赖具体的 Branch/Loop 类型。新增节点时扩展实现，不修改核心流程。

### 配置校验和运行求值分离

保存/发布时检查结构是否合法，运行时只处理真实输入。这样错误更早暴露，运行时逻辑更简单。

## 十、本轮手测目标

1. 注册 BRANCH Handler 后，Registry 能成功取出。
2. 重复注册同一类型时返回错误。
3. 查询不存在的节点类型时返回明确错误。
4. TASK 类型不要求存在控制 Handler。
5. `SelectedPorts` 能保存一个出口，也能保存多个出口。

## 十一点、Report 和控制节点的真实边界

Worker 只能领取 `TaskInstance`。而 `TaskInstance` 只应该由 `TASK` 节点创建，因此成功 Report 到达时，当前节点天然就是 TASK 节点。

所以 `CompleteSuccess` 不需要先判断“当前节点是不是 BRANCH”。正确流程是：

```text
Task 节点执行成功
    ↓
Worker Report SUCCESS
    ↓
CompleteSuccess 完成当前 Task/Attempt/NodeInstance
    ↓
查找当前节点的后继节点
    ↓
逐个判断后继节点的 NodeType
        ├── TASK：创建 TaskInstance
        └── 控制节点：调用控制节点执行逻辑
```

BRANCH、LOOP、PARALLEL 不经过 Worker Report。它们由 Server 在工作流推进过程中直接执行，执行后再继续寻找自己的后继节点。

因此第一步可以在 `internal/repository/workflow_runtime.go` 中增加：

- `advanceWorkflowAfterTaskSuccess`：由成功 Report 调用，负责从已完成的任务节点继续推进；
- `startWorkflowNode`：根据后继节点的 `NodeType` 分发 TASK 或控制节点；
- `createWorkflowTaskInstance`：保留现有创建任务实例的逻辑；
- `executeWorkflowControlNode`：控制节点统一入口，初期可以只支持 BRANCH，其他类型返回未实现。

这些方法都接收当前事务的 `*gorm.DB`，不能自行使用 `r.db` 开新事务。这样“当前任务成功、控制节点决策、后继任务创建”仍然属于同一个事务。

当前节点可以额外做一个数据一致性保护：查询到对应的 `WorkflowNode` 后，如果 `NodeType != TASK`，直接返回状态冲突或内部数据错误。但这属于兜底检查，不是正常分支判断。
