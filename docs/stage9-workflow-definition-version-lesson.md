# 阶段 9：WorkflowDefinition 与 WorkflowVersion 业务教学

## 本节开始前的遗留问题

1. 阶段 8 仍缺真实 Server、MySQL、Worker 的完整手工验收。
2. `TaskInstance.ScheduledAt` 的 struct tag 需要后续整理为规范的 JSON/GORM 标签。
3. 阶段 9 的六类模型和 AutoMigrate 已经接入，但还没有 Repository、Service、Handler 和路由。

## 一、本节要完成什么

本节先完成工作流的“身份和版本”管理，不马上处理节点执行。

业务链路是：

```text
创建 WorkflowDefinition
        ↓
创建 DRAFT WorkflowVersion
        ↓
向版本中添加节点和边
        ↓
发布版本
        ↓
PUBLISHED 版本才能启动
```

为什么先做这部分？因为后面的 WorkflowInstance 必须绑定一个已经发布且结构合法的版本。如果没有版本边界，运行时会一直读取正在修改的配置，历史执行也无法解释。

## 二、真实使用场景

用户想创建“每日销售报表”流程。

第一步创建工作流身份：

```text
WorkflowDefinition
name = 每日销售报表
status = ACTIVE
```

第二步创建一个草稿版本：

```text
WorkflowVersion
workflow_definition_id = 10
version_no = 1
status = DRAFT
```

第三步往 v1 中添加：

```text
fetch_orders → clean_orders → send_email
```

第四步发布：

```text
DRAFT → PUBLISHED
```

之后用户修改流程，不是修改 v1，而是创建 v2：

```text
v1：fetch_orders → clean_orders → send_email
v2：fetch_orders → clean_orders → build_report → send_email
```

旧的 WorkflowInstance 继续绑定 v1，新的运行绑定 v2。

## 三、两个对象的职责

### WorkflowDefinition

它是工作流的长期身份，类似一个目录或产品名称：

```text
每日销售报表
```

它主要负责：

- 归属哪个用户。
- 工作流叫什么名字。
- 工作流是否归档。
- 关联哪些版本。

它不保存具体节点和边，因为节点和边属于某个版本。

### WorkflowVersion

它是一次完整的流程配置：

```text
每日销售报表 v1
```

它主要负责：

- 属于哪个 WorkflowDefinition。
- 当前版本号是多少。
- 还是草稿，还是已发布。
- 什么时候发布。

发布后，版本中的节点和边都应该只读。

## 四、为什么不能只有一个 Workflow 表

假设工作流只有一张表，用户第一次配置：

```text
A → B → C
```

周一启动了一次运行，但 B 还没完成。周二用户把流程改成：

```text
A → B → D → C
```

如果直接修改原表，周一的运行就不知道应该继续按哪种结构执行。

版本化之后：

```text
Definition：每日销售报表
    ├── Version 1：A → B → C
    └── Version 2：A → B → D → C
```

运行实例永远绑定版本，因此历史运行不会受到后续修改影响。

## 五、版本状态机

第一版只需要三个状态：

```text
DRAFT → PUBLISHED → ARCHIVED
```

含义：

- `DRAFT`：可以继续编辑节点和边，不能启动。
- `PUBLISHED`：已经校验通过，可以启动；节点和边不可修改。
- `ARCHIVED`：保留历史数据，但不再接受新的运行。

重要规则：

```text
PUBLISHED 不能回到 DRAFT
PUBLISHED 不能直接修改节点和边
ARCHIVED 不能启动新的 WorkflowInstance
```

发布操作必须使用条件更新：

```sql
UPDATE workflow_versions
SET status = 'PUBLISHED', published_at = ?
WHERE id = ? AND status = 'DRAFT'
```

只有 `RowsAffected == 1` 才说明本次发布成功。否则表示版本已经被别人发布或状态发生变化。

## 六、Repository 应该负责什么

Repository 只负责数据库事实，不负责 HTTP 和业务文案。

第一版至少需要这些方法：

```text
CreateDefinition
FindDefinitionByIDAndUserID
CreateVersion
FindVersionByIDAndDefinitionID
FindLatestVersionNo
PublishVersion
```

每个用户查询都必须带 `user_id`：

```sql
WHERE id = ? AND user_id = ?
```

不能只根据工作流 ID 查询，否则用户 A 可能读取或发布用户 B 的工作流。

`PublishVersion` 的本质是条件状态更新，不应该先查询、解锁，再无条件修改。正确方式是数据库条件更新并检查影响行数。

## 七、Service 应该负责什么

Service 负责业务规则：

- 名称不能为空，长度不能超限。
- 用户 ID 必须有效。
- 新版本必须属于当前用户的工作流定义。
- 版本号应该由服务端生成，不能完全相信客户端。
- 只有 ACTIVE 的 WorkflowDefinition 才能创建新版本。
- 只有 DRAFT 版本才能编辑或发布。
- 发布前必须加载节点和边并执行 DAG 校验。

Service 不应该把客户端传来的 `user_id` 当作可信归属。用户身份应该来自 JWT，中间层传给 Service。

## 八、版本号怎么生成

例如当前最大版本是 3，新版本应该是 4：

```text
查询 MAX(version_no)
新版本号 = MAX + 1
```

但并发创建时可能出现两个请求都读到 3，然后都想创建 4。因此数据库必须有唯一索引：

```text
(workflow_definition_id, version_no)
```

Service 可以先查询最大值，再尝试插入；如果唯一索引冲突，返回冲突或重新获取最新版本号。第一版可以先用事务和唯一索引保证不会出现两个相同版本号。

## 九、创建版本和发布版本的边界

创建 DRAFT 版本时，可以只有版本记录：

```text
WorkflowVersion = DRAFT
WorkflowNode = 0 条
WorkflowEdge = 0 条
```

节点和边的保存属于下一步业务。发布时才要求：

- 至少有一个节点。
- 节点 key 唯一。
- 边引用的节点存在。
- 没有自环和重复边。
- 至少一个入口和出口。
- 拓扑排序无环。

不要在创建 DRAFT 时就强制要求图完整，否则用户无法逐步编辑流程。

## 十、下一步的实际编码顺序

你接下来按这个顺序自己写：

1. 先修正 `TaskInstance.ScheduledAt` 的 struct tag。
2. 确认六类模型已经加入迁移。
3. 创建 WorkflowDefinition Repository 接口和实现。
4. 创建 WorkflowVersion Repository 接口和实现。
5. 创建 WorkflowService 的输入结构和创建定义/创建版本方法。
6. 给定义和版本增加 Handler、JWT 用户隔离和路由。
7. 先让创建 DRAFT 版本的 HTTP 链路跑通。
8. 再实现节点/边保存和发布前 DAG 校验。
9. 最后实现 DRAFT → PUBLISHED 的条件更新。

当前不要做 WorkflowInstance 和 Worker 接入。先把“定义、版本、草稿、发布”做成稳定边界，后面的运行时才有可靠依据。

## 十一、本节完成标准

```text
用户可以创建自己的 WorkflowDefinition
用户不能读取其他用户的 Definition
可以创建 DRAFT WorkflowVersion
版本号不会在并发下重复
DRAFT 版本允许编辑
PUBLISHED 版本不能再次编辑
只有通过 DAG 校验的版本才能发布
WorkflowInstance 后续可以绑定一个固定 PUBLISHED 版本
```
