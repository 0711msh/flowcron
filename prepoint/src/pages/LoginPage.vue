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
  <div class="apple-pro-workspace">
    <!-- 环境背景声场光效 -->
    <div class="ambient-glow glow-primary" />
    <div class="ambient-glow glow-secondary" />
    <div class="precision-dot-matrix" />

    <!-- 顶部极简品牌栏 -->
    <header class="top-nav">
      <div class="brand-badge">
        <span class="pulse-indicator" />
        <span class="brand-name">FlowCron</span>
        <span class="brand-tag">PRO</span>
      </div>
      <div class="system-status">
        <span class="status-dot" /> Engine Ready
      </div>
    </header>

    <!-- 主体舞台 -->
    <main class="stage-container">
      
      <!-- 左侧：交互式自动化硅片光路 (Apple 硬件级视觉展示) -->
      <section class="visual-showcase">
        <div class="typography-hero">
          <h1 class="hero-title">
            Orchestrate.<br />
            <span class="title-gradient">In absolute silence.</span>
          </h1>
        </div>

        <!-- 互动式 DAG 拓扑核心 -->
        <div class="interactive-topology">
          <!-- 动态数据流光路 SVG -->
          <svg class="circuit-svg" viewBox="0 0 600 320" fill="none">
            <defs>
              <linearGradient id="beam-grad-1" x1="0%" y1="0%" x2="100%" y2="0%">
                <stop offset="0%" stop-color="rgba(41, 151, 255, 0)" />
                <stop offset="50%" stop-color="#2997FF" />
                <stop offset="100%" stop-color="rgba(191, 90, 242, 0)" />
              </linearGradient>
              <linearGradient id="beam-grad-2" x1="0%" y1="0%" x2="100%" y2="0%">
                <stop offset="0%" stop-color="rgba(48, 209, 88, 0)" />
                <stop offset="50%" stop-color="#30D158" />
                <stop offset="100%" stop-color="rgba(41, 151, 255, 0)" />
              </linearGradient>
            </defs>

            <!-- 底层暗轨 -->
            <path class="track-base" d="M 90 160 C 200 160, 200 70, 300 70 C 400 70, 400 160, 510 160" />
            <path class="track-base" d="M 90 160 C 200 160, 200 250, 300 250 C 400 250, 400 160, 510 160" />
            <path class="track-base" d="M 90 160 L 510 160" />

            <!-- 高速脉冲光束 -->
            <path class="energy-beam beam-1" d="M 90 160 C 200 160, 200 70, 300 70 C 400 70, 400 160, 510 160" stroke="url(#beam-grad-1)" />
            <path class="energy-beam beam-2" d="M 90 160 C 200 160, 200 250, 300 250 C 400 250, 400 160, 510 160" stroke="url(#beam-grad-2)" />
            <path class="energy-beam beam-3" d="M 90 160 L 510 160" stroke="url(#beam-grad-1)" />
          </svg>

          <!-- 可交互硬件级节点 (悬停产生光学折射与扩张) -->
          <div class="node-cluster">
            <div class="pro-node node-trigger" tabindex="0">
              <div class="node-halo" />
              <div class="node-core">
                <Zap :size="20" class="node-icon icon-blue" />
              </div>
              <span class="node-caption">Trigger</span>
            </div>

            <div class="node-vertical-pair">
              <div class="pro-node node-dag" tabindex="0">
                <div class="node-halo" />
                <div class="node-core">
                  <Workflow :size="20" class="node-icon icon-purple" />
                </div>
                <span class="node-caption">Mesh</span>
              </div>

              <div class="pro-node node-center-hub">
                <div class="hub-ring" />
                <div class="hub-dot" />
              </div>

              <div class="pro-node node- engine-sub" tabindex="0">
                <div class="node-halo" />
                <div class="node-core">
                  <span class="micro-code">01</span>
                </div>
                <span class="node-caption">Sync</span>
              </div>
            </div>

            <div class="pro-node node-guard" tabindex="0">
              <div class="node-halo" />
              <div class="node-core">
                <ShieldCheck :size="20" class="node-icon icon-green" />
              </div>
              <span class="node-caption">Verified</span>
            </div>
          </div>
        </div>
      </section>

      <!-- 右侧：悬浮毛玻璃控制中心 -->
      <section class="auth-dock">
        <div class="glass-monolith" :class="{ 'is-register': mode === 'register' }">
          <!-- 顶部镜面高光反射线 -->
          <div class="specular-edge" />

          <!-- Apple 风格分段控制器 (Segmented Control) -->
          <div class="segmented-picker">
            <div 
              class="segment-glider" 
              :style="{ transform: mode === 'login' ? 'translateX(0%)' : 'translateX(100%)' }" 
            />
            <button 
              type="button" 
              class="segment-btn" 
              :class="{ active: mode === 'login' }" 
              @click="mode = 'login'"
            >
              Sign In
            </button>
            <button 
              type="button" 
              class="segment-btn" 
              :class="{ active: mode === 'register' }" 
              @click="mode = 'register'"
            >
              Create ID
            </button>
          </div>

          <div class="monolith-header">
            <h2>{{ mode === 'login' ? 'Console Access' : 'New Operator' }}</h2>
          </div>

          <!-- 极简浮动表单 -->
          <form @submit.prevent="submit" class="precision-form" novalidate>
            <div class="input-vessel">
              <input 
                id="fc-user"
                v-model="username" 
                autocomplete="username" 
                placeholder=" " 
                required
              />
              <label for="fc-user">Identifier</label>
              <div class="focus-halo" />
            </div>

            <div class="input-vessel">
              <input 
                id="fc-pass"
                v-model="password" 
                autocomplete="current-password" 
                type="password" 
                placeholder=" " 
                required
              />
              <label for="fc-pass">Passkey</label>
              <div class="focus-halo" />
            </div>

            <!-- 丝滑折叠区：利用 CSS Grid 实现高度过渡 -->
            <div class="expandable-Field" :class="{ 'is-open': mode === 'register' }">
              <div class="expandable-inner">
                <div class="input-vessel">
                  <input 
                    id="fc-confirm"
                    v-model="confirm" 
                    autocomplete="new-password" 
                    type="password" 
                    placeholder=" " 
                    :disabled="mode !== 'register'"
                  />
                  <label for="fc-confirm">Verify Passkey</label>
                  <div class="focus-halo" />
                </div>
              </div>
            </div>

            <!-- 触感反馈提交按钮 -->
            <button class="kinetic-submit" :disabled="auth.loading" type="submit">
              <span class="submit-label">
                {{ auth.loading ? 'Synchronizing...' : (mode === 'login' ? 'Continue' : 'Initialize') }}
              </span>
              <span class="submit-icon- orb">
                <ArrowRight :size="16" />
              </span>
            </button>
          </form>
        </div>
      </section>

    </main>
  </div>
