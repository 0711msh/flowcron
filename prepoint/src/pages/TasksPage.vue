<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Filter, MoreHorizontal, Play, Plus, RefreshCw, Search, SlidersHorizontal } from 'lucide-vue-next'
import { taskApi, type TaskInput } from '@/api/tasks'
import type { TaskDefinition } from '@/types/api'
import { formatDate } from '@/utils/format'

const route = useRoute()
const router = useRouter()
const client = useQueryClient()
const page = ref(1)
const pageSize = ref(10)
const search = ref('')
const statusFilter = ref('ALL')
const showCreate = ref(false)
const submitting = ref(false)
const query = useQuery({ queryKey: computed(() => ['tasks', page.value, pageSize.value]), queryFn: () => taskApi.list(page.value, pageSize.value) })
const form = reactive<TaskInput>({ name: '', description: '', task_type: 'BUILTIN', schedule_type: 'ONCE', cron_expr: '', execute_time: null, payload: {}, timeout_seconds: 60, max_retry: 0, retry_interval_seconds: 10 })
const payloadForm = reactive({ action: 'echo', message: '', seconds: 1, method: 'GET', url: '', headers: '', body: '' })
const tasks = computed(() => (query.data.value?.items || []).filter((task) => task.name.toLowerCase().includes(search.value.toLowerCase()) && (statusFilter.value === 'ALL' || task.status === statusFilter.value)))
watch(() => route.query.create, (value) => { if (value) showCreate.value = true }, { immediate: true })

