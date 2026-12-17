<script setup>
// UptimeHeatmap：日历风格设备在线热图。
// 按自然月分块（周窗口为单周块）：每块 7 列 = 周一~周日、行 = 周次，
// 块间留间隔；颜色深浅 = 当日在线率：
//   无数据→灰 / 0→红 / <50%→橙 / <95%→黄 / ≥95%→绿；
// 窗口未满的当前月/周渲染完整，未来日期用淡框格占位。
// 数据来自 GET /api/devices/{id}/uptime（from = 自然日历窗口起点）。
import { computed } from 'vue'

const props = defineProps({
  data: { type: Object, default: null }, // { days: [{date, rate, samples}], overall, from }
  days: { type: Number, default: 90 },   // 时间窗（7=本周，其余=自然月窗口）
})

function fmtDate(d) {
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// months：日历块列表 [{title, cells}]。cells 为扁平 7 列矩阵（含行首空位）。
const months = computed(() => {
  const map = new Map((props.data?.days || []).map((d) => [d.date, d]))
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const thisYear = today.getFullYear()

  const ranges = []
  if (props.data?.from) {
    const [y, m, d] = String(props.data.from).split('-').map(Number)
    const start = new Date(y, m - 1, d)
    if (props.days === 7) {
      const end = new Date(today)
      end.setDate(end.getDate() + 6 - ((end.getDay() + 6) % 7)) // 本周日
      const p = (n) => String(n).padStart(2, '0')
      ranges.push({ start, end, title: `${p(start.getMonth() + 1)}-${p(start.getDate())} ~ ${p(end.getMonth() + 1)}-${p(end.getDate())}` })
    } else {
      // 逐自然月分块：起点月 .. 当前月（不满整月也显示整月）
      for (const cur = new Date(y, m - 1, 1); cur <= today; cur.setMonth(cur.getMonth() + 1)) {
        const blockStart = new Date(cur)
        const blockEnd = new Date(cur.getFullYear(), cur.getMonth() + 1, 0)
        const yy = blockStart.getFullYear()
        const mm = blockStart.getMonth() + 1
        ranges.push({
          start: blockStart,
          end: blockEnd,
          title: yy === thisYear ? `${mm}月` : `${yy}年${mm}月`,
        })
      }
    }
  } else {
    // 回退：无窗口起点时按滚动天数整体一块
    const start = new Date(today)
    start.setDate(start.getDate() - (Math.max(1, props.days || 90) - 1))
    ranges.push({ start, end: today, title: '' })
  }

  return ranges.map(({ start, end, title }) => {
    const cells = []
    for (let i = 0; i < (start.getDay() + 6) % 7; i++) cells.push({ blank: true })
    const cur = new Date(start)
    while (cur <= end) {
      const date = fmtDate(cur)
      const d = map.get(date)
      cells.push({
        date,
        rate: d ? d.rate : null,
        samples: d ? d.samples : 0,
        future: cur > today,
      })
      cur.setDate(cur.getDate() + 1)
    }
    return { title, cells }
  })
})

// cellClass：色档映射。
function cellClass(c) {
  if (c.blank) return 'blank'
  if (c.future) return 'future'
  if (c.rate == null) return 'nodata'
  if (c.rate <= 0) return 'c0'
  if (c.rate < 0.5) return 'c1'
  if (c.rate < 0.95) return 'c2'
  return 'c3'
}

// cellTitle：hover 提示（空位与未来日期不提示）。
function cellTitle(c) {
  if (c.blank || c.future) return ''
  if (c.rate == null) return `${c.date} · 无数据`
  return `${c.date} · 在线率 ${(c.rate * 100).toFixed(0)}%（${c.samples} 样本）`
}

const overallPct = computed(() =>
  props.data?.overall == null ? null : `${(props.data.overall * 100).toFixed(1)}%`)

const weekdayLabels = ['一', '二', '三', '四', '五', '六', '日']
</script>

<template>
  <div class="uptime-heatmap">
    <div class="hm-scroll">
      <div class="hm-row">
        <div v-for="(mo, mi) in months" :key="mi" class="hm-block">
          <div class="hm-title">{{ mo.title }}</div>
          <div class="hm-cal">
            <span v-for="w in weekdayLabels" :key="w" class="hm-wd">{{ w }}</span>
            <span
              v-for="(c, ci) in mo.cells"
              :key="ci"
              class="hm-cell"
              :class="cellClass(c)"
              :title="cellTitle(c)"
            />
          </div>
        </div>
      </div>
    </div>
    <div class="hm-footer">
      <span v-if="overallPct" class="hm-overall">整体在线率 <b>{{ overallPct }}</b></span>
      <span class="hm-legend">
        <span class="hm-legend-item"><i class="hm-cell nodata" />无数据</span>
        <span class="hm-legend-item"><i class="hm-cell c0" />0%</span>
        <span class="hm-legend-item"><i class="hm-cell c1" />&lt;50%</span>
        <span class="hm-legend-item"><i class="hm-cell c2" />&lt;95%</span>
        <span class="hm-legend-item"><i class="hm-cell c3" />≥95%</span>
      </span>
    </div>
  </div>
</template>

<style scoped>
.uptime-heatmap { padding: 4px 0; }
.hm-scroll { overflow-x: auto; padding-bottom: 2px; }
/* 月份块横向排列，块间留间隔；超宽横向滚动 */
.hm-row { display: flex; gap: 16px; align-items: flex-start; width: max-content; }
.hm-block { display: inline-block; }
.hm-title { height: 15px; margin-bottom: 3px; font-size: 10.5px; color: var(--text-dim); white-space: nowrap; }
.hm-cal { display: grid; grid-template-columns: repeat(7, 12px); gap: 3px; }
.hm-wd { width: 12px; height: 13px; font-size: 9px; color: var(--text-dim); line-height: 13px; text-align: center; }
.hm-cell { width: 12px; height: 12px; border-radius: 2.5px; display: inline-block; }
.hm-cell.blank { visibility: hidden; }
.hm-cell.future { background: transparent; box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--border-strong) 40%, transparent); }
.hm-cell.nodata { background: color-mix(in srgb, var(--border-strong) 55%, transparent); }
.hm-cell.c0 { background: #e5534b; }
.hm-cell.c1 { background: #e0821e; }
.hm-cell.c2 { background: #d0a215; }
.hm-cell.c3 { background: #2da44e; }
.hm-footer { display: flex; align-items: center; gap: 14px; margin-top: 8px; font-size: 12px; color: var(--text-dim); flex-wrap: wrap; }
.hm-overall b { color: var(--text); }
.hm-legend { display: inline-flex; align-items: center; gap: 10px; }
.hm-legend-item { display: inline-flex; align-items: center; gap: 4px; }
.hm-legend-item .hm-cell { width: 10px; height: 10px; }
</style>
