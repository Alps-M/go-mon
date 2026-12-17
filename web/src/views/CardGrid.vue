<script setup>
// 卡片平铺展开页：把某张 per-instance chart 卡的全部实例各画一张独立图表，
// 全屏平铺排列。支持拖拽排布 + 调整列数 + 编辑态拖拽缩放卡片尺寸，布局按设备+卡片持久化。
// 参考同类项目：Grafana Dashboard Solo 全屏模式 + 面板自由编辑。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import UPlotChart from '../components/UPlotChart.vue'
import TimeRangeFab from '../components/TimeRangeFab.vue'
import { useTimeRange } from '../lib/useTimeRange.js'
import { naturalSort } from '../lib/natsort.js'
import { GridLayout, GridItem } from 'grid-layout-plus'

const props = defineProps({
  id: { type: String, required: true },
  cardKey: { type: String, required: true }, // name|type
})

const card = ref(null)
const chartData = ref({}) // 实例 key → UPlotChart series
const error = ref('')
const cols = ref(Number(localStorage.getItem('go-mon-cardgrid-cols') || 3))
const order = ref([]) // 实例 key 的拖拽顺序；空=按 API 原序
const loading = ref(false)
// 绘制显现动画触发器：主动刷新路径（首载/手动刷新/切时间段/缩放）loadCharts(true) 递增，
// 透传 UPlotChart 播放擦除动画；自动刷新 tick 不传（与设备详情页行为一致）
const revealTick = ref(0)
// 立即刷新反馈：请求期间刷新按钮图标持续旋转
const refreshing = ref(false)

// grid-layout-plus 网格：编辑态可拖拽移动 + 缩放卡片尺寸，布局持久化
const COLS = 12
const ROW_H = 30
const editable = ref(false)
const layout = ref([])
const layoutReady = ref(false)

// instLabelOf：按实例 key 取展示名（编辑态 GridItem 用 item.i 反查）
function instLabelOf(key) {
  const it = instances.value.find((i) => i.key === key)
  return it ? it.label : key
}

// 网格布局存储 key（按设备+卡片独立）
function layoutStorageKey() { return `go-mon-cardgrid-layout-${props.id}-${props.cardKey}` }

// 默认布局：按 colCount 流式排列，每个实例占 ceil(12/cols) 宽、8 高
function buildDefaultLayout(insts) {
  const w = Math.ceil(COLS / colCount.value)
  const out = []
  let x = 0, y = 0, rowH = 0
  for (const it of insts) {
    if (x + w > COLS) { y += rowH; x = 0; rowH = 0 }
    out.push({ i: it.key, x, y, w, h: 8, minW: 2, minH: 4 })
    x += w
    rowH = Math.max(rowH, 8)
  }
  return out
}

// 合并已保存布局与当前实例集（新增实例追加、已删实例丢弃）
function syncLayout(insts) {
  const saved = JSON.parse(localStorage.getItem(layoutStorageKey()) || 'null')
  const byKey = new Map(insts.map((it) => [it.key, it]))
  const out = []
  const used = new Set()
  if (Array.isArray(saved)) {
    for (const it of saved) {
      if (!byKey.has(it.i)) continue
      out.push({ i: it.i, x: it.x || 0, y: it.y || 0, w: it.w || 4, h: it.h || 8, minW: 2, minH: 4 })
      used.add(it.i)
    }
  }
  // 未布局的新实例流式追加
  let x = 0, y = out.length ? Math.max(...out.map((it) => it.y + it.h)) : 0, rowH = 0
  const w = Math.ceil(COLS / colCount.value)
  for (const it of insts) {
    if (used.has(it.key)) continue
    if (x + w > COLS) { y += rowH; x = 0; rowH = 0 }
    out.push({ i: it.key, x, y, w, h: 8, minW: 2, minH: 4 })
    x += w; rowH = Math.max(rowH, 8)
  }
  layout.value = out
  layoutReady.value = true
}

function onLayoutUpdated(newLayout) { layout.value = newLayout }

function toggleEdit() {
  if (editable.value) {
    // 关闭编辑：保存布局
    localStorage.setItem(layoutStorageKey(), JSON.stringify(layout.value))
  }
  editable.value = !editable.value
}

function resetLayout() {
  // 重置为默认流式布局 + 清除拖拽顺序
  layout.value = buildDefaultLayout(instances.value)
  order.value = []
  localStorage.removeItem(`go-mon-cardgrid-order-${props.id}-${props.cardKey}`)
  localStorage.setItem(layoutStorageKey(), JSON.stringify(layout.value))
}
let refreshTimer = null
const refreshSec = ref(Number(localStorage.getItem('go-mon-cardgrid-refresh') || 0))

