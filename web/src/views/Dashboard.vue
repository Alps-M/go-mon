<script setup>
// 总览页（Dashboard）：Grafana 式可配置仪表盘。
// 布局与交互完全借鉴 DeviceDetail.vue 的拖拽卡片网格（grid-layout-plus）：
// 查看态只读定位，编辑态拖标题栏移动、右下角缩放；布局按用户保存到后端
// （GET/PUT /api/dashboard/layout，settings 表 per-user key）。
// 组件类型 9 种：设备/Agent 环形图、活跃告警、严重度分布、最近告警（系统 5 件套）
// + 文字卡（受限 Markdown）、拓扑图（TopoCanvas 只读）、指标图表（UPlotChart）、
// LLD 表格（设备详情页 table 卡实例行，配置选设备 + 表格卡）。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { GridLayout, GridItem } from 'grid-layout-plus'
import { api } from '../api/index.js'
import { extractMacroDevices, fmtUptime, isUptimeKey, formatSeriesRef } from '../macros.js' // 全局指标宏（{设备名:组/指标[/实例]}，与拓扑连线宏同源，图例默认名同用 formatSeriesRef）
import TopoCanvas from '../components/TopoCanvas.vue'
import UPlotChart from '../components/UPlotChart.vue'
import DashBackdrop from '../components/dashboard/DashBackdrop.vue' // 大屏沉浸式动态背景（per-screen fx）
import SystemCard from '../components/dashboard/SystemCard.vue' // 系统统计五件套（device/agent/alerts/severity/recent）
import TextCardBody from '../components/dashboard/TextCardBody.vue' // 文字卡正文渲染（受限 Markdown + 指标宏）
import CardConfigDialog from '../components/dashboard/CardConfigDialog.vue' // 组件配置弹窗（text/topo/chart/table 四合一）
import { ADD_OPTIONS, LINE_COLORS, SEV_ORDER, WIDGET_META } from '../components/dashboard/shared.js'
import { useTimeRange } from '../lib/useTimeRange.js' // 时间范围状态机（R-2，与 DeviceDetail 同源）
import TimeRangeFab from '../components/TimeRangeFab.vue' // 全局时间悬浮控件（预设/自定义/刷新）
import { confirm } from '../components/confirm.js'

const router = useRouter()

// ---- 网格常量（与 DeviceDetail 一致，保证两页视觉节奏统一） ----
const COLS = 12
const ROW_H = 30

// 系统统计五件套类型（交给 SystemCard 渲染；其余类型在下方分支展开）
const SYS_CARD_TYPES = ['device', 'agent', 'alerts', 'severity', 'recent']

// ---- 数据刷新（系统统计 + 图表卡数据，共用 autoMs 定时器） ----
const stats = ref(null)
const loading = ref(false)
const error = ref('')
const autoMs = ref(30000) // 自动刷新间隔（毫秒），0 = 关闭

// ---- 时间范围状态机（R-2，与 DeviceDetail 同款设计）：图表卡内拖选缩放、
// ---- 预设切换、自定义窗口统一经 tr；onApply 重载图表并播放显现动画。
// ---- 注意：tr 声明在 loadCharts 之后也可被其引用（函数调用时机在 onApply）。
const tr = useTimeRange({ defaultSec: 3600, onApply: () => loadCharts(true) })

// 图表内拖选缩放接线（UPlotChart @zoom）：写入自定义窗口后由 onApply 重载
function applyZoom(range) {
  tr.applyZoom(range)
}
const lastUpdated = ref('')
let timer = null

const AUTO_OPTIONS = [
  { value: 0, label: '自动刷新：关' },
  { value: 15000, label: '每 15 秒' },
  { value: 30000, label: '每 30 秒' },
  { value: 60000, label: '每 60 秒' },
]

// 严重度分布数组（按 critical→info 排序，数量为 0 的也显示，保持位置稳定）。
const severityRows = ref([])

