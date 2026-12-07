<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { ElMessage, ElMessageBox } from 'element-plus'
import { ArrowLeft, GitBranch, GitFork, Link2, Play, Plus, Save, Trash2, Upload, X } from 'lucide-vue-next'
import { taskApi } from '@/api/tasks'
import { workflowApi } from '@/api/workflows'
import type { TaskDefinition, WorkflowBranchConfig, WorkflowBranchRule, WorkflowDefinition, WorkflowDraftEdge, WorkflowDraftNode, WorkflowNodeType, WorkflowVersion, WorkflowVersionGraph } from '@/types/api'
import { formatDate } from '@/utils/format'
import TaskTypeIcon from '@/components/TaskTypeIcon.vue'

interface VisualNode extends WorkflowDraftNode { node_type: WorkflowNodeType; x: number; y: number }
interface StoredGraph { nodes: VisualNode[]; edges: WorkflowDraftEdge[] }
interface BranchRuleForm { port: string; path: string; operator: WorkflowBranchRule['condition']['operator']; value: string }
interface OutputPathOption { value: string; label: string; type?: string }
const VERSION_STORAGE_KEY = 'flowcron_workflow_versions'
const GRAPH_STORAGE_KEY = 'flowcron_workflow_graphs'
const NODE_WIDTH = 180
const NODE_HEIGHT = 70
function readStorage<T>(key: string, fallback: T): T { try { return JSON.parse(localStorage.getItem(key) || '') as T } catch { return fallback } }
const versionMap = reactive<Record<string, WorkflowVersion[]>>(readStorage(VERSION_STORAGE_KEY, {}))
const graphMap = reactive<Record<string, StoredGraph>>(readStorage(GRAPH_STORAGE_KEY, {}))
function persistVersions() { localStorage.setItem(VERSION_STORAGE_KEY, JSON.stringify(versionMap)) }
function persistGraphs() { localStorage.setItem(GRAPH_STORAGE_KEY, JSON.stringify(graphMap)) }

const client = useQueryClient()
const page = ref(1); const pageSize = ref(10)
const showCreate = ref(false); const showBranchCreate = ref(false); const creating = ref(false); const creatingVersion = ref(false); const saving = ref(false); const publishing = ref(false); const running = ref(false); const loadingVersions = ref(false); const graphLoading = ref(false)
const selectedWorkflow = ref<WorkflowDefinition | null>(null); const selectedVersion = ref<WorkflowVersion | null>(null)
const visualNodes = ref<VisualNode[]>([]); const draftEdges = ref<WorkflowDraftEdge[]>([])
const connectingFrom = ref<string | null>(null); const connectingPort = ref(''); const connectionPoint = reactive({ x: 0, y: 0 })
const movingNode = ref<string | null>(null); const moveOffset = reactive({ x: 0, y: 0 })
const draggedTaskId = ref<number | null>(null)
const createForm = reactive({ name: '', description: '' })
const branchForm = reactive({ name: '条件分支', sourceNodeKey: '', elsePort: 'ELSE', rules: [{ port: 'TRUE', path: '', operator: '>=' as BranchRuleForm['operator'], value: '' }] as BranchRuleForm[] })
let versionsRequestId = 0
let graphRequestId = 0

const workflowsQuery = useQuery({ queryKey: computed(() => ['workflows', page.value, pageSize.value]), queryFn: () => workflowApi.list(page.value, pageSize.value) })
const tasksQuery = useQuery({ queryKey: ['tasks', 'workflow-picker'], queryFn: () => taskApi.list(1, 100) })
const tasks = computed(() => tasksQuery.data.value?.items || [])
const versions = computed(() => selectedWorkflow.value ? (versionMap[String(selectedWorkflow.value.id)] || []) : [])
const canEdit = computed(() => selectedVersion.value?.status === 'DRAFT')
const branchSourceNodes = computed(() => visualNodes.value.filter((node) => node.node_type === 'TASK'))

