<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Activity, CheckCircle2, ChevronRight, CircleOff, RefreshCw, Search, XCircle } from 'lucide-vue-next'
import { taskApi } from '@/api/tasks'
import type { TaskInstance } from '@/types/api'
import { formatDate } from '@/utils/format'
import { formatJson, readAgentOutput, readAgentPayload } from '@/utils/agent'
import TaskTypeIcon from '@/components/TaskTypeIcon.vue'

const route = useRoute()
const router = useRouter()
const client = useQueryClient()
const page = ref(1)
const pageSize = ref(10)
const search = ref('')
const selectedID = computed(() => {
  const id = Number(route.query.instance)
  return Number.isSafeInteger(id) && id > 0 ? id : 0
})
const drawerOpen = computed({
  get: () => selectedID.value > 0,
  set: (value: boolean) => { if (!value) closeDetail() },
})
const canceling = ref(false)
const isActive = (instance?: TaskInstance) => !!instance && ['PENDING', 'RUNNING'].includes(instance.status)
const query = useQuery({
  queryKey: computed(() => ['instances', page.value, pageSize.value]),
  queryFn: () => taskApi.instances(page.value, pageSize.value),
  refetchInterval: (state) => state.state.data?.items.some(isActive) ? 5000 : false,
})
const detailQuery = useQuery({
  queryKey: computed(() => ['instance', selectedID.value]),
  queryFn: () => taskApi.instance(selectedID.value),
  enabled: computed(() => selectedID.value > 0),
  refetchInterval: (state) => isActive(state.state.data) ? 5000 : false,
})
const selected = computed(() => detailQuery.data.value)
const attemptsQuery = useQuery({
  queryKey: computed(() => ['attempts', selectedID.value]),
  queryFn: () => taskApi.attempts(selectedID.value),
  enabled: computed(() => selectedID.value > 0),
  refetchInterval: () => !detailQuery.isError.value && (!selected.value || isActive(selected.value)) ? 5000 : false,
})
const attempts = computed(() => [...(attemptsQuery.data.value || [])].sort((a, b) => b.attempt_no - a.attempt_no))
// 只认最近一次尝试的成功结果，避免把更早的尝试误展示为当前结果。
const latestAttempt = computed(() => attempts.value[0])
const agentOutput = computed(() => selected.value?.task_type === 'AGENT' && latestAttempt.value?.status === 'SUCCESS'
  ? readAgentOutput(latestAttempt.value.result) : null)
const agentInput = computed(() => selected.value?.task_type === 'AGENT' ? readAgentPayload(selected.value.payload_snapshot) : null)
const items = computed(() => (query.data.value?.items || []).filter((item) =>
  [item.id, item.task_definition_name || '', item.task_type].join(' ').toLowerCase().includes(search.value.toLowerCase())))

watch(() => selected.value?.status, (status, previous) => {
  if (!status || status === previous) return
  // 终态时补读结果，避免详情已结束轮询而尝试列表还停在 RUNNING。
  if (!isActive(selected.value)) attemptsQuery.refetch()
  client.invalidateQueries({ queryKey: ['instances'] })
})

function openDetail(instance: TaskInstance) {
  router.replace({ query: { ...route.query, instance: String(instance.id) } })
}
function closeDetail() {
  const nextQuery = { ...route.query }
  delete nextQuery.instance
  router.replace({ query: nextQuery })
}
function refreshDetail() {
  detailQuery.refetch()
  attemptsQuery.refetch()
}
async function cancel(instance: TaskInstance) {
  if (canceling.value) return
  try {
    await ElMessageBox.confirm('请求取消运行实例 #' + instance.id + '？执行中的任务需等待 Worker 响应取消请求。', '确认取消', { type: 'warning', confirmButtonText: '请求取消', cancelButtonText: '返回' })
    canceling.value = true
    const updated = await taskApi.cancel(instance.id)
    client.setQueryData(['instance', instance.id], updated)
    ElMessage.success(updated.status === 'CANCELED' ? '实例已取消' : '取消请求已提交，等待 Worker 停止执行')
    client.invalidateQueries({ queryKey: ['instances'] })
    refreshDetail()
  } catch (error) {
    if (error === 'cancel' || error === 'close') return
    ElMessage.error(error instanceof Error ? error.message : '取消失败')
  } finally { canceling.value = false }
}
function label(status: string) { return ({ PENDING: '排队中', RUNNING: '执行中', SUCCESS: '成功', FAILED: '失败', TIMEOUT: '超时', CANCELED: '已取消' } as Record<string, string>)[status] || status }
function triggerLabel(trigger: string) { return ({ MANUAL: '手动触发', SCHEDULED: '定时触发', WORKFLOW: '工作流触发' } as Record<string, string>)[trigger] || trigger }
</script>

