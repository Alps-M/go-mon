<script setup>
// Hint：字段/功能描述的悬浮提示图标（对齐 Zabbix 表单 ⓘ 惯例）。
// 「!」圆形小图标，鼠标悬浮或键盘聚焦时弹出气泡显示完整描述——替代直接
// 铺陈的长描述文本，节省版面。
// 气泡 Teleport 到 body 并以 fixed 定位（悬浮层惯例，对齐站内「悬浮图表
// 返回最上」层级语义）：全局最高层级、脱离文档流，不受卡片/面板 overflow
// 裁剪，也不会挤占容器内其他内容；位置按图标视口坐标计算，右缘溢出自动
// 收进视口、下方空间不足时翻转到图标上方。用法：<Hint>描述文本</Hint>。
import { nextTick, onBeforeUnmount, ref } from 'vue'

const iconEl = ref(null)
const popEl = ref(null)
const show = ref(false)
// 初始置于视口外：先渲染出真实尺寸供测量，再定位到目标坐标（避免首帧闪现）。
const style = ref({ top: '-9999px', left: '-9999px' })

// place：按图标当前视口矩形计算气泡坐标。测量先于定位（fixed 定位不改变
// 尺寸，宽度由 max-content + max-width 决定），滚动/缩放期间跟随重定位。
function place() {
  const icon = iconEl.value?.getBoundingClientRect()
  const pop = popEl.value
  if (!icon || !pop) return
  const r = pop.getBoundingClientRect()
  const vw = window.innerWidth
  const vh = window.innerHeight
  let left = icon.left - 6 // 左缘略偏左于图标，视觉上气泡指向图标
  if (left + r.width > vw - 8) left = vw - 8 - r.width
  left = Math.max(8, left)
  let top = icon.bottom + 7
  if (top + r.height > vh - 8) top = Math.max(8, icon.top - r.height - 7)
  style.value = { top: Math.round(top) + 'px', left: Math.round(left) + 'px' }
}

function open() {
  show.value = true
  nextTick(place)
  // capture 捕获容器内部滚动（卡片/面板 overflow 滚动不冒泡到 window 目标）。
  window.addEventListener('scroll', place, true)
  window.addEventListener('resize', place)
}

function close() {
  show.value = false
  window.removeEventListener('scroll', place, true)
  window.removeEventListener('resize', place)
}

onBeforeUnmount(close)
</script>

<template>
  <span
    ref="iconEl"
    class="hint-ic"
    tabindex="0"
    aria-label="查看说明"
    @mouseenter="open"
    @mouseleave="close"
    @focus="open"
    @blur="close"
  >!</span>
  <Teleport to="body">
    <span ref="popEl" v-show="show" class="hint-pop" :style="style"><slot /></span>
  </Teleport>
</template>
