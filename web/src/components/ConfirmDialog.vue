<script setup>
// ConfirmDialog：统一的删除/操作确认弹窗。
// 通过 confirm() 函数以 Promise 形式调用，所有删除/轮换/危险操作统一使用此组件。
// 参考 Beszel 等同类项目的确认弹窗设计：遮罩 + 居中卡片 + 危险按钮高亮。
import { nextTick, ref } from 'vue'

const visible = ref(false)
const title = ref('')
const message = ref('')
const confirmText = ref('确认')
const cancelText = ref('取消')
const danger = ref(false)
// 输入模式（Zabbix acknowledge 风格）：opts.input 存在时显示备注输入框，
// 确认 resolve 输入字符串、取消 resolve null；普通模式确认 true、取消 false。
const hasInput = ref(false)
const inputValue = ref('')
const inputPlaceholder = ref('')
const inputEl = ref(null)
let resolveFn = null

function open(opts = {}) {
  title.value = opts.title || '确认操作'
  message.value = opts.message || ''
  confirmText.value = opts.confirmText || '确认'
  cancelText.value = opts.cancelText || '取消'
  danger.value = opts.danger !== false
  hasInput.value = !!opts.input
  inputValue.value = opts.input?.value || ''
  inputPlaceholder.value = opts.input?.placeholder || ''
  visible.value = true
  // 输入模式默认聚焦输入框（nextTick 等 DOM 渲染完成）。
  if (hasInput.value) nextTick(() => inputEl.value?.focus())
  return new Promise((resolve) => { resolveFn = resolve })
}

function confirm() {
  visible.value = false
  if (resolveFn) resolveFn(hasInput.value ? inputValue.value : true)
  resolveFn = null
}

function cancel() {
  visible.value = false
  if (resolveFn) resolveFn(hasInput.value ? null : false)
  resolveFn = null
}

defineExpose({ open, confirm, cancel })
</script>

<template>
  <transition name="confirm-fade">
    <div v-if="visible" class="confirm-mask" @click.self="cancel">
      <div class="confirm-dialog" :class="{ danger }">
        <div class="confirm-icon" :class="danger ? 'danger' : 'info'">
          <svg v-if="danger" width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
            <line x1="12" y1="9" x2="12" y2="13" />
            <line x1="12" y1="17" x2="12.01" y2="17" />
          </svg>
          <svg v-else width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <circle cx="12" cy="12" r="10" />
            <line x1="12" y1="16" x2="12" y2="12" />
            <line x1="12" y1="8" x2="12.01" y2="8" />
          </svg>
        </div>
        <div class="confirm-body">
          <h3>{{ title }}</h3>
          <p v-if="message">{{ message }}</p>
          <input
            v-if="hasInput"
            ref="inputEl"
            v-model="inputValue"
            class="confirm-input"
            type="text"
            :placeholder="inputPlaceholder"
            @keydown.enter="confirm"
          />
        </div>
        <div class="confirm-actions">
          <button class="confirm-cancel" @click="cancel">{{ cancelText }}</button>
          <button class="confirm-ok" :class="{ danger }" @click="confirm">{{ confirmText }}</button>
        </div>
      </div>
    </div>
  </transition>
</template>

<style scoped>
.confirm-mask {
  position: fixed; inset: 0;
  background: rgba(0, 0, 0, 0.55);
  display: flex; align-items: center; justify-content: center;
  z-index: 200;
}
.confirm-dialog {
  background: var(--bg-panel);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  box-shadow: 0 12px 40px rgba(0, 0, 0, 0.35);
  padding: 24px;
  width: 400px;
  max-width: calc(100vw - 32px);
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.confirm-dialog.danger { border-color: rgba(239, 68, 68, 0.3); }

.confirm-icon {
  width: 44px; height: 44px; border-radius: 50%;
  display: flex; align-items: center; justify-content: center;
  flex: none;
}
.confirm-icon.danger { background: rgba(239, 68, 68, 0.12); color: var(--err); }
.confirm-icon.info { background: var(--accent-soft); color: var(--accent); }

.confirm-body h3 { margin: 0 0 6px; font-size: 15px; font-weight: 600; }
.confirm-body p { margin: 0; font-size: 13px; color: var(--text-dim); line-height: 1.5; word-break: break-word; white-space: pre-line; }
/* 备注输入框（输入模式）：样式对齐全局表单输入 */
.confirm-input {
  margin-top: 10px; width: 100%; box-sizing: border-box;
  padding: 8px 10px; font-size: 13px;
  background: var(--bg-input); border: 1px solid var(--border-strong);
  color: var(--text); border-radius: calc(var(--radius) - 3px);
}
.confirm-input:focus { outline: none; border-color: var(--accent); }

.confirm-actions { display: flex; gap: 8px; justify-content: flex-end; }
.confirm-cancel {
  padding: 8px 16px; font-size: 13px;
  background: var(--bg-input); border: 1px solid var(--border-strong);
  color: var(--text); border-radius: calc(var(--radius) - 3px); cursor: pointer;
  height: 36px;
}
.confirm-cancel:hover { background: var(--bg-hover); }
.confirm-ok {
  padding: 8px 16px; font-size: 13px;
  background: var(--accent); border: 1px solid var(--accent);
  color: #fff; border-radius: calc(var(--radius) - 3px); cursor: pointer;
  height: 36px;
}
.confirm-ok:hover { filter: brightness(1.1); }
.confirm-ok.danger { background: var(--err); border-color: var(--err); }

.confirm-fade-enter-active, .confirm-fade-leave-active { transition: opacity 0.15s ease; }
.confirm-fade-enter-from, .confirm-fade-leave-to { opacity: 0; }
.confirm-fade-enter-active .confirm-dialog { animation: confirm-pop 0.2s ease; }
@keyframes confirm-pop {
  from { transform: scale(0.95); opacity: 0; }
  to { transform: scale(1); opacity: 1; }
}

@media (max-width: 480px) {
  .confirm-dialog { width: calc(100vw - 24px); padding: 20px; }
}
</style>
