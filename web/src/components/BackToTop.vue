<script setup>
// BackToTop：全局返回顶部浮标（参考 GitHub / Grafana 通行做法）。
// 页面滚动超过一屏的约 1/3（360px）后淡入右下角，点击平滑滚动回顶；
// 弹窗打开时被遮罩自然盖住（z-index 低于弹窗层），不影响任何页面布局。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import IconGlyph from './IconGlyph.vue'

// 阈值：滚动 360px（约三分之一屏）才出现，短页面/表格小滚动不干扰
const THRESHOLD = 360
const visible = ref(false)
let onScroll = null

function toTop() {
  window.scrollTo({ top: 0, behavior: 'smooth' })
}

onMounted(() => {
  onScroll = () => { visible.value = window.scrollY > THRESHOLD }
  onScroll()
  window.addEventListener('scroll', onScroll, { passive: true })
})

onBeforeUnmount(() => {
  if (onScroll) window.removeEventListener('scroll', onScroll)
})
</script>

<template>
  <button class="back-to-top" :class="{ show: visible }" type="button" aria-label="返回顶部" title="返回顶部" @click="toTop">
    <IconGlyph name="arrow-up" :size="17" />
  </button>
</template>
