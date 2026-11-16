<script setup lang="ts">
import { computed } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import { ArrowUpRight, CheckCircle2, Clock3, ListTodo, Plus, Radio, TriangleAlert } from 'lucide-vue-next'
import { taskApi } from '@/api/tasks'
import { useRouter } from 'vue-router'
import { formatRelative } from '@/utils/format'

const router = useRouter()
const tasksQuery = useQuery({ queryKey: ['tasks', 'dashboard'], queryFn: () => taskApi.list(1, 100) })
const runsQuery = useQuery({ queryKey: ['instances', 'dashboard'], queryFn: () => taskApi.instances(1, 8) })
const tasks = computed(() => tasksQuery.data.value?.items || [])
const runs = computed(() => runsQuery.data.value?.items || [])
const stats = computed(() => [
  { label: '任务总数', value: tasksQuery.data.value?.total ?? '--', caption: `${tasks.value.filter((task) => task.status === 'ENABLED').length} 个运行中`, icon: ListTodo, tone: 'blue' },
  { label: '今日成功', value: runs.value.filter((run) => run.status === 'SUCCESS').length || '--', caption: '基于最近运行记录', icon: CheckCircle2, tone: 'green' },
  { label: '执行中', value: runs.value.filter((run) => run.status === 'RUNNING').length || '--', caption: '正在处理的实例', icon: Clock3, tone: 'amber' },
  { label: '异常运行', value: runs.value.filter((run) => ['FAILED', 'TIMEOUT'].includes(run.status)).length || '--', caption: '需要关注的实例', icon: TriangleAlert, tone: 'red' },
])
</script>

<template><div class="page-stack"><div class="page-heading"><div><div class="eyebrow">OPERATIONS OVERVIEW</div><h1>总览</h1><p>掌握自动化系统的运行节奏，从今天的关键状态开始。</p></div><div class="heading-actions"><button class="button primary" @click="router.push('/tasks?create=1')"><Plus :size="16" /> 创建任务</button></div></div><div class="stat-grid"><div v-for="stat in stats" :key="stat.label" class="stat-card"><div class="stat-card-top"><span>{{ stat.label }}</span><component :is="stat.icon" :size="18" :class="`tone-${stat.tone}`" /></div><strong>{{ stat.value }}</strong><small>{{ stat.caption }}</small></div></div><div class="dashboard-grid"><section class="content-panel"><div class="panel-heading"><div><h2>最近运行</h2><p>最近 8 条任务实例</p></div><button class="text-button" @click="router.push('/runs')">查看全部 <ArrowUpRight :size="15" /></button></div><div v-if="runsQuery.isLoading.value" class="loading-state">正在读取运行记录...</div><div v-else-if="!runs.length" class="empty-state"><Radio :size="22" /><strong>还没有运行记录</strong><span>手动运行一个任务后，执行轨迹会显示在这里。</span></div><div v-else class="run-list"><div v-for="run in runs" :key="run.id" class="run-row" @click="router.push(`/runs?instance=${run.id}`)"><span class="status-badge" :class="`status-${run.status.toLowerCase()}`"><i />{{ run.status }}</span><div class="run-main"><strong>任务实例 #{{ run.id }}</strong><span>{{ run.task_type }} · {{ formatRelative(run.created_at) }}</span></div><ArrowUpRight :size="15" /></div></div></section><section class="content-panel signal-panel"><div class="panel-heading"><div><h2>系统信号</h2><p>当前服务状态</p></div><span class="live-label"><i /> LIVE</span></div><div class="signal-item"><div class="signal-icon green"><CheckCircle2 :size="18" /></div><div><strong>API Server</strong><span>服务响应正常</span></div><em>正常</em></div><div class="signal-item"><div class="signal-icon blue"><Clock3 :size="18" /></div><div><strong>Scheduler</strong><span>持续扫描到期任务</span></div><em>运行中</em></div><div class="signal-item"><div class="signal-icon amber"><Radio :size="18" /></div><div><strong>Worker 集群</strong><span>连接状态将在后续版本接入</span></div><em>待接入</em></div></section></div></div></template>
