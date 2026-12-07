export interface ApiResponse<T> {
  code: number
  message: string
  data?: T
}

export interface UserProfile { id: number; username: string; created_at: string }

export type TaskType = 'HTTP' | 'BUILTIN' | 'AGENT'
export interface AgentPayload {
  model_ref: string
  instruction: string
  query: string
  tools: string[]
  max_iterations: number
}
export interface AgentOutput {
  text: string
  iterations?: number
  tool_call_count?: number
}
export type ScheduleType = 'ONCE' | 'CRON'
export type TaskStatus = 'ENABLED' | 'DISABLED'
export interface TaskDefinition {
  id: number
  user_id: number
  name: string
  description: string
  task_type: TaskType
  schedule_type: ScheduleType
  cron_expr: string
  execute_time?: string | null
  payload: Record<string, unknown> | string
  output_schema?: unknown
  timeout_seconds: number
  max_retry: number
  retry_interval_seconds: number
  status: TaskStatus
  next_run_time?: string | null
  last_run_time?: string | null
  created_at: string
  updated_at: string
}
export interface TaskInstance {
  id: number
  task_definition_id: number
  task_definition_name?: string | null
  user_id: number
  definition_version: number
  trigger_type: 'MANUAL' | 'SCHEDULED' | 'WORKFLOW'
  scheduled_at?: string | null
  status: 'PENDING' | 'RUNNING' | 'SUCCESS' | 'FAILED' | 'TIMEOUT' | 'CANCELED'
  timeout_seconds: number
  max_retry: number
  retry_interval_seconds: number
  next_attempt_at?: string | null
  task_type: TaskType
  payload_snapshot: Record<string, unknown> | string
  result_summary: string
  created_at: string
  started_at?: string | null
  finished_at?: string | null
  cancel_requested_at?: string | null
}
export interface TaskAttempt {
  id: number
  task_instance_id: number
  attempt_no: number
  worker_id: string
  status: 'RUNNING' | 'SUCCESS' | 'FAILED' | 'TIMEOUT' | 'CANCELED'
  started_at?: string | null
  heartbeat_at?: string | null
  lease_expire_at?: string | null
  finished_at?: string | null
  error_code: string
  error_message: string
  result?: unknown
  created_at: string
}
export interface Paged<T> { items: T[]; page: number; page_size: number; total: number }

export type WorkflowDefinitionStatus = 'ACTIVE' | 'ARCHIVED'
export type WorkflowVersionStatus = 'DRAFT' | 'PUBLISHED' | 'ARCHIVED'
export type WorkflowNodeType = 'TASK' | 'BRANCH' | 'LOOP' | 'PARALLEL'
export interface WorkflowBranchCondition {
  path: string
  operator: '==' | '!=' | '>' | '>=' | '<' | '<=' | 'in'
  value: unknown
}
export interface WorkflowBranchRule {
  port: string
  condition: WorkflowBranchCondition
}
export interface WorkflowBranchConfig {
  rules: WorkflowBranchRule[]
  else_port: string
}
export interface WorkflowDefinition {
  id: number
  user_id: number
  name: string
  description: string
  status: WorkflowDefinitionStatus
  created_at: string
  updated_at: string
}
export interface WorkflowVersion {
  id: number
  workflow_definition_id: number
  version_no: number
  status: WorkflowVersionStatus
  published_at?: string | null
  created_at: string
  updated_at: string
}

export interface WorkflowDraftNode {
  id?: number
  workflow_version_id?: number
  node_key: string
  name: string
  node_type?: WorkflowNodeType
  config?: WorkflowBranchConfig | Record<string, unknown> | null
  output_schema?: unknown
  outputSchema?: unknown
  output_fields?: string[]
  outputFields?: string[]
  task_definition_id?: number
  task_type_snapshot?: TaskType
  payload_snapshot?: unknown
  timeout_seconds?: number
  max_retry?: number
  retry_interval_seconds?: number
  created_at?: string
  updated_at?: string
}

export interface WorkflowDraftEdge {
  id?: number
  workflow_version_id?: number
  from_node_key: string
  to_node_key: string
  from_port?: string
  sort_order?: number
  created_at?: string
}

export interface WorkflowVersionGraph {
  version: WorkflowVersion
  nodes: WorkflowDraftNode[]
  edges: WorkflowDraftEdge[]
}
