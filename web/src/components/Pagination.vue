<script setup>
// Pagination：列表页通用分页控件（整改 C-4 前端接线）。
// 纯展示组件：父级持有 page 状态与数据切片（filtered 数组 .slice 窗口），
// 本组件只负责页码跳转与总数/页数展示；筛选变化导致的越界页码自动回卷。
// total/pageSize 变化时若当前页越界，emit 回卷到最后一页（数据收缩场景）。
import { computed, watch } from 'vue'
import DropdownSelect from './DropdownSelect.vue'

const props = defineProps({
  total: { type: Number, default: 0 }, // 过滤后总条数
  pageSize: { type: Number, default: 50 },
  page: { type: Number, default: 1 },
})
const emit = defineEmits(['update:page'])

const pages = computed(() => Math.max(1, Math.ceil(props.total / props.pageSize)))
// 页码候选：DropdownSelect（圆角弹出面板，与全站下拉统一；原生 select 弹层系统绘制不可定制）
const pageOptions = computed(() => Array.from({ length: pages.value }, (_, i) => ({ value: i + 1 })))
const first = computed(() => (props.total === 0 ? 0 : (props.page - 1) * props.pageSize + 1))
const last = computed(() => Math.min(props.total, props.page * props.pageSize))

watch([() => props.total, () => props.pageSize], () => {
  if (props.page > pages.value) emit('update:page', pages.value)
})
function go(d) {
  const p = props.page + d
  if (p >= 1 && p <= pages.value) emit('update:page', p)
}
</script>

<template>
  <div v-if="total > pageSize" class="pager">
    <button class="btn" :disabled="page <= 1" @click="go(-1)">‹ 上一页</button>
    <span class="pager-info">第 <DropdownSelect class="pager-page" :model-value="page" :options="pageOptions" @update:model-value="emit('update:page', $event)" /> / {{ pages }} 页</span>
    <button class="btn" :disabled="page >= pages" @click="go(1)">下一页 ›</button>
    <span class="pager-info dim">{{ first }}–{{ last }} 条 · 共 {{ total }} 条</span>
  </div>
</template>

<style scoped>
.pager { display: flex; align-items: center; gap: 10px; padding: 8px 2px; font-size: 13px; }
.pager .btn:disabled { opacity: 0.4; cursor: default; }
.pager-info { color: var(--text-dim); white-space: nowrap; font-variant-numeric: tabular-nums; }
/* 全局 select 为表单场景设了 width:100%，分页条内会拉满溢出压到相邻按钮——恢复固有宽度 */
.pager-info :deep(.ddsel-trigger) { width: auto; min-width: 48px; }
.pager-info.dim { margin-left: auto; }
</style>
