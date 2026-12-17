<script setup>
// CardsEditor：展示卡片（cards）的结构化编辑器。
// 采集模板内嵌 cards（metricGroups 提供下拉、校验引用）与
// 独立卡片模板（metricGroups 为空 → group/symbol 自由输入）共用本组件。
// 直接修改传入的 cards 数组（父组件持有响应式引用）。
/* eslint-disable vue/no-mutating-props -- 设计约定：编辑器就地修改父组件传入的响应式数组（同 MetricGroupEditor） */
import { onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import { confirm } from './confirm.js'
import ColorPicker from './ColorPicker.vue'
import Hint from './Hint.vue'
const props = defineProps({
  cards: { type: Array, required: true },
  metricGroups: { type: Array, default: null }, // [{ name, metrics: [{symbol}] }] | null
  disabled: { type: Boolean, default: false },
})

const emit = defineEmits(['change'])

// 加载后端返回的卡片数据时规整一遍：table 类型的 series 为 null、
// stat 类型的 source/columns 为 null 都要补成空数组/对象，避免点击按钮时崩溃。
onMounted(normalizeAll)
watch(() => props.cards, normalizeAll, { deep: false })

function notify() { emit('change', props.cards) }

// normalizeCard 规整卡片字段：后端返回的对象在 table 类型时 series 为 null、
// stat 类型时 source/columns 为 null。编辑器访问前必须保证字段存在。
// series 中的 match 字段（ratio 卡用）也在此保留，避免加载后端数据时丢失。
function normalizeCard(c) {
  if (!c) return c
  if (!Array.isArray(c.series)) c.series = []
  // 保留 series 各字段，防止后端返回的 match/icon/smooth/stats 被丢失
  for (const s of c.series) {
    if (s.icon === undefined) s.icon = ''
    if (s.format === undefined) s.format = ''
    if (s.match === undefined) s.match = null
    if (s.smooth === undefined) s.smooth = false
    if (s.stats === undefined) s.stats = false
    if (s.minmax === undefined) s.minmax = false
  }
  if (c.type === 'table') {
    if (!c.source) c.source = { group: props.metricGroups?.[0]?.name || '' }
    if (!Array.isArray(c.columns)) c.columns = []
  }
  if (c.type === 'rate') ensureRateFields(c)
  if (c.type === 'uptime' && !c.days) c.days = 90
  return c
}

// onMounted 与 cards 变化时规整一遍（卡片模板编辑器加载后端数据时尤其需要）。
function normalizeAll() {
  if (!Array.isArray(props.cards)) return
  props.cards.forEach(normalizeCard)
}

function addCard() {
  props.cards.push({ name: '', type: 'stat', mode: '', sparkline: '', series: [], source: null, columns: [], weight: 0 })
  notify()
}

// changeType 切换卡片类型：先 set type、同步完成字段初始化（onTypeChange），
// 再交给 Vue 渲染——保证 table 分支首次渲染时 source/columns 已就绪。
function changeType(card, value) {
  card.type = value
  onTypeChange(card)
  notify()
}

// watch type 切到 table/rate 时初始化对应字段
function onTypeChange(card) {
  if (card.type === 'table') {
    ensureTableFields(card)
  } else if (card.type === 'ratio') {
    // ratio 卡：确保有第一条 series 且带 match 值
    if (card.series.length === 0) {
      const firstGroup = props.metricGroups?.[0]?.name || ''
      card.series.push({ group: firstGroup, symbol: '', match: 1, label: '' })
      notify()
    }
  } else if (card.type === 'rate') {
    ensureRateFields(card)
  } else if (card.type === 'uptime') {
    if (!card.days) card.days = 90
  }
}

// ensureRateFields 初始化 rate 卡定义：分子/分母各一条指标引用 + 小数位（默认 2）。
function ensureRateFields(card) {
  if (card.rate) return
  const firstGroup = props.metricGroups?.[0]?.name || ''
  card.rate = {
    numerator: { group: firstGroup, symbol: '', agg: 'sum' },
    denominator: { group: firstGroup, symbol: '', agg: 'sum' },
    decimals: 2,
    label: '',
    icon: '',
    unit: '',
  }
}

// ensureFilter 懒初始化该侧实例匹配条件（filters[0]）：
// 字段/值全空 = 未配置（后端按未配置跳过，不参与过滤）。
function ensureFilter(side) {
  if (!Array.isArray(side.filters) || side.filters.length === 0) side.filters = [{}]
  if (!side.filters[0]) side.filters[0] = {}
  if (!side.filters[0].op) side.filters[0].op = 'contains'
  return side.filters[0]
}

// ensureValueCond 懒初始化该侧数值条件；op 为空 = 未配置。
function ensureValueCond(side) {
  if (!side.value_cond || typeof side.value_cond !== 'object') side.value_cond = { op: '', value: '' }
  return side.value_cond
}

// —— rate 卡实时预览（Grafana 式）：选设备拉取当前值，前端模拟过滤与聚合 ——
const previewDevices = ref([])
const previewDeviceID = ref(0)
const previewSeries = ref([])
const previewLoading = ref(false)

onMounted(async () => {
  try {
    const list = await api.listDevices()
    previewDevices.value = Array.isArray(list) ? list : []
  } catch { /* 预览设备列表获取失败不影响编辑 */ }
})

watch(previewDeviceID, async (id) => {
  if (!id) { previewSeries.value = []; return }
  previewLoading.value = true
  try {
    const list = await api.listSeries(id)
    previewSeries.value = Array.isArray(list) ? list : []
  } catch { previewSeries.value = [] }
  previewLoading.value = false
})

// condNumericOps 是值条件的数值族（其余为文本族，作用于 text_value）
const condNumericOps = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']

// rowPasses 复刻后端 seriesPassesFilters 语义（过滤实例行）。
function rowPasses(r, s) {
  for (const f of (s.filters || [])) {
    if (!f.label && !f.value) continue
    const hay = f.label === 'instance' ? r.instance : (r.labels?.[f.label] ?? r.text_value ?? '')
    let ok = false
    if (f.op === 'contains') ok = hay.toLowerCase().includes(String(f.value).toLowerCase())
    else if (f.op === 'eq') ok = hay === f.value
    else if (f.op === 'neq') ok = hay !== f.value
    else if (f.op === 're' || f.op === 'nre') {
      try { ok = new RegExp(f.value).test(hay); if (f.op === 'nre') ok = !ok } catch { ok = false }
    }
    if (!ok) return false
  }
  const vc = s.value_cond
  if (vc && vc.op) {
    if (condNumericOps.includes(vc.op)) {
      if (r.value == null) return false
      const thr = parseFloat(vc.value)
      if (isNaN(thr)) return false
      const v = r.value
      if (vc.op === 'eq' && v !== thr) return false
      if (vc.op === 'ne' && v === thr) return false
      if (vc.op === 'gt' && v <= thr) return false
      if (vc.op === 'gte' && v < thr) return false
      if (vc.op === 'lt' && v >= thr) return false
      if (vc.op === 'lte' && v > thr) return false
    } else {
      const hay = r.text_value ?? ''
      let ok = false
      if (vc.op === 'contains') ok = hay.toLowerCase().includes(String(vc.value).toLowerCase())
      else if (vc.op === 'ncontains') ok = !hay.toLowerCase().includes(String(vc.value).toLowerCase())
      else if (vc.op === 're' || vc.op === 'nre') {
        try { ok = new RegExp(vc.value).test(hay); if (vc.op === 'nre') ok = !ok } catch { ok = false }
      }
      if (!ok) return false
    }
  }
  return true
}

// rateSidePreview 计算一侧的匹配实例数与聚合值。
function rateSidePreview(side) {
  const rows = previewSeries.value.filter((r) => r.symbol === side.symbol && (!side.group || r.group === side.group))
  const passed = rows.filter((r) => rowPasses(r, side))
  const vals = passed.map((r) => r.value).filter((v) => v != null)
  let value = null
  switch (side.agg) {
    case 'count': value = passed.length; break
    case 'sum': value = vals.reduce((a, b) => a + b, 0); break
    case 'avg': value = vals.length ? vals.reduce((a, b) => a + b, 0) / vals.length : null; break
    case 'max': value = vals.length ? Math.max(...vals) : null; break
    case 'first': value = passed.find((r) => r.value != null)?.value ?? null; break
  }
  return { matched: passed.length, total: rows.length, value }
}

// ratePreviewText 汇总当前 rate 卡的预览文案（含最终比值，按小数位取整）。
function ratePreviewText(card) {
  if (!previewSeries.value.length) return previewLoading.value ? '加载数据中…' : ''
  const num = rateSidePreview(card.rate.numerator)
  const den = rateSidePreview(card.rate.denominator)
  const fmt = (p) => `${p.value ?? '-'}（匹配 ${p.matched}/${p.total} 实例）`
  let out = `分子 ${fmt(num)} ÷ 分母 ${fmt(den)}`
  if (num.value != null && den.value) {
    const d = Math.min(6, Math.max(0, card.rate.decimals ?? 2))
    const ratio = num.value / den.value
    // 与卡片渲染一致：单位为 % 时按百分比展示（×100）
    const isPct = (card.rate.unit || '').trim() === '%'
    const shown = isPct ? ratio * 100 : ratio
    out += ` → ${d === 0 ? Math.round(shown) : shown.toFixed(d)}${isPct ? '%' : ''}`
  } else {
    out += ' → -（分母为 0 或无数据）'
  }
  return out
}

// watch type 切到 table 时初始化 source/columns（onTypeChange 调用）
function ensureTableFields(card) {
  if (card.type === 'table') {
    if (!card.source) card.source = { group: props.metricGroups?.[0]?.name || '' }
    if (!Array.isArray(card.columns) || card.columns.length === 0) {
      card.columns = [{ label: '名称', from: 'label', key: '', symbol: '', unit: '' }]
    }
  }
}

async function removeCard(idx) {
  if (!await confirm({ title: '删除卡片', message: `删除卡片 ${props.cards[idx].name || '(未命名)'}？`, confirmText: '删除', danger: true })) return
  props.cards.splice(idx, 1)
  notify()
}

// 行内色板：与图表默认 series 颜色一致（UPlotChart.SERIES_COLORS），数据源行直接点选
const PALETTE = ['#3b82f6', '#34d399', '#fbbf24', '#f87171', '#a78bfa', '#22d3ee']
const autoColor = (si) => PALETTE[si % PALETTE.length]

function addSeries(card) {
  if (!Array.isArray(card.series)) {
    card.series = []
  }
  const firstGroup = props.metricGroups?.[0]?.name || ''
  card.series.push({
    group: firstGroup, symbol: '', agg: '', label: '', icon: '', color: '', unit: '', format: '', match: null,
  })
  notify()
}

// allSeriesFlag / setSeriesFlag：chart 卡的平滑曲线与统计值开关。
// 标志存储在 series 级（后端 schema），UI 在卡片级统一开关全部数据源。
function allSeriesFlag(card, key) {
  const list = card.series || []
  return list.length > 0 && list.every((s) => !!s[key])
}

function setSeriesFlag(card, key, value) {
  if (!Array.isArray(card.series)) card.series = []
  if (card.series.length === 0) {
    addSeries(card) // 空卡片先补一条数据源再开关
  }
  for (const s of card.series) s[key] = value
  notify()
}

// groupSymbols 返回指定采集组的指标名（有采集组上下文时用于下拉）。
function groupSymbols(groupName) {
  const g = props.metricGroups?.find((x) => x.name === groupName)
  return g ? g.metrics.map((m) => m.symbol) : []
}

// groupMacros 返回指定采集组的 LLD 发现列宏名（table 卡实例宏列下拉用）。
function groupMacros(groupName) {
  const g = props.metricGroups?.find((x) => x.name === groupName)
  return (g?.discovery || []).map((d) => d.macro).filter(Boolean)
}
</script>

<template>
  <div>
    <div v-for="(c, ci) in cards" :key="`card${ci}`" class="card-editor" :data-card="ci">
      <div class="row-set">
        <label class="field" style="flex: 1 1 200px; max-width: 340px"><span>卡片名称</span><input v-model="c.name" data-cf="name" :disabled="disabled" placeholder="如 接口流量" /></label>
        <label class="field" style="max-width: 80px" title="详情页自动排布的排序权重：越大越靠前，同权重按模板定义顺序；仅未手动保存布局时生效"><span>权重</span><input v-model.number="c.weight" type="number" min="0" :disabled="disabled" placeholder="0" /></label>
        <label class="field" style="max-width: 190px"><span>类型<Hint>stat = 数值卡（可带迷你趋势），chart = 时序图（渲染在设备详情页），table = LLD 实例表格，ratio = 比值计数（如接口 up 数 / 总数），uptime = 在线热图（按天展示最近 N 天设备在线情况，无需数据源）。{{ metricGroups ? '数据源必须引用本模板采集组中的指标。' : '数据源按指标名匹配设备实际采集项，采集组可留空表示不限。' }}</Hint></span>
          <!-- 不能用 v-model + @change：v-model 的 change 监听先执行，set 触发的重渲染
               会在 onTypeChange 初始化前 flush，table 分支访问 c.source.group 即崩。
               改为手工绑定，set type 与字段初始化在同一同步块内完成后才渲染。 -->
          <DropdownSelect :model-value="c.type" :disabled="disabled" :options="[
            { value: 'stat', label: 'stat（数值卡）' },
            { value: 'chart', label: 'chart（时序图）' },
            { value: 'table', label: 'table（LLD 实例表格）' },
            { value: 'ratio', label: 'ratio（实例匹配占比）' },
            { value: 'rate', label: 'rate（两指标比值）' },
            { value: 'uptime', label: 'uptime（在线热图）' },
          ]" @change="changeType(c, $event)" />
        </label>
        <label v-if="c.type === 'uptime'" class="field" style="max-width: 150px"><span>时间窗</span>
          <DropdownSelect v-model="c.days" :disabled="disabled" title="自然日历窗口：本周一 / 本月 1 日 / 近 N 个自然月（含当前月）" :options="[
            { value: 7, label: '本周（1 周）' },
            { value: 30, label: '本月（30 天）' },
            { value: 90, label: '近 3 个月' },
            { value: 180, label: '近半年' },
            { value: 365, label: '近一年' },
          ]" />
        </label>
        <label v-if="c.type === 'chart'" class="field" style="max-width: 190px"><span>实例模式</span>
          <DropdownSelect v-model="c.mode" :disabled="disabled" placeholder="per-instance（逐实例）" :options="[
            { value: '', label: 'per-instance（逐实例）' },
            { value: 'aggregate', label: 'aggregate（聚合）' },
          ]" />
        </label>
        <template v-if="c.type === 'chart'">
          <label class="check-inline" title="折线以平滑曲线渲染（Grafana 风格）">
            <input type="checkbox" :checked="allSeriesFlag(c, 'smooth')" :disabled="disabled" @change="setSeriesFlag(c, 'smooth', $event.target.checked)" />
            <span>平滑曲线</span>
          </label>
          <label class="check-inline" title="图表下方显示 max / avg / last 统计值">
            <input type="checkbox" :checked="allSeriesFlag(c, 'stats')" :disabled="disabled" @change="setSeriesFlag(c, 'stats', $event.target.checked)" />
            <span>统计值<Hint>统计值：图例统计行展示所绘曲线的最新 / 平均 / 最大。</Hint></span>
          </label>
          <label class="check-inline" title="长区间趋势数据源在图例统计行显示 min/max（不绘制走带）">
            <input type="checkbox" :checked="allSeriesFlag(c, 'minmax')" :disabled="disabled" @change="setSeriesFlag(c, 'minmax', $event.target.checked)" />
            <span>min/max<Hint>min/max：长区间趋势源时另展示底层样本极值（还原瞬时峰谷，不绘制走带；≤2d 原始区间两者数值一致）。</Hint></span>
          </label>
        </template>
        <label v-if="c.type === 'stat'" class="field" style="max-width: 130px"><span>趋势窗口</span><input v-model="c.sparkline" :disabled="disabled" placeholder="60m" /></label>
        <div class="field" style="margin-left: auto; display: flex; align-items: center">
          <button v-if="!disabled" class="danger" @click="removeCard(ci)">删除卡片</button>
        </div>
      </div>
      <div v-if="c.type === 'table'" class="sub-block">
        <h4>表格定义</h4>
        <div class="inline-row">
          <span class="side-tag dim">实例源</span>
          <template v-if="metricGroups">
            <DropdownSelect v-model="c.source.group" data-cf="source" :disabled="disabled" class="w-group" placeholder="选择采集组…" :options="[
              { value: '', label: '选择采集组…' },
              ...metricGroups.map((g) => ({ value: g.name, label: g.name })),
            ]" />
          </template>
          <input v-else v-model="c.source.group" data-cf="source" :disabled="disabled" placeholder="采集组名" class="mono w-group" />
          <span class="row-note">表格每行 = 该组的一个发现实例，下方列配置决定每行展示哪些宏与指标</span>
        </div>
        <!-- 列配置网格：表头与数据行列宽一一对应（grow/fit/narrow 阶梯），移动端隐藏表头（行纵向堆叠） -->
        <div class="col-head">
          <span class="h-grow">列标题</span><span class="h-fit">类型</span><span class="h-key">取值</span><span class="h-narrow">单位</span><span class="h-spark">趋势</span><span class="h-op"></span>
        </div>
        <div v-for="(col, coli) in c.columns" :key="`col${coli}`" class="inline-row">
          <input v-model="col.label" :disabled="disabled" placeholder="列标题" class="grow-sm" />
          <DropdownSelect v-model="col.from" :disabled="disabled" class="fit-sm" :options="[
            { value: 'label', label: '实例宏' },
            { value: 'metric', label: '指标值' },
          ]" />
          <!-- 有采集组上下文（且组内确有宏/指标）时下拉选择（对齐 chart/ratio 卡），独立卡片模板回退手输 -->
          <DropdownSelect v-if="col.from === 'label' && groupMacros(c.source.group).length" v-model="col.key" :disabled="disabled" class="mono grow-sm" style="flex: 1.2 1 150px" title="LLD 发现列宏" placeholder="选择宏…" :options="[
            { value: '', label: '选择宏…' },
            ...groupMacros(c.source.group).map((m) => ({ value: m, label: '{' + m + '}' })),
          ]" />
          <input v-else-if="col.from === 'label'" v-model="col.key" :disabled="disabled" placeholder="宏名，如 ifname" class="mono grow-sm" style="flex: 1.2 1 150px" />
          <DropdownSelect v-else-if="groupSymbols(c.source.group).length" v-model="col.symbol" :disabled="disabled" class="mono grow-sm" style="flex: 1.2 1 150px" title="采集指标" placeholder="选择指标…" :options="[
            { value: '', label: '选择指标…' },
            ...groupSymbols(c.source.group).map((sym) => ({ value: sym, label: sym })),
          ]" />
          <input v-else v-model="col.symbol" :disabled="disabled" placeholder="指标名" class="mono grow-sm" style="flex: 1.2 1 150px" />
          <input v-model="col.unit" :disabled="disabled" placeholder="单位" class="narrow" />
          <!-- Spark 开关：from=metric 时可选，开启后该列显示迷你趋势线+较上次变化（带单位）。
               样式复用全局 .check-inline（flex 垂直居中 + accent-color 主题色），与行内输入框水平对齐 -->
          <label v-if="col.from === 'metric'" class="check-inline spark-toggle" :title="'开启后该列单元格显示迷你趋势线 + 较上次变化量'">
            <input type="checkbox" v-model="col.spark" :disabled="disabled" @change="notify" />
            趋势
          </label>
          <!-- 实例宏行无趋势开关：等宽占位保持各行列宽一致（列标题/取值不因缺元素而变宽） -->
          <span v-else class="spark-spacer" aria-hidden="true"></span>
          <button v-if="!disabled" class="danger" @click="c.columns.splice(ci, 1); notify()">删</button>
        </div>
        <button v-if="!disabled" @click="c.columns.push({ label: '', from: 'label', key: '', symbol: '', unit: '', spark: false }); notify()">＋ 添加列</button>
      </div>
      <div v-if="c.type === 'ratio'" class="sub-block">
        <h4>比值定义（统计指标值等于 match 的实例数 / 全部实例数）<Hint>如 ifOperStatus match=1 → 统计值为 1（up）的接口数 / 全部接口数</Hint></h4>
        <div v-for="(s, si) in c.series.slice(0, 1)" :key="`r${si}`" class="inline-row">
          <template v-if="metricGroups">
            <DropdownSelect v-model="s.group" :disabled="disabled" class="w-group" placeholder="选择采集组…" :options="[
              { value: '', label: '选择采集组…' },
              ...metricGroups.map((g) => ({ value: g.name, label: g.name || '未命名组' })),
            ]" />
            <DropdownSelect v-model="s.symbol" :disabled="disabled || !s.group" class="w-metric" placeholder="选择指标…" :options="[
              { value: '', label: '选择指标…' },
              ...groupSymbols(s.group).map((sym) => ({ value: sym, label: sym })),
            ]" />
          </template>
          <template v-else>
            <input v-model="s.group" :disabled="disabled" placeholder="采集组（可留空）" class="mono w-group" />
            <input v-model="s.symbol" :disabled="disabled" placeholder="指标名，如 ifOperStatus" class="mono w-metric" />
          </template>
          <input v-model.number="s.match" type="number" data-cf="match" :disabled="disabled" placeholder="match 值" class="w-op" title="满足此值计入分子" />
          <input v-model="s.label" :disabled="disabled" placeholder="显示名，如 接口 up" class="grow-sm" />
          <DropdownSelect v-model="s.icon" :disabled="disabled" class="narrow" title="图标" placeholder="图标" :options="[
            { value: '', label: '图标' },
            { value: 'layers', label: '层叠' },
            { value: 'check', label: '勾选' },
            { value: 'activity', label: '波形' },
            { value: 'wifi', label: '网络' },
            { value: 'info', label: '信息' },
          ]" />
        </div>
      </div>
      <div v-if="c.type === 'rate'" class="sub-block">
        <h4>比值定义（分子聚合值 / 分母聚合值，结果取 N 位小数）<Hint>如 入流量/出流量、入错包/总包；分母为 0 或无数据时显示 -</Hint></h4>
        <!-- 分子/分母各一个子面板：指标行（Query + 聚合）与过滤行（值条件 + 实例匹配，均可选） -->
        <div v-for="side in ['numerator', 'denominator']" :key="side" class="side-panel">
          <div class="side-head">
            <span class="side-name">{{ side === 'numerator' ? '分子' : '分母' }}</span>
            <span class="side-hint">满足条件的实例聚合为一个值（{{ side === 'numerator' ? '被除数' : '除数，为 0 或无数据时结果显示 -' }}）</span>
          </div>
          <div class="inline-row">
            <span class="row-tag">指标</span>
            <template v-if="metricGroups">
              <DropdownSelect v-model="c.rate[side].group" :disabled="disabled" class="grow-sm" style="flex: 1 1 140px" placeholder="全部采集组" :options="[
                { value: '', label: '全部采集组' },
                ...metricGroups.map((g) => ({ value: g.name, label: g.name || '未命名组' })),
              ]" />
              <DropdownSelect v-model="c.rate[side].symbol" :data-cf="side === 'numerator' ? 'num-symbol' : 'den-symbol'" :disabled="disabled" class="grow-sm" style="flex: 1.4 1 180px" placeholder="选择指标…" :options="[
                { value: '', label: '选择指标…' },
                ...groupSymbols(c.rate[side].group).map((sym) => ({ value: sym, label: sym })),
              ]" />
            </template>
            <template v-else>
              <input v-model="c.rate[side].group" :disabled="disabled" placeholder="采集组（可留空）" class="mono grow-sm" style="flex: 1 1 140px" />
              <input v-model="c.rate[side].symbol" :data-cf="side === 'numerator' ? 'num-symbol' : 'den-symbol'" :disabled="disabled" placeholder="指标名" class="mono grow-sm" style="flex: 1.4 1 180px" />
            </template>
            <span class="row-tag">聚合</span>
            <DropdownSelect v-model="c.rate[side].agg" :disabled="disabled" class="narrow" title="计算方式（Reduce）：count=数实例个数，sum/avg/max=数值聚合" :options="[
              { value: 'sum', label: 'sum' },
              { value: 'avg', label: 'avg' },
              { value: 'max', label: 'max' },
              { value: 'first', label: 'first' },
              { value: 'count', label: 'count' },
            ]" />
          </div>
          <div class="inline-row">
            <span class="row-tag">过滤</span>
            <span class="mini-label">值条件</span>
            <DropdownSelect v-model="ensureValueCond(c.rate[side]).op" :disabled="disabled" class="w-op" title="满足条件的实例数值才参与计算，留空=全部实例" placeholder="无条件" :options="[
              { value: '', label: '无条件' },
              { group: '数值条件', value: 'eq', label: '=' },
              { group: '数值条件', value: 'ne', label: '≠' },
              { group: '数值条件', value: 'gt', label: '>' },
              { group: '数值条件', value: 'gte', label: '≥' },
              { group: '数值条件', value: 'lt', label: '<' },
              { group: '数值条件', value: 'lte', label: '≤' },
              { group: '文本条件（非数值指标）', value: 'contains', label: '包含' },
              { group: '文本条件（非数值指标）', value: 'ncontains', label: '不包含' },
              { group: '文本条件（非数值指标）', value: 're', label: '正则' },
              { group: '文本条件（非数值指标）', value: 'nre', label: '正则排除' },
            ]" />
            <input
              v-if="ensureValueCond(c.rate[side]).op"
              v-model="ensureValueCond(c.rate[side]).value"
              :disabled="disabled" class="grow-sm" placeholder="值" title="数值条件填数字（如 ifOperStatus 选 = 填 1 即统计 up）；文本条件填原文或正则"
            />
            <span class="mini-label">实例匹配</span>
            <template v-if="metricGroups">
              <DropdownSelect v-model="ensureFilter(c.rate[side]).label" :disabled="disabled" class="grow-sm" title="匹配字段：instance=实例键本身；发现宏为实例属性（ifname 等）；指标=按该指标当前值文本匹配" placeholder="匹配字段（可留空）" :options="[
                { value: '', label: '匹配字段（可留空）' },
                { group: '实例', value: 'instance', label: 'instance（实例键）' },
                ...(groupMacros(c.rate[side].group).length ? groupMacros(c.rate[side].group).map((m) => ({ group: '发现宏', value: m, label: m })) : []),
                ...(groupSymbols(c.rate[side].group).length ? groupSymbols(c.rate[side].group).map((sym) => ({ group: '指标（按当前值匹配）', value: sym, label: sym })) : []),
              ]" />
            </template>
            <input
              v-else
              v-model="ensureFilter(c.rate[side]).label"
              :disabled="disabled" class="mono grow-sm"
              placeholder="字段：instance/宏名/指标名" title="按实例属性（发现宏，如 ifname/ifalias）、instance（实例键）或指标名（按当前值文本）筛选实例行"
            />
            <DropdownSelect v-model="ensureFilter(c.rate[side]).op" :disabled="disabled" class="narrow" title="匹配方式" :options="[
              { value: 'contains', label: '包含' },
              { value: 'eq', label: '等于' },
              { value: 'neq', label: '排除（≠）' },
              { value: 're', label: '正则' },
              { value: 'nre', label: '正则排除' },
            ]" />
            <input
              v-model="ensureFilter(c.rate[side]).value"
              :disabled="disabled" class="grow-sm" style="min-width: 90px"
              placeholder="匹配值，可留空" title="如 eth（配合字段 ifname + 方式 包含 = 只统计接口名含 eth 的实例）"
            />
          </div>
        </div>
        <div class="inline-row">
          <span class="row-tag">展示</span>
          <input v-model.number="c.rate.decimals" type="number" min="0" max="6" :disabled="disabled" class="w-unit" title="小数位数（0-6）" placeholder="小数位" />
          <input v-model="c.rate.label" :disabled="disabled" placeholder="显示名，如 入/出比" class="grow-sm" />
          <input v-model="c.rate.unit" :disabled="disabled" placeholder="单位" class="w-unit" />
          <DropdownSelect v-model="c.rate.icon" :disabled="disabled" class="narrow" title="图标" placeholder="图标" :options="[
            { value: '', label: '图标' },
            { value: 'percent', label: '百分比' },
            { value: 'activity', label: '波形' },
            { value: 'upload', label: '上传' },
            { value: 'download', label: '下载' },
            { value: 'layers', label: '层叠' },
            { value: 'info', label: '信息' },
          ]" />
        </div>
        <!-- Grafana 式实时预览：选设备后按当前值模拟过滤与聚合，边改边看结果 -->
        <div class="inline-row rate-preview">
          <span class="row-tag">预览</span>
          <DropdownSelect v-model="previewDeviceID" class="grow-sm" title="选择一台挂载此模板的设备，实时预览计算结果" :options="[
            { value: 0, label: '选择预览设备…' },
            ...previewDevices.map((d) => ({ value: d.id, label: d.name })),
          ]" />
          <span v-if="previewDeviceID" class="preview-result" :class="{ loading: previewLoading }">
            {{ previewLoading ? '加载数据中…' : ratePreviewText(c) || '该设备无当前值数据' }}
          </span>
        </div>
      </div>
      <div v-if="c.type !== 'table' && c.type !== 'ratio' && c.type !== 'rate' && c.type !== 'uptime'" class="sub-block">
        <h4>数据源</h4>
        <!-- 数据源单行：组/指标/显示名三段弹性分宽（Grafana 查询行），行内色板直接点选 -->
        <div v-for="(s, si) in c.series" :key="`s${si}`" class="inline-row">
          <template v-if="metricGroups">
            <DropdownSelect v-model="s.group" :disabled="disabled" class="grow-sm" style="flex: 1 1 130px" placeholder="选择采集组…" :options="[
              { value: '', label: '选择采集组…' },
              ...metricGroups.map((g) => ({ value: g.name, label: g.name || '(未命名组)' })),
            ]" />
            <DropdownSelect v-model="s.symbol" :data-cf="`series-${si}-symbol`" :disabled="disabled || !s.group" class="grow-sm" style="flex: 1.4 1 160px" placeholder="选择指标…" :options="[
              { value: '', label: '选择指标…' },
              ...groupSymbols(s.group).map((sym) => ({ value: sym, label: sym })),
            ]" />
          </template>
          <template v-else>
            <input v-model="s.group" :disabled="disabled" placeholder="采集组（可留空）" class="mono grow-sm" style="flex: 1 1 130px" />
            <input v-model="s.symbol" :data-cf="`series-${si}-symbol`" :disabled="disabled" placeholder="指标名，如 ifHCInOctets" class="mono grow-sm" style="flex: 1.4 1 160px" />
          </template>
          <input v-model="s.label" :disabled="disabled" placeholder="显示名" class="grow-sm" />
          <DropdownSelect v-model="s.icon" :disabled="disabled" class="narrow" title="图标" placeholder="图标" :options="[
            { value: '', label: '图标' },
            { value: 'activity', label: '波形' },
            { value: 'clock', label: '时钟' },
            { value: 'upload', label: '上传' },
            { value: 'download', label: '下载' },
            { value: 'check', label: '勾选' },
            { value: 'cpu', label: 'CPU' },
            { value: 'wifi', label: '网络' },
            { value: 'layers', label: '层叠' },
            { value: 'percent', label: '百分比' },
            { value: 'info', label: '信息' },
          ]" />
          <DropdownSelect v-if="c.type === 'stat'" v-model="s.agg" :disabled="disabled" class="narrow" placeholder="sum" :options="[
            { value: '', label: 'sum' },
            { value: 'avg', label: 'avg' },
            { value: 'max', label: 'max' },
            { value: 'count', label: 'count' },
            { value: 'first', label: 'first' },
          ]" />
          <!-- 行内色板：常用 6 色单击即选（选中带 ring；未手动配色时按序号自动取色），末位自定义取色 -->
          <div class="swatch-row" role="radiogroup" aria-label="线条颜色">
            <button
              v-for="pc in PALETTE" :key="pc" type="button" class="swatch-dot"
              :class="{ on: (s.color || autoColor(si)) === pc }" :style="{ background: pc }"
              :title="pc" :disabled="disabled" @click="s.color = pc; notify()"
            ></button>
            <ColorPicker v-model="s.color" :disabled="disabled" />
          </div>
          <input v-model="s.unit" :disabled="disabled" class="w-unit" placeholder="单位" />
          <button v-if="!disabled" class="danger" @click="c.series.splice(si, 1); notify()">删</button>
        </div>
        <button v-if="!disabled" @click="addSeries(c)">＋ 添加数据源</button>
      </div>
    </div>
    <button v-if="!disabled" @click="addCard">＋ 添加卡片</button>
  </div>
