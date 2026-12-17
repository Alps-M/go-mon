<script setup>
// 登录页（Apple 设计语言重设计）：单卡片居中 + 全页连续背景。
// 旧版为左右分栏（左角色舞台 / 右表单），双面板在亮色主题下拼接过渡生硬，
// 重设计取消分栏——背景与卡片一体化，无拼接断层；表单逻辑保持原实现。
// 动态交互层：氛围光漂移 + 鼠标视差 + 分级入场 + 输入/按钮微反馈（prefers-reduced-motion 降级）。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/index.js'
import { toast } from '../toast.js'
import { auth } from '../store/auth.js'
import logoSvg from '../assets/gomon-logo.svg'

const router = useRouter()
// 构建版本（F-7）：Makefile/Dockerfile 构建时经 VITE_BUILD_VERSION 注入
// （vite 静态替换 import.meta.env），本地直接 npm run build 未注入时显示 dev。
const BUILD_VERSION = import.meta.env.VITE_BUILD_VERSION || 'dev'
const username = ref('admin')
const password = ref('')
const busy = ref(false)
const loginOk = ref(false)
const showPassword = ref(false)
const loginError = ref('')
const pwdErr = ref(false)

async function submit() {
  if (busy.value) return
  busy.value = true
  loginError.value = ''
  pwdErr.value = false
  try {
    await api.login(username.value, password.value)
    // 拉取 /api/auth/me 填充 role/permissions：导航按 hasPerm 显隐，
    // 不拉取则登录后导航全空，需刷新（路由守卫触发 check）才恢复
    await auth.check()
    toast.success('登录成功')
    loginOk.value = true
    setTimeout(() => router.push('/dashboard'), 900)
  } catch (e) {
    loginError.value = e.message || '登录失败'
    pwdErr.value = true
  } finally {
    busy.value = false
  }
}

// ---- 背景氛围光鼠标视差：光晕朝鼠标方向轻微偏移（呼应旧版角色眼球跟随，
// 弱化为纯氛围层）。rAF 合帧 + reduced-motion 时完全禁用 ----
const glowA = ref(null)
const glowB = ref(null)
let parallaxRaf = 0
function onParallax(e) {
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
  cancelAnimationFrame(parallaxRaf)
  parallaxRaf = requestAnimationFrame(() => {
    const nx = e.clientX / window.innerWidth - 0.5
    const ny = e.clientY / window.innerHeight - 0.5
    if (glowA.value) glowA.value.style.transform = `translate3d(${nx * 34}px, ${ny * 24}px, 0)`
    if (glowB.value) glowB.value.style.transform = `translate3d(${nx * -26}px, ${ny * -20}px, 0)`
  })
}
onMounted(() => document.addEventListener('mousemove', onParallax, { passive: true }))
onBeforeUnmount(() => {
  document.removeEventListener('mousemove', onParallax)
  cancelAnimationFrame(parallaxRaf)
})

// logo 点击小彩蛋：轻轻摇摆（旧版「戳角色」交互的一点遗痕）
const logoWiggle = ref(false)
let logoWiggleTimer = 0
function pokeLogo() {
  logoWiggle.value = false
  void document.body.offsetHeight // 强制回流使连续点击重播动画
  logoWiggle.value = true
  clearTimeout(logoWiggleTimer)
  logoWiggleTimer = setTimeout(() => (logoWiggle.value = false), 700)
}
</script>

