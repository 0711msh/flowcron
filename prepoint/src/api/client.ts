import axios from 'axios'
import type { ApiResponse } from '@/types/api'

export const api = axios.create({ baseURL: import.meta.env.VITE_API_BASE_URL || '', timeout: 12_000 })

api.interceptors.request.use((config) => {
  const token = localStorage.getItem('flowcron_token')
  if (token) config.headers.Authorization = `Bearer ${token}`
  return config
})

api.interceptors.response.use(
  (response) => response,
  (error) => {
    const message = error.response?.data?.message
    if (typeof message === 'string' && message) error.message = message
    if (error.response?.status === 401) {
      localStorage.removeItem('flowcron_token')
      window.dispatchEvent(new CustomEvent('flowcron:unauthorized'))
    }
    return Promise.reject(error)
  },
)

export async function unwrap<T>(request: Promise<{ data: ApiResponse<T> }>): Promise<T> {
  const { data } = await request
  if (data.code !== 0) throw new Error(data.message || '请求失败')
  return data.data as T
}
