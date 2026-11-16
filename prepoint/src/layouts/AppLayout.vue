<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { LayoutDashboard, ListTodo, Workflow, Activity, LogOut, ChevronDown, CircleHelp } from 'lucide-vue-next'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const collapsed = ref(false)
const active = computed(() => String(route.name || 'dashboard'))
const nav = [
  { name: 'dashboard', label: '总览', icon: LayoutDashboard },
  { name: 'tasks', label: '任务管理', icon: ListTodo },
  { name: 'runs', label: '运行记录', icon: Activity },
  { name: 'workflows', label: '工作流', icon: Workflow },
]
function go(name: string) { router.push({ name }) }
function logout() { auth.logout(); router.push('/login') }
</script>

<template>
  <div class="app-shell">
    <aside class="sidebar" :class="{ collapsed }">
      <div class="brand" @click="go('dashboard')">
        <div class="brand-mark">F</div>
        <div v-if="!collapsed" class="brand-copy"><strong>FlowCron</strong><span>Automation control plane</span></div>
      </div>
      <div v-if="!collapsed" class="nav-section-label">工作台</div>
      <nav class="primary-nav">
        <button v-for="item in nav" :key="item.name" class="nav-item" :class="{ active: active === item.name }" :title="item.label" @click="go(item.name)">
          <component :is="item.icon" :size="18" :stroke-width="1.8" /><span v-if="!collapsed">{{ item.label }}</span>
        </button>
      </nav>
      <div class="sidebar-spacer" />
      <div v-if="!collapsed" class="sidebar-note"><CircleHelp :size="17" /><span>先让自动化可靠运行</span></div>
      <button class="collapse-button" @click="collapsed = !collapsed"><ChevronDown :size="16" :class="{ rotate: collapsed }" /></button>
    </aside>
    <section class="main-shell">
      <header class="topbar">
        <div class="breadcrumb"><span>FlowCron</span><b>/</b><strong>{{ nav.find((item) => item.name === active)?.label || '总览' }}</strong></div>
        <div class="top-actions">
          <div class="connection-pill"><span class="status-dot" /> API 在线</div>
          <el-dropdown trigger="click">
            <button class="profile-button"><span class="avatar">{{ auth.user?.username?.slice(0, 1).toUpperCase() || 'U' }}</span><span class="profile-name">{{ auth.user?.username || '用户' }}</span><ChevronDown :size="14" /></button>
            <template #dropdown><el-dropdown-menu><el-dropdown-item @click="logout"><LogOut :size="15" /> 退出登录</el-dropdown-item></el-dropdown-menu></template>
          </el-dropdown>
        </div>
      </header>
      <main class="page-container"><RouterView /></main>
    </section>
  </div>
</template>
