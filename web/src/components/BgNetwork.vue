<script setup>
// 背景动效：粒子星链（canvas 绘制）。漂移粒子 + 近距连线（plexus 效果），
// 粒子数按面积自适应；跟随主题 accent 色（每 2s 轻量重读，切换主题无需刷新）；
// prefers-reduced-motion 时只静态绘制一帧。随父组件挂载/卸载自动启停。
import { onMounted, onBeforeUnmount, ref } from 'vue'

const cv = ref(null)
let ctx = null
let raf = 0
let parts = []
let W = 0
let H = 0
let accentRGB = [46, 141, 255]
let tick = 0
let reduced = false

const LINK = 130 // 连线距离阈值（px）

// readAccent 从根元素 CSS 变量读取 accent 并解析为 RGB（解析失败沿用旧值）
function readAccent() {
  const v = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()
  const m = /^#([0-9a-f]{6})$/i.exec(v)
  if (!m) return
  const n = parseInt(m[1], 16)
  accentRGB = [(n >> 16) & 255, (n >> 8) & 255, n & 255]
}

// resize 同步画布尺寸与 DPR，并按面积重撒粒子
function resize() {
  const c = cv.value
  if (!c) return
  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  W = c.clientWidth
  H = c.clientHeight
  c.width = Math.max(1, W * dpr)
  c.height = Math.max(1, H * dpr)
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  const n = Math.min(90, Math.max(30, Math.round((W * H) / 26000)))
  parts = Array.from({ length: n }, () => ({
    x: Math.random() * W,
    y: Math.random() * H,
    vx: (Math.random() - 0.5) * 0.32,
    vy: (Math.random() - 0.5) * 0.32,
    r: Math.random() * 1.3 + 0.7,
  }))
}

// drawFrame 推进一帧：粒子漂移（边缘环绕）+ 近距连线 + 粒子点
function drawFrame() {
  ctx.clearRect(0, 0, W, H)
  const [r, g, b] = accentRGB
  for (const p of parts) {
    p.x += p.vx
    p.y += p.vy
    if (p.x < -20) p.x = W + 20
    else if (p.x > W + 20) p.x = -20
    if (p.y < -20) p.y = H + 20
    else if (p.y > H + 20) p.y = -20
  }
  ctx.lineWidth = 1
  for (let i = 0; i < parts.length; i++) {
    const a = parts[i]
    for (let j = i + 1; j < parts.length; j++) {
      const q = parts[j]
      const dx = a.x - q.x
      const dy = a.y - q.y
      const d2 = dx * dx + dy * dy
      if (d2 < LINK * LINK) {
        const t = 1 - Math.sqrt(d2) / LINK
        ctx.strokeStyle = `rgba(${r},${g},${b},${(t * 0.2).toFixed(3)})`
        ctx.beginPath()
        ctx.moveTo(a.x, a.y)
        ctx.lineTo(q.x, q.y)
        ctx.stroke()
      }
    }
  }
  for (const p of parts) {
    ctx.fillStyle = `rgba(${r},${g},${b},0.45)`
    ctx.beginPath()
    ctx.arc(p.x, p.y, p.r, 0, Math.PI * 2)
    ctx.fill()
  }
}

// loop 主循环：约每 120 帧重读一次主题色
function loop() {
  drawFrame()
  if (++tick % 120 === 0) readAccent()
  raf = requestAnimationFrame(loop)
}

function onResize() {
  resize()
  if (reduced) drawFrame() // 静态模式下窗口变化重画一帧
}

onMounted(() => {
  const c = cv.value
  if (!c) return
  ctx = c.getContext('2d')
  readAccent()
  resize()
  reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  window.addEventListener('resize', onResize)
  if (reduced) drawFrame()
  else raf = requestAnimationFrame(loop)
})

onBeforeUnmount(() => {
  cancelAnimationFrame(raf)
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <canvas ref="cv" class="bg-net"></canvas>
</template>

<style scoped>
.bg-net {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  display: block;
}
</style>