// 时间范围状态机（R-2 抽取 useTimeRange，UI 由 TimeRangeFab 组件承载）：
// 预设选择持久化到 go-mon-cardgrid-range；切预设/应用自定义/拖选缩放统一经
// onApply 重载图表并播放显现动画。
const tr = useTimeRange({ storageKey: 'go-mon-cardgrid-range', onApply: () => loadCharts(true) })

// 实例列表：取卡的首个 series 的 keys + key_labels。无拖拽记录（order）时
// 按 key 自然排序（接口 1/0/2 < 1/0/10 按物理序展示）；有 order 时尊重用户排布。
const instances = computed(() => {
  const s = card.value?.series?.[0]
  if (!s) return []
  const keys = s.keys || []
  const labels = s.key_labels || []
  const items = keys.map((k, i) => ({ key: k, label: labels[i] || k }))
  if (order.value.length) {
    const byKey = new Map(items.map((it) => [it.key, it]))
    const ordered = order.value.map((k) => byKey.get(k)).filter(Boolean)
    const seen = new Set(order.value)
    return [...ordered, ...items.filter((it) => !seen.has(it.key))]
  }
  return naturalSort(items, (it) => it.key)
})

const colCount = computed(() => Math.max(1, Math.min(6, cols.value)))

// 每个 series 的实例 key：series[j].keys[i] 是第 j 个 series 在第 i 个实例上的 series key。
// 同一实例在所有 series 上的 keys 索引一致（后端 buildCardViews 按实例对齐）。
// instanceKeysFor(instIdx) 返回该实例在各 series 上的 series key 数组。
function instanceSeriesKeys(instIdx) {
  return (card.value?.series || []).map((s) => (s.keys || [])[instIdx]).filter(Boolean)
}

async function loadCard() {
  error.value = ''
  try {
    const resp = await api.deviceCards(props.id)
    card.value = (resp.cards || []).find((c) => `${c.name}|${c.type}` === props.cardKey) || null
    if (!card.value) {
      error.value = `未找到卡片：${props.cardKey}`
      return
    }
    // 恢复已保存的拖拽顺序
    const saved = localStorage.getItem(`go-mon-cardgrid-order-${props.id}-${props.cardKey}`)
    if (saved) {
      try { order.value = JSON.parse(saved) } catch { order.value = [] }
    }
    syncLayout(instances.value)
    await loadCharts(true) // 首次载入：播放绘制显现动画
  } catch (e) {
    error.value = e.message
  }
}

