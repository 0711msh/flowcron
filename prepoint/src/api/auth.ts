import { api, unwrap } from './client'
import type { UserProfile } from '@/types/api'

export interface AuthResult { access_token: string; token_type: string; expires_at: string }
export interface RegisterResult { id: number; username: string; created_at: string }
export const authApi = {
  login: (username: string, password: string) => unwrap<AuthResult>(api.post('/api/v1/auth/login', { username, password })),
  register: (username: string, password: string) => unwrap<RegisterResult>(api.post('/api/v1/auth/register', { username, password })),
  me: () => unwrap<UserProfile>(api.get('/api/v1/users/me')),
}
