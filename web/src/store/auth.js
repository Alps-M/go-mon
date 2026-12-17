import { reactive } from 'vue'

// auth 是极简的全局会话状态（页面量少，不引入 pinia）。
// RBAC：/api/auth/me 返回 { user_id, username, role, permissions, scope_mode }，
// permissions 为权限点数组（如 ["devices:read"]）或 ["*"]（全权限）。
export const auth = reactive({
  loggedIn: false,
  checked: false,
  username: '',
  role: '',
  permissions: [], // 权限点数组，默认空（未登录 / 旧后端无此字段）

  async check() {
    try {
      const resp = await fetch('/api/auth/me')
      this.loggedIn = resp.ok
      if (resp.ok) {
        const me = await resp.json().catch(() => ({}))
        this.username = me.username || ''
        this.role = me.role || ''
        this.permissions = Array.isArray(me.permissions) ? me.permissions : []
      } else {
        this.reset()
      }
    } catch {
      this.loggedIn = false
      this.reset()
    }
    this.checked = true
  },

  // hasPerm 判断是否拥有某权限点；"*" 通配全部。
  // 防御：permissions 为空（旧会话/旧后端）且 role === 'admin' 时视为全有；
  // 显隐只是体验层，服务端才是真正的权限边界（无权请求会 403）。
  hasPerm(key) {
    if (this.permissions.includes('*')) return true
    if (this.permissions.length === 0 && this.role === 'admin') return true
    return this.permissions.includes(key)
  },

  reset() {
    this.username = ''
    this.role = ''
    this.permissions = []
  },
})
