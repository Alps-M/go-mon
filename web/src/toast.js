// toast.js：全局 Toast 通知状态（被 Toast.vue 渲染，任意组件调用 API 触发）。
import { reactive } from 'vue'

let nextId = 1

export const toastState = reactive({ items: [] })

function push(type, message, duration = 3000) {
  const id = nextId++
  toastState.items.push({ id, type, message })
  setTimeout(() => {
    const idx = toastState.items.findIndex((t) => t.id === id)
    if (idx >= 0) toastState.items.splice(idx, 1)
  }, duration)
}

export const toast = {
  success: (msg, duration) => push('success', msg, duration),
  error: (msg, duration) => push('error', msg, duration || 4000),
  info: (msg, duration) => push('info', msg, duration),
}
