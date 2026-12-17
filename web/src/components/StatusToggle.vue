<script setup>
// StatusToggle 全局启/停切换按钮（对齐 Zabbix 列表原地 Enable/Disable 的交互）。
// 徽标药丸形态：启用=绿、禁用=灰；hover 抬升 + 光圈反馈；异步保存由父组件处理，
// busy 期间通过 disabled 防抖。任何需要列表内启停切换的场景统一使用本组件。
import { computed } from 'vue'

const props = defineProps({
  on: { type: Boolean, required: true }, // 是否启用
  onLabel: { type: String, default: '启用' }, // 启用态文案
  offLabel: { type: String, default: '禁用' }, // 禁用态文案
  disabled: { type: Boolean, default: false }, // 物理禁用（只读场景 / 保存中）
  disabledTip: { type: String, default: '' }, // disabled 时的悬浮提示（如「内置模板只读」）
  name: { type: String, default: '' }, // 对象名（tooltip 组装用，可空）
  size: { type: String, default: '' }, // 可选：sm（更小号的表格内嵌形态）
})
const emit = defineEmits(['toggle'])

const title = computed(() => {
  if (props.disabled) {
    return props.disabledTip || (props.on ? `点击${props.offLabel}` : `点击${props.onLabel}`)
  }
  const obj = props.name ? `「${props.name}」` : ''
  return props.on ? `点击${props.offLabel}${obj}` : `点击${props.onLabel}${obj}`
})
</script>

<template>
  <button
    class="badge status-toggle"
    :class="[on ? 'ok' : 'dim', size === 'sm' ? 'status-toggle-sm' : '']"
    :title="title"
    :disabled="disabled"
    @click="emit('toggle')"
  >
{{ on ? onLabel : offLabel }}
</button>
</template>
