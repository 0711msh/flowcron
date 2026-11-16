# Dify 风格条件分支设计

## 核心结论

条件分支不是大模型判断，而是：

用户保存规则 + 后端确定性求值器。

不同用户的差异保存在工作流版本的配置中，程序只负责读取配置并计算。

## Dify 的核心做法

Dify 提供专门的 IF/ELSE 节点，而不是让用户给每条边写任意代码。

一个条件节点包含：

- IF、ELIF、ELSE 分支
- 条件组
- 条件组的 AND/OR 关系
- 变量选择器
- 比较运算符
- 比较值
- 每个分支的输出连接点

例如：

    IF: fetch_order.amount > 1000
    ELIF: fetch_order.vip == true
    ELSE: 其他情况

运行时先读取上游输出，再按顺序选择第一个满足条件的分支。

## 为什么不同用户可以配置不同逻辑

规则属于工作流版本，不属于 Go 源码。

用户 A 可以保存：

    fetch_order.amount > 1000

用户 B 可以保存：

    fetch_order.vip == true

相同的 Evaluator 读取不同配置，就能产生不同结果，不需要为每个用户写新的判断代码。

## 边条件和条件节点的区别

把条件放在边上，改动小，适合最简单 MVP：

    A -> B，条件 amount > 1000
    A -> C，条件 amount <= 1000

但这种方案不容易表达 IF、ELIF、ELSE、条件组和可视化输出端口。

如果目标是接近 Dify，最终应采用专门的 IF/ELSE 节点：

    A -> IF/ELSE
             ├─ if 端口 -> B
             ├─ elif 端口 -> C
             └─ else 端口 -> D

## 推荐模型

当前 WorkflowNode 强制要求 TaskDefinitionID 和任务快照，这只适合普通任务节点。以后应增加节点类型：

    TASK
    IF_ELSE

TASK 节点保存 TaskDefinition 和快照。

IF_ELSE 节点不需要 TaskDefinition，可以保存条件配置 JSON。

条件配置示例：

    {
      "branches": [
        {
          "key": "if",
          "conditions": [
            {
              "variable": {
                "source": "node",
                "node_key": "fetch_order",
                "path": "amount"
              },
              "operator": "GT",
              "value": 1000
            }
          ],
          "logical_operator": "AND"
        },
        {
          "key": "else",
          "conditions": []
        }
      ]
    }

连接条件节点的边还要保存输出端口，例如 FromPortKey：

    IF/ELSE -> manual_review，FromPortKey = if
    IF/ELSE -> auto_ship，FromPortKey = else

## Evaluator 的工作流程

1. 构造运行上下文，包含工作流输入和已成功节点的结构化输出。
2. 根据变量选择器读取值，例如 fetch_order.amount。
3. 执行白名单比较，例如 EQ、NE、GT、GTE、LT、LTE、CONTAINS、EXISTS。
4. 计算条件组的 AND/OR。
5. 按 IF、ELIF、ELSE 顺序选择第一个满足的分支。
6. 激活选中端口的后继节点。
7. 未选中的路径标记为 SKIPPED。

禁止执行任意 Go、JavaScript、Lua、Shell、文件访问、网络访问和数据库写入。

## 条件节点和普通任务节点的区别

普通任务节点：

    NodeInstance
    -> TaskInstance
    -> Worker 执行
    -> Report

条件节点：

    NodeInstance
    -> 读取上游结果
    -> Evaluator 求值
    -> 选择端口
    -> 推进后继节点

条件节点本身不需要创建 TaskInstance，也不需要 Worker 执行。它属于工作流引擎内部的确定性计算。

## 对当前项目的建议

当前先完成普通节点和普通边的可视化编辑闭环：

    创建工作流
    创建版本
    保存节点和边
    查询图
    发布
    运行

不要现在临时把边条件塞进去后就认为已经实现 Dify 风格。等基础图编辑稳定后，再增加：

    WorkflowNodeType
    IF_ELSE 节点
    条件配置
    输出端口
    SKIPPED
    受限 Evaluator

这样后续模型和执行逻辑更清晰，也不用把简单边条件迁移成条件节点。