<template>
  <div class="page-stack">
    <div class="page-heading"><div><div class="eyebrow">EXECUTION HISTORY</div><h1>运行记录</h1><p>查看任务状态、Agent 完整回答和每一次执行尝试。运行中的记录每 5 秒刷新。</p></div><button class="icon-button large" title="刷新" @click="query.refetch()"><RefreshCw :size="17" /></button></div>
    <div class="toolbar content-panel"><div class="search-field"><Search :size="16" /><input v-model="search" placeholder="搜索本页实例 ID、任务名称或类型..." /></div><div class="toolbar-divider" /><div class="run-filter-label"><Activity :size="15" /> 最近运行</div></div>
    <div v-if="query.isError.value" class="error-note">运行记录读取失败：{{ query.error.value?.message }} <button class="text-button" @click="query.refetch()">重试</button></div>
    <section class="content-panel table-panel">
      <div class="table-header"><div><h2>任务实例</h2><span>{{ query.data.value?.total ?? 0 }} 次运行</span></div></div>
      <el-table v-loading="query.isLoading.value" :data="items" row-class-name="task-table-row" @row-click="openDetail">
        <el-table-column label="实例" width="170"><template #default="{ row }"><div class="instance-id"><span class="instance-dot" :class="row.status.toLowerCase()" /><strong>#{{ row.id }}</strong><small>{{ triggerLabel(row.trigger_type) }}</small></div></template></el-table-column>
        <el-table-column label="任务" min-width="220"><template #default="{ row }"><div class="task-cell compact"><TaskTypeIcon :type="row.task_type" /><div><strong>{{ row.task_definition_name || '任务定义 #' + row.task_definition_id }}</strong><small>{{ row.task_type }} · {{ formatDate(row.created_at) }}</small></div></div></template></el-table-column>
        <el-table-column label="状态" width="135"><template #default="{ row }"><span class="status-badge" :class="'status-' + row.status.toLowerCase()"><i />{{ label(row.status) }}</span></template></el-table-column>
        <el-table-column label="开始时间" width="180"><template #default="{ row }"><span class="muted-text">{{ formatDate(row.started_at || row.created_at) }}</span></template></el-table-column>
        <el-table-column label="" width="55" align="right"><template #default><ChevronRight :size="17" class="chevron" /></template></el-table-column>
        <template #empty><div class="table-empty"><span>还没有匹配的任务实例</span><small>从任务管理中手动运行一个任务即可看到记录。</small></div></template>
      </el-table>
      <div class="pagination-wrap"><span>共 {{ query.data.value?.total ?? 0 }} 条</span><el-pagination v-model:current-page="page" v-model:page-size="pageSize" layout="prev, pager, next" :total="query.data.value?.total || 0" /></div>
    </section>

    <el-drawer v-model="drawerOpen" title="运行详情" size="min(680px, 100vw)">
      <div v-if="detailQuery.isLoading.value" class="loading-state">正在读取运行详情...</div>
      <div v-else-if="detailQuery.isError.value" class="run-detail"><div class="error-note">无法读取实例：{{ detailQuery.error.value?.message }}</div><button class="button ghost" @click="refreshDetail">重新读取</button></div>
      <div v-else-if="selected" class="run-detail">
        <div class="detail-hero"><span class="status-badge" :class="'status-' + selected.status.toLowerCase()"><i />{{ label(selected.status) }}</span><h2>实例 #{{ selected.id }}</h2><p>{{ selected.task_definition_name || '任务定义 #' + selected.task_definition_id }} · {{ triggerLabel(selected.trigger_type) }}</p></div>
        <div class="detail-grid">
          <div><span>创建时间</span><strong>{{ formatDate(selected.created_at) }}</strong></div><div><span>开始时间</span><strong>{{ formatDate(selected.started_at) }}</strong></div>
          <div><span>完成时间</span><strong>{{ formatDate(selected.finished_at) }}</strong></div><div><span>任务类型</span><strong>{{ selected.task_type }}</strong></div>
          <div><span>超时</span><strong>{{ selected.timeout_seconds }} 秒</strong></div><div><span>重试策略</span><strong>最多 {{ selected.max_retry }} 次</strong></div>
        </div>
        <button class="button ghost full" :disabled="detailQuery.isFetching.value || attemptsQuery.isFetching.value" @click="refreshDetail"><RefreshCw :size="15" /> 刷新状态与结果</button>
        <div v-if="selected.status === 'PENDING'" class="agent-info-note">等待有空闲槽位且支持 {{ selected.task_type }} 的 Worker 领取任务。长时间排队时，请检查 Worker 是否在线。</div>
        <div v-if="selected.status === 'RUNNING' && selected.task_type === 'AGENT'" class="agent-info-note">Agent 正在执行。当前为非流式调用，完整回答将在成功上报后显示。</div>
        <div v-if="selected.cancel_requested_at && isActive(selected)" class="agent-info-note">取消请求已提交，等待 Worker 确认；此时还不代表执行已经停止。</div>

        <section v-if="agentInput" class="detail-section"><h3>本次问题</h3><div class="result-box preserve-text">{{ agentInput.query }}</div><p class="field-help">模型别名 {{ agentInput.model_ref }} · 最大 {{ agentInput.max_iterations }} 轮 · {{ agentInput.tools.length ? '可用工具：' + agentInput.tools.join('、') : '未启用工具' }}</p></section>
        <section class="detail-section"><h3>{{ selected.task_type === 'AGENT' ? 'Agent 回答' : '执行结果' }}</h3>
          <div v-if="attemptsQuery.isLoading.value" class="result-box">正在读取执行结果...</div>
          <div v-else-if="attemptsQuery.isError.value" class="error-note">结果读取失败：{{ attemptsQuery.error.value?.message }} <button class="text-button" @click="attemptsQuery.refetch()">重试</button></div>
          <template v-else-if="agentOutput">
            <!-- 模型输出不可信，按纯文本渲染，不使用 v-html。 -->
            <div class="agent-answer preserve-text">{{ agentOutput.text }}</div>
            <div class="agent-metrics"><span v-if="agentOutput.iterations !== undefined">模型回复 {{ agentOutput.iterations }} 轮</span><span v-if="agentOutput.tool_call_count !== undefined">提出工具调用 {{ agentOutput.tool_call_count }} 次</span></div>
            <p class="field-help">工具次数是模型提出的调用数量，不代表已审计的成功调用次数。</p>
          </template>
          <pre v-else-if="latestAttempt?.status === 'SUCCESS' && latestAttempt.result != null" class="payload-view">{{ formatJson(latestAttempt.result) }}</pre>
          <div v-else class="result-box">{{ selected.result_summary || (isActive(selected) ? '任务尚未完成，暂无最终结果。' : '暂无结果摘要，请查看下方执行尝试。') }}</div>
        </section>

        <section class="detail-section"><h3>执行尝试 <span class="muted-text">{{ attempts.length }} 次</span></h3>
          <p v-if="!attempts.length && !attemptsQuery.isError.value" class="field-help">{{ selected.status === 'PENDING' ? '任务还未被领取，暂无执行尝试。' : '暂无执行尝试记录。' }}</p>
          <div v-for="attempt in attempts" :key="attempt.id" class="attempt-card">
            <div class="attempt-heading"><strong>第 {{ attempt.attempt_no }} 次尝试</strong><span class="status-badge" :class="'status-' + attempt.status.toLowerCase()"><i />{{ label(attempt.status) }}</span></div>
            <p class="field-help">Worker：{{ attempt.worker_id }}<br />开始：{{ formatDate(attempt.started_at) }}<br />结束：{{ formatDate(attempt.finished_at) }}</p>
            <div v-if="attempt.error_code || attempt.error_message" class="error-note preserve-text"><strong>{{ attempt.error_code || '执行错误' }}</strong><br />{{ attempt.error_message }}</div>
            <details v-if="attempt.result != null"><summary>查看原始结果 JSON</summary><pre class="payload-view">{{ formatJson(attempt.result) }}</pre></details>
          </div>
        </section>
        <details class="detail-section"><summary>查看本次执行参数快照</summary><pre class="payload-view">{{ formatJson(selected.payload_snapshot) }}</pre></details>
        <button v-if="isActive(selected)" class="button danger full" :disabled="canceling || !!selected.cancel_requested_at" @click="cancel(selected)"><XCircle :size="16" /> {{ selected.cancel_requested_at ? '正在等待取消' : canceling ? '正在请求取消...' : '取消此次运行' }}</button>
        <div v-if="selected.status === 'SUCCESS'" class="success-note"><CheckCircle2 :size="17" /> 这次运行已成功完成</div>
        <div v-if="['FAILED', 'TIMEOUT'].includes(selected.status)" class="error-note"><CircleOff :size="17" /> 这次运行未成功，请查看执行尝试中的错误信息。</div>
      </div>
    </el-drawer>
  </div>
</template>
