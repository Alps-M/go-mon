// confirm.js：全局确认弹窗（Promise API）。
// 用法：import { confirm } from './components/ConfirmDialog.vue'
//       if (!await confirm({ title: '删除设备', message: '...', danger: true })) return
//
// 实现：在 main.js 挂载一个全局 ConfirmDialog 实例，confirm() 调用其 open() 方法。
import { createApp, ref } from 'vue'
import ConfirmDialog from './ConfirmDialog.vue'

let dialogInstance = null

function ensureDialog() {
  if (dialogInstance) return dialogInstance
  const wrapper = document.createElement('div')
  wrapper.id = 'confirm-dialog-root'
  document.body.appendChild(wrapper)
  const app = createApp(ConfirmDialog)
  dialogInstance = app.mount(wrapper)
  return dialogInstance
}

/**
 * confirm 弹出统一的确认弹窗，返回 Promise<boolean>（true=确认, false=取消）。
 * @param {object} opts
 * @param {string} opts.title - 标题（默认"确认操作"）
 * @param {string} opts.message - 提示内容
 * @param {string} opts.confirmText - 确认按钮文字（默认"确认"）
 * @param {string} opts.cancelText - 取消按钮文字（默认"取消"）
 * @param {boolean} opts.danger - 是否危险操作（红色按钮，默认 true）
 */
export function confirm(opts = {}) {
  const dialog = ensureDialog()
  return dialog.open(opts)
}
