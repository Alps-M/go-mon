<script setup>
// Sparkline：轻量 SVG 迷你趋势线（参考 Grafana table sparkline cell mode）。
// 接收 points: [{ts, v}]，画一条迷你折线 + 渐变面积，
// 并显示"当前值"与"较上次变化量"（带单位），用于 table 卡 Spark 列。
// 不引第三方库，纯 SVG 路径。
import { computed } from 'vue'

const props = defineProps({
  points: { type: Array, default: () => [] },
  width: { type: Number, default: 80 },
  height: { type: Number, default: 22 },
  color: { type: String, default: '#2e8dff' },
  unit: { type: String, default: '' },
  // lastValue：当前最新值（来自单元格 current_value），用于显示较上次的变化
  lastValue: { type: Number, default: null },
  // stretch：拉伸模式——SVG 用 viewBox + preserveAspectRatio=none，宽度撑满容器
  // （stat 卡里 sparkline 全宽铺底用；坐标按 viewBox 比例缩放，宽比高敏感度低）。
  stretch: { type: Boolean, default: false },
  // showDelta：是否显示"较上次变化量"角标（stat 卡 beszel 形态隐藏，table 列显示）。
  showDelta: { type: Boolean, default: true },
})

const path = computed(() => {
  const pts = (props.points || []).filter((p) => p.v != null)
  if (pts.length < 2) return { line: '', area: '', hasData: false }
  const xs = pts.map((p) => p.ts)
  const vs = pts.map((p) => p.v)
  const minX = Math.min(...xs), maxX = Math.max(...xs)
  let minV = Math.min(...vs), maxV = Math.max(...vs)
  if (maxV === minV) maxV = minV + 1 // 单值拉平防除0
  const w = props.width, h = props.height, pad = 1
  const x = (ts) => pad + ((ts - minX) / (maxX - minX || 1)) * (w - pad * 2)
  const y = (v) => pad + (1 - (v - minV) / (maxV - minV)) * (h - pad * 2)
  const line = pts.map((p, i) => `${i === 0 ? 'M' : 'L'}${x(p.ts).toFixed(1)},${y(p.v).toFixed(1)}`).join(' ')
  const area = `${line} L${x(pts[pts.length - 1].ts).toFixed(1)},${h - pad} L${x(pts[0].ts).toFixed(1)},${h - pad} Z`
  return { line, area, hasData: true }
})

// delta：当前值 - 趋势末点值（较上一次采样的变化）。
const delta = computed(() => {
  const pts = (props.points || []).filter((p) => p.v != null)
  if (pts.length === 0 || props.lastValue == null) return null
  const prev = pts[pts.length - 1].v
  return props.lastValue - prev
})

// 数值格式化（带单位）：bps/百分比/通用压缩。
function fmt(v) {
  if (v == null) return '-'
  const u = props.unit
  if (u === '%') return `${v.toFixed(1)}%`
  if (u === 'bps') {
    const units = ['bps', 'K', 'M', 'G']
    let i = 0, n = Math.abs(v)
    while (n >= 1000 && i < units.length - 1) { n /= 1000; i++ }
    return `${v >= 0 ? '' : '-'}${n.toFixed(1)}${units[i]}`
  }
  const a = Math.abs(v)
  if (a >= 1e9) return `${(v / 1e9).toFixed(1)}G`
  if (a >= 1e6) return `${(v / 1e6).toFixed(1)}M`
  if (a >= 1e3) return `${(v / 1e3).toFixed(1)}K`
  return v.toFixed(1)
}
function fmtDelta(v) {
  if (v == null) return ''
  const sign = v > 0 ? '▲' : v < 0 ? '▼' : '·'
  return `${sign}${fmt(Math.abs(v))}`
}
const deltaClass = computed(() => {
  const v = delta.value
  if (v == null) return ''
  if (v > 0) return 'up'
  if (v < 0) return 'down'
  return 'flat'
})
</script>

<template>
  <div class="spark-wrap">
    <svg
      v-if="path.hasData"
      :width="width"
      :height="height"
      :viewBox="stretch ? `0 0 ${width} ${height}` : undefined"
      :preserveAspectRatio="stretch ? 'none' : undefined"
      class="sparkline"
      :class="{ 'sparkline-stretch': stretch }"
    >
      <defs>
        <linearGradient :id="`sg-${color}`" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" :stop-color="color" stop-opacity="0.4" />
          <stop offset="100%" :stop-color="color" stop-opacity="0" />
        </linearGradient>
      </defs>
      <path :d="path.area" :fill="`url(#sg-${color})`" stroke="none" />
      <path :d="path.line" fill="none" :stroke="color" stroke-width="1.2" stroke-linejoin="round" />
    </svg>
    <span v-else class="spark-empty">—</span>
    <span v-if="showDelta && delta != null" class="spark-delta" :class="deltaClass">{{ fmtDelta(delta) }}</span>
  </div>
</template>

<style scoped>
.spark-wrap { display: inline-flex; align-items: center; gap: 6px; vertical-align: middle; }
.sparkline { display: inline-block; }
.sparkline-stretch { display: block; width: 100%; }
.spark-empty { color: var(--text-dim); font-size: 11px; }
.spark-delta { font-size: 11px; font-variant-numeric: tabular-nums; white-space: nowrap; }
.spark-delta.up { color: var(--ok); }
.spark-delta.down { color: var(--err); }
.spark-delta.flat { color: var(--text-dim); }
</style>