<template>
  <div class="login-page">
    <!-- 氛围光层：漂移 + 鼠标视差（纯装饰，不拦截交互） -->
    <div ref="glowA" class="glow glow-a" aria-hidden="true"></div>
    <div ref="glowB" class="glow glow-b" aria-hidden="true"></div>

    <main class="auth-card">
      <!-- 品牌组合（iOS 图标+名称语言）：Logo 徽章 + go-mon 字标一体，替代原标题/副标题 -->
      <div class="brand-lockup">
        <img class="logo-mark" :class="{ wiggle: logoWiggle }" :src="logoSvg" alt="go-mon" title="戳一下" @click="pokeLogo" />
        <span class="brand-name rise" style="animation-delay: 80ms"><b>go</b>-mon</span>
      </div>

      <div v-if="loginError" class="error-msg rise" style="animation-delay: 150ms">{{ loginError }}</div>

      <form @submit.prevent="submit">
        <div class="field rise" style="animation-delay: 160ms">
          <label for="login-username">用户名</label>
          <input id="login-username" v-model="username" type="text" autocomplete="username" />
        </div>

        <div class="field rise" style="animation-delay: 220ms">
          <label for="login-password" :class="{ 'error-label': pwdErr }">密码</label>
          <div class="input-wrapper">
            <input
              id="login-password"
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              autocomplete="current-password"
              :class="{ error: pwdErr }"
            />
            <button type="button" class="toggle-password" :title="showPassword ? '隐藏密码' : '显示密码'" @click="showPassword = !showPassword">
              <svg v-if="!showPassword" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
                <circle cx="12" cy="12" r="3" />
              </svg>
              <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19" />
                <path d="M14.12 14.12a3 3 0 1 1-4.24-4.24" />
                <line x1="1" y1="1" x2="23" y2="23" />
              </svg>
            </button>
          </div>
        </div>

        <button type="submit" class="btn-login rise" :class="{ ok: loginOk }" :disabled="busy" style="animation-delay: 280ms">
          {{ loginOk ? '✓ 登录成功' : busy ? '登录中…' : '登 录' }}
        </button>
      </form>
    </main>
    <!-- 构建版本（F-7 版本统一基建）：构建时经 VITE_BUILD_VERSION 注入（Makefile/Dockerfile），未注入显示 dev -->
    <p class="build-ver">Go-mon {{ BUILD_VERSION }}</p>
  </div>
</template>

<style scoped>
/* Apple 设计语言：连续柔和背景（无分栏拼接）、白色浮起卡片、填充式圆角输入框 */
.login-page {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--bg);
}

/* ---- 氛围光层：双光晕（品牌蓝/辅紫）缓慢漂移 + 鼠标视差（JS 轻推） ----
   旧版角色舞台的「活的背景」延续：改为纯氛围层，克制的低透明度长循环 */
.glow {
  position: fixed;
  border-radius: 50%;
  filter: blur(90px);
  pointer-events: none;
  z-index: 0;
  will-change: transform;
}
.glow-a {
  top: -12%;
  left: -6%;
  width: 560px;
  height: 560px;
  background: color-mix(in srgb, var(--accent) 13%, transparent);
  animation: drift-a 26s ease-in-out infinite alternate;
}
.glow-b {
  bottom: -16%;
  right: -8%;
  width: 620px;
  height: 620px;
  background: color-mix(in srgb, #7c52ff 11%, transparent);
  animation: drift-b 32s ease-in-out infinite alternate;
}
@keyframes drift-a {
  from { translate: 0 0; }
  to { translate: 90px 60px; }
}
@keyframes drift-b {
  from { translate: 0 0; }
  to { translate: -80px -70px; }
}
/* 视差叠加在漂移之上：translate 属性归 CSS 动画，JS 用 transform 不冲突 */
.auth-card { z-index: 1; }

.auth-card {
  width: 100%;
  max-width: 420px;
  background: var(--bg-panel);
  border: 1px solid var(--border);
  border-radius: 20px;
  padding: 44px 40px 36px;
  box-shadow: 0 12px 44px rgba(0, 0, 0, 0.10);
  animation: card-in 0.45s cubic-bezier(0.22, 1, 0.36, 1);
}
@keyframes card-in {
  from { opacity: 0; transform: translateY(16px) scale(0.985); }
}

/* 分级入场：logo → 标题 → 表单逐项浮现（40-60ms 步进，Apple 式节奏感） */
.logo-mark { animation: logo-pop 0.5s cubic-bezier(0.34, 1.56, 0.64, 1) both; }
.rise { animation: rise-in 0.4s cubic-bezier(0.22, 1, 0.36, 1) both; }
@keyframes logo-pop {
  from { opacity: 0; transform: scale(0.6); }
}
@keyframes rise-in {
  from { opacity: 0; transform: translateY(8px); }
}

.logo-mark {
  display: block;
  width: 64px;
  height: 64px;
  margin: 0 auto 20px;
  border-radius: 16px;
  box-shadow: 0 8px 28px rgba(12, 28, 51, 0.20);
  cursor: pointer;
  transition: transform 0.25s cubic-bezier(0.34, 1.56, 0.64, 1), box-shadow 0.25s;
}
/* 悬停轻微抬起；点击摇摆小彩蛋（旧版「戳角色」交互的遗痕） */
.logo-mark:hover { transform: translateY(-3px) scale(1.04); box-shadow: 0 10px 28px rgba(12, 28, 51, 0.24); }
.logo-mark.wiggle { animation: logo-wiggle 0.65s cubic-bezier(0.36, 0.07, 0.19, 0.97); }
@keyframes logo-wiggle {
  0%, 100% { rotate: 0deg; }
  25% { rotate: -8deg; }
  50% { rotate: 7deg; }
  75% { rotate: -3deg; }
}
/* 品牌组合：徽章 + go-mon 字标纵向排列（iOS 桌面图标+名称语言） */
.brand-lockup {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  margin-bottom: 30px;
}
.brand-name {
  font-size: 21px;
  font-weight: 700;
  letter-spacing: -0.2px;
  color: var(--text);
  line-height: 1;
}
.brand-name b { color: var(--accent); }
.error-msg {
  padding: 10px 14px;
  font-size: 13px;
  color: var(--err);
  background: color-mix(in srgb, var(--err) 8%, transparent);
  border: 1px solid color-mix(in srgb, var(--err) 22%, transparent);
  border-radius: 10px;
  margin-bottom: 18px;
}

.field { margin-bottom: 18px; }
.field label {
  display: block;
  font-size: 13px;
  font-weight: 500;
  color: var(--text-dim);
  margin-bottom: 7px;
  transition: color 0.2s, transform 0.2s;
}
/* 输入聚焦反馈联动：标签同步点亮为品牌色并轻抬（iOS 表单聚焦语言） */
.field:focus-within label { color: var(--accent); transform: translateY(-1px); }
.field label.error-label { color: var(--err) !important; }
.input-wrapper { position: relative; }
.field input {
  width: 100%;
  height: 46px;
  box-sizing: border-box;
  background: var(--bg-input);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 0 42px 0 14px;
  font-size: 15px;
  color: var(--text);
  outline: none;
  transition: border-color 0.2s, box-shadow 0.2s;
}
.field input:focus {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}
.field input.error {
  border-color: var(--err);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--err) 14%, transparent);
}
.toggle-password {
  position: absolute;
  right: 6px;
  top: 50%;
  transform: translateY(-50%);
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-dim);
  padding: 7px;
  border-radius: 8px;
  transition: color 0.2s;
  display: inline-flex;
}
.toggle-password:hover { color: var(--text); }

