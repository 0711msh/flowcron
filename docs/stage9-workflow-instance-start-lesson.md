# 阶段 9：启动已发布工作流——WorkflowInstance 与 WorkflowNodeInstance

## 本节开始前的状态

- 工作流版本发布闭环已经接通：Handler → Service → DAG 校验 → Repository 条件更新。
- 用户决定暂时跳过不影响主流程的小型错误映射和防御性细节，优先完成可运行的工作流主线。
- 现在还没有“点击运行一个已发布工作流”的运行时入口。本节开始建立运行时数据。

## 一、本节到底要解决什么

发布解决的是：

```text
这份工作流配置是否合法、是否可以被启动？
```

启动解决的是：

```text
用户现在要运行哪一个已发布版本？
这次运行有哪些节点？哪些节点现在可以执行？
```

例如已经发布：

```text
每日销售报表 v1

fetch_orders → clean_orders → build_report → send_email
```

用户点击“运行”后，不能直接修改 `WorkflowNode` 的定义记录，也不能只创建一条 TaskInstance 就结束。必须创建一组“本次运行专属”的状态记录：

```text
WorkflowInstance       本次工作流运行
WorkflowNodeInstance   本次运行中每个节点的状态
TaskInstance           真正交给 Worker 执行的任务实例
```

## 二、Definition、Version、Instance、NodeInstance 的关系

可以用“程序、版本、进程、线程”来类比：

```text
WorkflowDefinition：程序名称，例如“每日销售报表”
WorkflowVersion：程序的固定版本，例如 v1
WorkflowInstance：启动一次程序得到的进程
WorkflowNodeInstance：这个进程里的某个节点状态
TaskInstance：真正交给 Worker 执行的一次任务
```

一次运行必须绑定：

```text
WorkflowDefinitionID = 10
WorkflowVersionID = 3
UserID = 7
```

这样以后即使 Definition 出现 v2，新创建的运行使用 v2，已经运行中的 Instance 仍然使用 v1。

## 三、启动请求是什么

推荐接口：

```http
POST /api/v1/workflows/:workflow_id/versions/:version_id/run
Authorization: Bearer <JWT>
```

例如：

```http
POST /api/v1/workflows/10/versions/3/run
```

请求体第一版可以为空。前端只提供：

```text
JWT 中的 UserID
路径中的 WorkflowDefinitionID
路径中的 WorkflowVersionID
```

不要让前端传：

```text
WorkflowInstanceID
status
started_at
节点状态
```

这些是服务端创建和推进的运行时数据。

## 四、启动 Service 的完整流程

建议新增：

```go
type StartWorkflowInput struct {
    UserID               uint64
    WorkflowDefinitionID uint64
    WorkflowVersionID    uint64
}

func (s *WorkflowInstanceService) Start(
    ctx context.Context,
    input *StartWorkflowInput,
) (*model.WorkflowInstance, error)
```

Service 按下面顺序执行：

### 第一步：校验输入

```text
input != nil
UserID != 0
WorkflowDefinitionID != 0
WorkflowVersionID != 0
```

### 第二步：确认 Definition 属于当前用户

调用：

```go
FindDefinitionByIDAndUserID(ctx, definitionID, userID)
```

如果查不到，不能告诉用户“别人有这个工作流”，统一返回不存在。

### 第三步：确认 Version 属于 Definition

调用：

```go
FindVersionByIDAndDefinitionID(ctx, versionID, definitionID)
```

然后确认：

```text
version.Status == PUBLISHED
```

DRAFT 不能启动，ARCHIVED 也不能接受新的运行。

### 第四步：读取固定版本的图

加载：

```text
WorkflowNode(versionID)
WorkflowEdge(versionID)
```

这里读取的是已经发布的版本配置。发布后节点和边不应再改变，因此这次运行可以安全地建立在这份图上。

### 第五步：确定入口节点

入口节点就是入度为 0 的节点，也就是没有任何前置依赖的节点。

例如：

```text
A → B → C
```

