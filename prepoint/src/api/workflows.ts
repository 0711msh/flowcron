import { api, unwrap } from './client'
import type { Paged, WorkflowDefinition, WorkflowDraftEdge, WorkflowDraftNode, WorkflowVersion, WorkflowVersionGraph } from '@/types/api'

export interface CreateWorkflowInput {
  name: string
  description: string
}

export interface SaveWorkflowDraftInput {
  nodes: WorkflowDraftNode[]
  edges: WorkflowDraftEdge[]
}

export const workflowApi = {
  create: (input: CreateWorkflowInput) =>
    unwrap<WorkflowDefinition>(api.post('/api/v1/workflows', input)),
  list: (page = 1, pageSize = 20) =>
    unwrap<Paged<WorkflowDefinition>>(api.get('/api/v1/workflows', { params: { page, page_size: pageSize } })),
  get: (workflowId: number) =>
    unwrap<WorkflowDefinition>(api.get(`/api/v1/workflows/${workflowId}`)),
  remove: (workflowId: number) =>
    unwrap<{ deleted: boolean }>(api.delete(`/api/v1/workflows/${workflowId}`)),
  createVersion: (workflowId: number) =>
    unwrap<WorkflowVersion>(api.post(`/api/v1/workflows/${workflowId}/versions`)),
  listVersions: (workflowId: number, page = 1, pageSize = 100) =>
    unwrap<Paged<WorkflowVersion>>(api.get(`/api/v1/workflows/${workflowId}/versions`, { params: { page, page_size: pageSize } })),
  getVersionGraph: (workflowId: number, versionId: number) =>
    unwrap<WorkflowVersionGraph>(api.get(`/api/v1/workflows/${workflowId}/versions/${versionId}`)),
  removeVersion: (workflowId: number, versionId: number) =>
    unwrap<{ deleted: boolean }>(api.delete(`/api/v1/workflows/${workflowId}/versions/${versionId}`)),
  saveDraft: (workflowId: number, versionId: number, input: SaveWorkflowDraftInput) =>
    unwrap<string>(api.put(`/api/v1/workflows/${workflowId}/versions/${versionId}/draft`, input)),
  publish: (workflowId: number, versionId: number) =>
    unwrap<string>(api.post(`/api/v1/workflows/${workflowId}/versions/${versionId}/publish`)),
  run: (workflowId: number, versionId: number) =>
    unwrap<string>(api.post(`/api/v1/workflows/${workflowId}/versions/${versionId}/run`)),
}
