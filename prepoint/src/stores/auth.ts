import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { authApi } from '@/api/auth'
import type { UserProfile } from '@/types/api'

export const useAuthStore = defineStore('auth', () => {
  const token = ref(localStorage.getItem('flowcron_token') || '')
  const user = ref<UserProfile | null>(null)
  const loading = ref(false)
  const isAuthenticated = computed(() => Boolean(token.value))

  async function login(username: string, password: string) {
    loading.value = true
    try {
      const result = await authApi.login(username, password)
      token.value = result.access_token
      localStorage.setItem('flowcron_token', result.access_token)
      user.value = await authApi.me()
    } finally { loading.value = false }
  }
  async function register(username: string, password: string) {
    loading.value = true
    try {
      await authApi.register(username, password)
      const result = await authApi.login(username, password)
      token.value = result.access_token
      localStorage.setItem('flowcron_token', result.access_token)
      user.value = await authApi.me()
    } finally { loading.value = false }
  }
  async function hydrate() { if (token.value && !user.value) user.value = await authApi.me() }
  function logout() { token.value = ''; user.value = null; localStorage.removeItem('flowcron_token') }
  return { token, user, loading, isAuthenticated, login, register, hydrate, logout }
})
