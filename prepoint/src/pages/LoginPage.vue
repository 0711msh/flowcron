<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { ArrowRight, ShieldCheck, Zap, Workflow } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'

const router = useRouter(); const auth = useAuthStore()
const mode = ref<'login' | 'register'>('login'); const username = ref(''); const password = ref(''); const confirm = ref('')
const usernamePattern = /^[a-zA-Z0-9_]{3,32}$/
async function submit() {
  const normalizedUsername = username.value.trim()
  if (!usernamePattern.test(normalizedUsername)) { ElMessage.warning('用户名必须为 3 到 32 位，只能包含字母、数字和下划线'); return }
  if (password.value.length < 8 || password.value.length > 72) { ElMessage.warning('密码长度必须为 8 到 72 位'); return }
  if (mode.value === 'register' && password.value !== confirm.value) { ElMessage.warning('两次密码不一致'); return }
  try { mode.value === 'login' ? await auth.login(normalizedUsername, password.value) : await auth.register(normalizedUsername, password.value); router.push('/dashboard') }
  catch (error) { ElMessage.error(error instanceof Error ? error.message : '请求失败，请检查服务是否启动') }
}
</script>

<template>
  <div class="auth-page">
    <div class="auth-visual">
      <div class="visual-grid" />
      <div class="auth-visual-content"><div class="eyebrow"><span class="eyebrow-dot" /> AUTOMATION CONTROL PLANE</div><h1>让每一次运行，<br /><em>都有迹可循。</em></h1><p>统一管理任务、工作流和分布式执行节点，把复杂的自动化变成可观察、可恢复的日常能力。</p><div class="visual-features"><span><Zap :size="16" />可靠调度</span><span><Workflow :size="16" />DAG 编排</span><span><ShieldCheck :size="16" />安全隔离</span></div></div>
      <div class="visual-footer"><span>FLOWCRON / 0.1</span><span>BUILT FOR OPERATIONS</span></div>
    </div>
    <div class="auth-panel"><div class="auth-form-wrap"><div class="mobile-brand"><div class="brand-mark">F</div><strong>FlowCron</strong></div><div class="form-heading"><div class="eyebrow">{{ mode === 'login' ? 'WELCOME BACK' : 'GET STARTED' }}</div><h2>{{ mode === 'login' ? '欢迎回来' : '创建账户' }}</h2><p>{{ mode === 'login' ? '登录控制台，查看自动化系统的最新状态。' : '创建一个账户，开始编排你的第一个流程。' }}</p></div><form @submit.prevent="submit"><label>用户名<input v-model="username" autocomplete="username" placeholder="3-32 位字母、数字或下划线" /></label><label>密码<input v-model="password" autocomplete="current-password" type="password" placeholder="至少 8 位字符" /></label><label v-if="mode === 'register'">确认密码<input v-model="confirm" autocomplete="new-password" type="password" placeholder="再次输入密码" /></label><button class="primary-submit" :disabled="auth.loading">{{ auth.loading ? '处理中...' : (mode === 'login' ? '进入控制台' : '创建账户') }}<ArrowRight :size="17" /></button></form><div class="switch-mode">{{ mode === 'login' ? '还没有账户？' : '已经有账户？' }}<button @click="mode = mode === 'login' ? 'register' : 'login'">{{ mode === 'login' ? '立即注册' : '返回登录' }}</button></div></div></div>
  </div>
</template>
