<!-- Dialog.vue：统一对话框组件（整改 D-6「小而美」）。
     复用全局 .dialog-mask/.dialog 样式（styles.css），补齐键盘与可访问性：
     - Esc 关闭（persistent 时禁用）+ 遮罩点击关闭
     - 打开时焦点移入对话框、关闭时还原到触发元素
     - role=dialog / aria-modal / aria-label / 关闭按钮 aria-label
     - Teleport 到 body（不受父级 transform/overflow 裁剪影响）
     用法：
       <Dialog :open="show" title="标题" @close="show = false">
         …表单内容…
         <template #actions><button>保存</button></template>
       </Dialog>
     width：''（默认 480）| 'wide'（720）| 'fullscreen'（900，头部固定）——映射既有全局类。
     迁移指南（剩余视图渐进替换）：原 <div class="dialog-mask" @click.self="x=false"><div class="dialog">
     结构整体替换为本组件，h2 标题挪到 title prop，dialog-actions 挪到 #actions 插槽。 -->
<script setup>
import { watch, ref, nextTick, onBeforeUnmount } from 'vue'

const props = defineProps({
  open: Boolean,
  title: String,
  width: { type: String, default: '' },
  persistent: Boolean, // true：不响应 Esc / 遮罩点击（防误触丢失表单）
})
const emit = defineEmits(['close'])

const dlgRef = ref(null)
let prevFocus = null

function onKey(e) {
  if (e.key === 'Escape' && !props.persistent) emit('close')
}

watch(() => props.open, (v) => {
  if (v) {
    prevFocus = document.activeElement
    document.addEventListener('keydown', onKey)
    nextTick(() => dlgRef.value?.focus())
  } else {
    document.removeEventListener('keydown', onKey)
    if (prevFocus?.focus) prevFocus.focus() // 焦点还原到打开前的触发元素
    prevFocus = null
  }
})
onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="dialog-mask" @click.self="!persistent && emit('close')">
      <div
        ref="dlgRef"
        class="dialog"
        :class="width"
        role="dialog"
        aria-modal="true"
        :aria-label="title"
        tabindex="-1"
      >
        <h2 v-if="title">{{ title }}</h2>
        <slot />
        <div v-if="$slots.actions" class="dialog-actions"><slot name="actions" /></div>
      </div>
    </div>
  </Teleport>
</template>