function parseNodePayload(node: VisualNode) {
  if (typeof node.payload_snapshot !== 'string') return node.payload_snapshot
  try { return JSON.parse(node.payload_snapshot) } catch { return null }
}
function parseJSONValue(value: unknown): unknown {
  if (typeof value !== 'string') return value
  try { return JSON.parse(value) } catch { return value }
}
function schemaTypeLabel(value: unknown): string | undefined {
  if (!value || typeof value !== 'object') return undefined
  const type = (value as Record<string, unknown>).type
  if (typeof type === 'string') return type
  if (Array.isArray(type)) return type.join(' | ')
  return undefined
}
function schemaOutputPaths(value: unknown, prefix: string, result: OutputPathOption[]) {
  const parsed = parseJSONValue(value)
  if (!parsed || typeof parsed !== 'object') return
  const record = parsed as Record<string, unknown>
  if (record.properties && typeof record.properties === 'object') {
    for (const [key, property] of Object.entries(record.properties as Record<string, unknown>)) {
      const path = `${prefix}.${key}`
      result.push({ value: path, label: path, type: schemaTypeLabel(property) })
      schemaOutputPaths(property, path, result)
    }
    return
  }
  // A leaf JSON Schema descriptor (for example { type: 'string' }) has no
  // child output fields. Plain object maps are still accepted for convenience.
  if ('type' in record || 'items' in record || '$ref' in record) return
  for (const [key, property] of Object.entries(record)) {
    const path = `${prefix}.${key}`
    result.push({ value: path, label: path, type: schemaTypeLabel(property) })
    schemaOutputPaths(property, path, result)
  }
}
function normalizeOutputPath(nodeKey: string, value: string) {
  const path = value.trim().replace(/^\$\.?/, '')
  if (!path) return ''
  if (path === `${nodeKey}.output` || path.startsWith(`${nodeKey}.output.`)) return path
  if (path === 'output' || path.startsWith('output.')) return `${nodeKey}.${path}`
  return `${nodeKey}.output.${path}`
}
function outputPathsForNode(node: VisualNode): OutputPathOption[] {
  const paths: OutputPathOption[] = [{ value: `${node.node_key}.output`, label: `${node.node_key}.output`, type: 'object' }]
  const payload = parseNodePayload(node) as Record<string, unknown> | null
  if (node.task_type_snapshot === 'BUILTIN' && payload?.action === 'echo') paths.push({ value: `${node.node_key}.output.message`, label: `${node.node_key}.output.message`, type: 'string' })
  if (node.task_type_snapshot === 'BUILTIN' && payload?.action === 'sleep') paths.push({ value: `${node.node_key}.output.slept_seconds`, label: `${node.node_key}.output.slept_seconds`, type: 'number' })
  const config = node.config && typeof node.config === 'object' ? node.config as Record<string, unknown> : null
  const schema = parseJSONValue(node.output_schema ?? node.outputSchema ?? config?.output_schema ?? config?.outputSchema ?? payload?.output_schema ?? payload?.outputSchema)
  schemaOutputPaths(schema, `${node.node_key}.output`, paths)
  const fields = node.output_fields ?? node.outputFields ?? (config?.output_fields as string[] | undefined) ?? (config?.outputFields as string[] | undefined) ?? (payload?.output_fields as string[] | undefined) ?? (payload?.outputFields as string[] | undefined)
  if (Array.isArray(fields)) {
    for (const field of fields) if (typeof field === 'string') {
      const path = normalizeOutputPath(node.node_key, field)
      if (path) paths.push({ value: path, label: path })
    }
  }
  const unique = [...new Map(paths.map((option) => [option.value, option])).values()]
  return unique.map((option) => ({
    ...option,
    label: `${node.name} · ${option.value === `${node.node_key}.output` ? '完整 output' : option.value.slice(`${node.node_key}.`.length)}${option.type ? ` (${option.type})` : ''}`,
  }))
}
const branchOutputOptions = computed<OutputPathOption[]>(() => {
  const source = branchSourceNodes.value.find((node) => node.node_key === branchForm.sourceNodeKey)
  return source ? outputPathsForNode(source) : []
})
function changeBranchSource(nodeKey: string) {
  const source = branchSourceNodes.value.find((node) => node.node_key === nodeKey)
  const options = source ? outputPathsForNode(source) : []
  for (const rule of branchForm.rules) rule.path = options[0]?.value || ''
}

