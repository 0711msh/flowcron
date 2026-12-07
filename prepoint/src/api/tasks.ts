import { api, unwrap } from './client'
import type { Paged, ScheduleType, TaskAttempt, TaskDefinition, TaskInstance, TaskType } from '@/types/api'

export interface TaskInput {
  name: string; description: string; task_type: TaskType; schedule_type: ScheduleType; cron_expr: string
  execute_time?: string | null; payload: unknown; timeout_seconds: number; max_retry: number; retry_interval_seconds: number
}
export const taskApi = {
  list: (page = 1, pageSize = 20) => unwrap<Paged<TaskDefinition>>(api.get('/api/v1/tasks', { params: { page, page_size: pageSize } })),
  get: (id: number) => unwrap<TaskDefinition>(api.get(`/api/v1/tasks/${id}`)),
  create: (input: TaskInput) => unwrap<TaskDefinition>(api.post('/api/v1/tasks', input)),
  remove: (id: number) => unwrap<{ deleted: boolean }>(api.delete(`/api/v1/tasks/${id}`)),
  enable: (id: number) => unwrap<TaskDefinition>(api.post(`/api/v1/tasks/${id}/enable`)),
  disable: (id: number) => unwrap<TaskDefinition>(api.post(`/api/v1/tasks/${id}/disable`)),
  run: (id: number) => unwrap<TaskInstance>(api.post(`/api/v1/tasks/${id}/run`)),
  instances: (page = 1, pageSize = 20) => unwrap<Paged<TaskInstance>>(api.get('/api/v1/task-instances', { params: { page, page_size: pageSize } })),
  instance: (id: number) => unwrap<TaskInstance>(api.get(`/api/v1/task-instances/${id}`)),
  cancel: (id: number) => unwrap<TaskInstance>(api.post(`/api/v1/task-instances/${id}/cancel`)),
  attempts: (id: number) => unwrap<TaskAttempt[]>(api.get(`/api/v1/task-instances/${id}/attempts`)),
}