</template>

<style scoped>
.card-editor { border: 1px dashed var(--border-strong); border-radius: 8px; padding: 12px; margin-bottom: 12px; }
.row-set { display: flex; gap: 14px; flex-wrap: wrap; align-items: flex-end; }
.row-set .field { margin-bottom: 8px; }
/* 卡片级开关（平滑曲线/统计值） */
.check-inline { display: inline-flex; align-items: center; gap: 5px; font-size: 12.5px; margin-bottom: 8px; cursor: pointer; white-space: nowrap; }
.check-inline input { width: auto; height: auto; margin: 0; accent-color: var(--accent); }
/* 数据源行：单行纪律（Grafana 式）——查询行永不折行，窄容器收缩省略；
   移动端行改纵向堆叠（见底部 @media），保住触控可用性 */
.inline-row {
  display: flex;
  gap: 8px;
  margin-bottom: 8px;
  align-items: center;
  flex-wrap: nowrap;
}
/* 输入基线交由全局 styles.css 的列宽阶梯（.inline-row .ddsel-trigger 与 w-* 阶梯）统一管 */
.inline-row .danger { flex: none; }
/* Spark 趋势开关：复用全局 .check-inline（已含 flex 居中），仅补 flex:none 防被压缩 */
.spark-toggle { flex: none; }
/* 实例宏行的趋势占位：宽度 = 复选框 14 + gap 5 + 「趋势」文字，与开关行等宽对齐 */
.spark-spacer { flex: none; width: 44px; }
/* 数据源行内色板：6 色直接点选（无需弹层），选中 ring 标记；末位 ColorPicker 为自定义取色入口 */
.swatch-row { display: flex; align-items: center; gap: 3px; flex: none; margin-bottom: 8px; }
.swatch-dot { width: 14px; height: 14px; padding: 0; border-radius: 50%; border: 1px solid rgba(0, 0, 0, 0.15); cursor: pointer; flex: none; transition: transform 0.1s; }
.swatch-dot:hover:not(:disabled) { transform: scale(1.2); }
.swatch-dot.on { box-shadow: 0 0 0 1.5px var(--bg-panel), 0 0 0 3px var(--accent); }
.swatch-dot:disabled { cursor: not-allowed; opacity: 0.5; }
/* rate 卡：分子/分母子面板（边框分组，取代松散的标签行） */
.side-panel { border: 1px solid var(--border); border-radius: 8px; padding: 4px 12px 2px; margin-bottom: 8px; }
.side-head { display: flex; align-items: baseline; gap: 10px; margin: 6px 0 2px; }
.side-name { font-size: 13px; font-weight: 600; }
.side-hint { font-size: 12px; color: var(--text-dim); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* 统一行标签列：右对齐不换行（指标/聚合/过滤/展示/预览） */
.row-tag { flex: 0 0 40px; font-size: 12.5px; color: var(--text-dim); text-align: right; line-height: 32px; white-space: nowrap; }
/* 过滤行内的小节标签（值条件 / 实例匹配） */
.mini-label { flex: none; font-size: 12px; color: var(--text-dim); }
/* rate 卡实时预览行：设备选择 + 模拟计算结果 */
.rate-preview .preview-result {
  flex: 1;
  font-size: 12.5px;
  color: var(--accent);
  font-family: var(--mono, monospace);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rate-preview .preview-result.loading { color: var(--text-dim, var(--text-secondary)); }
.sub-block { margin: 12px 0; padding: 12px; border: 1px dashed var(--border-strong); border-radius: 8px; }
.sub-block h4 { margin: 0 0 10px; font-size: 12.5px; color: var(--text-dim); }
.sub-block button[type="button"],
.sub-block > button { margin-top: 4px; }
/* 实例源行的行尾说明（table 卡）：次要信息弱化展示，不与下拉争抢宽度 */
.row-note { flex: 1 1 auto; min-width: 0; font-size: 12px; color: var(--text-dim); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* table 卡列配置表头：与数据行列宽阶梯一一对应 */
.col-head { display: flex; gap: 8px; align-items: center; margin-bottom: 4px; font-size: 11.5px; color: var(--text-dim); user-select: none; }
.col-head .h-grow { flex: 1 1 150px; }
.col-head .h-fit { flex: 0 1 110px; }
/* 取值列与列标题共同 grow（长指标名如 ifHCInOctets 需要宽度），数据行用相同阶梯 */
.col-head .h-key { flex: 1.2 1 150px; }
.col-head .h-narrow { flex: 0 0 84px; }
.col-head .h-spark { flex: none; min-width: 44px; }
.col-head .h-op { flex: none; width: 28px; }

@media (max-width: 768px) {
  .inline-row { flex-direction: column; align-items: stretch; }
  .inline-row input { width: 100% !important; flex: none !important; }
  .row-set { flex-direction: column; align-items: stretch; }
  .col-head { display: none; }
  .row-note { white-space: normal; }
  .row-tag { text-align: left; line-height: 24px; }
  .side-hint { white-space: normal; }
}
</style>