function resetCreate() { Object.assign(createForm, { name: '', description: '' }) }
function resetEditor() { versionsRequestId += 1; graphRequestId += 1; selectedWorkflow.value = null; selectedVersion.value = null; visualNodes.value = []; draftEdges.value = []; connectingFrom.value = null; movingNode.value = null }
function storeVersion(version: WorkflowVersion) {
  const key = String(version.workflow_definition_id); if (!versionMap[key]) versionMap[key] = []
  const index = versionMap[key].findIndex((item) => item.id === version.id)
  if (index >= 0) versionMap[key][index] = version; else versionMap[key].push(version)
  versionMap[key].sort((a, b) => b.version_no - a.version_no); persistVersions()
}
function loadCachedGraph(version: WorkflowVersion | null) {
  const graph = version ? graphMap[String(version.id)] : undefined
  visualNodes.value = graph?.nodes?.map((node) => ({ ...node })) || []
  draftEdges.value = graph?.edges?.map((edge) => ({ ...edge })) || []
  connectingFrom.value = null
}
function layoutPosition(index: number) {
  const column = index % 3
  const row = Math.floor(index / 3)
  return { x: 45 + column * 245, y: 45 + row * 125 }
}
function applyGraph(version: WorkflowVersion, graph: Pick<WorkflowVersionGraph, 'nodes' | 'edges'>) {
  const cached = graphMap[String(version.id)]
  const cachedPositions = new Map((cached?.nodes || []).map((node) => [node.node_key, { x: node.x, y: node.y }]))
  visualNodes.value = graph.nodes.map((node, index) => {
    const position = cachedPositions.get(node.node_key) || layoutPosition(index)
    return { ...node, node_type: node.node_type || 'TASK', x: position.x, y: position.y }
  })
  draftEdges.value = graph.edges.map((edge) => ({ ...edge }))
  graphMap[String(version.id)] = { nodes: visualNodes.value.map((node) => ({ ...node })), edges: draftEdges.value.map((edge) => ({ ...edge })) }
  persistGraphs()
  connectingFrom.value = null
}
async function loadGraphFromServer(version: WorkflowVersion) {
  const requestId = ++graphRequestId
  graphLoading.value = true
  try {
    const graph = await workflowApi.getVersionGraph(version.workflow_definition_id, version.id)
    if (requestId !== graphRequestId || selectedVersion.value?.id !== version.id) return
    const serverVersion = graph.version || version
    selectedVersion.value = serverVersion
    storeVersion(serverVersion)
    applyGraph(serverVersion, graph)
  } catch (error) {
    if (requestId !== graphRequestId) return
    loadCachedGraph(version)
    ElMessage.warning(error instanceof Error ? `${error.message}，已显示本地缓存` : '版本图读取失败，已显示本地缓存')
  } finally {
    if (requestId === graphRequestId) graphLoading.value = false
  }
}
async function loadVersionsFromServer(workflow: WorkflowDefinition, preferredVersionId?: number) {
  const requestId = ++versionsRequestId
  loadingVersions.value = true
  try {
    const result = await workflowApi.listVersions(workflow.id)
    if (requestId !== versionsRequestId || selectedWorkflow.value?.id !== workflow.id) return
    versionMap[String(workflow.id)] = result.items || []
    persistVersions()
    const nextVersion = (preferredVersionId ? result.items.find((version) => version.id === preferredVersionId) : undefined) || result.items[0]
    if (nextVersion) {
      selectedVersion.value = nextVersion
      await loadGraphFromServer(nextVersion)
    } else {
      selectedVersion.value = null
      visualNodes.value = []
      draftEdges.value = []
    }
  } catch (error) {
    if (requestId !== versionsRequestId) return
    const cachedVersions = versionMap[String(workflow.id)] || []
    if (cachedVersions.length) {
      const nextVersion = (preferredVersionId ? cachedVersions.find((version) => version.id === preferredVersionId) : undefined) || cachedVersions[0]
      selectedVersion.value = nextVersion
      loadCachedGraph(nextVersion)
      ElMessage.warning(error instanceof Error ? `${error.message}，已显示本地版本缓存` : '版本列表读取失败，已显示本地版本缓存')
    } else {
      selectedVersion.value = null
      visualNodes.value = []
      draftEdges.value = []
      ElMessage.error(error instanceof Error ? error.message : '版本列表读取失败')
    }
  } finally {
    if (requestId === versionsRequestId) loadingVersions.value = false
  }
}
function selectVersion(version: WorkflowVersion) { selectedVersion.value = version; visualNodes.value = []; draftEdges.value = []; void loadGraphFromServer(version) }
async function createVersionFor(workflow: WorkflowDefinition, open = true) {
  try {
    creatingVersion.value = true; const version = await workflowApi.createVersion(workflow.id); storeVersion(version)
    if (open || selectedWorkflow.value?.id === workflow.id) { selectedWorkflow.value = workflow; await loadVersionsFromServer(workflow, version.id) }
    ElMessage.success(`已创建 DRAFT v${version.version_no}`); return version
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '创建版本失败'); return null } finally { creatingVersion.value = false }
}
async function createWorkflow() {
  try {
    if (!createForm.name.trim()) throw new Error('工作流名称不能为空')
    creating.value = true; const workflow = await workflowApi.create({ name: createForm.name.trim(), description: createForm.description.trim() })
    showCreate.value = false; resetCreate(); client.invalidateQueries({ queryKey: ['workflows'] }); await createVersionFor(workflow)
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '创建失败') } finally { creating.value = false }
}
function openEditor(workflow: WorkflowDefinition) {
  selectedWorkflow.value = workflow
  selectedVersion.value = null
  visualNodes.value = []
  draftEdges.value = []
  void loadVersionsFromServer(workflow)
}
async function removeWorkflow(workflow: WorkflowDefinition) {
  try {
    await ElMessageBox.confirm(`删除“${workflow.name}”？工作流及其版本会被隐藏，历史运行记录会保留。`, '确认删除工作流', { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' })
    await workflowApi.remove(workflow.id)
    delete versionMap[String(workflow.id)]
    persistVersions()
    client.invalidateQueries({ queryKey: ['workflows'] })
    if (selectedWorkflow.value?.id === workflow.id) resetEditor()
    ElMessage.success('工作流已删除')
  } catch (error) {
    if (error !== 'cancel' && error !== 'close') ElMessage.error(error instanceof Error ? error.message : '删除工作流失败')
  }
}
async function removeVersion(version: WorkflowVersion) {
  const workflow = selectedWorkflow.value
  if (!workflow) return
  try {
    await ElMessageBox.confirm(`删除 v${version.version_no}？版本及其画布会被隐藏，历史运行记录会保留。`, '确认删除版本', { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' })
    await workflowApi.removeVersion(workflow.id, version.id)
    delete graphMap[String(version.id)]
    persistGraphs()
    await loadVersionsFromServer(workflow)
    ElMessage.success('工作流版本已删除')
  } catch (error) {
    if (error !== 'cancel' && error !== 'close') ElMessage.error(error instanceof Error ? error.message : '删除版本失败')
  }
}
function parsePayload(task: TaskDefinition) {
  if (typeof task.payload !== 'string') return task.payload
  try { return JSON.parse(task.payload) } catch { throw new Error('任务 Payload 不是合法 JSON') }
}
function resetBranchForm() {
  branchForm.name = '条件分支'
  branchForm.sourceNodeKey = branchSourceNodes.value[0]?.node_key || ''
  branchForm.elsePort = 'ELSE'
  const firstPath = branchOutputOptions.value[0]?.value || ''
  branchForm.rules = [{ port: 'TRUE', path: firstPath, operator: '>=', value: '' }]
}
function createNodeKey(prefix: string) {
  const normalizedPrefix = prefix.replace(/[^a-zA-Z0-9_]/g, '_').toLowerCase()
  const existingKeys = new Set(visualNodes.value.map((node) => node.node_key))
  let nodeKey = `${normalizedPrefix}_${crypto.randomUUID().replace(/-/g, '').slice(0, 8)}`
  while (existingKeys.has(nodeKey)) nodeKey = `${normalizedPrefix}_${crypto.randomUUID().replace(/-/g, '').slice(0, 8)}`
  return nodeKey
}
async function openBranchCreate() {
  if (!canEdit.value) {
    ElMessage.warning('只有 DRAFT 版本可以编辑')
    return
  }
  const saved = await saveDraft({ silent: true })
  if (saved) showBranchCreate.value = true
}
function addBranchRule() {
  const next = branchForm.rules.length + 1
  branchForm.rules.push({ port: `CASE_${next}`, path: branchOutputOptions.value[0]?.value || '', operator: '==', value: '' })
}
function removeBranchRule(index: number) { if (branchForm.rules.length > 1) branchForm.rules.splice(index, 1) }
function createBranchNode() {
  if (!canEdit.value) { ElMessage.warning('只有 DRAFT 版本可以编辑'); return }
  try {
    const ports = new Set<string>()
    const rules = branchForm.rules.map((rule, index) => {
      const port = rule.port.trim().toUpperCase()
      const path = rule.path.trim().replace(/^\$\.?/, '')
      if (!port || !path || rule.value === '') throw new Error(`请补全第 ${index + 1} 条分支规则`)
      if (!/^[A-Za-z0-9_-]+\.output(?:\.[A-Za-z0-9_-]+)*$/.test(path)) throw new Error(`第 ${index + 1} 条变量路径格式不正确，应为 node_key.output.xxx`)
      if (port === branchForm.elsePort.trim().toUpperCase() || ports.has(port)) throw new Error('出口标识必须唯一，且不能与 ELSE 出口相同')
      ports.add(port)
      let value: unknown
      try { value = JSON.parse(rule.value) } catch { value = rule.value }
      return { port, condition: { path, operator: rule.operator, value } }
    })
    const elsePort = branchForm.elsePort.trim().toUpperCase()
    if (!elsePort || ports.has(elsePort)) throw new Error('ELSE 出口标识必须唯一')
    const nodeKey = createNodeKey('branch')
    const position = layoutPosition(visualNodes.value.length)
    const config: WorkflowBranchConfig = { rules, else_port: elsePort }
    visualNodes.value.push({ node_key: nodeKey, name: branchForm.name.trim() || '条件分支', node_type: 'BRANCH', config, ...position })
    showBranchCreate.value = false
    resetBranchForm()
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '分支配置无效') }
}
function nodePorts(node: VisualNode) {
  if (node.node_type !== 'BRANCH') return []
  const config = node.config as WorkflowBranchConfig | undefined
  return [...(config?.rules || []).map((rule) => rule.port), ...(config?.else_port ? [config.else_port] : [])]
}
function addNodeFromTask(taskId: number, x = 80, y = 80) {
  if (!canEdit.value) { ElMessage.warning('只有 DRAFT 版本可以编辑'); return }
  const task = tasks.value.find((item) => item.id === taskId); if (!task) return
  const nodeKey = createNodeKey(`task_${task.id}`)
  try { visualNodes.value.push({ node_key: nodeKey, name: task.name, node_type: 'TASK', task_definition_id: task.id, task_type_snapshot: task.task_type, payload_snapshot: parsePayload(task), output_schema: task.output_schema, timeout_seconds: task.timeout_seconds, max_retry: task.max_retry, retry_interval_seconds: task.retry_interval_seconds, x, y }) } catch (error) { ElMessage.error(error instanceof Error ? error.message : '节点添加失败') }
}
function paletteDragStart(task: TaskDefinition, event: DragEvent) { draggedTaskId.value = task.id; event.dataTransfer?.setData('text/plain', String(task.id)); if (event.dataTransfer) event.dataTransfer.effectAllowed = 'copy' }
function canvasDragOver(event: DragEvent) { event.preventDefault(); if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy' }
function canvasDrop(event: DragEvent) { event.preventDefault(); if (!draggedTaskId.value) return; const rect = (event.currentTarget as HTMLElement).getBoundingClientRect(); addNodeFromTask(draggedTaskId.value, Math.max(20, event.clientX - rect.left - 88), Math.max(20, event.clientY - rect.top - 35)); draggedTaskId.value = null }
function beginMove(node: VisualNode, event: PointerEvent) {
  if (!canEdit.value || connectingFrom.value) return
  const canvas = (event.currentTarget as HTMLElement).closest('.workflow-canvas') as HTMLElement; const rect = canvas.getBoundingClientRect()
  movingNode.value = node.node_key; moveOffset.x = event.clientX - rect.left - node.x; moveOffset.y = event.clientY - rect.top - node.y; canvas.setPointerCapture?.(event.pointerId)
}
function moveNode(event: PointerEvent) {
  if (!movingNode.value) return
  const canvas = event.currentTarget as HTMLElement; const rect = canvas.getBoundingClientRect(); const node = visualNodes.value.find((item) => item.node_key === movingNode.value); if (!node) return
  node.x = Math.max(12, Math.min(Math.max(12, rect.width - NODE_WIDTH - 12), event.clientX - rect.left - moveOffset.x)); node.y = Math.max(12, Math.min(Math.max(12, rect.height - NODE_HEIGHT - 12), event.clientY - rect.top - moveOffset.y))
}
function endMove() { movingNode.value = null }
function beginConnection(nodeKey: string, port: string, event: PointerEvent) { if (!canEdit.value) return; event.stopPropagation(); const canvas = (event.currentTarget as HTMLElement).closest('.workflow-canvas') as HTMLElement; const rect = canvas.getBoundingClientRect(); connectingFrom.value = nodeKey; connectingPort.value = port; connectionPoint.x = event.clientX - rect.left; connectionPoint.y = event.clientY - rect.top }
function moveConnection(event: PointerEvent) { if (!connectingFrom.value) return; const rect = (event.currentTarget as HTMLElement).getBoundingClientRect(); connectionPoint.x = event.clientX - rect.left; connectionPoint.y = event.clientY - rect.top }
function handleCanvasPointerMove(event: PointerEvent) { moveNode(event); moveConnection(event) }
function finishConnection(nodeKey: string, event: PointerEvent) { if (!connectingFrom.value || connectingFrom.value === nodeKey) return; event.stopPropagation(); const edge = { from_node_key: connectingFrom.value, to_node_key: nodeKey, ...(connectingPort.value ? { from_port: connectingPort.value } : {}) }; if (!draftEdges.value.some((item) => item.from_node_key === edge.from_node_key && item.to_node_key === edge.to_node_key && (item.from_port || '') === (edge.from_port || ''))) draftEdges.value.push(edge); connectingFrom.value = null; connectingPort.value = '' }
function endCanvasInteraction() { movingNode.value = null; connectingFrom.value = null; connectingPort.value = '' }

function findNode(nodeKey: string) { return visualNodes.value.find((node) => node.node_key === nodeKey) }
function pathBetween(from: VisualNode, toX: number, toY: number, fromPort = '') {
  const fromCenterX = from.x + NODE_WIDTH / 2
  const fromCenterY = from.y + NODE_HEIGHT / 2
  if (from.node_type === 'BRANCH' && fromPort) {
    const ports = nodePorts(from)
    const portIndex = Math.max(0, ports.indexOf(fromPort))
    const startX = from.x + NODE_WIDTH
    const portOffsets = [0.22, 0.40, 0.58, 0.76]
    const startY = from.y + NODE_HEIGHT * (portOffsets[portIndex] ?? 0.85)
    const curve = Math.max(42, Math.abs(toX - startX) * 0.42)
    return `M ${startX} ${startY} C ${startX + curve} ${startY}, ${toX - curve} ${toY}, ${toX} ${toY}`
  }
  const dx = toX - fromCenterX
  const dy = toY - fromCenterY
  if (Math.abs(dx) >= Math.abs(dy)) {
    const direction = dx >= 0 ? 1 : -1
    const startX = direction > 0 ? from.x + NODE_WIDTH : from.x
    const startY = fromCenterY
    const curve = Math.max(42, Math.abs(dx) * 0.42)
    const control1X = startX + direction * curve
    const control2X = toX - direction * curve
    return `M ${startX} ${startY} C ${control1X} ${startY}, ${control2X} ${toY}, ${toX} ${toY}`
  }
  const direction = dy >= 0 ? 1 : -1
  const startX = fromCenterX
  const startY = direction > 0 ? from.y + NODE_HEIGHT : from.y
  const curve = Math.max(42, Math.abs(dy) * 0.42)
  const control1Y = startY + direction * curve
  const control2Y = toY - direction * curve
  return `M ${startX} ${startY} C ${startX} ${control1Y}, ${toX} ${control2Y}, ${toX} ${toY}`
}
function edgePath(edge: WorkflowDraftEdge) {
  const from = findNode(edge.from_node_key)
  const to = findNode(edge.to_node_key)
  if (!from || !to) return ''
  const toX = to.x + NODE_WIDTH / 2
  const toY = to.y + NODE_HEIGHT / 2
  const dx = toX - (from.x + NODE_WIDTH / 2)
  const dy = toY - (from.y + NODE_HEIGHT / 2)
  if (Math.abs(dx) >= Math.abs(dy)) {
  return pathBetween(from, dx >= 0 ? to.x : to.x + NODE_WIDTH, toY, edge.from_port || '')
  }
  return pathBetween(from, toX, dy >= 0 ? to.y : to.y + NODE_HEIGHT)
}
function connectionPreviewPath() {
  const from = connectingFrom.value ? findNode(connectingFrom.value) : undefined
  return from ? pathBetween(from, connectionPoint.x, connectionPoint.y, connectingPort.value) : ''
}
function removeNode(nodeKey: string) { visualNodes.value = visualNodes.value.filter((node) => node.node_key !== nodeKey); draftEdges.value = draftEdges.value.filter((edge) => edge.from_node_key !== nodeKey && edge.to_node_key !== nodeKey) }
function removeEdge(index: number) { draftEdges.value.splice(index, 1) }
async function saveDraft(options: { silent?: boolean } = {}) {
  if (!selectedWorkflow.value || !selectedVersion.value) return false
  const workflow = selectedWorkflow.value
  const version = selectedVersion.value
  try {
    saving.value = true
    const nodes = visualNodes.value.map(({ x: _x, y: _y, id: _id, workflow_version_id: _versionId, created_at: _createdAt, updated_at: _updatedAt, ...node }) => node)
    const edges = draftEdges.value.map(({ id: _id, workflow_version_id: _versionId, created_at: _createdAt, ...edge }) => edge)
    await workflowApi.saveDraft(workflow.id, version.id, { nodes, edges })
    graphMap[String(version.id)] = { nodes: visualNodes.value.map((node) => ({ ...node })), edges: draftEdges.value.map((edge) => ({ ...edge })) }
    persistGraphs()
    await loadGraphFromServer(version)
    if (!options.silent) ElMessage.success('草稿已保存')
    return true
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '保存失败')
    return false
  } finally { saving.value = false }
}
async function publish() { if (!selectedWorkflow.value || !selectedVersion.value) return; const workflow = selectedWorkflow.value; const version = selectedVersion.value; try { publishing.value = true; await workflowApi.publish(workflow.id, version.id); await loadVersionsFromServer(workflow, version.id); ElMessage.success('版本已发布') } catch (error) { ElMessage.error(error instanceof Error ? error.message : '发布失败') } finally { publishing.value = false } }
async function run() { if (!selectedWorkflow.value || !selectedVersion.value) return; try { running.value = true; await workflowApi.run(selectedWorkflow.value.id, selectedVersion.value.id); ElMessage.success('工作流已启动') } catch (error) { ElMessage.error(error instanceof Error ? error.message : '启动失败') } finally { running.value = false } }
async function confirmPublish() { await ElMessageBox.confirm('发布后该版本将变为只读，确认发布？', '确认发布', { type: 'warning', confirmButtonText: '发布', cancelButtonText: '取消' }); await publish() }
</script>

<template>
  <div class="page-stack workflow-page">
    <template v-if="!selectedWorkflow">
      <div class="page-heading"><div><div class="eyebrow">DAG ORCHESTRATION</div><h1>工作流</h1><p>创建工作流、管理版本，并在画布中编排任务依赖。</p></div><button class="button primary" @click="showCreate = true"><Plus :size="16" /> 新建工作流</button></div>
      <section class="content-panel table-panel"><div class="table-header"><div><h2>我的工作流</h2><span>{{ workflowsQuery.data.value?.total ?? 0 }} 个定义</span></div><button class="icon-button" title="刷新" @click="workflowsQuery.refetch()"><GitBranch :size="16" /></button></div><el-table v-loading="workflowsQuery.isLoading.value" :data="workflowsQuery.data.value?.items || []" row-class-name="task-table-row" @row-click="openEditor"><el-table-column label="工作流" min-width="280"><template #default="{ row }"><div class="task-cell"><span class="task-type-icon builtin"><GitBranch :size="16" /></span><div><strong>{{ row.name }}</strong><small>{{ row.description || '暂无描述' }}</small></div></div></template></el-table-column><el-table-column label="状态" width="130"><template #default="{ row }"><span class="status-badge" :class="row.status === 'ACTIVE' ? 'status-success' : 'status-muted'"><i />{{ row.status === 'ACTIVE' ? '可用' : '已归档' }}</span></template></el-table-column><el-table-column label="创建时间" width="180"><template #default="{ row }"><span class="muted-text">{{ formatDate(row.created_at) }}</span></template></el-table-column><el-table-column label="操作" width="190" align="right"><template #default="{ row }"><button class="text-button" @click.stop="openEditor(row)">打开工作台</button><button class="text-button danger" @click.stop="removeWorkflow(row)">删除</button></template></el-table-column><template #empty><div class="table-empty"><span>还没有工作流</span><button class="text-button" @click="showCreate = true">创建第一个工作流</button></div></template></el-table><div class="pagination-wrap"><span>共 {{ workflowsQuery.data.value?.total ?? 0 }} 条</span><el-pagination v-model:current-page="page" v-model:page-size="pageSize" layout="prev, pager, next" :total="workflowsQuery.data.value?.total || 0" /></div></section>
    </template>
    <template v-else>
      <div class="workflow-toolbar"><button class="text-button" @click="resetEditor"><ArrowLeft :size="15" /> 返回工作流</button><div class="workflow-title"><div class="eyebrow">WORKFLOW EDITOR</div><h1>{{ selectedWorkflow.name }}</h1><p>{{ selectedWorkflow.description || '暂无描述' }}</p></div><div class="workflow-toolbar-actions"><button class="button ghost" :disabled="creatingVersion" @click="createVersionFor(selectedWorkflow, false)"><Plus :size="15" /> {{ creatingVersion ? '创建中...' : '新建版本' }}</button></div></div>
      <section class="content-panel editor-shell"><aside class="version-sidebar"><div class="sidebar-heading"><div><span class="eyebrow">VERSIONS</span><h2>版本</h2></div><button class="icon-button" :disabled="creatingVersion || loadingVersions" title="新建版本" @click="createVersionFor(selectedWorkflow, false)"><Plus :size="16" /></button></div><div v-if="loadingVersions" class="workflow-placeholder">正在读取版本...</div><template v-else><button v-for="version in versions" :key="version.id" class="version-card" :class="{ selected: selectedVersion?.id === version.id }" @click="selectVersion(version)"><span>v{{ version.version_no }}</span><small :class="version.status.toLowerCase()">{{ version.status }}</small><em>{{ formatDate(version.created_at) }}</em></button><div v-if="!versions.length" class="workflow-placeholder">暂无版本</div></template></aside><main v-if="selectedVersion" class="editor-main"><div class="editor-main-head"><div><strong>v{{ selectedVersion.version_no }}</strong><span class="status-badge" :class="selectedVersion.status === 'DRAFT' ? 'status-pending' : 'status-success'"><i />{{ selectedVersion.status }}</span></div><div class="editor-actions"><button v-if="canEdit" class="button ghost" :disabled="saving || publishing" @click="saveDraft"><Save :size="15" />{{ saving ? '保存中...' : '保存草稿' }}</button><button v-if="canEdit" class="button ghost" :disabled="saving || publishing" @click="confirmPublish"><Upload :size="15" />{{ publishing ? '发布中...' : '发布版本' }}</button><button v-if="selectedVersion.status === 'PUBLISHED'" class="button primary" :disabled="running" @click="run"><Play :size="15" />{{ running ? '启动中...' : '运行版本' }}</button><button class="button ghost danger" :disabled="saving || publishing" @click="removeVersion(selectedVersion!)"><Trash2 :size="15" />删除版本</button></div></div><div class="editor-help"><span><strong>拖入</strong>左侧任务到画布添加节点</span><span><strong>移动</strong>节点调整布局</span><span><strong>连线</strong>按住节点出口拖到下一个节点</span></div><div class="workflow-workspace"><aside class="task-palette"><div class="palette-heading"><div><h3>任务库</h3><p>拖拽到画布，Agent 也可作为任务节点</p></div><span>{{ tasks.length }}</span></div><div v-for="task in tasks" :key="task.id" class="palette-task" draggable="true" @dragstart="paletteDragStart(task, $event)"><TaskTypeIcon :type="task.task_type" /><div><strong>{{ task.name }}</strong><small>#{{ task.id }} · {{ task.task_type }}</small></div></div><div v-if="!tasks.length" class="workflow-placeholder">暂无可用任务</div><button v-if="canEdit" class="palette-branch" @click="openBranchCreate"><GitFork :size="15" /><span><strong>条件分支</strong><small>按任务输出选择路径</small></span></button></aside><div class="workflow-canvas" @dragover="canvasDragOver" @drop="canvasDrop" @pointermove="handleCanvasPointerMove" @pointerup="endCanvasInteraction" @pointercancel="endCanvasInteraction"><div v-if="graphLoading" class="canvas-loading">正在读取版本图...</div><div v-else-if="!visualNodes.length" class="canvas-empty"><GitBranch :size="25" /><strong>添加任务或条件分支</strong><span>从左侧拖入任务，或选择条件分支</span></div><svg class="edge-layer"><defs><marker id="flow-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M 0 0 L 10 5 L 0 10 z" /></marker></defs><path v-for="(edge, index) in draftEdges" :key="`${edge.from_node_key}-${edge.to_node_key}-${edge.from_port || ''}-${index}`" :d="edgePath(edge)" marker-end="url(#flow-arrow)" /><path v-if="connectingFrom" class="connection-preview" :d="connectionPreviewPath()" /></svg><div v-for="node in visualNodes" :key="node.node_key" class="canvas-node" :class="[{ connecting: connectingFrom === node.node_key }, node.node_type === 'BRANCH' ? 'branch-node' : 'task-node']" :style="{ left: `${node.x}px`, top: `${node.y}px` }" @pointerup.stop="finishConnection(node.node_key, $event)"><button v-for="port in (node.node_type === 'BRANCH' ? nodePorts(node) : [''])" :key="port || 'default'" class="node-link-port" :class="{ 'branch-link-port': node.node_type === 'BRANCH' }" :title="node.node_type === 'BRANCH' ? `连接 ${port} 出口` : '拖动创建依赖'" @pointerdown="beginConnection(node.node_key, port, $event)"><span v-if="node.node_type === 'BRANCH'">{{ port }}</span></button><div class="node-drag-area" @pointerdown="beginMove(node, $event)"><span v-if="node.node_type === 'BRANCH'" class="task-type-icon branch"><GitFork :size="15" /></span><TaskTypeIcon v-else :type="node.task_type_snapshot" /><div><strong>{{ node.name }}</strong><small>{{ node.node_key }}</small></div></div><button v-if="canEdit" class="node-remove" title="删除节点" @click="removeNode(node.node_key)"><X :size="13" /></button></div></div></div><div v-if="draftEdges.length" class="edge-summary"><span v-for="(edge, index) in draftEdges" :key="`${edge.from_node_key}-${edge.to_node_key}-${edge.from_port || ''}-summary`"><Link2 :size="12" />{{ edge.from_node_key }}<template v-if="edge.from_port"> · {{ edge.from_port }}</template> → {{ edge.to_node_key }}<button v-if="canEdit" title="删除依赖" @click="removeEdge(index)"><Trash2 :size="12" /></button></span></div></main><main v-else class="editor-empty"><GitBranch :size="30" /><strong>还没有可编辑版本</strong><span>点击左侧加号创建 DRAFT 版本。</span></main></section>
    </template>
    <el-dialog v-model="showCreate" title="新建工作流" width="460px" @closed="resetCreate"><el-form label-position="top"><el-form-item label="名称"><el-input v-model="createForm.name" maxlength="128" show-word-limit placeholder="例如：每日销售报表" /></el-form-item><el-form-item label="描述"><el-input v-model="createForm.description" type="textarea" :rows="3" maxlength="512" show-word-limit /></el-form-item></el-form><template #footer><button class="button ghost" @click="showCreate = false">取消</button><button class="button primary" :disabled="creating" @click="createWorkflow">{{ creating ? '创建中...' : '创建工作流并生成版本' }}</button></template></el-dialog>
    <el-dialog v-model="showBranchCreate" title="添加条件分支" width="620px" @open="resetBranchForm" @closed="resetBranchForm"><el-form label-position="top"><el-form-item label="节点名称"><el-input v-model="branchForm.name" maxlength="128" /></el-form-item><el-form-item label="输出变量来源（可选）"><el-select v-model="branchForm.sourceNodeKey" clearable placeholder="可选择一个任务来生成字段" :disabled="!branchSourceNodes.length" @change="changeBranchSource"><el-option v-for="node in branchSourceNodes" :key="node.node_key" :label="`${node.name} · ${node.node_key}`" :value="node.node_key" /></el-select><small>这里只决定字段提示，不会自动创建画布连线；前置关系请在画布上手动连接。</small></el-form-item><div v-for="(rule, index) in branchForm.rules" :key="index" class="branch-rule-form"><el-form-item :label="`出口 ${index + 1} 标识`"><el-input v-model="rule.port" placeholder="例如 VIP" /></el-form-item><el-form-item label="条件变量路径"><el-select v-model="rule.path" filterable allow-create default-first-option placeholder="选择或输入 node_key.output.xxx"><el-option v-for="option in branchOutputOptions" :key="option.value" :label="option.label" :value="option.value" /></el-select><small v-if="branchForm.sourceNodeKey && !branchOutputOptions.length">该节点没有输出 Schema，可手动输入变量路径。</small></el-form-item><el-form-item label="比较方式"><el-select v-model="rule.operator"><el-option label="等于" value="==" /><el-option label="不等于" value="!=" /><el-option label="大于" value=">" /><el-option label="大于等于" value=">=" /><el-option label="小于" value="<" /><el-option label="小于等于" value="<=" /><el-option label="包含" value="in" /></el-select></el-form-item><el-form-item label="比较值（JSON 字符串、数字、布尔值或数组）"><el-input v-model="rule.value" placeholder='例如 "gold"、10、true 或 ["a","b"]' /></el-form-item><button v-if="branchForm.rules.length > 1" class="icon-button branch-rule-remove" title="删除规则" @click="removeBranchRule(index)"><Trash2 :size="14" /></button></div><button class="button ghost" @click="addBranchRule"><Plus :size="14" />添加出口规则</button><el-form-item label="兜底出口标识"><el-input v-model="branchForm.elsePort" /></el-form-item></el-form><template #footer><button class="button ghost" @click="showBranchCreate = false">取消</button><button class="button primary" @click="createBranchNode">添加分支节点</button></template></el-dialog>
  </div>
</template>