async function load(animate = false) {
  loading.value = true
  error.value = ''
  try {
    stats.value = await api.dashboard()
    const m = stats.value.alert_by_severity || {}
    severityRows.value = SEV_ORDER.map((s) => ({ sev: s, n: m[s] || 0 }))
    lastUpdated.value = new Date().toLocaleTimeString()
    loadCharts(animate) // 图表卡跟随刷新（静默更新，失败不打断统计刷新）
    loadTextMacros() // 文字卡指标宏数据跟随刷新
    loadTables() // LLD 表格卡实例行跟随刷新
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

function startAuto() {
  stopAuto()
  if (autoMs.value > 0) timer = setInterval(() => load(), autoMs.value)
}
function stopAuto() { if (timer) { clearInterval(timer); timer = null } }

watch(autoMs, startAuto)

// ---- 布局：layout 只存坐标（grid-layout-plus 会原地修改），widget 定义单独存，靠 i 关联 ----
// 多大屏：screens 为屏列表 [{id,name}]，activeId 为当前屏；每屏布局独立保存
// （?screen=<id>），无屏上下文时回退旧单屏 key。localStorage 记忆当前选择。
const layout = ref([])
const widgets = ref([]) // [{i, type, title, text, mapId, deviceId, keys, labels, rangeSec, unit}]
const layoutReady = ref(false)
const editable = ref(false)
const saving = ref(false)
const screens = ref([])
const activeId = ref('')
const switching = ref(false) // 切屏中：防止连点重入与自动刷新竞态
const SCREEN_KEY = 'go-mon:dash:screen'
const screenOptions = computed(() => screens.value.map((s) => ({ value: s.id, label: s.name })))

// ---- 背景动效：per-screen 属性（dashScreen.bg，空 = 默认星云），编辑态切换即时落库 ----
const BG_FX_OPTIONS = [
  { value: 'aurora', label: '星云光斑（默认）' },
  { value: 'network', label: '粒子星链' },
  { value: 'pulse', label: '声呐脉冲' },
  { value: 'sweep', label: '雷达扫描' },
  { value: 'mesh', label: '流动光晕' },
  { value: 'stars', label: '深空星野' },
  { value: 'none', label: '无背景' },
]
const activeScreen = computed(() => screens.value.find((s) => s.id === activeId.value))
const bgFx = computed(() => activeScreen.value?.bg || 'aurora')

// onBgFxChange 切换背景动效：乐观更新本地 + 调接口落库，失败回滚
async function onBgFxChange(v) {
  const cur = activeScreen.value
  if (!cur || v === (cur.bg || 'aurora')) return
  const old = cur.bg || ''
  cur.bg = v
  try {
    await api.renameDashScreen(activeId.value, '', v)
  } catch (e) {
    cur.bg = old
    error.value = `背景动效保存失败: ${e.message}`
  }
}

// ---- 卡片透明度：per-screen 属性（dashScreen.glass，0 = 默认跟随主题），滑块连续调节 ----
// 存的是面板不透明度（越大越实），通过覆盖 .page 上的 --glass-card 变量作用于毛玻璃卡片
const glassLabel = computed(() => {
  const g = activeScreen.value?.glass || 0
  return g ? `${Math.round(g * 100)}%` : '默认'
})
// glassStyle 把不透明度映射为 --glass-card 变量覆盖（绑在 .page 上，作用于毛玻璃卡片）
const glassStyle = computed(() => {
  const g = activeScreen.value?.glass || 0
  if (!g) return undefined
  return { '--glass-card': `color-mix(in srgb, var(--bg-panel) ${Math.round(g * 100)}%, transparent)` }
})

// onGlassInput 拖动中：即时预览（只改本地不落库），首次触发记下拖动前值用于失败回滚
let glassOld = null
function onGlassInput(e) {
  const cur = activeScreen.value
  if (!cur) return
  if (glassOld === null) glassOld = cur.glass || 0
  cur.glass = Number(e.target.value) / 100
}

// onGlassCommit 松手落库（0 = 重置为跟随主题），失败回滚到拖动前值
async function onGlassCommit(e) {
  const cur = activeScreen.value
  if (!cur) return
  const g = Number(e.target.value) / 100
  const old = glassOld ?? g
  glassOld = null
  if (g === old) return
  try {
    await api.renameDashScreen(activeId.value, '', '', g)
  } catch (err) {
    cur.glass = old
    e.target.value = Math.round(old * 100)
    error.value = `透明度保存失败: ${err.message}`
  }
}

const widgetOf = (i) => widgets.value.find((w) => w.i === i)

function titleOf(w) {
  if (!w) return ''
  if (w.title) return w.title
  if (w.type === 'chart' && w.deviceId) return deviceName(w.deviceId) || WIDGET_META.chart.label
  // LLD 表格默认标题：设备名 · 卡名（两者都有才拼，否则回退类型 label）
  if (w.type === 'table' && w.deviceId && w.card) {
    const dn = deviceName(w.deviceId)
    return dn ? `${dn} · ${w.card}` : w.card
  }
  return WIDGET_META[w.type]?.label || w.type
}
const isConfigurable = (w) => !!w && !!WIDGET_META[w.type]?.configurable

// 未保存过布局时的出厂默认（与改造前页面排布一致：4 统计卡一行 + 最近告警通栏）。
function defaultLayoutAll() {
  const defs = [
    { type: 'device', x: 0, y: 0 },
    { type: 'agent', x: 3, y: 0 },
    { type: 'alerts', x: 6, y: 0 },
    { type: 'severity', x: 9, y: 0 },
    { type: 'recent', x: 0, y: 6 },
  ]
  const out = []
  for (const d of defs) {
    const meta = WIDGET_META[d.type]
    const i = `sys-${d.type}`
    widgets.value.push({ i, type: d.type, title: '', text: '', mapId: null, deviceId: null, keys: [], labels: {}, rangeSec: 3600, unit: '' })
    out.push({ i, x: d.x, y: d.y, w: meta.w, h: meta.h, minW: meta.minW, minH: meta.minH })
  }
  return out
}

// applyLayout 把保存的布局条目拆分为坐标 + 定义；未知类型直接丢弃（防止类型演进后残留垃圾）。
function applyLayout(saved) {
  widgets.value = []
  const out = []
  if (Array.isArray(saved)) {
    for (const raw of saved) {
      const meta = WIDGET_META[raw.type]
      if (!meta || !raw.i) continue
      widgets.value.push({
        i: raw.i, type: raw.type,
        title: raw.title || '', text: raw.text || '',
        mapId: raw.mapId ?? null, deviceId: raw.deviceId ?? null,
        keys: Array.isArray(raw.keys) ? raw.keys : [],
        labels: raw.labels && typeof raw.labels === 'object' ? raw.labels : {},
        // colors：chart 卡逐序列配色（保存体展开整个 widget，此前恢复时遗漏导致刷新丢配色）
        colors: raw.colors && typeof raw.colors === 'object' ? raw.colors : {},
        rangeSec: raw.rangeSec || 3600, unit: raw.unit || '',
        // card：table 卡绑定的 table 卡名（同类遗漏，刷新后表格卡空白）
        card: raw.card || '',
      })
      out.push({
        i: raw.i, x: raw.x || 0, y: raw.y || 0,
        w: Math.min(raw.w || meta.w, COLS), h: Math.max(meta.minH, raw.h || meta.h),
        minW: meta.minW, minH: meta.minH,
      })
    }
  }
  // 未配置过（null）落出厂默认布局；显式空数组 = 用户清空过的屏，保持空屏不回弹
  layout.value = out.length ? out : (Array.isArray(saved) ? [] : defaultLayoutAll())
  layoutReady.value = true
}

// 编辑模式切换：关闭编辑时保存布局（与 DeviceDetail 一致）。
function toggleEdit() {
  if (editable.value) saveLayout()
  editable.value = !editable.value
}

async function saveLayout() {
  // 保存时合并坐标与定义字段为一个完整条目数组。
  const body = layout.value.map((it) => {
    const w = widgetOf(it.i)
    return { ...(w || { i: it.i, type: 'text' }), x: it.x, y: it.y, w: it.w, h: it.h }
  })
  saving.value = true
  try {
    await api.saveDashLayout(body, activeId.value)
  } catch (e) {
    error.value = `布局保存失败: ${e.message}`
  } finally {
    saving.value = false
  }
}

// ---- 多大屏：切换 + 管理（新建/重命名/删除） ----

// loadActiveLayout 拉取当前屏布局并应用（失败/未配置时落到出厂默认布局）。
async function loadActiveLayout() {
  layoutReady.value = false
  applyLayout(await api.getDashLayout(activeId.value).catch(() => null))
}

// onSwitchScreen 切换大屏：先把旧屏编辑态布局落盘（此时 activeId 仍是旧屏），
// 再切 activeId 并加载新屏布局。注意必须手动管理（不能用 v-model），
// 否则 v-model 先更新 activeId 会导致 saveLayout 把旧屏布局写进新屏 key。
async function onSwitchScreen(id) {
  if (!id || id === activeId.value || switching.value) return
  switching.value = true
  try {
    if (editable.value) { editable.value = false; await saveLayout() }
    activeId.value = id
    localStorage.setItem(SCREEN_KEY, id)
    await loadActiveLayout()
    load(true)
  } finally {
    switching.value = false
  }
}

// ---- 大屏管理弹窗：screensForm 是 screens 的拷贝，重命名 @change 即时落库 ----
const showScreenMgr = ref(false)
const screensForm = ref([])

function openScreenMgr() {
  screensForm.value = screens.value.map((s) => ({ ...s }))
  showScreenMgr.value = true
}

// onScreenNameChange 重命名即时保存（失焦触发）；空名时回滚为当前名称。
async function onScreenNameChange(item) {
  const name = item.name.trim()
  if (!name) {
    item.name = screens.value.find((s) => s.id === item.id)?.name || item.name
    return
  }
  item.name = name
  try {
    await api.renameDashScreen(item.id, name)
    const t = screens.value.find((s) => s.id === item.id)
    if (t) t.name = name
  } catch (e) {
    error.value = `重命名失败: ${e.message}`
  }
}

// addScreen 新建大屏并立即切换过去。
async function addScreen() {
  try {
    const sc = await api.createDashScreen('')
    screens.value.push(sc)
    screensForm.value.push({ ...sc })
    await onSwitchScreen(sc.id)
  } catch (e) {
    error.value = `新建大屏失败: ${e.message}`
  }
}

// delScreen 删除大屏（连同布局）；至少保留一块；删除当前屏时自动切到剩余第一块。
async function delScreen(item) {
  if (screens.value.length <= 1) { error.value = '至少保留一个大屏'; return }
  if (!await confirm({
    title: '删除大屏',
    message: `删除大屏「${item.name}」？其布局将一并删除。`,
    confirmText: '删除', danger: true,
  })) return
  try {
    await api.deleteDashScreen(item.id)
    const isCurrent = activeId.value === item.id
    screens.value = screens.value.filter((s) => s.id !== item.id)
    screensForm.value = screensForm.value.filter((s) => s.id !== item.id)
    if (isCurrent) {
      editable.value = false // 被删屏的编辑态直接丢弃，不落盘
      const next = screens.value[0]
      if (next) await onSwitchScreen(next.id)
    }
  } catch (e) {
    error.value = `删除失败: ${e.message}`
  }
}

// ---- 添加 / 删除组件 ----
const addType = ref(null)
watch(addType, (t) => {
  if (!t) return
  addWidget(t)
  addType.value = null
})

function addWidget(type) {
  const meta = WIDGET_META[type]
  if (!meta) return
  const i = `${type}-${Date.now().toString(36)}`
  const maxY = layout.value.length ? Math.max(...layout.value.map((it) => it.y + it.h)) : 0
  widgets.value.push({ i, type, title: '', text: '', mapId: null, deviceId: null, keys: [], labels: {}, rangeSec: 3600, unit: '', card: '' })
  layout.value.push({ i, x: 0, y: maxY, w: Math.min(meta.w, COLS), h: meta.h, minW: meta.minW, minH: meta.minH })
  if (meta.configurable) openConfig(i)
  else nextTick(() => window.scrollTo({ top: document.body.scrollHeight, behavior: 'smooth' }))
}

function removeWidget(i) {
  layout.value = layout.value.filter((it) => it.i !== i)
  widgets.value = widgets.value.filter((w) => w.i !== i)
}

// ---- 配置弹窗（text/topo/chart/table 四合一组件 CardConfigDialog，深拷贝编辑保存时写回） ----
const showConfig = ref(false)
const configWidget = ref(null) // 当前配置的 widget 引用（对话框内部深拷贝编辑）

const devices = ref([])
function deviceName(id) { return devices.value.find((d) => d.id === id)?.name || '' }

// openConfig 打开配置弹窗：widget 引用交给对话框深拷贝编辑（依赖数据由对话框按类型拉取）。
function openConfig(i) {
  const w = widgetOf(i)
  if (!w) return
  configWidget.value = w
  showConfig.value = true
}

// onSaveConfig 配置保存：写回 widget 并按类型立即刷新对应卡数据（保存即可见，不等下一轮自动刷新）。
function onSaveConfig(form) {
  const w = widgetOf(form.i)
  if (w) Object.assign(w, form)
  showConfig.value = false
  // chart 配置变化后立即刷新该卡数据（播动画）。
  if (form.type === 'chart') loadCharts(true)
  // text 卡宏自带设备名：保存后立即刷新宏数据（保存即可见宏值，不等下一轮自动刷新）。
  if (form.type === 'text') loadTextMacros()
  // LLD 表格卡：保存后立即拉取所选设备表格数据，保存即可见。
  if (form.type === 'table') loadTables()
}

// ---- 指标图表卡数据（数据流与 DeviceDetail.loadCharts 一致） ----
const chartData = ref({})
const revealTick = ref(0)

function yFormatOf(w) {
  if (w.unit === '%') return 'percent'
  if (w.unit === 'bps') return 'bps'
  return 'auto'
}

async function loadCharts(animate = false) {
  const charts = widgets.value.filter((w) => w.type === 'chart' && w.deviceId && (w.keys || []).length)
  // 时间窗：拖选缩放/自定义期间跟随全局窗口（tr.activeRange，与 DeviceDetail 一致），
  // 否则保持每卡独立 rangeSec 的既有行为
  const g = tr.useCustomRange ? tr.activeRange() : null
  await Promise.all(charts.map(async (w) => {
    const to = g ? g.to : Math.floor(Date.now() / 1000)
    const from = g ? g.from : to - (w.rangeSec || 3600)
    try {
      const resp = await api.queryMetrics(w.deviceId, { from, to, keys: w.keys, max: 600 })
      const out = w.keys.map((k, idx) => ({
        // 图例：手动配置优先，未配置按统一宏格式显示（formatSeriesRef，macros.js 单一实现）；
        // 颜色：手动配色优先，未配色按序号轮转。
        label: w.labels?.[k] || formatSeriesRef(deviceName(w.deviceId), k),
        color: w.colors?.[k] || LINE_COLORS[idx % LINE_COLORS.length],
        points: resp.series?.[k] || [],
      }))
      chartData.value = { ...chartData.value, [w.i]: out }
    } catch { /* 单卡失败不影响其他卡 */ }
  }))
  if (animate) revealTick.value++
}

// ---- LLD 表格卡数据：复用设备详情页 table 卡（LLD 实例行），按设备去重拉取 /devices/{id}/cards ----
const tableData = ref({}) // widget.i → table CardView（columns + rows）

async function loadTables() {
  const tws = widgets.value.filter((w) => w.type === 'table' && w.deviceId && w.card)
  if (!tws.length) return
  // 同设备多卡共享一次请求；单设备失败不影响其他卡
  const views = {} // deviceId → deviceCardsView
  await Promise.all([...new Set(tws.map((w) => w.deviceId))].map(async (id) => {
    try { views[id] = await api.deviceCards(id) } catch { /* 单设备失败不影响其他卡 */ }
  }))
  const next = { ...tableData.value }
  for (const w of tws) {
    const card = (views[w.deviceId]?.cards || []).find((c) => c.type === 'table' && c.name === w.card)
    next[w.i] = card || null // 表格被删/改名时置空，渲染回落到提示文案
  }
  tableData.value = next
}

// ---- 文字卡指标宏（Grafana 风格）：{设备名:组/指标[/实例]} 替换为设备最新值，随自动刷新动态更新 ----
const textSeries = ref({}) // deviceId → seriesView[]（宏数据源按设备共享，卡内宏自带设备名不依赖卡片绑定）

// loadTextMacros 拉取所有文字卡宏引用设备的最新值快照（30s 自动刷新与手动刷新共用）。
async function loadTextMacros() {
  const names = new Set()
  for (const w of widgets.value) {
    if (w.type === 'text') extractMacroDevices(w.text).forEach((n) => names.add(n))
  }
  if (!names.size) return
  // 设备名 → id 映射依赖设备列表；首屏 load 先于设备列表到达时此处补拉一次
  if (!devices.value.length) {
    try { devices.value = (await api.listDevices()) || [] } catch { return }
  }
  const ids = [...names]
    .map((n) => devices.value.find((d) => d.name === n)?.id)
    .filter((id) => id != null)
  await Promise.all(ids.map(async (id) => {
    try {
      textSeries.value = { ...textSeries.value, [id]: await api.listSeries(id) }
    } catch { /* 单设备失败不影响其他卡 */ }
  }))
}

// seriesMacroKey 指标的宏标识：ifHCInOctets/3（无实例时仅符号）。
const seriesMacroKey = (s) => (s.instance ? `${s.symbol}/${s.instance}` : s.symbol)

// findSeries 按宏标识查指标：先精确匹配 symbol/instance，再回退同符号第一条（容错省写实例）。
function findSeries(arr, macroKey) {
  if (!arr || !macroKey) return null
  // 宏标识支持三种写法：指标/实例（sysUptime）、组/指标（system/sysUptime）、组/指标/实例（ifHCInOctets/3 同理）。
  const full = (s) => [s.group, s.symbol, s.instance].filter(Boolean).join('/')
  return arr.find((s) => seriesMacroKey(s) === macroKey)
    || arr.find((s) => full(s) === macroKey)
    || arr.find((s) => s.symbol === macroKey)
    || null
}

// macroText 文字卡宏取值：按宏内设备名定位设备，查其最新值快照（设备不存在显示 --）。
function macroText(devName, key) {
  const id = devices.value.find((d) => d.name === devName)?.id
  return seriesValText(findSeries(textSeries.value[id], key))
}

// fmtMetricVal 最新值自适应格式化：% / bps / 时长（uptime 类无单位秒数）专用，通用 k/M/G 简写 + 单位。
function fmtMetricVal(s) {
  const v = s.value
  const u = s.unit || ''
  const abs = Math.abs(v)
  if (u === '%') return v.toFixed(1) + '%'
  if (u === 'bps') {
    if (abs >= 1e9) return (v / 1e9).toFixed(2) + ' Gbps'
    if (abs >= 1e6) return (v / 1e6).toFixed(2) + ' Mbps'
    if (abs >= 1e3) return (v / 1e3).toFixed(1) + ' Kbps'
    return v.toFixed(0) + ' bps'
  }
  // uptime 类指标（sysUptime 等）后端存秒数：全局 fmtUptime 格式化成人类可读时长（在线时间）。
  if (!u && isUptimeKey(s.symbol)) return fmtUptime(v)
  let n
  if (abs >= 1e9) n = (v / 1e9).toFixed(2) + 'G'
  else if (abs >= 1e6) n = (v / 1e6).toFixed(2) + 'M'
  else if (abs >= 1e3) n = (v / 1e3).toFixed(1) + 'K'
  else if (abs >= 100) n = v.toFixed(0)
  else if (abs >= 10) n = v.toFixed(1)
  else n = v.toFixed(2)
  return n + (u ? ' ' + u : '')
}

// seriesValText 宏显示文本：数值自适应格式化，无数值回退文本值，找不到显示 --（Grafana N/A 风格）。
function seriesValText(s) {
  if (!s) return '--'
  return s.value != null ? fmtMetricVal(s) : (s.text_value || '--')
}

// macroAutoName 宏的自动名（Grafana "Value and name" 模式）：设备名 · 指标中文名（无中文名回退宏键）。
// 行文字为空或多宏区分时作为 stat 名字显示在值下方；series 未拉到时回退宏键本身。
function macroAutoName(devName, key) {
  const id = devices.value.find((d) => d.name === devName)?.id
  const s = findSeries(textSeries.value[id], key)
  return `${devName} · ${s ? (s.label || seriesMacroKey(s)) : key}`
}

// previewMacroText 配置预览宏取值：设备快照未拉过时异步补拉（响应式更新后预览自动出值）。
function previewMacroText(devName, key) {
  const dev = devices.value.find((d) => d.name === devName)
  if (!dev) return '--'
  if (!textSeries.value[dev.id]) {
    textSeries.value = { ...textSeries.value, [dev.id]: [] } // 占位防止重复拉取
    api.listSeries(dev.id)
      .then((s) => { textSeries.value = { ...textSeries.value, [dev.id]: s } })
      .catch(() => {})
  }
  return seriesValText(findSeries(textSeries.value[dev.id], key))
}

// ---- 拓扑卡：点击节点跳设备详情 ----
function onTopoNodeClick(deviceId) {
  if (deviceId) router.push(`/devices/${deviceId}`)
}

// 拖拽/缩放结束后回写布局（grid-layout-updated 传出的是同一数组引用，赋值不会引发回环）。
function onLayoutUpdated(newLayout) {
  layout.value = newLayout
}

onMounted(async () => {
  // 大屏列表：失败时降级为空列表（activeId 空 → 布局请求不带 screen 参数，回退旧单屏 key）
  try {
    screens.value = (await api.listDashScreens()).items || []
  } catch { screens.value = [] }
  const savedScreen = localStorage.getItem(SCREEN_KEY)
  activeId.value = savedScreen && screens.value.some((s) => s.id === savedScreen)
    ? savedScreen
    : (screens.value[0]?.id || '')
  await loadActiveLayout()
  load(true)
  startAuto()
  // 设备列表供 chart 卡标题与配置弹窗使用（失败不阻塞页面）。
  api.listDevices().then((ds) => { devices.value = ds || [] }).catch(() => {})
})
onBeforeUnmount(stopAuto)
</script>

<template>
  <div class="page" :style="glassStyle">
    <!-- 沉浸式动态背景层（按大屏配置切换动效，fixed 全屏铺底，纯装饰不响应交互） -->
    <DashBackdrop :fx="bgFx" />
    <div class="page-head">
      <h1>总览</h1>
      <div class="actions">
        <!-- 多大屏：右上角下拉切换 + 管理弹窗（重命名失焦即时保存） -->
        <div class="scr-picker">
          <DropdownSelect :model-value="activeId" :options="screenOptions" style="width: 150px"
            :disabled="switching" @update:model-value="onSwitchScreen" />
          <button :disabled="switching" title="管理大屏（新建 / 重命名 / 删除）" @click="openScreenMgr">⚙</button>
        </div>
        <span v-if="lastUpdated" class="hint update-hint"><i class="upd-dot" :class="{ busy: loading }" aria-hidden="true"></i>{{ lastUpdated }} 更新</span>
        <DropdownSelect v-model="autoMs" style="width: 150px" :options="AUTO_OPTIONS" />
        <!-- 刷新：文本固定防宽度变化抖动，loading 反馈由旋转指示点（upd-dot）承担 -->
        <button :disabled="loading" title="刷新" @click="load(true)">刷新</button>
        <!-- 添加组件（仅编辑态）：选中类型即添加，可配置类型自动打开配置弹窗 -->
        <DropdownSelect v-if="editable" v-model="addType" style="width: 140px" :options="ADD_OPTIONS" placeholder="＋ 添加组件" />
        <!-- 背景动效（仅编辑态）：per-screen 属性，切换即时落库 -->
        <DropdownSelect v-if="editable" :model-value="bgFx" :options="BG_FX_OPTIONS" style="width: 158px"
          title="背景动效（按大屏保存）" @update:model-value="onBgFxChange" />
        <!-- 卡片透明度（仅编辑态）：滑块连续调节，拖动即时预览，松手落库（0 = 默认跟随主题） -->
        <div v-if="editable" class="glass-ctl" title="卡片透明度（按大屏保存）">
          <input type="range" min="0" max="100" step="1" aria-label="卡片透明度"
            :value="Math.round((activeScreen?.glass || 0) * 100)"
            @input="onGlassInput" @change="onGlassCommit" />
          <span>{{ glassLabel }}</span>
        </div>
        <button :class="{ on: editable }" :disabled="saving" @click="toggleEdit"
          :title="editable ? '退出编辑并保存布局' : '进入布局编辑（拖拽标题栏移动卡片）'">
          {{ editable ? '完成布局' : '编辑布局' }}
        </button>
      </div>
    </div>

    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="dash-grid-wrap" :class="{ editing: editable }">
      <GridLayout
        v-if="layoutReady && layout.length > 0"
        :layout="layout"
        :col-num="COLS"
        :row-height="ROW_H"
        :margin="[8, 8]"
        :is-draggable="editable"
        :is-resizable="editable"
        :vertical-compact="true"
        :use-css-transforms="true"
        @layout-updated="onLayoutUpdated"
        class="card-grid"
      >
        <GridItem
          v-for="(item, idx) in layout"
          :key="item.i"
          :x="item.x" :y="item.y" :w="item.w" :h="item.h"
          :min-w="item.minW" :min-h="item.minH"
          :i="item.i"
          drag-allow-from=".grid-panel-head"
          drag-ignore-from="select, button, input, a, textarea, canvas, .uplot, .uplot-wrap"
        >
          <div v-if="widgetOf(item.i)" class="grid-panel" :data-type="widgetOf(item.i).type" :style="{ '--stagger': idx }">
            <!-- 统一标题栏：编辑态加拖柄 + 配置/删除；查看态仅标题 -->
            <div class="grid-panel-head">
              <span v-if="editable" class="grid-panel-grip" title="拖拽移动卡片">⠿</span>
              <span class="grid-panel-title" :title="titleOf(widgetOf(item.i))">{{ titleOf(widgetOf(item.i)) }}</span>
              <button v-if="editable && isConfigurable(widgetOf(item.i))" class="gp-btn" title="配置组件"
                @click="openConfig(item.i)">
⚙
</button>
              <button v-if="editable" class="gp-btn gp-btn-del" title="删除组件"
                @click="removeWidget(item.i)">
✕
</button>
            </div>
            <div class="grid-panel-body">
              <!-- 系统统计五件套：device/agent/alerts/severity/recent 交给 SystemCard 渲染（片段根直插 grid-panel-body） -->
              <SystemCard v-if="SYS_CARD_TYPES.includes(widgetOf(item.i).type)"
                :type="widgetOf(item.i).type" :stats="stats" :sev-rows="severityRows" />

              <!-- 文字卡片：受限 Markdown + {设备名:组/指标[/实例]} 宏；
                   宏行渲染为 Grafana Stat 块（label 小灰字 + 大号数值），单 stat 块时 hero 模式 -->
              <TextCardBody v-else-if="widgetOf(item.i).type === 'text'"
                :text="widgetOf(item.i).text || ''" :get-text="macroText" :get-name="macroAutoName"
                hero-mode empty-text="空白文字卡，点击 ⚙ 编辑内容" />

              <!-- 拓扑图：只读画布，点击节点跳设备详情 -->
              <template v-else-if="widgetOf(item.i).type === 'topo'">
                <TopoCanvas v-if="widgetOf(item.i).mapId" :map-id="widgetOf(item.i).mapId"
                  :interval="autoMs ? autoMs / 1000 : 0" @node-click="onTopoNodeClick" />
                <p v-else class="hint empty-hint">未选择拓扑图，点击 ⚙ 配置</p>
              </template>

              <!-- 指标图表：UPlotChart，跟随自动刷新 -->
              <template v-else-if="widgetOf(item.i).type === 'chart'">
                <UPlotChart v-if="widgetOf(item.i).deviceId && (widgetOf(item.i).keys || []).length"
                  :reveal-key="revealTick" :series="chartData[item.i] || []"
                  :y-format="yFormatOf(widgetOf(item.i))" :area="true"
                  @zoom="applyZoom" />
                <p v-else class="hint empty-hint">未选择设备指标，点击 ⚙ 配置</p>
              </template>

              <!-- LLD 表格：设备详情页 table 卡实例行，样式与最近告警表格一致（卡内滚动） -->
              <template v-else-if="widgetOf(item.i).type === 'table'">
                <template v-if="widgetOf(item.i).deviceId && widgetOf(item.i).card">
                  <div v-if="tableData[item.i]?.rows?.length" class="recent-body">
                    <table class="data">
                      <thead>
                        <tr><th v-for="col in tableData[item.i].columns" :key="col">{{ col }}</th></tr>
                      </thead>
                      <tbody>
                        <tr v-for="row in tableData[item.i].rows" :key="row.key">
                          <td v-for="(cell, j) in row.cells" :key="j" class="mono">
                            {{ cell.text_value ?? (cell.value == null ? '-' : fmtMetricVal({ value: cell.value, unit: cell.unit })) }}
                          </td>
                        </tr>
                      </tbody>
                    </table>
                  </div>
                  <p v-else class="hint empty-hint">暂无实例数据（等待采集或表格已移除）</p>
                </template>
                <p v-else class="hint empty-hint">未选择设备 LLD 表格，点击 ⚙ 配置</p>
              </template>
            </div>
          </div>
        </GridItem>
      </GridLayout>
      <p v-else-if="layoutReady" class="hint empty-hint">
        当前没有任何组件，点击「编辑布局」后通过「＋ 添加组件」自由搭建仪表盘。
      </p>
    </div>

    <!-- 组件配置弹窗（text/topo/chart/table 四合一组件）：对话框内深拷贝编辑，保存时写回 widget -->
    <CardConfigDialog v-if="showConfig && configWidget" :widget="configWidget" :devices="devices"
      :preview-text="previewMacroText" :preview-name="macroAutoName"
      @save="onSaveConfig" @close="showConfig = false" />

    <!-- 大屏管理弹窗：重命名失焦即时保存；新建立即切换；删除需确认且至少保留一块 -->
    <div v-if="showScreenMgr" class="dialog-mask" @click.self="showScreenMgr = false">
      <div class="dialog" style="max-width: 460px; width: 92%">
        <h2>管理大屏</h2>
        <p class="hint">修改名称后失焦即保存；删除大屏会一并删除其布局。</p>
        <div class="scr-list">
          <div v-for="s in screensForm" :key="s.id" class="scr-row">
            <input v-model="s.name" maxlength="50" placeholder="大屏名称"
              @change="onScreenNameChange(s)" />
            <button class="scr-del" title="删除大屏" :disabled="screensForm.length <= 1"
              @click="delScreen(s)">
✕
</button>
          </div>
        </div>
        <div class="dialog-actions">
          <button @click="addScreen">＋ 新建大屏</button>
          <button class="primary" @click="showScreenMgr = false">完成</button>
        </div>
      </div>
    </div>

    <!-- 全局时间悬浮控件（Grafana 风格，与 DeviceDetail 同款）：图表卡内拖选缩放 /
         预设切换 / 自定义窗口统一经 tr；刷新控制与工具栏 autoMs 联动（同一状态） -->
    <TimeRangeFab :tr="tr" :refresh-sec="autoMs ? Math.round(autoMs / 1000) : 0" :refreshing="loading"
      @custom-from="(v) => (tr.customFrom = v)" @custom-to="(v) => (tr.customTo = v)"
      @reset-zoom="applyZoom(null)" @set-refresh="(sec) => (autoMs = sec * 1000)" @refresh-now="load(true)" />
  </div>
</template>

<style scoped>
.update-hint { font-size: 12px; display: inline-flex; align-items: center; gap: 6px; }

/* 多大屏：右上角切换器 + 管理弹窗 */
.scr-picker { display: inline-flex; align-items: center; gap: 6px; }
.scr-list { display: flex; flex-direction: column; gap: 8px; margin: 12px 0; }
.scr-row { display: flex; align-items: center; gap: 8px; }
.scr-row input { flex: 1; min-width: 0; }
.scr-del {
  flex: none; width: 30px; height: 30px; padding: 0;
  color: var(--err); font-size: 14px; line-height: 1;
}
.scr-del:disabled { opacity: 0.35; cursor: not-allowed; }

/* 刷新指示点：空闲为静默圆点，请求中变为旋转弧 */
.upd-dot {
  width: 7px; height: 7px; border-radius: 50%;
  background: var(--text-dim); opacity: 0.75; flex: none;
}
.upd-dot.busy {
  background: transparent;
  border: 2px solid var(--border-strong); border-top-color: var(--accent);
  animation: rot 0.7s linear infinite;
}
@keyframes rot { to { transform: rotate(360deg); } }

/* 工具栏控件跟随卡片玻璃化：与卡片共用 --glass-card / --glass-border（未配置时=主题默认玻璃，
   调透明度滑块后同步变化），半透明底上加与卡片同款高斯模糊保证文字可读；仅覆盖本页右上角 */
.page-head .actions button {
  background: var(--glass-card);
  border-color: var(--glass-border);
  backdrop-filter: blur(18px) saturate(1.5);
  -webkit-backdrop-filter: blur(18px) saturate(1.5);
}
.page-head .actions :deep(.ddsel-trigger) {
  background-color: var(--glass-card);
  backdrop-filter: blur(18px) saturate(1.5);
  -webkit-backdrop-filter: blur(18px) saturate(1.5);
}

/* 卡片透明度滑块（编辑态工具栏）：与 DropdownSelect 触发器同一视觉（bg-input + ring + 同圆角） */
.glass-ctl {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: 34px;
  padding: 0 10px;
  background: var(--glass-card);
  backdrop-filter: blur(18px) saturate(1.5);
  -webkit-backdrop-filter: blur(18px) saturate(1.5);
  border-radius: calc(var(--radius) - 3px);
  box-shadow: 0 0 0 1px var(--border-strong);
}
/* 自绘滑块：细轨道 + accent 圆点，去原生粗轨与 focus 光晕；
   负水平 margin 补偿 thumb 半宽，让 0%/100% 时圆点贴齐容器消除两侧空白 */
.glass-ctl input[type='range'] {
  -webkit-appearance: none;
  appearance: none;
  width: 92px;
  height: 12px;
  margin: 0 -6px;
  background: transparent;
  cursor: pointer;
}
.glass-ctl input[type='range']:focus {
  outline: none;
}
.glass-ctl input[type='range']::-webkit-slider-runnable-track {
  height: 4px;
  border-radius: 2px;
  background: color-mix(in srgb, var(--text) 18%, transparent);
}
.glass-ctl input[type='range']::-webkit-slider-thumb {
  -webkit-appearance: none;
  appearance: none;
  width: 12px;
  height: 12px;
  margin-top: -4px;
  border-radius: 50%;
  background: var(--accent);
  border: none;
  box-shadow: none;
}
.glass-ctl input[type='range']::-moz-range-track {
  height: 4px;
  border-radius: 2px;
  background: color-mix(in srgb, var(--text) 18%, transparent);
}
.glass-ctl input[type='range']::-moz-range-thumb {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: var(--accent);
  border: none;
}
.glass-ctl span {
  font-size: 12px;
  color: var(--text-dim);
  min-width: 30px;
  text-align: right;
}

/* ---- 网格与卡片骨架（与 DeviceDetail 同款，Grafana 风格） ---- */
.dash-grid-wrap { margin: -8px; } /* 抵消 GridItem margin，与页面边缘对齐 */
.card-grid { min-height: 100px; --vgl-placeholder-bg: var(--accent-soft); --vgl-placeholder-opacity: 0.7; }

.vgl-layout {
  background: transparent;
  --vgl-placeholder-bg: var(--accent-soft);
  --vgl-placeholder-opacity: 0.6;
  --vgl-placeholder-z-index: 2;
  --vgl-item-dragging-z-index: 100;
  --vgl-item-dragging-opacity: 0.95;
  --vgl-item-resizing-z-index: 100;
  --vgl-item-resizing-opacity: 0.95;
  --vgl-resizer-size: 14px;
  --vgl-resizer-border-color: var(--text-dim);
  --vgl-resizer-border-width: 2px;
}

/* .page 抬升为堆叠上下文：DashBackdrop（fixed、z-index:-1）沉入底部，页面内容浮于背景之上 */
.page { position: relative; z-index: 1; }

/* 卡片项：沉浸式毛玻璃面板（高斯模糊透出背景光斑，hover 边框提亮 + 主题色光晕） */
.vgl-item {
  background: var(--glass-card);
  border: 1px solid var(--glass-border);
  border-radius: var(--radius);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14), 0 8px 28px rgba(0, 0, 0, 0.14),
    inset 0 1px 0 var(--glass-hi);
  backdrop-filter: blur(18px) saturate(1.5);
  -webkit-backdrop-filter: blur(18px) saturate(1.5);
  overflow: hidden;
  transition: box-shadow 0.15s ease, border-color 0.15s ease;
}
.vgl-item:hover {
  border-color: color-mix(in srgb, var(--accent) 38%, var(--glass-border));
  box-shadow: 0 6px 18px rgba(0, 0, 0, 0.2),
    0 0 30px color-mix(in srgb, var(--accent) 13%, transparent),
    inset 0 1px 0 var(--glass-hi);
}
.editing .vgl-item { user-select: none; }
.editing .vgl-item input,
.editing .vgl-item select,
.editing .vgl-item textarea { user-select: text; }

.grid-panel {
  position: relative;
  height: 100%; display: flex; flex-direction: column; min-height: 0;
  /* 入场瀑布：按卡片序号错峰淡入上浮（挂载时播一次，布局更新不重播） */
  animation: panel-in 0.5s cubic-bezier(0.22, 1, 0.36, 1) backwards;
  animation-delay: min(calc(var(--stagger, 0) * 45ms), 0.6s);
}
@keyframes panel-in {
  from { opacity: 0; transform: translateY(12px) scale(0.985); }
}
/* hover 顶部主题色细线淡入（Grafana 面板质感） */
.grid-panel::before {
  content: '';
  position: absolute; top: 0; left: 0; right: 0; height: 2px;
  border-radius: var(--radius) var(--radius) 0 0;
  background: linear-gradient(90deg, var(--accent), transparent 72%);
  opacity: 0; transition: opacity 0.2s ease;
  pointer-events: none;
}
.vgl-item:hover .grid-panel::before { opacity: 0.55; }
.grid-panel-head {
  flex: none;
  display: flex; align-items: center; gap: 6px;
  padding: 7px 12px 5px;
}
.grid-panel-grip {
  flex: none;
  color: var(--text-dim);
  font-size: 13px; line-height: 1;
  letter-spacing: -2px;
  cursor: grab;
  opacity: 0.7;
}
.grid-panel-head:hover .grid-panel-grip { opacity: 1; color: var(--accent); }
.editing .grid-panel-head { cursor: grab; }
.editing .grid-panel-head:active { cursor: grabbing; }
.grid-panel-title {
  flex: 1; min-width: 0;
  font-size: 12px; color: var(--text-dim);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.grid-panel-body { flex: 1; min-height: 0; padding: 0 12px 10px; display: flex; overflow: hidden; }
.grid-panel-body > * { flex: 1; min-width: 0; min-height: 0; }

/* 编辑态标题栏小按钮（配置/删除） */
.gp-btn {
  flex: none;
  width: 22px; height: 22px;
  padding: 0;
  font-size: 12px; line-height: 1;
  border: 1px solid var(--border-strong);
  border-radius: calc(var(--radius) - 5px);
  background: var(--bg-input); color: var(--text-dim);
  cursor: pointer;
}
.gp-btn:hover { color: var(--accent); border-color: var(--accent); }
.gp-btn-del:hover { color: var(--err); border-color: var(--err); }

/* 统计卡内容垂直居中（设备/Agent/告警卡） */
.grid-panel[data-type="device"] .grid-panel-body,
.grid-panel[data-type="agent"] .grid-panel-body,
.grid-panel[data-type="alerts"] .grid-panel-body { align-items: center; }

/* ---- 最近活跃告警：内容区可滚动，新告警行从左闪现 ---- */
.recent-body { overflow: auto; }
.recent-body table { width: 100%; }
.recent-body tbody tr {
  animation: row-in 0.35s ease backwards;
  animation-delay: var(--d, 0ms);
}
@keyframes row-in { from { opacity: 0; transform: translateX(-6px); } }
.empty-hint { padding: 18px 0; text-align: center; width: 100%; margin: 0; align-self: center; }

/* 无障碍：用户偏好减少动效时，关闭主文件仍持有的装饰动画
   （卡片内容动画已随 SystemCard/TextCardBody/CardConfigDialog/DashBackdrop 各自处理） */
@media (prefers-reduced-motion: reduce) {
  .grid-panel, .upd-dot.busy, .recent-body tbody tr { animation: none !important; }
}

/* 移动端（≤768px）：page-head 换行由全局 styles.css 统一处理，这里补总览页特有部分 */
@media (max-width: 768px) {
  /* 多大屏切换/自动刷新下拉在窄屏不再固定 150px 宽，随内容自适应 */
  .page-head .actions .ddsel-trigger { width: auto !important; min-width: 110px; }
  .scr-picker { display: flex; flex: 1 1 100%; }
  .scr-picker .ddsel-trigger { flex: 1; }
  /* 网格按 12 列排布（布局坐标按桌面语义存储），窄屏容器横向滑动查看完整布局；
     编辑布局（拖拽/缩放）仍建议桌面操作 */
  .dash-grid-wrap { overflow-x: auto; -webkit-overflow-scrolling: touch; }
  /* 更新时间提示窄屏隐藏，给刷新/编辑按钮腾空间 */
  .hint.update-hint { display: none; }
}
</style>
