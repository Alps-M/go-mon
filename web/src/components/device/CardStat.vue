<script setup>
// CardStat：stat/ratio/rate 信息卡内容（R-7 抽出）：beszel 卡形态——
// 横向分格，label 小字 + 大值 + 全宽迷你趋势。标题栏由父级渲染
// （查看态信息卡无标题栏、编辑态回归，v-if 逻辑留在父级）。
import IconGlyph from '../IconGlyph.vue'
import Sparkline from '../Sparkline.vue'
import { fmtCompact, fmtRateValue, fmtStatValue } from '../../lib/cardFormat.js'

const props = defineProps({
  card: { type: Object, required: true },
  sparklineData: { type: Object, default: () => ({}) },
})

// sparkPointsFor：stat 卡 item 的迷你趋势点。
// 单条 series 直接用；多条 series（逐实例仅取前 4）按时间戳求和——
// 聚合口径与后端 stat 卡数值的 Sum 一致。
function sparkPointsFor(it) {
  const pts = (it.spark_keys || []).map((k) => props.sparklineData[k] || []).filter((a) => a.length > 0)
  if (pts.length === 0) return []
  if (pts.length === 1) return pts[0]
  const tsSet = new Set()
  for (const arr of pts) for (const p of arr) tsSet.add(p.ts)
  return [...tsSet].sort((a, b) => a - b).map((ts) => ({
    ts,
    v: pts.reduce((s, arr) => { const p = arr.find((x) => x.ts === ts); return s + (p ? p.v : 0) }, 0),
  }))
}
</script>

<template>
  <!-- stat：beszel 卡形态——横向分格，label 小字 + 大值 + 全宽迷你趋势 -->
  <div v-if="card.type === 'stat'" class="panel-stat">
    <div v-for="it in card.items" :key="it.label" class="panel-stat-item">
      <span class="panel-stat-label"><IconGlyph v-if="it.icon" :name="it.icon" :size="12" />{{ it.label || card.name }}</span>
      <span class="panel-stat-value">{{ it.text_value || (it.value != null ? fmtStatValue(it) : '-') }}</span>
      <Sparkline
        v-if="(it.spark_keys || []).length && it.value != null"
        class="ps-spark"
        :stretch="true"
        :show-delta="false"
        :width="220"
        :height="26"
        :points="sparkPointsFor(it)"
        :unit="it.unit"
        color="#2e8dff"
      />
    </div>
  </div>
  <!-- ratio -->
  <div v-else-if="card.type === 'ratio' && card.ratio" class="panel-stat">
    <div class="panel-stat-item">
      <span class="panel-stat-label"><IconGlyph v-if="card.ratio.icon" :name="card.ratio.icon" :size="12" />{{ card.ratio.label || card.name }}</span>
      <span class="panel-stat-value">{{ card.ratio.match }}<span class="panel-stat-dim">/{{ card.ratio.total }}</span></span>
    </div>
  </div>
  <!-- rate -->
  <div v-else-if="card.type === 'rate' && card.rate" class="panel-stat">
    <div class="panel-stat-item">
      <span class="panel-stat-label"><IconGlyph v-if="card.rate.icon" :name="card.rate.icon" :size="12" />{{ card.rate.label || card.name }}</span>
      <span class="panel-stat-value">{{ fmtRateValue(card.rate) }}</span>
      <span v-if="card.rate.numerator != null && card.rate.denominator != null" class="panel-stat-sub">
        {{ fmtCompact(card.rate.numerator) }} / {{ fmtCompact(card.rate.denominator) }}
      </span>
    </div>
  </div>
</template>

<style scoped>
/* 统计面板（stat/ratio/rate）：beszel 卡形态——
   stat 卡横向分格（label 左上 + 大值 + 全宽迷你趋势撑底）；
   ratio/rate 单格占满整行，观感一致 */
.panel-stat {
  display: flex; align-items: stretch; justify-content: space-between;
  gap: 22px; width: 100%;
}
.panel-stat-item {
  flex: 1; min-width: 0;
  display: flex; flex-direction: column; align-items: flex-start; gap: 3px;
}
.panel-stat-label {
  font-size: 12px; color: var(--text-dim);
  display: inline-flex; align-items: center; gap: 4px;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%;
}
.panel-stat-value { font-size: 22px; font-weight: 600; line-height: 1.2; color: var(--text); }
.panel-stat-dim { font-size: 15px; font-weight: 400; color: var(--text-dim); }
.panel-stat-sub { font-size: 11px; color: var(--text-dim); }
.ps-spark { width: 100%; margin-top: 2px; }
</style>
