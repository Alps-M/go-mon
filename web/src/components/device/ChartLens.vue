<script setup>
// ChartLens：图表放大浮层（R-7 抽出）：参考平铺页观感——全屏大图 + 底部图例，
// 沿用页面全局时间选择器（z-index 低于时间悬浮件，放大态下右上角仍可调时间范围/刷新）。
// DropdownSelect 为 main.js 全局注册组件（与原页面一致，不显式导入）。
import UPlotChart from '../UPlotChart.vue'

defineProps({
  card: { type: Object, required: true },
  series: { type: Array, default: () => [] },
  tr: { type: Object, required: true },
  revealTick: { type: Number, default: 0 },
  selectedIdx: { type: Number, default: 0 },
  perInstance: { type: Boolean, default: false },
  instanceNames: { type: Array, default: () => [] },
  yFormat: { type: Function, default: null },
})
defineEmits(['close', 'set-inst', 'zoom'])
</script>

<template>
  <div class="chart-lens">
    <div class="chart-lens-head">
      <button class="chart-lens-back" @click="$emit('close')">← 返回详情</button>
      <h1 :title="card.name">{{ card.name }}</h1>
      <DropdownSelect
        v-if="perInstance"
        :model-value="selectedIdx"
        @change="$emit('set-inst', Number($event))"
        class="card-instance-select"
        :options="instanceNames.map((name, k) => ({ value: k, label: name }))"
      />
      <span class="spacer" />
      <span class="hint mono" :title="tr.useCustomRange ? '自定义时间段' : '预设时间段'">{{ tr.currentRangeLabel }}</span>
      <button title="关闭（Esc）" @click="$emit('close')">✕</button>
    </div>
    <div class="chart-lens-body">
      <UPlotChart
        :reveal-key="revealTick"
        :series="series || []"
        :y-format="yFormat"
        :area="card.name !== '运行状态'"
        :fill="true"
        @zoom="(r) => $emit('zoom', r)"
      />
    </div>
  </div>
</template>

<style scoped>
/* 图表放大浮层：覆盖详情页（低于 sticky 头 45 与时间悬浮件 60，右上角时间选择仍可调），
   布局语言抄平铺页：back + 大标题 + 实例下拉 + 全屏大图（fill 模式占满剩余高度） */
.chart-lens { position: fixed; inset: 0; z-index: 55; background: var(--bg); display: flex; flex-direction: column; padding: 0 24px 20px; }
.chart-lens-head { display: flex; flex-wrap: nowrap; align-items: center; gap: 12px; padding: 16px 0 12px; }
/* 标题单行省略：长图表名不再折成两行（返回详情/实例选择等右侧元素让位，名称截断显示） */
.chart-lens-head h1 { font-size: 18px; margin: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; flex: 1 1 auto; min-width: 0; }
.chart-lens-head .spacer { flex: 1; }
.chart-lens-head button { height: 30px; padding: 0 12px; }
/* 返回按钮永不换行；实例下拉限宽 220px 且可收缩，把宽度让给标题单行省略（悬浮 h1 title 看全名） */
.chart-lens-head .chart-lens-back { color: var(--accent); border-color: var(--border); white-space: nowrap; flex-shrink: 0; }
.chart-lens-head .card-instance-select { flex: 0 1 auto; max-width: 220px; min-width: 100px; }
.chart-lens-body { flex: 1; min-height: 0; display: flex; background: var(--bg-panel); border-radius: var(--radius-in); box-shadow: 0 0 0 1px var(--border); padding: 12px 12px 6px; }
.chart-lens-body .uplot-wrap { width: 100%; }
/* 实例下拉通用外观：与主文件网格卡内同名规则一致（浮层内的下拉同款观感） */
.card-instance-select {
  flex: none; max-width: 55%; height: 24px; font-size: 12px; padding: 0 6px;
  border: 1px solid var(--border-strong); border-radius: calc(var(--radius) - 4px);
  background: var(--bg-input); color: var(--text);
}
</style>