</template>

<style scoped>
/* ==========================================================================
   1. 基础变量与深空环境 (Apple Pro Dark Aesthetics)
   ========================================================================== */
.apple-pro-workspace {
  --bg-void: #000000;
  --glass-surface: rgba(22, 22, 24, 0.68);
  --glass-border: rgba(255, 255, 255, 0.08);
  --glass-highlight: rgba(255, 255, 255, 0.22);
  --text-primary: #F5F5F7;
  --text-secondary: #86868B;
  --text-muted: #48484A;
  --accent-blue: #2997FF;
  --accent-purple: #BF5AF2;
  --accent-green: #30D158;
  --spring-easing: cubic-bezier(0.16, 1, 0.3, 1);

  position: relative;
  min-height: 100vh;
  width: 100%;
  background-color: var(--bg-void);
  color: var(--text-primary);
  font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", "SF Pro Text", "Helvetica Neue", sans-serif;
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  user-select: none;
}

/* 环境流体背景光晕 */
.ambient-glow {
  position: absolute;
  border-radius: 50%;
  filter: blur(130px);
  opacity: 0.28;
  pointer-events: none;
  z-index: 0;
  animation: float-Aurora 18s ease-in-out infinite alternate;
}

.glow-primary {
  width: 55vw;
  height: 55vw;
  max-width: 720px;
  max-height: 720px;
  background: radial-gradient(circle, #2997FF 0%, rgba(0, 0, 0, 0) 70%);
  top: -18%;
  left: -10%;
}

.glow-secondary {
  width: 45vw;
  height: 45vw;
  max-width: 600px;
  max-height: 600px;
  background: radial-gradient(circle, #5E5CE6 0%, rgba(0, 0, 0, 0) 70%);
  bottom: -15%;
  right: 5%;
  animation-delay: -9s;
}

@keyframes float-Aurora {
  0% { transform: translate(0, 0) scale(1); }
  100% { transform: translate(4%, 6%) scale(1.08); }
}

/* 纳米级精密点阵背景 */
.precision-dot-matrix {
  position: absolute;
  inset: 0;
  background-image: radial-gradient(rgba(255, 255, 255, 0.09) 1px, transparent 1px);
  background-size: 32px 32px;
  mask-image: radial-gradient(circle at 50% 50%, black 30%, transparent 85%);
  -webkit-mask-image: radial-gradient(circle at 50% 50%, black 30%, transparent 85%);
  pointer-events: none;
  z-index: 0;
}

/* ==========================================================================
   2. 顶部极简导航栏
   ========================================================================== */
.top-nav {
  position: relative;
  z-index: 10;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 28px 48px;
  max-width: 1440px;
  width: 100%;
  margin: 0 auto;
  box-sizing: border-box;
}

.brand-badge {
  display: flex;
  align-items: center;
  gap: 10px;
}

.pulse-indicator {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-primary);
  box-shadow: 0 0 12px var(--text-primary);
}

.brand-name {
  font-size: 15px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--text-primary);
}

