<script setup>
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { useRouter } from 'vue-router'
import { api } from './api/index.js'
import { auth } from './store/auth.js'
import { themeStore } from './store/theme.js'
import { toast } from './toast.js'
import Toast from './components/Toast.vue'
import Dialog from './components/Dialog.vue'
import NotificationBell from './components/NotificationBell.vue'
import BackToTop from './components/BackToTop.vue'
import IconGlyph from './components/IconGlyph.vue'
import { markInvalidFields } from './composables/useFormErrors.js'

themeStore.init()
const router = useRouter()
// 主题按钮提示：说明当前模式并提示下一次点击的结果（循环：自动→亮→暗→自动）
const themeModeTitle = computed(() => {
  const cur = themeStore.current === 'dark' ? '暗色' : '亮色'
  const next = { auto: '亮色', light: '暗色', dark: '自动' }[themeStore.mode]
  return `当前${themeStore.mode === 'auto' ? `自动（${cur}）` : cur}，点击切换${next}`
})

// 构建版本徽标（F-7 版本统一基建）：登录后从 /api/version 拉取 hub 构建版本
// （需登录端点，版本号不对匿名暴露）；失败静默（未登录/请求异常时徽标隐藏）。
const hubVersion = ref('')
const hubBuildTime = ref('')
watch(() => auth.loggedIn, (on) => {
  if (!on) { hubVersion.value = ''; hubBuildTime.value = ''; return }
  api.version().then((v) => {
    hubVersion.value = v.version || ''
    hubBuildTime.value = v.build_time || ''
  }).catch(() => {}) // 静默：徽标不展示即可，不打扰使用
}, { immediate: true })
const showPassword = ref(false)
const showConfig = ref(false)
const showSettings = ref(false)
const showProfile = ref(false)

// 导航「告警」计数角标：活跃告警数（P2）。SSE 无告警事件，采用轻量轮询 60s，
// 有 alerts:read 权限才拉取；失败静默（角标保持上次值）。
const alertCount = ref(0)
let alertTimer = null
async function refreshAlertCount() {
  try { alertCount.value = (await api.listActiveAlerts()).length } catch { /* 静默 */ }
}
onMounted(() => {
  if (!auth.hasPerm('alerts:read')) return
  refreshAlertCount()
  alertTimer = setInterval(refreshAlertCount, 60000)
})
onBeforeUnmount(() => clearInterval(alertTimer))
const pw = ref({ old: '', next1: '', next2: '' })
const pwError = ref('')
const pwOk = ref(false)
let closeTimer = null

// 下拉整体显隐：子项全部无权限时连按钮一起隐藏（显隐仅体验层，服务端才是权限边界）
const canConfig = computed(() => auth.hasPerm('templates:read') || auth.hasPerm('macros:read') || auth.hasPerm('topology:manage') || auth.hasPerm('devices:read'))
const canSettings = computed(() => auth.hasPerm('users:manage') || auth.hasPerm('settings:manage') || auth.hasPerm('logs:read'))

async function logout() {
  await api.logout().catch(() => {})
  auth.loggedIn = false
  location.href = '/login'
}

