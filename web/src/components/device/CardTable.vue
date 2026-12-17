<script setup>
// CardTable：表格卡内容（R-7 抽出）：Spark 列在模板列定义里配置（非页面开关），
// 每列各画一条迷你趋势 + 较上次变化。标题栏由父级渲染（grid-panel 骨架样式在父级 scoped）。
import Sparkline from '../Sparkline.vue'
import { formatCell } from '../../lib/cardFormat.js'

defineProps({
  card: { type: Object, required: true },
  sparklineData: { type: Object, default: () => ({}) },
})

// table 卡 sparkline：开关由模板列定义的 Spark 字段控制（非页面级开关）。
// hasSparkColumns：该卡是否有任一列开启了 Spark（决定是否拉趋势数据）。
function cardHasSpark(card) {
  if (card.type !== 'table') return false
  return (card.rows || []).some((r) => (r.cells || []).some((c) => c.spark && c.series_key))
}
</script>

<template>
  <div class="panel-table-wrap">
    <table class="data table-card" :class="{ 'has-spark': cardHasSpark(card) }">
      <thead>
        <!-- th 与 spark 列同步加宽（依据首行 cells 的 spark 标记），避免 sparkline 撑宽导致表头错位 -->
        <tr>
          <th
            v-for="(col, j) in card.columns"
            :key="col"
            :class="{ 'spark-col': card.rows?.[0]?.cells?.[j]?.spark }"
          >
{{ col }}
</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="row in card.rows" :key="row.key">
          <td v-for="(cell, j) in row.cells" :key="j" class="mono" :class="{ 'spark-col-cell': cell.spark }">
            <template v-if="cell.spark && cell.series_key">
              <!-- Sparkline 含趋势线 + 较上次变化（带单位） -->
              <Sparkline
                :points="sparklineData[cell.series_key] || []"
                :width="72"
                :height="22"
                :unit="cell.unit"
                :last-value="cell.value"
                :color="'#2e8dff'"
              />
            </template>
            <template v-else>
              {{ cell.text_value ?? (cell.value == null ? '-' : formatCell(cell.value, cell.unit)) }}
            </template>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.panel-table-wrap { overflow: auto; }
.panel-table-wrap table { width: 100%; }
/* Spark 列：th/td 同步最小宽 + 居中，sparkline 固定宽防数据加载后列宽跳动错位 */
.table-card .spark-col,
.table-card .spark-col-cell { min-width: 150px; text-align: center; }
.table-card .spark-col-cell { white-space: nowrap; }
.table-card.has-spark .spark-col-cell .sparkline { vertical-align: middle; }
@media (max-width: 768px) {
  .table-card { min-width: 0; }
}
</style>