.brand-tag {
  font-size: 10px;
  font-weight: 700;
  letter-spacing: 0.08em;
  padding: 2px 6px;
  border-radius: 4px;
  background: rgba(255, 255, 255, 0.1);
  color: var(--text-secondary);
}

.system-status {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  font-weight: 500;
  color: var(--text-secondary);
  letter-spacing: 0.02em;
  padding: 6px 14px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.03);
  border: 1px solid rgba(255, 255, 255, 0.06);
  backdrop-filter: blur(12px);
}

.status-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background-color: var(--accent-green);
  box-shadow: 0 0 8px var(--accent-green);
  animation: status-breathe 3s ease-in-out infinite;
}

@keyframes status-breathe {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.4; }
}

/* ==========================================================================
   3. 主体舞台布局
   ========================================================================== */
.stage-container {
  position: relative;
  z-index: 5;
  flex: 1;
  display: grid;
  grid-template-columns: 1.15fr 0.85fr;
  align-items: center;
  max-width: 1320px;
  width: 100%;
  margin: 0 auto;
  padding: 0 48px 48px;
  box-sizing: border-box;
  gap: 64px;
}

/* ==========================================================================
   4. 左侧：视觉与互动拓扑区 (Apple 芯片/光路级交互)
   ========================================================================== */
.visual-showcase {
  display: flex;
  flex-direction: column;
  gap: 56px;
}

.hero-title {
  font-size: clamp(44px, 5vw, 68px);
  font-weight: 700;
  line-height: 1.04;
  letter-spacing: -0.035em;
  margin: 0;
  color: var(--text-primary);
}

