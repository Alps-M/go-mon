// 主题管理：三态模式（auto 跟随系统 / dark / light），写入 localStorage（整改 D-7）。
// auto 模式实时跟随系统偏好（matchMedia change）；应用主题始终为 dark/light
// 两种取值（styles.css 仅区分这两态），current 为实际生效主题（uPlot 等图表
// 监听 theme-change 事件后用新配色重渲染）。
// store 用 reactive 包装：current/mode 为响应式字段，模板绑定（切换按钮图标等）即时更新。
import { reactive } from 'vue'

function applyTheme(theme) {
  document.documentElement.dataset.theme = theme
  window.dispatchEvent(new CustomEvent('theme-change', { detail: theme }))
}

function systemTheme() {
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

// 主题切换过渡：切换瞬间挂 theme-switching 类（styles.css 内全局颜色属性 0.28s 过渡），
// 350ms 后摘除——常驻过渡会拖慢 hover 等交互，只在切换窗口内生效
let switchTimer = null

export const themeStore = reactive({
  current: 'dark', // 实际生效主题（dark/light，供图表/图标判断）
  mode: 'dark',    // 用户选择模式（auto/dark/light）
  init() {
    this.mode = localStorage.getItem('go-mon-theme') || 'auto'
    // 首次应用不播过渡（App 挂载前 index.html 内联脚本已设好 data-theme 防首帧闪色）
    this.current = this.mode === 'auto' ? systemTheme() : this.mode
    applyTheme(this.current)
    // auto 模式下系统偏好变化实时跟随
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
      if (this.mode === 'auto') {
        this.current = systemTheme()
        applyTheme(this.current)
      }
    })
  },
  apply() {
    const theme = this.mode === 'auto' ? systemTheme() : this.mode
    if (theme === this.current) return // 同主题（auto 跟随解析结果未变）不重播过渡
    const root = document.documentElement
    root.classList.add('theme-switching')
    clearTimeout(switchTimer)
    switchTimer = setTimeout(() => root.classList.remove('theme-switching'), 350)
    this.current = theme
    applyTheme(theme)
  },
  set(mode) {
    this.mode = mode
    localStorage.setItem('go-mon-theme', mode)
    this.apply()
  },
  // 循环切换：自动 → 亮色 → 暗色 → 自动
  toggle() {
    this.set(this.mode === 'auto' ? 'light' : this.mode === 'light' ? 'dark' : 'auto')
  },
})