async function loadCharts(animate = false) {
  if (!card.value) return
  loading.value = true
  try {
    // 当前生效查询窗口：自定义（含拖选缩放）优先，否则按预设回看（useTimeRange 状态机）
    const { from, to } = tr.activeRange()
    const seriesList = card.value.series || []
    if (seriesList.length === 0 || (seriesList[0].keys || []).length === 0) return
    // 收集全部 series × 全部实例的 series key，经 POST /metrics/query 一次批量查询
    // （单卡实例数可远超 GET /metrics 的 32 上限）。
    const allKeys = []
    for (const s of seriesList) for (const k of (s.keys || [])) allKeys.push(k)
    const resp = await api.queryMetricsBatch(props.id, { from, to, keys: allKeys, max: 600 })
    // 每实例：合成该实例在各 series 上的多条曲线
    const numInst = (seriesList[0].keys || []).length
    const next = {}
    for (let i = 0; i < numInst; i++) {
      const instKey = (seriesList[0].keys || [])[i]
      const lines = []
      for (const s of seriesList) {
        const sk = (s.keys || [])[i]
        if (!sk) continue
        lines.push({
          label: s.label,
          color: s.color,
          points: resp.series[sk] || [],
          smooth: s.smooth, stats: s.stats, minmax: s.minmax,
        })
      }
      next[instKey] = lines
    }
    chartData.value = next
    if (animate) revealTick.value++ // 数据到达后递增触发擦除显现动画
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

function setCols(n) {
  cols.value = n
  localStorage.setItem('go-mon-cardgrid-cols', String(n))
  // 列数变化：未自定义布局时按新列数重建默认流式布局
  if (!editable.value) {
    layout.value = buildDefaultLayout(instances.value)
  }
}
function setRefresh(sec) {
  refreshSec.value = sec
  localStorage.setItem('go-mon-cardgrid-refresh', String(sec))
  clearTimeout(refreshTimer)
  if (sec > 0) {
    const tick = () => { loadCharts().finally(() => { if (refreshSec.value > 0) refreshTimer = setTimeout(tick, sec * 1000) }) }
    refreshTimer = setTimeout(tick, sec * 1000)
  }
}

// 拖拽排序：HTML5 draggable，dragstart 记录源，drop 时重排。
let dragKey = null
function onDragStart(e, key) { dragKey = key; e.dataTransfer.effectAllowed = 'move' }
function onDragOver(e) { e.preventDefault(); e.dataTransfer.dropEffect = 'move' }
function onDrop(e, targetKey) {
  e.preventDefault()
  if (!dragKey || dragKey === targetKey) return
  const cur = instances.value.map((it) => it.key)
  const from = cur.indexOf(dragKey), to = cur.indexOf(targetKey)
  if (from < 0 || to < 0) return
  cur.splice(to, 0, cur.splice(from, 1)[0])
  order.value = cur
  localStorage.setItem(`go-mon-cardgrid-order-${props.id}-${props.cardKey}`, JSON.stringify(cur))
  dragKey = null
}

function resetOrder() {
  order.value = []
  localStorage.removeItem(`go-mon-cardgrid-order-${props.id}-${props.cardKey}`)
}

const yFormat = computed(() => {
  const unit = card.value?.series?.[0]?.unit || ''
  if (unit === '%') return 'percent'
  if (unit === 'bps') return 'bps'
  return 'auto'
})

// 立即刷新一次图表：请求期间按钮图标持续旋转；数据到达后各图播放 0.4s
// 从左到右擦除显现动画（与设备详情页行为一致；自动刷新 tick 不播动画）
async function refreshNow() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await loadCharts(true)
  } finally {
    refreshing.value = false
  }
}

onMounted(() => {
  loadCard()
  // 时间面板的外点/Esc 关闭已收进 TimeRangeFab 组件（R-2 抽取）
})
onBeforeUnmount(() => {
  clearTimeout(refreshTimer)
})
watch(instances, (insts) => { if (layoutReady.value) syncLayout(insts) })
</script>

<template>
  <div class="cardgrid-page">
    <!-- 全局时间悬浮控件（与设备详情页共用，R-2 抽取 TimeRangeFab） -->
    <TimeRangeFab :tr="tr" :refresh-sec="refreshSec" :refreshing="refreshing"
      @custom-from="(v) => (tr.customFrom = v)" @custom-to="(v) => (tr.customTo = v)"
      @reset-zoom="tr.applyZoom(null)" @set-refresh="setRefresh" @refresh-now="refreshNow" />

    <div class="cardgrid-toolbar">
      <router-link :to="`/devices/${id}`" class="back">← 返回设备</router-link>
      <h1 v-if="card">{{ card.name }} · 平铺视图</h1>
      <span v-else class="hint">加载中…</span>
      <div class="spacer"></div>
      <div class="cols-group">
        <span class="hint">列数</span>
        <button v-for="n in [1,2,3,4,6]" :key="n" :class="{ on: cols === n }" @click="setCols(n)">{{ n }}</button>
      </div>
      <button :class="{ on: editable }" @click="toggleEdit" :title="editable ? '退出编辑并保存布局' : '进入编辑（拖拽移动/缩放卡片）'">
        {{ editable ? '完成布局' : '编辑布局' }}
      </button>
      <button @click="resetLayout" title="重置为默认流式布局并保存">重置</button>
    </div>

    <p v-if="error" class="error-text">{{ error }}</p>

    <!-- 编辑态：grid-layout-plus 可拖拽移动 + 缩放尺寸 -->
    <GridLayout
      v-if="layoutReady && editable && instances.length > 0"
      :layout="layout"
      :col-num="COLS"
      :row-height="ROW_H"
      :margin="[10, 10]"
      :is-draggable="true"
      :is-resizable="true"
      :vertical-compact="true"
      :use-css-transforms="true"
      @layout-updated="onLayoutUpdated"
      class="card-grid"
    >
      <GridItem
        v-for="item in layout"
        :key="item.i"
        :x="item.x" :y="item.y" :w="item.w" :h="item.h"
        :min-w="item.minW" :min-h="item.minH" :i="item.i"
        drag-allow-from=".mosaic-head"
        drag-ignore-from="select, button, input, a, textarea, canvas, .uplot, .uplot-wrap"
      >
        <div class="mosaic-cell">
          <div class="mosaic-head">
            <span class="grip" title="拖拽移动卡片">⠿</span>
            <span class="mosaic-title" :title="instLabelOf(item.i)">{{ instLabelOf(item.i) }}</span>
          </div>
          <UPlotChart :reveal-key="revealTick" :series="chartData[item.i] || []" :y-format="yFormat" :height="Math.max(120, item.h * ROW_H - 40)" :area="true" @zoom="(r) => tr.applyZoom(r)" />
        </div>
      </GridItem>
    </GridLayout>

    <!-- 查看态：CSS grid 按列数流式排列（稳定渲染，编辑态才用网格）。
         注意：draggable 必须只挂在 .mosaic-head（标题栏）上——若挂在整个卡片上，
         图表区域按下拖动会触发 HTML5 原生 drag，接管鼠标事件流导致图表拖选失效。
         dragover/drop 保留在卡片上（事件冒泡，整卡均为放置目标）。 -->
    <div v-else-if="layoutReady && instances.length > 0" class="cardgrid-mosaic" :style="{ '--cols': colCount }">
      <div
        v-for="inst in instances"
        :key="inst.key"
        class="mosaic-cell"
        @dragover="onDragOver"
        @drop="onDrop($event, inst.key)"
      >
        <div class="mosaic-head" draggable="true" @dragstart="onDragStart($event, inst.key)">
          <span class="grip" title="拖拽交换位置">⠿</span>
          <span class="mosaic-title" :title="inst.label">{{ inst.label }}</span>
        </div>
        <UPlotChart :reveal-key="revealTick" :series="chartData[inst.key] || []" :y-format="yFormat" :height="220" :area="true" @zoom="(r) => tr.applyZoom(r)" />
      </div>
    </div>
    <p v-if="!loading && instances.length === 0" class="hint">该卡片无实例数据。</p>
  </div>
