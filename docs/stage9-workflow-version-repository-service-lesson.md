# 阶段 9：WorkflowVersion 仓储与服务业务教学

## 本节开始前的遗留问题

1. 阶段 8 仍缺少真实 Server、MySQL、Worker 的完整手工验收；这不阻塞当前 DAG 主线，但后续必须补验收。
2. `TaskInstance.ScheduledAt` 的 struct tag 仍需要整理为规范的 JSON/GORM 标签。
3. `WorkflowDefinition` 的 Repository 和 Service 已完成，但还没有接入 Handler、路由和真实 HTTP 链路。
4. 阶段 9 的 WorkflowVersion、WorkflowNode、WorkflowEdge 还没有业务仓储和服务；本节只做 Version，不做节点执行。

## 一、本节到底要解决什么

现在系统已经能表示一个工作流的“身份”：

```text
WorkflowDefinition = 每日销售报表
```

但这个身份还不能代表一套可以执行的流程。真正执行需要知道：

```text
每日销售报表 v1
每日销售报表 v2
```

因此本节要建立版本边界：

```text
创建 Definition
    ↓
创建 DRAFT Version
    ↓
后续添加 Node 和 Edge
    ↓
校验 DAG
    ↓
发布为 PUBLISHED
    ↓
WorkflowInstance 固定绑定这个版本
```

本节先完成 Version 的创建和查询。发布时的 DAG 校验要等节点和边保存逻辑完成后再接入，不要现在提前把发布流程写成“空校验”。

## 二、用真实场景理解为什么需要版本

假设用户配置了一个“每日销售报表”流程：

```text
拉取订单 → 清洗数据 → 发送邮件
```

周一早上，这条流程已经启动，当前正在执行“清洗数据”。周一下午，用户想增加一个“生成 PDF”节点：

```text
拉取订单 → 清洗数据 → 生成 PDF → 发送邮件
```

如果直接修改原来的流程，周一早上已经运行的实例就会遇到问题：它到底要不要执行新加的节点？如果数据库中的节点被替换，历史运行甚至无法还原当时的流程结构。

版本化后，结果很明确：

```text
v1：拉取订单 → 清洗数据 → 发送邮件
v2：拉取订单 → 清洗数据 → 生成 PDF → 发送邮件
```

周一已经创建的 `WorkflowInstance` 继续使用 v1；用户下次启动时使用 v2。版本不是为了好看，而是为了让运行中的流程、历史记录和未来修改互不污染。

## 三、三个对象的边界

### 1. WorkflowDefinition：长期身份

它类似一个项目或目录，负责：

- 属于哪个用户；
- 工作流叫什么；
- 是否归档；
- 下面有哪些版本。

它不直接保存某次流程的节点结构。

### 2. WorkflowVersion：一份完整配置

它负责：

- 属于哪个 Definition；
- 是第几个版本；
- 当前是草稿、已发布还是归档；
- 什么时候发布。

### 3. WorkflowInstance：一次实际运行

它必须固定保存 `WorkflowVersionID`。运行实例不能只保存 `WorkflowDefinitionID`，因为 Definition 后面还会出现 v2、v3。

可以把三者理解成：

```text
Definition：书名
Version：某一版印刷内容
Instance：某个人正在阅读的这一册
```

## 四、版本状态机

本项目第一版使用三个状态：

```text
DRAFT → PUBLISHED → ARCHIVED
```

含义如下：

- `DRAFT`：可以添加、修改、删除节点和边，不能启动工作流。
- `PUBLISHED`：已经通过 DAG 合法性校验，可以创建新的 WorkflowInstance；节点和边不可修改。
- `ARCHIVED`：保留历史记录，但不再接受新的运行。

必须拒绝这些非法操作：

```text
PUBLISHED → DRAFT       不允许
PUBLISHED 继续修改节点  不允许
ARCHIVED 启动新实例     不允许
```

这里最重要的原则是：发布不是一个普通字段修改，而是“冻结配置”的业务动作。

