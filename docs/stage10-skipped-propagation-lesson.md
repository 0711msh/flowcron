# 分支节点运行收口与 SKIPPED 传播

本节基于当前 workflow_runtime.go 和 CompleteSuccess 的实际代码。此前“边上保存条件”的方案已被独立 BRANCH 节点方案替代；条件属于 WorkflowNode.Config，边通过 FromPort 标记出口。

## 开始前先修正的实际问题

1. CompleteSuccess 的 Model(node) 操作的是 WorkflowNode 定义表。分支运行的 SUCCESS、SelectedPorts、Output、FinishedAt 必须写入本次 WorkflowNodeInstance。按 workflow_instance_id 和 workflow_node_id 查询并锁定，只处理 WAITING 且未绑定任务的实例；更新检查 RowsAffected。
2. 分支计算成功后先 JSON 编码出口列表并持久化，再判断后继依赖。HandelAfterNode 会读取 SelectedPorts，不能先推进后存结果。
3. 控制节点处理结束后需要 continue 或使用互斥的 else 路径，不能继续执行下面创建 TaskInstance 的代码。
4. handeleNotTasknode 对 LOOP、PARALLEL 和未知类型目前返回 nil, nil，调用处的 *prot 可能 panic。未实现类型返回明确错误，不得伪装成成功。返回值推荐使用 Go 惯例：结果在前、error 在后；当前 Branch 可以返回 string, error。
5. matchCondition 的 != 两次解析 condition.Value，必须分别读取配置值和实际值。未支持运算符应返回错误，不能默认 false。当前只支持顶层字段和整数，应明确限制；data[path] 必须先检查字段存在，避免缺失值被误当作零值。

以上是运行正确性的前提，不是格式问题。

## 一、SKIPPED 的含义

节点由于本次选路没有收到任何有效输入路径，不需要执行，就标记为 SKIPPED。这是运行实例状态，不改变 WorkflowNode 定义。

不会创建 TaskInstance，不会交给 Worker，不发送 Report，也不释放 Worker 槽位。写入 FinishedAt、UpdatedAt，StartedAt 可以保持空；如需原因，可使用现有字段记录跳过说明，但它并非执行错误。

## 二、先约定本项目的汇聚规则

不存在所有引擎都相同的汇聚语义。本节采用：普通并行依赖仍然等待所有实际参与的上游成功；未参与路径可以跳过；至少存在一条有效入边时才能启动。

- WAITING/READY/RUNNING 的上游使其出边暂未确定。
- SUCCESS 的 TASK 使普通出边有效。
- SUCCESS 的 BRANCH 只有 FromPort 出现在 SelectedPorts 中的出边有效；其他出边无效。
- SKIPPED 节点的所有出边无效。
- FAILED/CANCELED 不视为 SKIPPED，不因为另一个上游成功而放行；继续使用既有失败/取消策略。

当目标节点所有入边都已确定：存在有效入边则启动；全部无效则跳过。只要仍有未确定入边，就等待。无入边的根节点由启动流程单独放行，不能按“全部无效”处理。

## 三、真实例子

```text
查询订单 → 金额分支
              ├─ vip    → VIP通知 ──┐
              └─ normal → 普通通知 ─┴→ 归档
```

金额分支选中 vip 后：

1. 保存分支节点实例 SUCCESS 和 SelectedPorts=["vip"]。
2. VIP通知的入边有效，因此创建任务。
3. 普通通知的唯一入边无效，因此标记 SKIPPED。
4. 继续检查普通通知的后继“归档”。普通通知虽跳过，但 VIP通知未完成，所以归档仍等待。
5. VIP通知成功后，归档的入边全部确定：一条有效、一条无效，因此启动归档。

不能把未选中出口下所有可达节点直接批量跳过，因为两条路径可能共享后继节点。

再如：未选中的普通通知后面还有“普通积分”，普通积分只有这一条来源，那么它也应该自动跳过；即使没有任何新的 Worker Report，跳过也必须继续传播。

## 四、结合当前代码应怎样调整

保持 TaskAttempt、TaskInstance 成功和 Worker 槽位释放逻辑。工作流部分需要共享一种依赖判断，不能一边使用旧 FindContinueNodes（只认 SUCCESS），另一边使用 HandelAfterNode（检查出口但不认 SKIPPED）。

建议在当前 workflow_runtime.go 中增加 assessWorkflowNode：

- 输入：本次运行、目标节点、其入边以及上游节点定义和实例。
- 输出：WAIT、START、SKIP 中的一种决策和错误。
- 只判断，不创建任务，不更新状态。

继续用一个推进方法 advanceWorkflowNodes 处理队列：

1. 将刚刚完成节点的全部直接后继放入队列，按目标节点去重。必须包含未选中出口的目标，不能只用 FindPort 找命中出口。
2. 取出候选，确认工作流仍 RUNNING，目标实例仍 WAITING。
3. 调用 assessWorkflowNode。
4. WAIT：此次不动；其他前驱结束时会再次触发检查。
5. SKIP：条件更新为 SKIPPED，然后将它的所有直接后继入队。
6. START+TASK：沿用现有 TaskInstance 创建代码；等待未来 Report，不立即推进它的后继。
7. START+BRANCH：读取约定的上游 Output 并求值，保存 SUCCESS、SelectedPorts 和 Output，再把所有直接后继入队。
8. 其他尚未实现的类型返回明确错误，后续在 Draft/Publish 阶段禁止发布。
9. 队列处理完，统计是否所有节点均为 SUCCESS 或 SKIPPED；且工作流仍 RUNNING 时才能收敛为 SUCCESS。

队列是一次事务中的局部工作列表，不是后台常驻进程、ticker 或新的消息队列。每当节点成功/跳过，继续检查其后继即可。

去重只针对当前待处理队列；节点以 WAIT 出队后，若另一个前驱后来在同一次推进中被跳过，必须允许重新入队。不能用全程 visited 永久跳过它。

## 五、事务和重复推进

所有数据库操作继续使用外层 tx。依赖判断和更新沿用本次 WorkflowInstance 的锁，限定 workflow_instance_id，避免其他运行的节点状态混入。

只允许 WAITING 的节点被启动或跳过，检查 RowsAffected；不重复创建 TaskInstance，也不覆盖已 RUNNING/SUCCESS/FAILED/CANCELED 的节点。

完成统计使用 status NOT IN (SUCCESS, SKIPPED)。FAILED/CANCELED 并不是成功，不能仅判断“所有节点进入终态”。

## 六、本轮实现顺序与手测

先修正分支实例落库、SelectedPorts 和普通任务路径的隔离；然后实现三态依赖判断；最后实现跳过传播和完成统计。

用以下场景手测：

1. 单一分支选中 A：A 创建一个任务，B 跳过且无 TaskInstance。
2. B 后面有专属 C：B 和 C 都跳过，无需等待新 Report。
3. A/B 汇聚到 D：B 跳过后 D 等待 A；A 成功后 D 只创建一个任务。
4. 两个普通 TASK 同时指向 D：仍必须等两个都成功。
5. 同一任务重复上报：不能重复计算并落库后继任务。

当前启动流程仍默认所有根节点都是 TASK。建议本阶段先只允许 TASK 根节点，BRANCH 只接一个上游；在发布时校验这些限制。后续再接根控制节点和多来源输入，不能把它们当作已经支持。
