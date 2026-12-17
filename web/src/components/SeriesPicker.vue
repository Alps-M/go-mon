<script setup>
// SeriesPicker：指标选择面板（图表配置弹窗内嵌使用），交互对齐「最新数据」页的筛选方式：
//   筛选条 = 指标组多选下拉（MultiSelectDropdown）+ 名称搜索框；
//   下方表格 = 复选框 + 指标符号（如 ifHCInOctets，主行）/实例别名（副行）；
//   点击行即勾选/取消，已选顺序 = 选择顺序（图表配色顺序依赖此顺序）。
// props.series 直接消费后端 seriesView 结构（key/group/instance/label/name/unit/value/text_value）。
import { computed, ref, watch } from 'vue'
import MultiSelectDropdown from './MultiSelectDropdown.vue'
import { naturalSort } from '../lib/natsort.js'

const props = defineProps({
  modelValue: { type: Array, default: () => [] }, // 已选 key 数组（顺序 = 选择顺序）
  series: { type: Array, default: () => [] }, // seriesView 列表
})
const emit = defineEmits(['update:modelValue'])

const selGroups = ref([]) // 组过滤（多选）
const kw = ref('') // 名称搜索（与最新数据页一致的即时过滤）

// 切换设备后 series 整体更换，旧筛选条件可能过滤掉全部新指标——重置。
watch(() => props.series, () => { selGroups.value = []; kw.value = '' })

const selectedSet = computed(() => new Set(props.modelValue))
const groupOpts = computed(() => [...new Set(props.series.map((s) => s.group || '其他'))].sort().map((g) => ({ value: g, label: g })))

// mainLabel 主行文案：指标符号 + 实例号（如 ifHCInOctets/3）；无实例号时回退名称/键。
function mainLabel(s) {
  const base = s.symbol || s.name || s.key
  return s.instance ? `${base}/${s.instance}` : base
}

// filtered 组过滤 + 名称/别名/键模糊过滤（前端过滤，无请求）。
// 排序：自然排序让实例数字段按数值排（接口 1/0/2 < 1/0/10），按物理序展示；
// 已选项的展示顺序仍由 modelValue（选择顺序）决定，此处仅影响列表浏览顺序。
const filtered = computed(() => {
  const k = kw.value.trim().toLowerCase()
  return naturalSort(
    props.series.filter((s) => {
      const g = s.group || '其他'
      if (selGroups.value.length && !selGroups.value.includes(g)) return false
      if (!k) return true
      return [s.name, s.label, s.key, s.instance].some((x) => String(x || '').toLowerCase().includes(k))
    }),
    (s) => s.key,
  )
})

// toggle 点击行切换勾选：追加到尾部（保持选择顺序语义）。
function toggle(key) {
  emit('update:modelValue',
    selectedSet.value.has(key) ? props.modelValue.filter((v) => v !== key) : [...props.modelValue, key])
}
</script>

<template>
  <div class="spp">
    <div class="spp-filter">
      <MultiSelectDropdown v-model="selGroups" :options="groupOpts" placeholder="全部指标组"
        search-placeholder="搜索指标组…" style="width: 170px" />
      <input v-model="kw" type="text" placeholder="按名称过滤…" />
      <span class="hint">{{ filtered.length }} 条</span>
    </div>
    <!-- 紧凑单行列表：名称 + 实例别名（同行淡色）+ 右侧最新值；label 包裹原生 checkbox 整行可点 -->
    <div class="spp-list">
      <label v-for="s in filtered" :key="s.key" class="spp-row" :class="{ on: selectedSet.has(s.key) }"
        :title="s.key">
        <input type="checkbox" :checked="selectedSet.has(s.key)" tabindex="-1" @change="toggle(s.key)" />
        <span class="spp-name">{{ mainLabel(s) }}</span>
        <span class="spp-sub">{{ s.label || s.instance }}</span>
      </label>
      <div v-if="!filtered.length" class="spp-empty hint">{{ series.length ? '无匹配指标' : '该设备暂无上报指标' }}</div>
    </div>
    <div class="spp-foot hint">已选 {{ modelValue.length }} 项（顺序 = 配色顺序）</div>
  </div>
</template>

<style scoped>
.spp { border: 1px solid var(--border); border-radius: calc(var(--radius) - 2px); }
.spp-filter {
  display: flex; align-items: center; gap: 8px;
  padding: 7px 8px; border-bottom: 1px solid var(--border);
}
.spp-filter input {
  flex: 1; min-width: 0; height: 28px; padding: 0 8px;
  background: var(--bg-input); color: var(--text);
  border: 1px solid var(--border-strong); border-radius: 4px;
  font-size: 12.5px; font-family: inherit; outline: none;
}
.spp-filter input:focus { border-color: var(--accent); }
.spp-list { max-height: 240px; overflow-y: auto; padding: 3px 0; }
/* 行：紧凑单行 26px；hover 浮起、选中淡 accent 底 */
.spp-row {
  display: flex; align-items: center; gap: 8px;
  padding: 4px 10px; font-size: 12.5px; line-height: 18px;
  cursor: pointer; user-select: none;
}
.spp-row:hover { background: var(--bg-hover, rgba(128, 128, 128, 0.07)); }
.spp-row.on { background: var(--accent-soft); }
.spp-row input[type='checkbox'] { flex: none; width: 13px; height: 13px; margin: 0; accent-color: var(--accent); cursor: pointer; }
.spp-name { flex: none; max-width: 45%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; }
.spp-row.on .spp-name { color: var(--accent); }
.spp-sub {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: 11.5px; color: var(--text-dim);
}
.spp-empty { text-align: center; padding: 16px; }
.spp-foot { padding: 5px 10px; border-top: 1px solid var(--border); font-size: 11.5px; }
</style>
