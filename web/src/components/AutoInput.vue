<script setup>
// AutoInput：自适应高度的输入框（contenteditable 方案）。
// 默认单行高度与普通 input 一致，内容超出时自动换行增高，删除后自然恢复。
// 用 contenteditable div 替代 textarea，天然无滚动条、高度自适应。
import { ref, watch, onMounted, nextTick } from 'vue'

const props = defineProps({
  modelValue: { type: String, default: '' },
  placeholder: { type: String, default: '' },
})
const emit = defineEmits(['update:modelValue'])

const el = ref(null)

// 外部值变化时同步到 DOM（避免光标跳动，仅在值不同时更新）
watch(() => props.modelValue, (v) => {
  if (el.value && el.value.innerText !== v) {
    el.value.innerText = v || ''
  }
})

function onInput() {
  emit('update:modelValue', el.value.innerText)
}

onMounted(() => {
  if (props.modelValue && el.value) {
    el.value.innerText = props.modelValue
  }
})
</script>

<template>
  <div
    ref="el"
    class="auto-input"
    contenteditable="true"
    spellcheck="false"
    :data-ph="placeholder"
    @input="onInput"
  ></div>
</template>

<style scoped>
.auto-input {
  /* 与全局 input 完全一致的尺寸/字体/边框/圆角 */
  background: var(--bg-input);
  color: var(--text);
  border: 1px solid var(--border-strong);
  border-radius: calc(var(--radius) - 3px);
  padding: 0 11px;
  font-size: 13px;
  font-family: inherit;
  line-height: 34px;
  min-height: 34px;
  width: 100%;
  box-sizing: border-box;
  overflow-wrap: break-word;
  word-break: break-all;
  white-space: pre-wrap;
  cursor: text;
  transition: border-color 0.12s, box-shadow 0.12s;
}
.auto-input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}
.auto-input:empty::before {
  content: attr(data-ph);
  color: var(--text-dim);
}
</style>