.title-gradient {
  background: linear-gradient(135deg, #86868B 0%, #F5F5F7 50%, #48484A 100%);
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
}

/* 交互式拓扑容器 */
.interactive-topology {
  position: relative;
  width: 100%;
  max-width: 600px;
  height: 320px;
  border-radius: 28px;
  background: linear-gradient(180deg, rgba(255, 255, 255, 0.03) 0%, rgba(255, 255, 255, 0.008) 100%);
  border: 1px solid rgba(255, 255, 255, 0.07);
  box-shadow: 0 30px 60px rgba(0, 0, 0, 0.45), inset 0 1px 0 rgba(255, 255, 255, 0.1);
  backdrop-filter: blur(20px);
  display: flex;
  align-items: center;
  justify-content: center;
  transition: transform 0.6s var(--spring-easing), border-color 0.6s ease, box-shadow 0.6s ease;
  overflow: hidden;
}

.interactive-topology:hover {
  transform: scale(1.015) translateY(-4px);
  border-color: rgba(255, 255, 255, 0.15);
  box-shadow: 0 40px 80px rgba(0, 0, 0, 0.65), 0 0 40px rgba(41, 151, 255, 0.08);
}

.circuit-svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
}

.track-base {
  stroke: rgba(255, 255, 255, 0.07);
  stroke-width: 1.5;
  stroke-linecap: round;
}

/* 能量脉冲动画 */
.energy-beam {
  stroke-width: 2.5;
  stroke-linecap: round;
  stroke-dasharray: 120 450;
  stroke-dashoffset: 570;
  animation: pulse-flow 4.5s cubic-bezier(0.4, 0, 0.2, 1) infinite;
}

.beam-2 {
  animation-delay: -1.8s;
  animation-duration: 5.2s;
}

.beam-3 {
  stroke-dasharray: 80 420;
  animation-delay: -0.9s;
  animation-duration: 3.6s;
}

.interactive-topology:hover .energy-beam {
  animation-duration: 2.2s;
}

@keyframes pulse-flow {
  0% { stroke-dashoffset: 570; opacity: 0; }
  15% { opacity: 1; }
  85% { opacity: 1; }
  100% { stroke-dashoffset: 0; opacity: 0; }
}

/* 硬件节点集群 */
.node-cluster {
  position: relative;
  z-index: 2;
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 58px;
  box-sizing: border-box;
}

.node-vertical-pair {
  height: 100%;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  align-items: center;
  padding: 38px 0;
  box-sizing: border-box;
}

.pro-node {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  cursor: pointer;
  outline: none;
}

.node-core {
  width: 56px;
  height: 56px;
  border-radius: 18px;
  background: rgba(28, 28, 30, 0.85);
  border: 1px solid rgba(255, 255, 255, 0.12);
  box-shadow: 0 12px 24px rgba(0, 0, 0, 0.5), inset 0 1px 0 rgba(255, 255, 255, 0.2);
  display: flex;
  align-items: center;
  justify-content: center;
  transition: all 0.45s var(--spring-easing);
  backdrop-filter: blur(16px);
}

.node-halo {
  position: absolute;
  width: 56px;
  height: 56px;
  border-radius: 18px;
  background: var(--accent-blue);
  filter: blur(20px);
  opacity: 0;
  transition: opacity 0.45s ease, transform 0.45s var(--spring-easing);
  pointer-events: none;
}

.pro-node:hover .node-core {
  transform: scale(1.14) translateY(-3px);
  border-color: rgba(255, 255, 255, 0.35);
  background: rgba(44, 44, 46, 0.95);
}

.pro-node:hover .node-halo {
  opacity: 0.45;
  transform: scale(1.25);
}

.node-icon {
  transition: transform 0.4s var(--spring-easing);
}

.pro-node:hover .node-icon {
  transform: scale(1.12);
}

.icon-blue { color: var(--accent-blue); }
.icon-purple { color: var(--accent-purple); }
.icon-green { color: var(--accent-green); }

.micro-code {
  font-family: "SF Mono", ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  letter-spacing: 0.05em;
}

