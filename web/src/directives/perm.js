// v-perm 指令：按权限点隐藏无权操作的按钮/控件。
// 用法：v-perm="'devices:manage'"（元素在无该权限时 display:none）。
// 响应式：auth.permissions 变化（登录切换/权限调整）时自动重新求值。
// 注意：这是体验层（隐藏入口），服务端 403 才是安全边界。
import { auth } from '../store/auth.js'

function apply(el, key) {
  if (!key) return
  el.style.display = auth.hasPerm(key) ? '' : 'none'
}

export const permDirective = {
  mounted(el, binding) {
    apply(el, binding.value)
  },
  updated(el, binding) {
    apply(el, binding.value)
  },
}