async function changePassword() {
  pwError.value = ''
  // 本地校验（与全站表单统一）：必填/长度/一致性，红框定位 + 吸底汇总条
  const errors = []
  if (!pw.value.old) errors.push({ selector: '#pw-old', msg: '请输入当前密码' })
  if (!pw.value.next1 || pw.value.next1.length < 8) errors.push({ selector: '#pw-next1', msg: '新密码至少 8 位' })
  if (!pw.value.next2) errors.push({ selector: '#pw-next2', msg: '请再次输入新密码' })
  else if (pw.value.next1 && pw.value.next1 !== pw.value.next2) errors.push({ selector: '#pw-next2', msg: '两次输入的新密码不一致' })
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    pwError.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`
    return
  }
  try {
    await api.changePassword(pw.value.old, pw.value.next1)
    pwOk.value = true
    toast.success('密码已更新')
    setTimeout(() => { showPassword.value = false; pwOk.value = false; pw.value = { old: '', next1: '', next2: '' } }, 1200)
  } catch (e) { pwError.value = e.message }
}

function closeAll() {
  clearTimeout(closeTimer)
  closeTimer = setTimeout(() => { showConfig.value = false; showSettings.value = false; showProfile.value = false }, 150)
}
// 下拉互斥展开：打开一个先收起其余。按钮位于 .dropdown-wrap（@click.stop）内不冒泡到
// document 的 closeAll，若不手动互斥，点开「设置」后再点「配置」两张卡片会叠加。
function toggleDropdown(which) {
  clearTimeout(closeTimer)
  showConfig.value = which === 'config' ? !showConfig.value : false
  showSettings.value = which === 'settings' ? !showSettings.value : false
  showProfile.value = which === 'profile' ? !showProfile.value : false
}
// 滚动边缘效果（iOS 导航栏同款）：页面在顶部时顶栏/二级导航全透明与背景同色
function updateScrollEdge() { document.body.classList.toggle('is-scrolled', window.scrollY > 8) }

// Esc 立即收起全部下拉（与点击空白一致，但不延迟）
function onKeydown(e) {
  if (e.key !== 'Escape') return
  clearTimeout(closeTimer)
  showConfig.value = false; showSettings.value = false; showProfile.value = false
}
onMounted(() => {
  document.addEventListener('click', closeAll)
  document.addEventListener('keydown', onKeydown)
  window.addEventListener('scroll', updateScrollEdge, { passive: true })
  updateScrollEdge()
})
onBeforeUnmount(() => {
  document.removeEventListener('click', closeAll)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('scroll', updateScrollEdge)
  document.body.classList.remove('is-scrolled')
  clearTimeout(closeTimer)
})
</script>

<template>
  <header v-if="$route.path !== '/login'" class="app-header">
    <span class="logo"><i class="live-dot" aria-hidden="true"></i><b>go</b>-mon</span>

    <!-- 菜单按权限显隐（体验层优化，服务端 403 才是真正的权限边界） -->
    <nav class="main-nav">
      <!-- 功能分区（参照 Zabbix 三段式：监控观察 / 资产拓扑 / 配置系统），告警前移贴近设备；
           无权限项渲染禁用占位而非消失，防止导航布局跳动 -->
      <router-link v-if="auth.hasPerm('devices:read')" to="/dashboard">总览</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">总览</span>
      <router-link v-if="auth.hasPerm('devices:read')" to="/devices">设备</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">设备</span>
      <router-link v-if="auth.hasPerm('devices:read')" to="/latest">最新数据</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">最新数据</span>
      <router-link v-if="auth.hasPerm('alerts:read')" to="/alerts">告警<span v-if="alertCount" class="nav-badge">{{ alertCount > 99 ? '99+' : alertCount }}</span></router-link>
      <span v-else class="nav-item-disabled" title="权限不足">告警</span>
      <router-link v-if="auth.hasPerm('reports:send')" to="/reports">报表</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">报表</span>
      <span class="nav-sep" />
      <router-link v-if="auth.hasPerm('topology:read')" to="/topology">拓扑</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">拓扑</span>
      <router-link v-if="auth.hasPerm('discovery:manage')" to="/discover">发现</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">发现</span>
      <router-link v-if="auth.hasPerm('agents:read')" to="/agents">Agent</router-link>
      <span v-else class="nav-item-disabled" title="权限不足">Agent</span>
      <span class="nav-sep" />

      <!-- 配置下拉：模板/卡片模板/全局变量（含拓扑图标管理，均为资产类配置） -->
      <div v-if="canConfig" class="dropdown-wrap" @click.stop>
        <button class="nav-link" :class="{ active: $route.meta.nav === 'config', open: showConfig }" aria-haspopup="menu" :aria-expanded="showConfig" @click="toggleDropdown('config')">
          配置 <span class="caret">▾</span>
        </button>
        <transition name="dropdown">
        <div v-if="showConfig" class="dropdown-menu popup-panel" @click.stop>
          <div class="menu-head">监控资产</div>
          <router-link v-if="auth.hasPerm('templates:read')" to="/templates" class="dropdown-item popup-item" @click="showConfig = false"><IconGlyph name="layers" :size="13" />监控模板</router-link>
          <router-link v-if="auth.hasPerm('macros:read')" to="/global-vars" class="dropdown-item popup-item" @click="showConfig = false"><IconGlyph name="percent" :size="13" />全局宏与正则</router-link>
          <router-link v-if="auth.hasPerm('macros:read')" to="/global-transforms" class="dropdown-item popup-item" @click="showConfig = false"><IconGlyph name="zap" :size="13" />全局转换</router-link>
          <div class="menu-sep" />
          <div class="menu-head">展示资产</div>
          <router-link v-if="auth.hasPerm('templates:read')" to="/card-templates" class="dropdown-item popup-item" @click="showConfig = false"><IconGlyph name="eye" :size="13" />卡片模板</router-link>
          <router-link v-if="auth.hasPerm('topology:manage')" to="/topo-icons" class="dropdown-item popup-item" @click="showConfig = false"><IconGlyph name="wifi" :size="13" />拓扑图标管理</router-link>
        </div>
        </transition>
      </div>

      <!-- 设置下拉：用户管理 / 数据保留 / 日志（系统级管理收敛于此） -->
      <div v-if="canSettings" class="dropdown-wrap" @click.stop>
        <button class="nav-link" :class="{ active: $route.meta.nav === 'settings', open: showSettings }" aria-haspopup="menu" :aria-expanded="showSettings" @click="toggleDropdown('settings')">
          设置 <span class="caret">▾</span>
        </button>
        <transition name="dropdown">
        <div v-if="showSettings" class="dropdown-menu popup-panel" @click.stop>
          <div class="menu-head">访问控制</div>
          <router-link v-if="auth.hasPerm('users:manage')" to="/users" class="dropdown-item popup-item" @click="showSettings = false"><IconGlyph name="info" :size="13" />用户管理</router-link>
          <div class="menu-sep" />
          <div class="menu-head">系统</div>
          <router-link v-if="auth.hasPerm('settings:manage')" to="/global-config" class="dropdown-item popup-item" @click="showSettings = false"><IconGlyph name="edit" :size="13" />全局配置</router-link>
          <router-link v-if="auth.hasPerm('settings:manage')" to="/settings" class="dropdown-item popup-item" @click="showSettings = false"><IconGlyph name="clock" :size="13" />数据保留</router-link>
          <router-link v-if="auth.hasPerm('logs:read')" to="/logs" class="dropdown-item popup-item" @click="showSettings = false"><IconGlyph name="download" :size="13" />日志</router-link>
        </div>
        </transition>
      </div>
    </nav>

    <span class="spacer" />

    <NotificationBell />
    <!-- 构建版本信息移入个人中心菜单（顶栏降噪）；登录后从 /api/version 拉取 -->
    <!-- 顶栏三图标统一 SVG 线性风格（16px，feather 风格与铃铛同源），尺寸/描边一致 -->
    <button class="icon-btn" :title="themeModeTitle" @click="themeStore.toggle()">
      <svg v-if="themeStore.mode === 'auto'" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
        <!-- 自动：显示器（跟随系统偏好） -->
        <rect x="2" y="3" width="20" height="14" rx="2" ry="2" />
        <line x1="8" y1="21" x2="16" y2="21" /><line x1="12" y1="17" x2="12" y2="21" />
      </svg>
      <svg v-else-if="themeStore.current === 'dark'" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
        <circle cx="12" cy="12" r="5" />
        <line x1="12" y1="1" x2="12" y2="3" /><line x1="12" y1="21" x2="12" y2="23" />
        <line x1="4.22" y1="4.22" x2="5.64" y2="5.64" /><line x1="18.36" y1="18.36" x2="19.78" y2="19.78" />
        <line x1="1" y1="12" x2="3" y2="12" /><line x1="21" y1="12" x2="23" y2="12" />
        <line x1="4.22" y1="19.78" x2="5.64" y2="18.36" /><line x1="18.36" y1="5.64" x2="19.78" y2="4.22" />
      </svg>
      <svg v-else width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
        <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
      </svg>
    </button>

    <!-- 个人中心：改密 + 退出（右对齐，避免溢出屏幕） -->
    <div class="dropdown-wrap profile-wrap" @click.stop>
      <button class="icon-btn" title="个人中心" aria-haspopup="menu" :aria-expanded="showProfile" @click="toggleDropdown('profile')">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
          <circle cx="12" cy="12" r="3" />
          <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z" />
        </svg>
      </button>
      <transition name="dropdown">
        <div v-if="showProfile" class="dropdown-menu profile-menu popup-panel" @click.stop>
          <div class="menu-head">Go-mon <span class="menu-ver">{{ hubVersion || '' }}</span><span v-if="hubBuildTime" class="menu-ver-sub">构建 {{ hubBuildTime }}</span></div>
          <div class="menu-sep" />
          <button class="dropdown-item popup-item" @click="showPassword = true; showProfile = false">修改密码</button>
          <button class="dropdown-item popup-item danger" @click="logout">退出登录</button>
        </div>
      </transition>
    </div>
  </header>

  <!-- 页面切换过渡：淡出旧页 + 新页轻微上浮淡入（out-in 避免双页重叠跳动） -->
  <router-view v-slot="{ Component }">
    <transition name="page" mode="out-in">
      <component :is="Component" />
    </transition>
  </router-view>
  <Toast />
  <!-- 全局返回顶部浮标：页面滚动超过 360px 后右下角淡入（登录页也适用，无干扰） -->
  <BackToTop />

  <Dialog :open="showPassword" title="修改密码" persistent @close="showPassword = false">
    <!-- novalidate：关闭原生校验气泡，统一走本地校验（红框 + 定位 + 吸底汇总条） -->
    <form id="pw-form" novalidate @submit.prevent="changePassword">
      <label class="field"><span>当前密码</span><input id="pw-old" v-model="pw.old" type="password" autocomplete="current-password" required /></label>
      <label class="field"><span>新密码（至少 8 位）</span><input id="pw-next1" v-model="pw.next1" type="password" autocomplete="new-password" required minlength="8" /></label>
      <label class="field"><span>确认新密码</span><input id="pw-next2" v-model="pw.next2" type="password" autocomplete="new-password" required minlength="8" /></label>
      <p v-if="pwOk" class="hint">密码已更新 ✓</p>
    </form>
    <template #actions>
      <!-- 汇总条在吸底操作栏内（换行占整行），保存失败时滚动全程可见 -->
      <p v-if="pwError" class="error-banner">{{ pwError }}</p>
      <button type="button" @click="showPassword = false">取消</button>
      <button type="submit" form="pw-form" class="primary" style="margin-left: 8px">保存</button>
    </template>
  </Dialog>
</template>

<style scoped>
.main-nav { display: flex; gap: 2px; align-items: center; }
.main-nav a, .nav-link {
  /* 与 styles.css 顶栏导航同步提亮（--text-dim 暗色小字对比不足） */
  color: color-mix(in srgb, var(--text) 80%, var(--bg));
  padding: 6px 14px;
  /* 胶囊分段控件式（与 styles.css 顶栏导航同语言） */
  border-radius: 999px;
  font-size: 13px;
  background: none;
  border: none;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  transition: color 0.15s, background 0.15s;
}
.main-nav a:hover, .nav-link:hover { color: var(--text); background: var(--bg-hover); text-decoration: none; }
.main-nav a.router-link-active, .nav-link.active { color: var(--accent); background: var(--accent-soft); font-weight: 600; box-shadow: 0 0 16px var(--accent-soft), inset 0 0 0 1px color-mix(in srgb, var(--accent) 28%, transparent); }
.caret { font-size: 10px; display: inline-block; transition: transform 0.18s ease; }
/* 下拉展开时箭头翻转（0.18s 标准缓动） */
.nav-link.open .caret { transform: rotate(180deg); }
/* logo 实时采集状态点：呼吸动画（NOC「在线」隐喻，Beszel/Grafana 惯例的克制循环动效） */
.live-dot {
  width: 7px; height: 7px; border-radius: 50%; flex: none;
  background: var(--ok); box-shadow: 0 0 6px var(--ok);
  display: inline-block; margin-right: 7px; vertical-align: 1px;
  animation: live-pulse 2.4s ease-in-out infinite;
}
@keyframes live-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }

.dropdown-wrap { position: relative; }
.profile-wrap { margin-left: 2px; }
/* 导航「告警」活跃计数角标：红胶囊小号，99+ 封顶 */
.nav-badge {
  margin-left: 5px;
  min-width: 16px;
  height: 16px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--err);
  color: #fff;
  font-size: 10.5px;
  font-weight: 700;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  vertical-align: 1px;
}
/* 分区分隔（Zabbix 三段式导航惯例）：hairline 竖线，移动端隐藏 */
.nav-sep { width: 1px; height: 16px; background: var(--border); flex: none; margin: 0 4px; align-self: center; }
/* 无权限项禁用占位：与导航项同宽同字号，保持布局稳定（服务端才是权限边界） */
.nav-item-disabled {
  padding: 6px 14px;
  font-size: 13px;
  border-radius: 999px;
  color: var(--text);
  opacity: 0.35;
  cursor: not-allowed;
  user-select: none;
  white-space: nowrap;
}
@media (max-width: 768px) { .nav-sep { display: none; } }
/* 下拉项内嵌 13px 图标：淡化 + 不参与换行（feather 线性与铃铛同源） */
.dropdown-item :deep(svg) { flex: none; opacity: 0.72; }
/* 下拉分组头 + hairline 分隔（Apple 菜单惯例：小号灰字组名轻引导，不做大标题） */
.menu-head {
  padding: 8px 14px 3px;
  font-size: 11px;
  font-weight: 600;
  color: var(--text-dim);
  letter-spacing: 0.4px;
  user-select: none;
}
.menu-ver { color: var(--text); font-weight: 600; }
.menu-ver-sub { margin-left: 6px; font-weight: 400; opacity: 0.75; }
.menu-sep {
  height: 1px;
  margin: 5px 8px;
  background: var(--border);
}
.dropdown-menu {
  position: absolute;
  left: 0;
  top: calc(100% + 6px);
  min-width: 160px;
  z-index: 120;
  padding: 4px 0;
}
/* 配置下拉右对齐 */
.main-nav .dropdown-wrap:last-child .dropdown-menu { left: auto; right: 0; }
/* 个人中心下拉右对齐（避免溢出屏幕） */
.profile-menu { left: auto; right: 0; }
.dropdown-item {
  display: flex; align-items: center; width: 100%;
  padding: 8px 14px; background: none; border: none;
  color: var(--text); font-size: 13px; cursor: pointer;
  height: auto; text-align: left; transition: background 0.12s;
}
.dropdown-item:hover { background: var(--bg-hover); text-decoration: none; }
.dropdown-item.danger:hover { color: var(--err); }

.dropdown-enter-active, .dropdown-leave-active { transition: all 0.15s ease; }
.dropdown-enter-from, .dropdown-leave-to { opacity: 0; transform: translateY(-6px); }

/* 页面切换过渡：短促淡入上浮，out-in 模式下旧页快速淡出 */
.page-enter-active { transition: opacity 0.22s cubic-bezier(0.2, 0.8, 0.2, 1), transform 0.22s cubic-bezier(0.2, 0.8, 0.2, 1); }
.page-leave-active { transition: opacity 0.14s ease; }
.page-enter-from { opacity: 0; transform: translateY(6px); }
.page-leave-to { opacity: 0; }

@media (max-width: 768px) {
  /* 导航单行横向滚动（滚动条隐藏 + 两端渐隐提示）：顶栏高度恒定 44px，
     page-head 吸顶停靠点重新可预测（styles.css 同步恢复移动端吸顶） */
  .main-nav {
    flex-wrap: nowrap;
    overflow-x: auto;
    scrollbar-width: none;
    min-width: 0;
    mask-image: linear-gradient(90deg, transparent 0, #000 14px, #000 calc(100% - 14px), transparent 100%);
    -webkit-mask-image: linear-gradient(90deg, transparent 0, #000 14px, #000 calc(100% - 14px), transparent 100%);
  }
  .main-nav::-webkit-scrollbar { display: none; }
  .main-nav a, .nav-link { padding: 4px 7px; font-size: 12px; white-space: nowrap; }
  .dropdown-menu { right: 0; left: auto; min-width: 140px; }
  .app-header { padding: 0 10px; gap: 6px; }
  .app-header .logo { font-size: 13px; flex: none; }
  .app-header .spacer { display: none; }
}
@media (max-width: 480px) {
  .main-nav { gap: 0; }
  .main-nav a, .nav-link { padding: 3px 5px; font-size: 11px; }
}
</style>