## 五、本节的业务流程

### 流程 A：创建草稿版本

用户请求：

```text
POST /workflow-definitions/10/versions
```

请求中不应该让客户端传 `version_no`，因为版本号属于服务端管理。服务端流程是：

1. 从认证上下文取得 `userID`。
2. 校验 `definitionID` 不为 0。
3. 查询 `WorkflowDefinition(id=10, user_id=userID)`。
4. 如果不存在，返回统一的“工作流定义不存在”，不要暴露“存在但属于别人”。
5. 如果 Definition 已经是 `ARCHIVED`，拒绝创建版本。
6. 查询这个 Definition 当前最大的版本号。
7. 新版本号等于最大版本号加 1；没有版本时从 1 开始。
8. 创建一条 `DRAFT` 版本记录。
9. 返回新版本的 ID、版本号和状态。

刚创建的版本可以暂时没有节点和边，因为用户通常会分多次保存编辑内容。

### 流程 B：查询版本

查询版本时，不能只写：

```sql
WHERE id = ?
```

至少要确保这个版本属于当前用户。最容易理解的做法是：

1. 先用 `definitionID + userID` 查询 Definition。
2. 再用 `versionID + definitionID` 查询 Version。

这样即使用户知道别人的版本 ID，也无法读取别人的版本。

### 流程 C：发布版本的边界

本节可以先定义发布接口和状态规则，但真正执行发布要等下一块节点/边业务完成。完整发布流程应该是：

```text
查询并锁定 DRAFT Version
    ↓
加载全部 Node 和 Edge
    ↓
检查节点、边、入口、出口和环
    ↓
校验通过
    ↓
条件更新 DRAFT → PUBLISHED
    ↓
写入 PublishedAt
```

现在如果还没有 DAG 校验器，就不要把“没有节点”当成合法发布。可以先只实现创建和查询，发布放到节点/边完成后实现。

## 六、Repository 应该怎么设计

Repository 只负责数据库事实，不负责用户提示语、JWT 和 HTTP 状态码。

建议先准备这些能力：

```text
CreateVersion(ctx, version)
FindLatestVersionNo(ctx, definitionID)
FindVersionByIDAndDefinitionID(ctx, versionID, definitionID)
PublishVersion(ctx, versionID, now)
```

其中：

- `CreateVersion`：插入已经由 Service 组装好的 Version。
- `FindLatestVersionNo`：查询某个 Definition 的最大 `version_no`；没有记录时返回 0。
- `FindVersionByIDAndDefinitionID`：保证版本不会串到别的 Definition 下。
- `PublishVersion`：以后使用条件更新，只允许当前状态是 `DRAFT` 的版本发布。

Repository 不应该：

- 从 HTTP 请求读取用户身份；
- 决定名称是否为空；
- 把所有版本强行设置为 `PUBLISHED`；
- 先查询状态、解锁，再无条件更新；
- 吞掉 `gorm.ErrRecordNotFound` 或数据库唯一键错误。

错误要使用 `%w` 包装，这样 Service 才能用 `errors.Is` 或 `errors.As` 识别具体原因。

## 七、版本号为什么必须由服务端生成

客户端如果可以传版本号，会出现两个问题：

1. 客户端可以伪造版本号，造成重复或倒退。
2. 两个客户端同时创建版本时，都可能认为自己应该创建 v4。

正确做法是服务端查询最大值再加一：

```text
当前最大版本：3
新版本：4
```

但“查询最大值再加一”本身不是并发安全的。两个请求可能同时读到 3：

```text
请求 A：读到 3，准备写 4
请求 B：读到 3，准备写 4
```

所以模型上的唯一索引非常重要：

```text
(workflow_definition_id, version_no)
```

它表达的是业务事实：同一个工作流定义内，不能同时存在两个 v4。即使 Service 判断失误，数据库也会拒绝重复数据。

