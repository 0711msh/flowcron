import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import LoginPage from '@/pages/LoginPage.vue'
import AppLayout from '@/layouts/AppLayout.vue'
import DashboardPage from '@/pages/DashboardPage.vue'
import TasksPage from '@/pages/TasksPage.vue'
import TaskDetailPage from '@/pages/TaskDetailPage.vue'
import TaskRunsPage from '@/pages/TaskRunsPage.vue'
import WorkflowsPage from '@/pages/WorkflowsPage.vue'
import NotFoundPage from '@/pages/NotFoundPage.vue'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', name: 'login', component: LoginPage, meta: { public: true } },
    { path: '/', component: AppLayout, children: [
      { path: '', redirect: '/dashboard' },
      { path: 'dashboard', name: 'dashboard', component: DashboardPage },
      { path: 'tasks', name: 'tasks', component: TasksPage },
      { path: 'tasks/:id', name: 'task-detail', component: TaskDetailPage },
      { path: 'runs', name: 'runs', component: TaskRunsPage },
      { path: 'workflows', name: 'workflows', component: WorkflowsPage },
    ] },
    { path: '/:pathMatch(.*)*', component: NotFoundPage },
  ],
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  if (to.meta.public) { if (auth.isAuthenticated) return '/dashboard'; return true }
  if (!auth.isAuthenticated) return '/login'
  if (!auth.user) { try { await auth.hydrate() } catch { auth.logout(); return '/login' } }
  return true
})
window.addEventListener('flowcron:unauthorized', () => { useAuthStore().logout(); router.push('/login') })
export default router