function resetForm() {
  Object.assign(form, { name: '', description: '', task_type: 'BUILTIN', schedule_type: 'ONCE', cron_expr: '', execute_time: null, payload: {}, timeout_seconds: 60, max_retry: 0, retry_interval_seconds: 10 })
  Object.assign(payloadForm, { action: 'echo', message: '', seconds: 1, method: 'GET', url: '', headers: '', body: '' })
}
function parseOptionalJson(value: string, label: string) {
  if (!value.trim()) return undefined
  try { return JSON.parse(value) } catch { throw new Error(`${label}必须是合法 JSON`) }
}
function parseJsonObject(value: string, label: string) {
  const parsed = parseOptionalJson(value, label)
  if (parsed !== undefined && (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed))) throw new Error(`${label}必须是 JSON 对象`)
  return parsed as Record<string, unknown> | undefined
}
function parseStringMap(value: string, label: string) {
  const parsed = parseJsonObject(value, label)
  if (parsed && Object.values(parsed).some((item) => typeof item !== 'string')) throw new Error(`${label}的值必须是字符串`)
  return parsed as Record<string, string> | undefined
}
function buildPayload() {
  if (form.task_type === 'BUILTIN') {
    if (payloadForm.action === 'sleep') return { action: 'sleep', seconds: Number(payloadForm.seconds) }
    return { action: payloadForm.action, message: payloadForm.message.trim() }
  }
  const payload: Record<string, unknown> = { method: payloadForm.method, url: payloadForm.url.trim() }
  const headers = parseStringMap(payloadForm.headers, '请求头')
  const body = parseOptionalJson(payloadForm.body, '请求体')
  if (headers !== undefined) payload.headers = headers
  if (body !== undefined) payload.body = body
  return payload
}
async function createTask() {
  try {
    if (!form.name.trim()) throw new Error('任务名称不能为空')
    if (form.schedule_type === 'ONCE' && (!form.execute_time || new Date(form.execute_time).getTime() <= Date.now())) throw new Error('请选择未来的执行时间')
    if (form.schedule_type === 'CRON' && !form.cron_expr.trim()) throw new Error('请填写 Cron 表达式')
    const payload = buildPayload()
    if (form.task_type === 'BUILTIN' && ['echo', 'fail'].includes(payloadForm.action) && !payloadForm.message.trim()) throw new Error(`${payloadForm.action} 任务必须填写消息内容`)
    if (form.task_type === 'BUILTIN' && payloadForm.action === 'sleep' && (payloadForm.seconds < 1 || payloadForm.seconds > 300)) throw new Error('sleep 秒数必须在 1 到 300 之间')
    if (form.task_type === 'HTTP' && (!payloadForm.url || !/^https?:\/\//i.test(payloadForm.url))) throw new Error('请输入合法的 HTTP/HTTPS 地址')
    submitting.value = true
    await taskApi.create({ ...form, execute_time: form.execute_time ? new Date(form.execute_time).toISOString() : null, payload })
    ElMessage.success('任务已创建'); showCreate.value = false; resetForm(); client.invalidateQueries({ queryKey: ['tasks'] })
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '创建失败') } finally { submitting.value = false }
}
async function toggle(task: TaskDefinition) { try { await (task.status === 'ENABLED' ? taskApi.disable(task.id) : taskApi.enable(task.id)); ElMessage.success(task.status === 'ENABLED' ? '任务已停用' : '任务已启用'); client.invalidateQueries({ queryKey: ['tasks'] }) } catch (error) { ElMessage.error(error instanceof Error ? error.message : '操作失败') } }
async function run(task: TaskDefinition) { try { const instance = await taskApi.run(task.id); ElMessage.success(`已创建运行实例 #${instance.id}`); client.invalidateQueries({ queryKey: ['instances'] }) } catch (error) { ElMessage.error(error instanceof Error ? error.message : '运行失败') } }
async function confirmRun(task: TaskDefinition) { await ElMessageBox.confirm(`立即运行“${task.name}”？`, '确认运行', { type: 'info', confirmButtonText: '运行', cancelButtonText: '取消' }); await run(task) }
</script>

<template>
  <div class="page-stack">
    <div class="page-heading"><div><div class="eyebrow">TASK DEFINITIONS</div><h1>任务管理</h1><p>定义一次性或周期性任务，并控制它们何时进入执行队列。</p></div><button class="button primary" @click="showCreate = true"><Plus :size="16" /> 创建任务</button></div>
    <div class="toolbar content-panel"><div class="search-field"><Search :size="16" /><input v-model="search" placeholder="搜索任务名称..." /></div><div class="toolbar-divider" /><button class="filter-button" :class="{ selected: statusFilter !== 'ALL' }" @click="statusFilter = statusFilter === 'ALL' ? 'ENABLED' : statusFilter === 'ENABLED' ? 'DISABLED' : 'ALL'"><Filter :size="16" /> {{ statusFilter === 'ALL' ? '全部状态' : statusFilter === 'ENABLED' ? '运行中' : '已停用' }}</button><button class="icon-button" title="刷新" @click="query.refetch()"><RefreshCw :size="16" /></button><button class="icon-button" title="筛选设置"><SlidersHorizontal :size="16" /></button></div>
    <section class="content-panel table-panel"><div class="table-header"><div><h2>全部任务</h2><span>{{ query.data.value?.total ?? 0 }} 个定义</span></div><span class="table-hint">最后更新：刚刚</span></div><el-table v-loading="query.isLoading.value" :data="tasks" row-class-name="task-table-row" @row-click="(row: TaskDefinition) => router.push(`/tasks/${row.id}`)"><el-table-column label="任务" min-width="250"><template #default="{ row }"><div class="task-cell"><span class="task-type-icon" :class="row.task_type.toLowerCase()">{{ row.task_type === 'HTTP' ? '↗' : 'ƒ' }}</span><div><strong>{{ row.name }}</strong><small>{{ row.description || '暂无描述' }}</small></div></div></template></el-table-column><el-table-column label="调度" width="180"><template #default="{ row }"><span class="schedule-cell"><b>{{ row.schedule_type }}</b><small>{{ row.schedule_type === 'CRON' ? row.cron_expr : formatDate(row.execute_time) }}</small></span></template></el-table-column><el-table-column label="状态" width="120"><template #default="{ row }"><span class="status-badge" :class="row.status === 'ENABLED' ? 'status-success' : 'status-muted'"><i />{{ row.status === 'ENABLED' ? '运行中' : '已停用' }}</span></template></el-table-column><el-table-column label="最近运行" width="170"><template #default="{ row }"><span class="muted-text">{{ formatDate(row.last_run_time) }}</span></template></el-table-column><el-table-column label="操作" width="155" align="right"><template #default="{ row }"><div class="row-actions" @click.stop><button class="icon-button" title="立即运行" @click="confirmRun(row)"><Play :size="15" /></button><el-dropdown trigger="click"><button class="icon-button"><MoreHorizontal :size="16" /></button><template #dropdown><el-dropdown-menu><el-dropdown-item @click="toggle(row)">{{ row.status === 'ENABLED' ? '停用任务' : '启用任务' }}</el-dropdown-item><el-dropdown-item @click="router.push(`/tasks/${row.id}`)">查看详情</el-dropdown-item></el-dropdown-menu></template></el-dropdown></div></template></el-table-column><template #empty><div class="table-empty"><span>没有匹配的任务</span><button class="text-button" @click="showCreate = true">创建第一个任务</button></div></template></el-table><div class="pagination-wrap"><span>共 {{ query.data.value?.total ?? 0 }} 条</span><el-pagination v-model:current-page="page" v-model:page-size="pageSize" layout="prev, pager, next" :total="query.data.value?.total || 0" :page-sizes="[10, 20, 50]" /></div></section>
    <el-drawer v-model="showCreate" title="创建任务" size="520px" @closed="resetForm"><div class="drawer-content"><p class="drawer-intro">配置一个可被 Scheduler 或手动触发的任务定义。</p><el-form label-position="top"><el-form-item label="任务名称"><el-input v-model="form.name" placeholder="例如：每日订单同步" /></el-form-item><el-form-item label="描述"><el-input v-model="form.description" type="textarea" :rows="2" placeholder="说明这个任务的用途" /></el-form-item><div class="form-row"><el-form-item label="任务类型"><el-select v-model="form.task_type"><el-option label="Builtin" value="BUILTIN" /><el-option label="HTTP" value="HTTP" /></el-select></el-form-item><el-form-item label="调度类型"><el-select v-model="form.schedule_type"><el-option label="一次性" value="ONCE" /><el-option label="Cron 周期" value="CRON" /></el-select></el-form-item></div><el-form-item v-if="form.schedule_type === 'CRON'" label="Cron 表达式"><el-input v-model="form.cron_expr" placeholder="例如：0 9 * * *" /></el-form-item><el-form-item v-else label="执行时间"><el-date-picker v-model="form.execute_time" type="datetime" placeholder="选择未来时间" /></el-form-item><template v-if="form.task_type === 'BUILTIN'"><el-form-item label="动作"><el-select v-model="payloadForm.action"><el-option label="echo（返回消息）" value="echo" /><el-option label="sleep（等待）" value="sleep" /><el-option label="fail（模拟失败）" value="fail" /></el-select></el-form-item><el-form-item v-if="payloadForm.action === 'echo' || payloadForm.action === 'fail'" :label="payloadForm.action === 'echo' ? '消息内容' : '失败原因'"><el-input v-model="payloadForm.message" type="textarea" :rows="3" placeholder="请输入内容" /></el-form-item><el-form-item v-if="payloadForm.action === 'sleep'" label="等待秒数"><el-input-number v-model="payloadForm.seconds" :min="1" :max="300" /></el-form-item></template><template v-else><el-form-item label="HTTP 方法"><el-select v-model="payloadForm.method"><el-option v-for="method in ['GET', 'POST', 'PUT', 'PATCH', 'DELETE']" :key="method" :label="method" :value="method" /></el-select></el-form-item><el-form-item label="请求地址"><el-input v-model="payloadForm.url" placeholder="https://example.com/api" /></el-form-item><el-form-item label="请求头 JSON（可选）"><el-input v-model="payloadForm.headers" type="textarea" :rows="3" placeholder='{"Authorization":"Bearer ..."}' /></el-form-item><el-form-item label="请求体 JSON（可选）"><el-input v-model="payloadForm.body" type="textarea" :rows="4" placeholder='{"key":"value"}' /></el-form-item></template><div class="form-row"><el-form-item label="超时（秒）"><el-input-number v-model="form.timeout_seconds" :min="1" :max="3600" /></el-form-item><el-form-item label="最大重试"><el-input-number v-model="form.max_retry" :min="0" :max="10" /></el-form-item></div><el-form-item label="重试间隔（秒）"><el-input-number v-model="form.retry_interval_seconds" :min="1" :max="86400" /></el-form-item></el-form><div class="drawer-actions"><button class="button ghost" @click="showCreate = false">取消</button><button class="button primary" :disabled="submitting" @click="createTask">{{ submitting ? '创建中...' : '创建任务' }}</button></div></div></el-drawer>
  </div>
</template>