.node-caption {
  font-size: 11px;
  font-weight: 500;
  letter-spacing: 0.04em;
  color: var(--text-secondary);
  transition: color 0.3s ease;
}

.pro-node:hover .node-caption {
  color: var(--text-primary);
}

/* 中心微型枢纽 */
.node-center-hub {
  position: relative;
  width: 24px;
  height: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
}

.hub-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-primary);
  box-shadow: 0 0 12px var(--accent-blue);
}

.hub-ring {
  position: absolute;
  inset: 0;
  border-radius: 50%;
  border: 1px solid rgba(255, 255, 255, 0.25);
  animation: hub-ripple 2.5s cubic-bezier(0.16, 1, 0.3, 1) infinite;
}

@keyframes hub-ripple {
  0% { transform: scale(0.6); opacity: 1; }
  100% { transform: scale(2.2); opacity: 0; }
}

/* ==========================================================================
   5. 右侧：悬浮光学玻璃登录舱
   ========================================================================== */
.auth-dock {
  display: flex;
  justify-content: flex-end;
}

.glass-monolith {
  position: relative;
  width: 100%;
  max-width: 400px;
  padding: 40px;
  border-radius: 32px;
  background: var(--glass-surface);
  backdrop-filter: blur(40px) saturate(180%);
  -webkit-backdrop-filter: blur(40px) saturate(180%);
  border: 1px solid var(--glass-border);
  box-shadow: 
    0 32px 64px -16px rgba(0, 0, 0, 0.75),
    0 0 1px 1px rgba(255, 255, 255, 0.05);
  transition: transform 0.5s var(--spring-easing), box-shadow 0.5s ease;
  box-sizing: border-box;
}

.glass-monolith:hover {
  box-shadow: 
    0 40px 80px -16px rgba(0, 0, 0, 0.85),
    0 0 1px 1px rgba(255, 255, 255, 0.1);
}

/* 顶部高光折射边 */
.specular-edge {
  position: absolute;
  top: 0;
  left: 15%;
  right: 15%;
  height: 1px;
  background: linear-gradient(90deg, transparent, var(--glass-highlight), transparent);
  pointer-events: none;
}

/* Apple 风格分段控制器 (Segmented Picker) */
.segmented-picker {
  position: relative;
  display: grid;
  grid-template-columns: 1fr 1fr;
  padding: 4px;
  border-radius: 14px;
  background: rgba(0, 0, 0, 0.45);
  border: 1px solid rgba(255, 255, 255, 0.06);
  margin-bottom: 32px;
}

.segment-glider {
  position: absolute;
  top: 4px;
  bottom: 4px;
  left: 4px;
  width: calc(50% - 4px);
  border-radius: 10px;
  background: rgba(255, 255, 255, 0.14);
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.35), inset 0 1px 0 rgba(255, 255, 255, 0.15);
  transition: transform 0.45s var(--spring-easing);
  pointer-events: none;
}

.segment-btn {
  position: relative;
  z-index: 1;
  appearance: none;
  border: none;
  background: transparent;
  padding: 8px 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-secondary);
  cursor: pointer;
  transition: color 0.3s ease;
  letter-spacing: -0.01em;
}

.segment-btn.active {
  color: var(--text-primary);
}

.monolith-header {
  margin-bottom: 28px;
}

.monolith-header h2 {
  font-size: 26px;
  font-weight: 600;
  letter-spacing: -0.025em;
  margin: 0;
  color: var(--text-primary);
}

/* ==========================================================================
   6. 极简浮动标签输入框 & 动效按钮
   ========================================================================== */