```text
A：入度 0，入口
B：入度 1
C：入度 1，出口
```

如果是分支：

```text
A → B
A → C
```

入口仍然只有 A，B 和 C 等待 A 成功。

如果有多个根节点：

```text
A       B
 \     /
  → C ←
```

A 和 B 都是入口，可以同时进入 READY。

### 第六步：创建 WorkflowInstance

创建：

```go
instance := &model.WorkflowInstance{
    WorkflowDefinitionID: definitionID,
    WorkflowVersionID:    versionID,
    UserID:               userID,
    Status:               model.WorkflowInstanceStatusPending,
    CreatedAt:            now,
}
```

为什么先用 `PENDING`？

因为“实例已经创建”和“入口节点已经成功推进”是两个动作。事务中全部准备好后，可以再改成 `RUNNING`；如果创建过程中出错，不应该留下一个看似正在运行但没有节点状态的实例。

第一版也可以在同一事务内创建后直接设置：

```text
Status = RUNNING
StartedAt = now
```

但要保持语义一致：只有入口节点已经进入可执行状态，才算真正开始。

### 第七步：为每个节点创建 WorkflowNodeInstance

对版本中的每个 Node 创建一条运行时记录：

入口节点：

```go
Status: WorkflowNodeInstanceStatusReady
```

非入口节点：

```go
Status: WorkflowNodeInstanceStatusWaiting
```

每条记录保存：

```text
WorkflowInstanceID
WorkflowNodeID
NodeKey
Status
ErrorMessage = ""
CreatedAt
UpdatedAt
```

注意：`WorkflowNodeInstance.TaskInstanceID` 此时可以为空，因为还没有真正创建 Worker 执行任务。

## 五、入口节点什么时候创建 TaskInstance

这里有两种设计，项目第一版建议使用“启动时立即创建入口 TaskInstance”：

```text
创建 WorkflowInstance
    ↓
创建所有 WorkflowNodeInstance
    ↓
入口 NodeInstance = READY
    ↓
根据入口 WorkflowNode 的快照创建 TaskInstance
    ↓
NodeInstance = RUNNING，写入 TaskInstanceID
    ↓
Worker 通过现有 Acquire 领取
```

为什么入口节点可以立即创建？因为它没有前置依赖，启动时就满足执行条件。

非入口节点不能立即创建 TaskInstance，因为它们还没有满足依赖。它们要等前置 NodeInstance 成功后再变成 READY。

## 六、TaskInstance 如何复用现有执行链路

工作流节点不要让 Worker 直接认识 DAG。Worker 仍然只认识普通的 TaskInstance：

```text
WorkflowNode 快照
    ↓
TaskInstance
    ↓
Worker Acquire
    ↓
租约、执行、续租、Report、Retry、Cancel
```

创建工作流节点的 TaskInstance 时，使用 Node 的快照：

```go
taskInstance := &model.TaskInstance{
    TaskDefinitionID: node.TaskDefinitionID,
    UserID:           userID,
    DefinitionVersion: 1,
    TriggerType:      model.TriggerTypeWorkflow,
    Status:           model.TaskInstanceStatusPending,
    TimeoutSeconds:   node.TimeoutSeconds,
    MaxRetry:         node.MaxRetry,
    RetryIntervalSeconds: node.RetryIntervalSeconds,
    TaskType:         node.TaskTypeSnapshot,
    PayloadSnapshot:  node.PayloadSnapshot,
}
```

关键是：

```text
TriggerType = WORKFLOW
```

这样可以区分：

```text
独立 Cron 任务 → SCHEDULED
用户手动运行   → MANUAL
工作流节点     → WORKFLOW
```

Worker 不需要知道这是 DAG 的第几个节点；它只负责执行这个 TaskInstance。

## 七、启动时的事务边界

下面这些数据必须作为一个整体创建：

```text
WorkflowInstance
WorkflowNodeInstance（全部节点）
入口节点的 TaskInstance
入口 NodeInstance 与 TaskInstance 的关联
```

