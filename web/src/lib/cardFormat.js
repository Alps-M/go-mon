// cardFormat：设备详情页卡片数值/文本格式化纯函数（R-7 从 DeviceDetail.vue 抽出）。
// 只依赖入参，不读组件状态；fmtUptime 复用 macros.js 唯一实现（R-6 格式化收敛）。
import { fmtUptime } from '../macros.js'

// formatCell 表格单元格数值格式化：百分比一位小数，千/百万/十亿自动缩写。
export function formatCell(v, unit) {
  if (v == null) return '-'
  const abs = Math.abs(v)
  if (unit === '%') return `${v.toFixed(1)}%`
  if (abs >= 1e9) return `${(v / 1e9).toFixed(1)}G${unit}`
  if (abs >= 1e6) return `${(v / 1e6).toFixed(1)}M${unit}`
  if (abs >= 1e3) return `${(v / 1e3).toFixed(1)}K${unit}`
  return `${Math.round(v)}${unit ? ' ' + unit : ''}`
}

// fmtCompact 压缩展示分子/分母原始聚合值（悬浮提示用）。
export function fmtCompact(v) {
  const abs = Math.abs(v)
  if (abs >= 1e9) return `${(v / 1e9).toFixed(2)}G`
  if (abs >= 1e6) return `${(v / 1e6).toFixed(2)}M`
  if (abs >= 1e3) return `${(v / 1e3).toFixed(2)}K`
  return Number(v.toFixed(2)).toString()
}

// fmtStatValue stat 卡条目数值格式化（duration 格式走 fmtUptime）。
export function fmtStatValue(item) {
  const v = item.value
  if (v == null) return '-'
  if (item.format === 'duration') return fmtUptime(v)
  if (item.unit === '%') return `${v.toFixed(1)}%`
  const abs = Math.abs(v)
  if (abs >= 1e9) return `${(v / 1e9).toFixed(1)}G`
  if (abs >= 1e6) return `${(v / 1e6).toFixed(1)}M`
  if (abs >= 1e3) return `${(v / 1e3).toFixed(1)}K`
  return Math.round(v).toLocaleString()
}

// fmtRateValue 格式化 rate 卡比值（单位 % 时 ×100 带后缀，Grafana percent 惯例）。
export function fmtRateValue(r) {
  if (r.value == null) return '-'
  const isPct = (r.unit || '').trim() === '%'
  const dec = Math.min(Math.max(r.decimals ?? 2, 0), 6)
  return (isPct ? (r.value * 100).toFixed(dec) : r.value.toFixed(dec)) + (isPct ? '%' : '')
}

// fmtBps 流量数值缩写（bps/Kbps/Mbps/Gbps，保留一位小数或整数）。
export function fmtBps(v) {
  if (v == null) return '-'
  const units = ['bps', 'Kbps', 'Mbps', 'Gbps']
  let i = 0
  let n = v
  while (Math.abs(n) >= 1000 && i < units.length - 1) { n /= 1000; i++ }
  return `${n.toFixed(Math.abs(n) >= 100 ? 0 : 1)}`
}

// fmtBpsUnit 流量数值对应的单位文本（与 fmtBps 同一换算链）。
export function fmtBpsUnit(v) {
  if (v == null) return ''
  const units = ['bps', 'Kbps', 'Mbps', 'Gbps']
  let i = 0
  let n = v
  while (Math.abs(n) >= 1000 && i < units.length - 1) { n /= 1000; i++ }
  return units[i]
}

// fmtPct 百分比一位小数（空值 '-'）。
export function fmtPct(v) {
  return v == null ? '-' : `${v.toFixed(1)}%`
}

// fmtDateTime 设备记录时间字段的本地化展示（空值返回 ''，供外层 '-' 兜底）。
export function fmtDateTime(v) {
  if (!v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleString('zh-CN', { hour12: false })
}