.precision-form {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.input-vessel {
  position: relative;
  width: 100%;
}

.input-vessel input {
  width: 100%;
  height: 58px;
  padding: 22px 18px 6px;
  border-radius: 16px;
  background: rgba(255, 255, 255, 0.04);
  border: 1px solid rgba(255, 255, 255, 0.09);
  color: var(--text-primary);
  font-size: 15px;
  font-weight: 500;
  letter-spacing: -0.01em;
  outline: none;
  box-sizing: border-box;
  transition: background 0.3s ease, border-color 0.3s ease, box-shadow 0.3s ease;
}

.input-vessel input:hover {
  background: rgba(255, 255, 255, 0.065);
  border-color: rgba(255, 255, 255, 0.16);
}

.input-vessel input:focus {
  background: rgba(0, 0, 0, 0.4);
  border-color: var(--accent-blue);
  box-shadow: 0 0 0 4px rgba(41, 151, 255, 0.18);
}

/* 浮动 Label 动画 */
.input-vessel label {
  position: absolute;
  left: 18px;
  top: 50%;
  transform: translateY(-50%);
  font-size: 15px;
  font-weight: 400;
  color: var(--text-secondary);
  pointer-events: none;
  transform-origin: left top;
  transition: all 0.25s var(--spring-easing);
}

.input-vessel input:focus ~ label,
.input-vessel input:not(:placeholder-shown) ~ label {
  top: 12px;
  transform: translateY(0) scale(0.75);
  color: var(--text-secondary);
  letter-spacing: 0.02em;
}

.input-vessel input:focus ~ label {
  color: var(--accent-blue);
}

/* 注册确认密码的丝滑折叠动画 */
.expandable-Field {
  display: grid;
  grid-template-rows: 0fr;
  opacity: 0;
  transition: grid-template-rows 0.45s var(--spring-easing), opacity 0.35s ease, margin 0.45s var(--spring-easing);
  margin-top: -16px;
}

.expandable-Field.is-open {
  grid-template-rows: 1fr;
  opacity: 1;
  margin-top: 0;
}

.expandable-inner {
  overflow: hidden;
  padding: 2px;
  margin: -2px;
}

/* Apple 触感主按钮 */
.kinetic-submit {
  margin-top: 8px;
  height: 56px;
  width: 100%;
  border-radius: 16px;
  border: none;
  background: var(--text-primary);
  color: var(--bg-void);
  font-size: 15px;
  font-weight: 600;
  letter-spacing: -0.01em;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 10px 0 24px;
  cursor: pointer;
  transition: transform 0.35s var(--spring-easing), background-color 0.3s ease, box-shadow 0.35s ease;
}

.kinetic-submit:hover:not(:disabled) {
  background: #FFFFFF;
  transform: scale(1.015);
  box-shadow: 0 12px 30px rgba(255, 255, 255, 0.18);
}

.kinetic-submit:active:not(:disabled) {
  transform: scale(0.985);
}

.kinetic-submit:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.submit-icon-orb {
  width: 38px;
  height: 38px;
  border-radius: 12px;
  background: var(--bg-void);
  color: var(--text-primary);
  display: flex;
  align-items: center;
  justify-content: center;
  transition: transform 0.35s var(--spring-easing), background-color 0.3s ease;
}

.kinetic-submit:hover:not(:disabled) .submit-icon-orb {
  transform: translateX(2px) scale(1.05);
  background: var(--accent-blue);
  color: #FFFFFF;
}

/* ==========================================================================
   7. 响应式适配
   ========================================================================== */
@media (max-width: 980px) {
  .top-nav {
    padding: 20px 24px;
  }
  .stage-container {
    grid-template-columns: 1fr;
    gap: 40px;
    padding: 16px 24px 48px;
    justify-items: center;
  }
  .visual-showcase {
    align-items: center;
    text-align: center;
    gap: 32px;
    width: 100%;
  }
  .auth-dock {
    width: 100%;
    justify-content: center;
  }
}

@media (max-width: 520px) {
  .interactive-topology {
    height: 240px;
  }
  .node-cluster {
    padding: 0 24px;
  }
  .glass-monolith {
    padding: 28px 22px;
    border-radius: 26px;
  }
}
</style>