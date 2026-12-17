<script setup>
// ExprHelper：触发器表达式插入辅助条（Zabbix 表达式构造器的轻量版）。
// 三组插入源：历史函数（点击插入 fn()，光标落括号内）、指标宏（下拉按采集组分组）、全局宏（下拉）。
// 不直接操作 textarea：emit('insert', { text, back })，由父组件定位光标插入。
import { computed } from 'vue'

const props = defineProps({
  metrics: { type: Array, default: () => [] }, // [{ group, symbol }]
  macros: { type: Array, default: () => [] }, // [{ name }]
})
const emit = defineEmits(['insert'])

// Zabbix 历史函数精选集（窗口/心跳/变化量）
const FNS = [
  { name: 'last', tip: 'last({{group.symbol}}) 当前值；last(...,#N) 最近第 N 个采样点' },
  { name: 'avg', tip: 'avg({{group.symbol}},5m) 5 分钟窗口均值' },
  { name: 'min', tip: 'min({{group.symbol}},5m) 窗口最小值' },
  { name: 'max', tip: 'max({{group.symbol}},5m) 窗口最大值' },
  { name: 'sum', tip: 'sum({{group.symbol}},5m) 窗口求和' },
  { name: 'delta', tip: 'delta({{group.symbol}},5m) 窗口内 max-min' },
  { name: 'count', tip: 'count({{group.symbol}},30m) 窗口有效样本数' },
  { name: 'nodata', tip: 'nodata({{group.symbol}},3m) 窗口无样本=1（心跳监控）' },
  { name: 'change', tip: 'change({{group.symbol}}) 最新两个采样点之差' },
]

// 指标宏按采集组分组（下拉 optgroup）
const metricGroups = computed(() => {
  const map = new Map()
  for (const m of props.metrics || []) {
    if (!map.has(m.group)) map.set(m.group, [])
    map.get(m.group).push(m)
  }
  return [...map.entries()].map(([group, items]) => ({ group, items }))
})

function insert(text, back = 0) {
  emit('insert', { text, back })
}

// 下拉选择后立即插入并复位（model-value 固定为 ''，选择后自动回到 placeholder 可再次选择）
function pickMetric(v) {
  if (!v) return
  const [group, symbol] = v.split('.')
  insert('{{' + group + '.' + symbol + '}}')
}

function pickMacro(v) {
  if (!v) return
  insert('{$' + v + '}')
}
</script>

<template>
  <div class="expr-helper">
    <div class="eh-group">
      <span class="eh-label">函数</span>
      <button v-for="f in FNS" :key="f.name" type="button" class="eh-chip"
              :title="f.tip" @click="insert(f.name + '()', 1)">
{{ f.name }}
</button>
    </div>
    <div class="eh-group">
      <span class="eh-label">指标宏</span>
      <DropdownSelect class="eh-select" title="插入 {{采集组.指标}} 指标宏" :model-value="''" @change="pickMetric($event)" :options="[
        { value: '', label: '选择指标…', dim: true },
        ...metricGroups.flatMap((g) => g.items.map((m) => ({ group: g.group, value: m.group + '.' + m.symbol, label: m.symbol }))),
      ]" />
    </div>
    <div class="eh-group" v-if="macros.length">
      <span class="eh-label">全局宏</span>
      <DropdownSelect class="eh-select" title="插入 {$NAME} 全局宏（每轮评估动态展开）" :model-value="''" @change="pickMacro($event)" :options="[
        { value: '', label: '选择宏…', dim: true },
        ...macros.map((m) => ({ value: m.name, label: m.name })),
      ]" />
    </div>
  </div>
</template>

<style scoped>
.expr-helper {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px 16px;
  padding: 10px 12px;
  background: var(--bg-muted, rgba(128, 128, 128, 0.06));
  border: 1px solid var(--border);
  border-top: 0;
  border-radius: 0 0 6px 6px;
}
.eh-group { display: flex; align-items: center; gap: 5px; flex-wrap: wrap; }
.eh-label {
  font-size: 12px;
  color: var(--text-dim);
  font-weight: 600;
  letter-spacing: 0.4px;
  white-space: nowrap;
}
.eh-chip {
  height: 27px;
  padding: 0 12px;
  font-size: 12.5px;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  border: 1px solid var(--border);
  border-radius: 11px;
  background: var(--bg-input, transparent);
  color: var(--text);
  cursor: pointer;
}
.eh-chip:hover { border-color: var(--accent); color: var(--accent); }
</style>