理想事务流程：

```text
BEGIN
  查询并确认 PUBLISHED Version
  查询 Nodes/Edges
  创建 WorkflowInstance
  创建全部 WorkflowNodeInstance
  创建入口 TaskInstance
  更新入口 NodeInstance = RUNNING、TaskInstanceID
  更新 WorkflowInstance = RUNNING、StartedAt
COMMIT
```

如果中间任何一步失败：

```text
ROLLBACK
```

不能出现：

```text
WorkflowInstance 已创建
但 NodeInstance 没有创建
或 NodeInstance 已 RUNNING 但 TaskInstance 不存在
```

第一版可以先把整个流程写在一个 WorkflowInstance Repository 的事务方法中，以尽快保证数据一致性。后续再拆分更细的仓储方法。

## 八、启动后第一次 Worker 执行的完整链路

```text
用户点击运行
    ↓
创建 WorkflowInstance
    ↓
入口 NodeInstance 变为 RUNNING
    ↓
创建 TriggerType=WORKFLOW 的 TaskInstance
    ↓
Scheduler/Acquire 发现 PENDING TaskInstance
    ↓
Worker 领取并执行
    ↓
Worker Report SUCCESS/FAILED/TIMEOUT/CANCELED
    ↓
Server 完成 TaskInstance
    ↓
WorkflowNodeInstance 同步终态
    ↓
如果成功：检查后继节点依赖
    ↓
依赖满足的后继节点变 READY 并创建 TaskInstance
```

启动业务只负责把第一批入口节点推起来；后续节点推进是下一块“节点完成后的 DAG 推进”业务。

## 九、当前先实现哪些 Repository

最小可用版本建议新增：

```text
WorkflowInstanceRepository.CreateWithEntryNodes
WorkflowNodeInstanceRepository.CreateBatch
WorkflowNodeInstanceRepository.UpdateToRunning
```

如果希望快速完成，也可以先把这些动作合成一个 Repository 方法：

```go
StartWorkflowTransaction(ctx, input) (*model.WorkflowInstance, error)
```

Repository 内部用 GORM Transaction 完成多表写入。Service 负责前置业务校验和确定入口节点，Repository 负责事务落库。

## 十、Handler 和路由

可以继续复用现有 `WorkflowHandler`，不需要新建 Handler 文件。

新增方法：

```go
func (h *WorkflowHandler) StartWorkflow(c *gin.Context)
```

路由：

```http
POST /api/v1/workflows/:workflow_id/versions/:version_id/run
```

Handler 只做：

```text
JWT → UserID
路径 → DefinitionID、VersionID
调用 StartWorkflow Service
返回 WorkflowInstance
```

## 十一、手工验收场景

### 线性图

```text
A → B → C
```

启动后预期：

```text
WorkflowInstance = RUNNING
A = RUNNING 或 READY
B = WAITING
C = WAITING
只创建 A 的 TaskInstance
```

### 分支图

```text
A → B
A → C
```

启动后预期：

```text
A = RUNNING
B = WAITING
C = WAITING
只创建 A 的 TaskInstance
```

### 多入口图

```text
A       B
 \     /
  → C ←
```

启动后预期：

```text
A = RUNNING
B = RUNNING
C = WAITING
创建 A、B 两个 TaskInstance
```

### 非法启动

```text
DRAFT Version → 拒绝
ARCHIVED Version → 拒绝
其他用户 Version → 拒绝
```

## 十二、本节完成标准

```text
只有 PUBLISHED Version 可以启动
启动会创建 WorkflowInstance
每个 WorkflowNode 都有对应 NodeInstance
入口节点进入 READY/RUNNING
非入口节点保持 WAITING
入口节点的 TaskInstance 使用 WORKFLOW trigger
启动数据通过事务保持一致
Worker 可以沿用现有 Acquire/Report 链路执行入口任务
```

完成本节后，下一块业务就是“TaskInstance Report 成功后，如何把工作流节点标记成功并推进后继节点”。
