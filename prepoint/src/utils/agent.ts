import type { AgentOutput, AgentPayload } from '@/types/api'

// 配置范围与当前 Server/Worker 一致，不在浏览器中保存供应商密钥。
export const agentModelRef = 'support-model'
export const agentToolName = 'lookup_policy'

export function readJsonObject(value: unknown): Record<string, unknown> | null {
  if (typeof value === 'string') {
    try { value = JSON.parse(value) } catch { return null }
  }
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown> : null
}

export function readAgentPayload(value: unknown): AgentPayload | null {
  const payload = readJsonObject(value)
  if (!payload || typeof payload.instruction !== 'string' || typeof payload.query !== 'string') return null
  return {
    model_ref: typeof payload.model_ref === 'string' ? payload.model_ref : '',
    instruction: payload.instruction,
    query: payload.query,
    tools: Array.isArray(payload.tools) ? payload.tools.filter((tool): tool is string => typeof tool === 'string') : [],
    max_iterations: typeof payload.max_iterations === 'number' ? payload.max_iterations || 3 : 3,
  }
}

export function readAgentOutput(value: unknown): AgentOutput | null {
  const output = readJsonObject(value)
  if (!output || typeof output.text !== 'string') return null
  return {
    text: output.text,
    iterations: typeof output.iterations === 'number' ? output.iterations : undefined,
    tool_call_count: typeof output.tool_call_count === 'number' ? output.tool_call_count : undefined,
  }
}

export function formatJson(value: unknown): string {
  if (value === null || value === undefined || value === '') return '暂无数据'
  if (typeof value === 'string') {
    try { return JSON.stringify(JSON.parse(value), null, 2) } catch { return value }
  }
  return JSON.stringify(value, null, 2)
}