</template>

<style scoped>
.cardgrid-page { padding: 0 16px 40px; }

/* 时间悬浮控件样式已收进 components/TimeRangeFab.vue（R-2 抽取） */

.cardgrid-toolbar { display: flex; align-items: center; gap: 12px; padding: 10px 0; flex-wrap: wrap; }
.cardgrid-toolbar h1 { margin: 0; font-size: 16px; }
.back { color: var(--accent); text-decoration: none; font-size: 13px; }
.spacer { flex: 1; }
.cols-group { display: inline-flex; align-items: center; gap: 2px; }
.cols-group button { padding: 0 10px; height: 26px; font-size: 12px; border-radius: calc(var(--radius) - 3px); }
.cols-group button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.cardgrid-toolbar .hint { font-size: 12px; color: var(--text-dim); margin-right: 4px; }

/* 平铺网格：CSS grid auto-wrap，列数由 --cols 控制 */
.cardgrid-mosaic {
  display: grid;
  grid-template-columns: repeat(var(--cols, 3), 1fr);
  gap: 10px;
}
.mosaic-cell {
  background: var(--bg-panel);
  border-radius: var(--radius);
  overflow: hidden;
  display: flex; flex-direction: column;
}
.mosaic-cell.dragging { opacity: 0.4; }
.mosaic-head { display: flex; align-items: center; gap: 6px; padding: 6px 10px; cursor: grab; }
.mosaic-head:active { cursor: grabbing; }
.grip { color: var(--text-dim); font-size: 13px; opacity: 0.6; }
.mosaic-cell:hover .grip { opacity: 1; color: var(--accent); }
.mosaic-title {
  font-size: 12px; color: var(--text-dim); flex: 1; min-width: 0;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}

/* grid-layout-plus 编辑态样式（与设备详情页一致） */
.card-grid { --vgl-placeholder-bg: var(--accent-soft); --vgl-placeholder-opacity: 0.6; --vgl-resizer-size: 14px; --vgl-resizer-border-color: var(--text-dim); --vgl-resizer-border-width: 2px; }
.card-grid .vgl-item { background: var(--bg-panel); border-radius: var(--radius); box-shadow: var(--shadow); overflow: hidden; }
.card-grid .vgl-item:hover { box-shadow: 0 0 0 1px var(--accent), 0 4px 12px rgba(0,0,0,0.12); }
.card-grid .vgl-item--placeholder { background: var(--accent-soft) !important; border: 2px dashed var(--accent) !important; border-radius: var(--radius); }
.card-grid .mosaic-cell { height: 100%; display: flex; flex-direction: column; }
</style>
