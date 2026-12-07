<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { ElMessage, ElMessageBox } from 'element-plus'
import { ArrowLeft, Pause, Play, RefreshCw, Trash2 } from 'lucide-vue-next'
import { taskApi } from '@/api/tasks'
import { formatDate } from '@/utils/format'
import { readAgentPayload } from '@/utils/agent'

const route = useRoute(); const router = useRouter(); const client = useQueryClient()
const id = computed(() => Number(route.params.id))
const query = useQuery({ queryKey: computed(() => ['task', id.value]), queryFn: () => taskApi.get(id.value), enabled: computed(() => id.value > 0) })
const agentConfig = computed(() => query.data.value?.task_type === 'AGENT' ? readAgentPayload(query.data.value.payload) : null)
const starting = ref(false)
async function toggle() { if (!query.data.value) return; try { await (query.data.value.status === 'ENABLED' ? taskApi.disable(id.value) : taskApi.enable(id.value)); ElMessage.success('状态已更新'); client.invalidateQueries({ queryKey: ['task', id.value] }); client.invalidateQueries({ queryKey: ['tasks'] }) } catch (error) { ElMessage.error(error instanceof Error ? error.message : '操作失败') } }
async function run() {
  if (starting.value) return
  try {
    if (query.data.value?.task_type === 'AGENT') {
      await ElMessageBox.confirm('运行将调用 Worker 配置的真实模型服务，可能产生费用。是否继续？', '运行 Agent', { confirmButtonText: '运行', cancelButtonText: '取消' })
    }
    starting.value = true
    const result = await taskApi.run(id.value)
    client.invalidateQueries({ queryKey: ['instances'] })
    ElMessage.success(`已创建运行实例 #${result.id}`)
    router.push(`/runs?instance=${result.id}`)
  } catch (error) {
    if (error !== 'cancel' && error !== 'close') ElMessage.error(error instanceof Error ? error.message : '运行失败')
  } finally { starting.value = false }
}
async function remove() {
  if (!query.data.value) return
  try {
    await ElMessageBox.confirm(`删除“${query.data.value.name}”？删除后任务定义无法恢复，历史运行记录会保留。`, '确认删除', { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' })
    await taskApi.remove(id.value)
    ElMessage.success('任务定义已删除')
    client.invalidateQueries({ queryKey: ['tasks'] })
    router.push('/tasks')
  } catch (error) {
    if (error === 'cancel' || error === 'close') return
    ElMessage.error(error instanceof Error ? error.message : '删除失败')
  }
}
</script>
<template><div class="page-stack"><div class="detail-back"><button class="text-button" @click="router.push('/tasks')"><ArrowLeft :size="15" /> 返回任务列表</button></div><div v-if="query.isLoading.value" class="content-panel loading-state">正在读取任务详情...</div><template v-else-if="query.data.value"><div class="page-heading"><div><div class="eyebrow">TASK DEFINITION / #{{ query.data.value.id }}</div><h1>{{ query.data.value.name }}</h1><p>{{ query.data.value.description || '暂无描述' }}</p></div><div class="heading-actions"><button class="button ghost" @click="toggle"><Pause v-if="query.data.value.status === 'ENABLED'" :size="16" /><Play v-else :size="16" /> {{ query.data.value.status === 'ENABLED' ? '停用任务' : '启用任务' }}</button><button class="button primary" :disabled="starting" @click="run"><Play :size="16" /> {{ starting ? '正在启动...' : '立即运行' }}</button><button class="button ghost danger-action" @click="remove"><Trash2 :size="16" /> 删除任务</button></div></div><div class="detail-layout"><section class="content-panel detail-card"><div class="panel-heading"><div><h2>运行配置</h2><p>任务定义当前保存的执行参数</p></div><span class="status-badge" :class="query.data.value.status === 'ENABLED' ? 'status-success' : 'status-muted'"><i />{{ query.data.value.status === 'ENABLED' ? '运行中' : '已停用' }}</span></div><div class="detail-grid large"><div><span>任务类型</span><strong>{{ query.data.value.task_type }}</strong></div><div><span>调度类型</span><strong>{{ query.data.value.schedule_type }}</strong></div><div><span>执行计划</span><strong>{{ query.data.value.schedule_type === 'CRON' ? query.data.value.cron_expr : formatDate(query.data.value.execute_time) }}</strong></div><div><span>下次运行</span><strong>{{ formatDate(query.data.value.next_run_time) }}</strong></div><div><span>超时</span><strong>{{ query.data.value.timeout_seconds }} 秒</strong></div><div><span>最大重试</span><strong>{{ query.data.value.max_retry }} 次</strong></div></div></section><section v-if="agentConfig" class="content-panel detail-card"><div class="panel-heading"><div><h2>Agent 配置</h2><p>当前使用固定问题；加入工作流后仍按此配置运行。</p></div></div><div class="detail-grid"><div><span>模型别名</span><strong>{{ agentConfig.model_ref }}</strong></div><div><span>最大模型轮数</span><strong>{{ agentConfig.max_iterations }} 轮</strong></div></div><div class="agent-config-section"><h3>指令</h3><div class="result-box preserve-text">{{ agentConfig.instruction }}</div></div><div class="agent-config-section"><h3>固定问题</h3><div class="result-box preserve-text">{{ agentConfig.query }}</div></div><div class="agent-config-section"><h3>允许的工具</h3><div class="result-box">{{ agentConfig.tools.length ? agentConfig.tools.join('、') : '未启用工具，仅由模型回答' }}</div></div><p class="field-help">模型服务与密钥由 Worker 管理。lookup_policy 仅提供演示政策。</p></section><section class="content-panel detail-card"><div class="panel-heading"><div><h2>Payload</h2><p>发送给执行器的参数</p></div><RefreshCw :size="16" class="muted-icon" /></div><pre class="payload-view">{{ typeof query.data.value.payload === 'string' ? query.data.value.payload : JSON.stringify(query.data.value.payload, null, 2) }}</pre></section></div></template><div v-else class="content-panel table-empty"><span>任务不存在或暂时无法读取</span></div></div></template>