第一版可以采用“查询最大值 + 插入 + 捕获唯一键冲突”的方案。发生冲突时返回状态冲突，或者重新查询最大版本后重试一次。关键是不能依赖内存里的计数器，因为多个 Server 进程之间不会共享内存。

## 八、Service 应该负责什么

`WorkflowVersionService` 至少要负责这些规则：

- 输入不能为空；
- 当前用户必须有效；
- Definition ID 必须有效；
- Definition 必须属于当前用户；
- Definition 必须是 `ACTIVE`；
- 新版本状态固定为 `DRAFT`；
- 版本号由服务端生成；
- Repository 错误转换为统一的 `apperror`。

建议输入结构只携带业务必需信息：

```text
CreateWorkflowVersionInput
    UserID
    WorkflowDefinitionID
```

不要把 `VersionNo` 和 `Status` 放在创建输入里。它们不是用户决定的字段：

- `VersionNo` 由服务端生成；
- `Status` 创建时永远是 `DRAFT`。

查询输入可以是：

```text
FindWorkflowVersionInput
    UserID
    WorkflowDefinitionID
    VersionID
```

## 九、错误如何映射

Service 不要把所有错误都返回成 500。至少区分：

```text
输入为空或 ID 为 0       → InvalidParams
用户未登录               → Unauthorized
Definition 不存在/不归属 → WorkflowDefinitionNotFound
Version 不存在           → WorkflowVersionNotFound
Definition 已归档        → TaskStateConflict 或专用状态冲突
版本号唯一键冲突         → 状态冲突，表示并发创建竞争
数据库连接或 SQL 错误     → Internal
```

对外的“定义不存在或不属于当前用户”统一返回同一个错误，是为了避免通过错误差异猜测其他用户的数据。

## 十、你接下来实际写代码的顺序

按下面顺序实现，不要一上来同时写 Handler、发布、节点和 DAG：

1. 创建 `internal/repository/workflow_version_repository.go`。
2. 定义 Repository 结构体、构造函数和创建/查询方法。
3. 实现 `FindLatestVersionNo`，没有版本时按 0 处理。
4. 创建 `internal/service/workflow_version_service.go`。
5. 定义创建输入和查询输入，不允许客户端传版本号与状态。
6. Service 先查询并校验当前用户拥有的 Definition。
7. 校验 Definition 是 `ACTIVE`，然后生成下一个版本号。
8. 组装 `WorkflowVersion{Status: DRAFT}` 并调用 Repository。
9. 添加必要的 `WorkflowVersionNotFound` 错误定义。
10. 先执行 `gofmt` 和 `go build ./...`。

本轮暂时不要做：

- WorkflowNode 和 WorkflowEdge 的保存；
- 拓扑排序和环检测；
- WorkflowInstance 创建；
- Worker 领取工作流节点；
- 把 PUBLISHED 版本重新改成 DRAFT。

## 十一、手工验收场景

完成后至少手测这些场景：

1. 用户 A 创建自己的 Definition，再创建版本，得到 v1、状态 DRAFT。
2. 同一个 Definition 再创建一次，得到 v2，而不是再次得到 v1。
3. 用户 B 使用用户 A 的 Definition ID 创建版本，必须失败。
4. 归档 Definition 后再创建版本，必须失败。
5. 查询不存在的 Version，返回统一的 NotFound。
6. 模拟两个请求同时创建版本，数据库不能留下两个相同的 `(definition_id, version_no)`。
7. 创建的版本没有节点和边时仍然可以保存为 DRAFT。

## 十二、本节完成标准

```text
可以为自己的 WorkflowDefinition 创建 DRAFT WorkflowVersion
版本号由服务端生成，并且同一 Definition 内不重复
用户不能读取或修改其他用户的版本
ARCHIVED Definition 不能创建新版本
查询不到数据时能返回明确的统一错误
版本创建不依赖节点和边，允许后续逐步编辑
```

完成这些后，下一整块业务才是 WorkflowNode/WorkflowEdge 的保存，以及发布前 DAG 合法性校验。
