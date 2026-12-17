<script setup>
// Toast：全局统一通知组件（成功/失败/信息），替代 alert()。
// 用法：import { toast } from './toast.js'; toast.success('...'); toast.error('...');
import { toastState } from '../toast.js'
</script>

<template>
  <Teleport to="body">
    <transition-group name="toast" tag="div" class="toast-container">
      <div v-for="t in toastState.items" :key="t.id" class="toast-item" :class="t.type">
        <span class="toast-icon">{{ t.type === 'success' ? '✓' : t.type === 'error' ? '✗' : 'ℹ' }}</span>
        <span class="toast-text">{{ t.message }}</span>
      </div>
    </transition-group>
  </Teleport>
</template>

<style>
.toast-container {
  position: fixed;
  top: 64px;
  right: 20px;
  z-index: 200;
  display: flex;
  flex-direction: column;
  gap: 10px;
  pointer-events: none;
}
.toast-item {
  display: flex;
  align-items: center;
  gap: 10px;
  background: var(--bg-panel);
  border: 1px solid var(--border-strong);
  border-left: 3px solid var(--text-dim);
  border-radius: var(--radius);
  box-shadow: var(--shadow-md);
  padding: 12px 18px;
  min-width: 240px;
  max-width: 400px;
  font-size: 13.5px;
  color: var(--text);
}
.toast-item.success { border-left-color: var(--ok); }
.toast-item.error { border-left-color: var(--err); }
.toast-item.info { border-left-color: var(--accent); }
.toast-icon { font-weight: 700; flex: none; }
.toast-item.success .toast-icon { color: var(--ok); }
.toast-item.error .toast-icon { color: var(--err); }
.toast-item.info .toast-icon { color: var(--accent); }
.toast-text { flex: 1; word-break: break-all; }

.toast-enter-active, .toast-leave-active { transition: all 0.25s ease; }
.toast-enter-from { opacity: 0; transform: translateX(30px); }
.toast-leave-to { opacity: 0; transform: translateX(30px); }

/* 移动端：贴底展示（顶部两行导航占位更高，贴底不遮挡内容，且避让底部安全区） */
@media (max-width: 768px) {
  .toast-container {
    top: auto;
    bottom: calc(16px + env(safe-area-inset-bottom, 0px));
    left: 12px;
    right: 12px;
    align-items: stretch;
  }
  .toast-item { min-width: 0; max-width: 100%; }
}

/* 拓扑图沉浸页（body.topo-immersive）：toast 移至右下——原右上位置恰好压住顶部工具条按钮
（topo-head top:66px），提示期间按钮被遮挡无法点击；右下为画布空白区，无交互元素。
仅桌面端生效，移动端仍走上方贴底规则 */
@media (min-width: 769px) {
  body.topo-immersive .toast-container {
    top: auto;
    bottom: 20px;
  }
  body.topo-immersive .toast-enter-from,
  body.topo-immersive .toast-leave-to {
    transform: translateY(20px);
  }
}
</style>