/* 主按钮：品牌色填充 + 12px 圆角（iOS 大按钮语言），按压轻微回缩；
   悬停时一道柔光自左向右扫过（::after 高光层，克制的 sheen） */
.btn-login {
  position: relative;
  overflow: hidden;
  width: 100%;
  height: 48px;
  margin-top: 6px;
  border: none;
  border-radius: 12px;
  background: var(--accent);
  color: #fff;
  font-size: 15px;
  font-weight: 600;
  letter-spacing: 0.2px;
  cursor: pointer;
  transition: background 0.2s, transform 0.12s, box-shadow 0.2s;
}
.btn-login::after {
  content: '';
  position: absolute;
  top: 0;
  left: -70%;
  width: 45%;
  height: 100%;
  background: linear-gradient(105deg, transparent, rgba(255, 255, 255, 0.35), transparent);
  transform: skewX(-18deg);
  transition: left 0.55s ease;
  pointer-events: none;
}
.btn-login:hover:not(:disabled)::after { left: 130%; }
.btn-login:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 88%, #000);
  box-shadow: 0 6px 18px var(--accent-soft);
}
.btn-login:active:not(:disabled) { transform: scale(0.985); }
.btn-login:disabled { opacity: 0.65; cursor: not-allowed; }
.btn-login.ok { background: #15803d; }

/* 构建版本角标：右下角小字，低调半透明 */
.build-ver {
  position: fixed;
  right: 14px;
  bottom: 10px;
  font-size: 12px;
  color: var(--text-dim);
  opacity: 0.65;
  user-select: none;
}

@media (max-width: 480px) {
  .auth-card { padding: 34px 24px 28px; border-radius: 16px; }
}

/* 无障碍降级：偏好减少动态效果时关停所有装饰性动效（入场瞬间完成、光晕静止） */
@media (prefers-reduced-motion: reduce) {
  .glow-a, .glow-b { animation: none; }
  .auth-card, .logo-mark, .rise { animation-duration: 0.01ms !important; animation-delay: 0ms !important; }
  .logo-mark, .btn-login { transition: none; }
  .btn-login::after { display: none; }
}
</style>
