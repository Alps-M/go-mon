<script setup>
// 设备详情页：统计卡、系统信息，图表由模板 cards 定义驱动。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import DeviceForm from '../components/DeviceForm.vue'
import UPlotChart from '../components/UPlotChart.vue'
import UptimeHeatmap from '../components/UptimeHeatmap.vue'
import IconGlyph from '../components/IconGlyph.vue'
import Dialog from '../components/Dialog.vue'
import TimeRangeFab from '../components/TimeRangeFab.vue'
import DeviceActions from '../components/device/DeviceActions.vue'
import CardNeighbors from '../components/device/CardNeighbors.vue'
import CardSysInfo from '../components/device/CardSysInfo.vue'
import CardTable from '../components/device/CardTable.vue'
import CardStat from '../components/device/CardStat.vue'
import ChartLens from '../components/device/ChartLens.vue'
import { useTimeRange } from '../lib/useTimeRange.js'
import { toast } from '../toast.js'
import { fmtUptime } from '../macros.js' // 运行时长格式化唯一实现（R-6 格式化收敛）
import { fmtCompact, fmtDateTime, fmtStatValue, fmtBps, fmtPct } from '../lib/cardFormat.js'
import {
  COLS, ROW_H, CARD_SIZES, SNAP_W,
  cardKey, cardNaturalH, flowLayout, byWeight,
  defaultLayoutAll, pinDeviceCard, layoutCoordsEqual,
} from '../lib/cardLayout.js'
// grid-layout-plus（Vue3 稳定版网格）：卡片可拖拽/缩放、布局按设备持久化。
import { GridLayout, GridItem } from 'grid-layout-plus'

const props = defineProps({ id: { type: String, required: true } })

const device = ref(null)
const templates = ref([])
const groups = ref([])
const seriesList = ref([])      // 全部 series 最新值（表格/系统信息）
const cardView = ref(null)      // /api/devices/{id}/cards：cards 定义 + 可渲染信息
const neighbors = ref([])       // LLDP 邻居快照（F-3 重构：LibreNMS Device → Neighbors 式信息卡）
const neighborsAt = ref(null)   // 快照时间（agent 上报时刻）

// 自动尺寸开关（设备级编辑表单可配）：开启且用户未手动保存过布局时，
// 布局高度按当前内容自然值渲染（见 cardNaturalH）。
const autoSizeOn = computed(() => !!device.value?.card_auto_size)
const chartData = ref({})       // cardKey(card) → UPlotChart series
const error = ref('')
const formError = ref('')
const showEdit = ref(false)
// 每张 per-instance chart 卡各自的选中实例索引（key = 卡片 name）。
// 多 LLD 组 chart 卡实例体系不同，不能用全局 idx 共享，否则下拉名与实际数据错位。
const selectedByCard = ref({})
const defaultApplied = ref(false)
const refreshSec = ref(Number(localStorage.getItem('go-mon-chart-refresh') || 0))

// 设备置顶条：网格内设备卡滚出视口（被 app-header 遮住）后浮现，名称与操作按钮随处可用
const showDeviceBar = ref(false)

// ---- 卡片网格布局（拖拽/缩放编辑，按设备持久化）----
// layoutItem: { i: cardKey, x, y, w, h, minW, minH }
// 编辑模式开启后卡片可拖拽与缩放，实时预览；关闭后自动保存到后端。
const editable = ref(false)
// table 卡 sparkline 开关：开启后数值列显示短时趋势迷你折线（Grafana table sparkline cell mode）。
// table 卡 sparkline：开关由模板列定义的 Spark 字段控制（非页面级开关）。
// 列 Spark=true 的 from=metric 单元格画迷你趋势线，并显示较上次的变化量与单位。
const sparklineData = ref({}) // series_key → [{ts, v}]
const SPARK_RANGE = 3600 // sparkline 时间窗：最近 1 小时
// sparkCellsForRow：取行内 Spark=true 的单元格（多个 Spark 列各画一条）。
function sparkCellsForRow(cells) { return (cells || []).filter((c) => c.spark && c.series_key) }
// loadSparklines：拉取 Spark 列与 stat 卡 item 的短时趋势数据。
// stat 卡 items 的 spark_keys 由后端填充（逐实例最多前 4 条 series），
// 优先 stat 卡的 key，table 列 spark 次之（查询接口上限 32 keys）。
async function loadSparklines() {
  const keys = []
  const seen = new Set()
  const push = (k) => { if (k && !seen.has(k)) { seen.add(k); keys.push(k) } }
  for (const c of (cardView.value?.cards || [])) {
    if (c.type === 'stat') {
      for (const it of c.items || []) for (const k of it.spark_keys || []) push(k)
    }
    if (c.type !== 'table') continue
    for (const row of (c.rows || [])) for (const cell of (row.cells || [])) {
      if (cell.spark && cell.series_key) push(cell.series_key)
    }
  }
  if (keys.length === 0) return
  const keyArr = keys.slice(0, 32) // 后端限制 max 32 keys
  try {
    const to = Math.floor(Date.now() / 1000)
    const from = to - SPARK_RANGE
    const resp = await api.queryMetrics(props.id, { from, to, keys: keyArr, max: 60 })
    const next = {}
    for (const k of keyArr) next[k] = resp.series[k] || []
    sparklineData.value = { ...sparklineData.value, ...next }
  } catch (e) { /* sparkline 缺失不影响主数据 */ }
}

const layout = ref([])
const layoutReady = ref(false)
// 设备默认布局快照（「存为默认」写入；重置时的恢复点，未设置回退出厂默认）。
const defaultLayoutRaw = ref(null)

// 页面级伪卡片：设备名称与系统信息也参与网格布局（非模板产生，前端固定注入）。
const PSEUDO_CARDS = [
  { name: '设备信息', type: 'device' },
  { name: '系统信息', type: 'sysinfo' },
]

// LLDP 邻居合成卡（非模板产生、非常驻伪卡）：仅当设备上报过邻居快照时出现，
// 未上报的设备（host 设备/未启用 LLDP 轮询）不渲染，不干扰既有布局——
// 已保存布局里它会按「未布局新卡」流式追加到底部，而非置顶插入。
const neighborsCard = computed(() => (neighbors.value.length ? { name: 'LLDP 邻居', type: 'neighbors' } : null))

// 网格容纳的卡片：伪卡片（设备信息/系统信息）+ LLDP 邻居合成卡 + 全部展示卡类型。
const gridCards = computed(() => [
  ...PSEUDO_CARDS,
  ...(neighborsCard.value ? [neighborsCard.value] : []),
  ...(cardView.value?.cards || []).filter((c) => {
    if (c.unsupported) return false
    switch (c.type) {
      case 'chart': return (c.series || []).length > 0
      case 'table': return (c.rows || []).length > 0
      case 'stat': return (c.items || []).length > 0
      case 'ratio': return !!c.ratio
      case 'rate': return !!c.rate
      case 'uptime': return true
      default: return false
    }
  }),
])

// 新增卡片（布局里没有的）流式追加到已有内容下方；布局里多余的项（卡片已删）丢弃。
// 伪卡片（设备信息/系统信息）缺失时置顶插入，其余布局整体下移。
// ---- 设备信息卡常驻置顶（pinned header）----
// 「设备信息」卡是整页信息的锚点：无论用户如何布局/编辑，它始终占 y=0 的全宽
// 行，其余卡片全部在其下方。编辑模式下该卡为网格 static 项（库保证不可拖动/
// 缩放，且拖入顶部的卡片会被压回其下方）；保存的布局里钉定逻辑兜底归位。
const pseudoDeviceKey = cardKey(PSEUDO_CARDS[0]) // '设备信息|device'

function syncLayout(saved, autoH = false) {
  const byKey = {}
  for (const c of gridCards.value) byKey[cardKey(c)] = c
  const out = []
  const used = new Set()
  if (Array.isArray(saved)) {
    for (const item of saved) {
      if (!byKey[item.i]) continue
      const size = CARD_SIZES[byKey[item.i].type] || CARD_SIZES.chart
      // 自动尺寸：高度重算为内容自然值（x/y/w 保持骨架）；手动模式照用保存的 h
      const natH = autoH ? cardNaturalH(byKey[item.i], neighbors.value.length) : (item.h || size.h)
      out.push({
        i: item.i, x: item.x || 0, y: item.y || 0,
        w: Math.min(item.w || size.w, COLS), h: Math.max(size.minH, natH),
        minW: size.minW, minH: size.minH,
      })
      used.add(item.i)
    }
  }
  // 从未保存过布局：直接采用原始版式（与可编辑功能加入前的页面排布一致）。
  if (out.length === 0) {
    layout.value = pinDeviceCard(defaultLayoutAll(gridCards.value, autoH, neighbors.value.length), pseudoDeviceKey)
    layoutReady.value = true
    return
  }
  // 伪卡片（设备信息/系统信息）缺失：置顶插入并整体下移已有布局。
  const missingPseudo = PSEUDO_CARDS.filter((c) => !used.has(cardKey(c)))
  if (missingPseudo.length) {
    let yOff = 0
    const inserts = []
    for (const c of missingPseudo) {
      const size = CARD_SIZES[c.type]
      inserts.push({ i: cardKey(c), x: 0, y: yOff, w: Math.min(size.w, COLS), h: size.h, minW: size.minW, minH: size.minH })
      yOff += size.h
    }
    for (const it of out) it.y += yOff
    out.unshift(...inserts)
    for (const c of missingPseudo) used.add(cardKey(c))
  }
  // 未布局的新卡：从已布局内容最低点之下流式追加。
  const newCards = gridCards.value.filter((c) => !used.has(cardKey(c)))
  const { items } = flowLayout(byWeight(newCards), out.length ? Math.max(...out.map((it) => it.y + it.h)) : 0, autoH, neighbors.value.length)
  out.push(...items)
  layout.value = pinDeviceCard(out, pseudoDeviceKey) // 设备信息卡兜底归位（历史布局可能存在中位置）
  layoutReady.value = true
}

// 编辑模式切换：开启进入编辑，关闭时保存布局。
function toggleEdit() {
  if (editable.value) {
    // 关闭编辑：保存当前布局到后端。
    saveLayout()
  }
  editable.value = !editable.value
}

async function saveLayout() {
  try {
    await api.saveCardLayout(props.id, layout.value)
  } catch (e) {
    error.value = `布局保存失败: ${e.message}`
  }
}

function resetLayout() {
  // 重置布局：优先恢复「存为默认」的版式（经 syncLayout 合并补齐新增卡片，
  // 自动尺寸设备的高度按当前内容重算），未设置默认时回退系统出厂默认。
  // 重置后立即保存为当前布局（保存值即后续手动版式）。
  syncLayout(defaultLayoutRaw.value || [], autoSizeOn.value)
  saveLayout()
}

async function saveAsDefault() {
  try {
    await api.saveDefaultCardLayout(props.id, layout.value)
    defaultLayoutRaw.value = JSON.parse(JSON.stringify(layout.value))
    toast.success('已将当前布局保存为默认，重置时将恢复此版式')
  } catch (e) {
    error.value = `默认布局保存失败: ${e.message}`
  }
}

function onItemResized(i) {
  const it = layout.value.find((v) => v.i === i)
  if (!it) return
  let best = it.w
  let bestD = 2 // 阈值 ±1 格：离吸附点超过 1 格不干预
  for (const p of SNAP_W) {
    const d = Math.abs(p - it.w)
    if (d < bestD || (d === bestD && p > best)) { best = p; bestD = d }
  }
  if (best === it.w) return
  const nw = Math.min(best, COLS - it.x) // 吸附后防越界
  if (nw === it.w) return
  layout.value = layout.value.map((v) => (v.i === i ? { ...v, w: nw } : v))
}

function onLayoutUpdated(newLayout) {
  // 拖拽/缩放时实时更新（预览），不立即保存（关闭编辑时统一保存）。
  // 设备信息卡是 static 置顶卡（库保证其它卡片压回其下），此处回钉仅作
  // 双保险：坐标未变化时保持原引用，避免外部赋值在编辑态引发回环。
  const pinned = pinDeviceCard(newLayout)
  if (!layoutCoordsEqual(pinned, layout.value)) {
    layout.value = pinned
  }
}
let sse = null
let refreshTimer = null

// 时间范围状态机（R-2 抽取 useTimeRange，UI 由 TimeRangeFab 组件承载）：
// 切预设/应用自定义/拖选缩放统一经 onApply 重载图表并播放显现动画。
const tr = useTimeRange({ defaultSec: 3600, onApply: () => loadCharts(true) })

// 图表内拖选缩放（Zabbix 交互）：range 为 null 时（双击图表）回退到预设时间段。
// 多张图表 cursor.sync 会互相转发选区、重复触发，同区间只查询一次（状态机内去重）。
let lastZoomAt = 0 // 最近一次选区缩放时间戳：放大点击需排除拖选手势
function applyZoom(range) {
  lastZoomAt = Date.now()
  tr.applyZoom(range)
}

// ---- 卡片点击放大（chart 卡查看态）：参考平铺页的全屏大图浮层 ----
// 时间沿用页面全局时间选择器（两页一致，以设备详情页选择器为基准）；
// 拖选缩放手势不触发放大（选区后 250ms 内的 click 跳过），双击重置缩放时取消放大，
// 单击图表卡延迟 260ms 打开——给双击留出判定窗口。
const enlargedCardKey = ref(null)
const enlargedCard = computed(() => gridCards.value.find((c) => cardKey(c) === enlargedCardKey.value) || null)
let enlargeTimer = null

function scheduleEnlarge(card) {
  if (editable.value) return // 编辑态点击服务于拖拽/缩放布局
  if (Date.now() - lastZoomAt < 250) return // 属于缩放手势的收尾 click
  clearTimeout(enlargeTimer)
  enlargeTimer = setTimeout(() => { enlargedCardKey.value = cardKey(card) }, 260)
}

function cancelEnlarge() {
  clearTimeout(enlargeTimer)
}

function closeEnlarge() {
  enlargedCardKey.value = null
}

function setRefresh(sec) {
  refreshSec.value = sec
  localStorage.setItem('go-mon-chart-refresh', String(sec))
  setupRefresh()
}

// 用递归 setTimeout 替代 setInterval，避免上次请求未完成时重叠
function setupRefresh() {
  clearTimeout(refreshTimer)
  if (refreshSec.value > 0) {
    const tick = () => {
      loadCharts().finally(() => {
        if (refreshSec.value > 0) {
          refreshTimer = setTimeout(tick, refreshSec.value * 1000)
        }
      })
    }
    refreshTimer = setTimeout(tick, refreshSec.value * 1000)
  }
}

// 立即刷新一次图表：请求期间按钮图标持续旋转；数据到达后各图播放 0.4s
// 从左到右擦除显现动画（revealTick 透传 UPlotChart，自动刷新不播，见 loadCharts）
const refreshing = ref(false)
// 绘制显现动画触发器：主动刷新路径 loadCharts(true) 递增，透传给 UPlotChart 播放擦除动画
const revealTick = ref(0)
async function refreshNow() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await loadCharts(true)
  } finally {
    refreshing.value = false
  }
}

// ---- cards 驱动的图表 ----

// setSelectedInst 统一更新实例选中索引并记忆到 localStorage（按 设备+卡片+接口名）。
// 两处下拉（卡片网格、放大浮层）共用，确保切换接口后下次进入默认回到该接口。
function setSelectedInst(card, idx) {
  selectedByCard.value = { ...selectedByCard.value, [cardKey(card)]: idx }
  const names = cardInstanceNames(card)
  const name = names[idx]
  if (name) localStorage.setItem(`go-mon-inst-${props.id}-${cardKey(card)}`, name)
}

// cardOf 按 layout item 的 key（name|type）反查卡片对象，供网格内渲染引用。
const cardByKey = computed(() => {
  const m = new Map()
  for (const c of gridCards.value) m.set(cardKey(c), c)
  return m
})
function cardOf(key) {
  return cardByKey.value.get(key)
}

const chartCards = computed(() =>
  (cardView.value?.cards || []).filter(
    (c) => c.type === 'chart' && !c.unsupported && (c.series || []).length > 0))

const tableCards = computed(() =>
  (cardView.value?.cards || []).filter(
    (c) => c.type === 'table' && !c.unsupported && (c.rows || []).length > 0))

// uptime 卡（在线热图）：数据一次性加载，不随图表时间段/刷新周期变化。
const uptimeCards = computed(() =>
  (cardView.value?.cards || []).filter((c) => c.type === 'uptime' && !c.unsupported))

const uptimeData = ref({})

async function loadUptime() {
  // 索引用 cardKey（name|type），与网格布局 item key 一致。
  for (const card of uptimeCards.value) {
    try {
      uptimeData.value = { ...uptimeData.value, [cardKey(card)]: await api.deviceUptime(props.id, card.days || 90) }
    } catch { /* 热图数据缺失按无数据处理 */ }
  }
}

// per-instance 模式：实例下拉下沉到每张卡片，各自独立。
// cardInstanceNames 返回某张 per-instance 卡的首个 series 实例名列表。
function cardInstanceNames(card) {
  return card?.series?.[0]?.key_labels || []
}

// isPerInstance 卡是否逐实例渲染（需要实例下拉）。
function isPerInstance(card) {
  return card.mode !== 'aggregate' && cardInstanceNames(card).length > 1
}

// cardSelectedIdx 取某卡当前选中的实例索引（默认 0）。
function cardSelectedIdx(card) {
  const v = selectedByCard.value[cardKey(card)]
  return v == null ? 0 : v
}

// flowCard：找出基于 interfaces 组的 per-instance 流量 chart 卡，
// 供 fallback 接口统计卡取选中实例的实时流量。其他组卡不涉及。
const flowCard = computed(() =>
  chartCards.value.find((c) =>
    isPerInstance(c) && (c.series || []).some((s) =>
      (s.keys || []).some((k) => k && k.includes('/interfaces/')))))

const flowCardSelectedIdx = computed(() => flowCard.value ? cardSelectedIdx(flowCard.value) : -1)

function yFormatOf(card) {
  const unit = card.series?.[0]?.unit || ''
  if (unit === '%') return 'percent'
  if (unit === 'bps') return 'bps'
  return 'auto'
}

async function loadCharts(animate = false) {
  if (chartCards.value.length === 0) return
  // 当前生效查询窗口：自定义（含拖选缩放）优先，否则按预设回看（useTimeRange 状态机）
  const { from, to } = tr.activeRange()
  // 各卡并行拉取，聚合卡内多序列也并行（串行 await 在多卡多序列时累积等待明显）。
  await Promise.all(chartCards.value.map(async (card) => {
    const out = []
    try {
      if (card.mode === 'aggregate') {
        // 多实例聚合：每个 series 的全部 keys 求和为一条线。
        const rows = await Promise.all(card.series.filter((s) => s.keys?.length).map(async (s) => {
          const resp = await api.queryMetrics(props.id, { from, to, keys: s.keys, max: 600 })
          return { label: s.label, color: s.color, points: sumSeries(resp.series, s.keys), smooth: s.smooth, stats: s.stats, minmax: s.minmax }
        }))
        out.push(...rows)
      } else {
        // 逐实例：每张卡用自己的选中实例索引（不同 LLD 组实例体系不同，不能共享全局 idx）。
        const idx = cardSelectedIdx(card)
        const keys = card.series.map((s) => {
          const ks = s.keys || []
          return ks[Math.min(idx, ks.length - 1)] || ks[0]
        }).filter(Boolean)
        if (keys.length === 0) return
        const resp = await api.queryMetrics(props.id, { from, to, keys, max: 600 })
        card.series.forEach((s, i) => {
          const pts = resp.series[keys[i]] || []
          out.push({ label: s.label, color: s.color, points: pts, smooth: s.smooth, stats: s.stats, minmax: s.minmax })
        })
      }
    } catch (e) {
      error.value = e.message
    }
    chartData.value = { ...chartData.value, [cardKey(card)]: out }
  }))
  // 主动触发（首载/手动刷新/切时间范围/缩放）时播放绘制显现动画；自动刷新静默更新
  if (animate) revealTick.value++
}

// sumSeries 将多 key 的查询结果按时间戳求和为一条线。
// 趋势源点的 lo/hi（min/max）随 v 一并求和，供图例统计行展示底层极值。
// 缺口点 v=null：不参与求和（JS 中 null 会隐式转 0 造成假 0 值），全部为 null 时输出 null 缺口。
function sumSeries(seriesMap, keys) {
  const acc = new Map()
  for (const key of keys) {
    for (const p of seriesMap[key] || []) {
      const cur = acc.get(p.ts) || { v: 0, vn: 0, lo: 0, hi: 0, n: 0 }
      if (p.v != null) { cur.v += p.v; cur.vn++ }
      if (p.lo != null) { cur.lo += p.lo; cur.hi += (p.hi ?? 0); cur.n++ }
      acc.set(p.ts, cur)
    }
  }
  return [...acc.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([ts, c]) => ({
      ts,
      v: c.vn > 0 ? c.v : null,
      ...(c.n > 0 ? { lo: c.lo, hi: c.hi } : {}),
    }))
}

// ---- 系统信息 / 接口总览 / 统计卡 ----

const systemInfo = computed(() => {
  const wanted = ['sysName', 'sysDescr', 'sysLocation', 'sysContact', 'sysUptime']
  const info = {}
  for (const s of seriesList.value) {
    if (s.group === 'system' && wanted.includes(s.symbol)) {
      info[s.symbol] = s.symbol === 'sysUptime' && s.value != null ? fmtUptime(s.value) : (s.text_value ?? '-')
    }
  }
  return info
})

// 主机设备（kind=host）与主机静态系统信息（hello 上报，devices.sys_info）。
const isHostDevice = computed(() => device.value?.kind === 'host')

// deviceLine 是顶部条/设备卡的副标题：host 设备展示「主机自监控 · 分组 · 平台」。
const deviceLine = computed(() => {
  const d = device.value
  if (!d) return ''
  if (d.kind === 'host') {
    const platform = hostSysInfo.value.platformText
    return `主机自监控 · ${d.group_name || '默认'}${platform ? ` · ${platform}` : ''}`
  }
  return `${d.host}:${d.port} · SNMP${d.auth_version || '2c'}${d.group_name ? ` · ${d.group_name}` : ''}`
})

const hostSysInfo = computed(() => {
  const si = device.value?.sys_info || {}
  const platform = [si.platform, si.platform_version].filter(Boolean).join(' ')
  const arch = [si.kernel_arch, si.go_arch].filter((v, i, a) => v && a.indexOf(v) === i).join(' · ')
  return {
    ...si,
    platformText: platform || si.os || '',
    archText: arch || '',
  }
})

const interfaces = computed(() => {
  const map = new Map()
  for (const s of seriesList.value) {
    if (s.group !== 'interfaces' || !s.instance) continue
    if (!map.has(s.instance)) {
      const ifname = s.labels?.ifname || s.labels?.ifdescr || s.instance
      const ifalias = s.labels?.ifalias || ''
      map.set(s.instance, {
        instance: s.instance,
        // Zabbix 图例风格：接口名 + 描述（别名与名称不同时）
        ifname: ifalias && ifalias !== ifname ? `${ifname} (${ifalias})` : ifname,
        status: null,
        inBps: null,
        outBps: null,
        inUtil: null,
        outUtil: null,
      })
    }
    const iface = map.get(s.instance)
    if (s.symbol === 'ifOperStatus') iface.status = s.text_value
    if (s.symbol === 'ifHCInOctets') iface.inBps = s.value
    if (s.symbol === 'ifHCOutOctets') iface.outBps = s.value
    if (s.symbol === 'ifInUtilPct') iface.inUtil = s.value
    if (s.symbol === 'ifOutUtilPct') iface.outUtil = s.value
  }
  return [...map.values()].sort((a, b) => a.instance.localeCompare(b.instance, undefined, { numeric: true }))
})

// ---- 详情页顶部统计卡：优先使用模板 cards 中定义的 stat 卡，无则回退到内置接口统计 ----

// 从 cards API 提取 stat 卡的聚合值（后端已按 agg 计算）。
// ratio 卡也作为统计卡展示（如"接口 14/14 up"）；rate 卡（两指标比值）同样按单值统计卡展示。
const templateStatCards = computed(() => {
  const cards = cardView.value?.cards || []
  const stats = cards.filter(
    (c) => c.type === 'stat' && !c.unsupported && (c.items || []).length > 0)
  const ratios = cards.filter(
    (c) => c.type === 'ratio' && !c.unsupported && c.ratio)
  const rates = cards.filter(
    (c) => c.type === 'rate' && !c.unsupported && c.rate)
  if (stats.length === 0 && ratios.length === 0 && rates.length === 0) return null

  const out = []
  for (const c of stats) {
    for (const item of (c.items || [])) {
      out.push({
        label: item.label || c.name,
        icon: item.icon || 'info',
        value: item.text_value || (item.value != null ? fmtStatValue(item) : '-'),
        sub: c.name !== item.label ? c.name : '',
        unit: item.unit || '',
        format: item.format || '',
      })
    }
  }
  for (const c of ratios) {
    const r = c.ratio
    out.push({
      label: r.label || c.name,
      icon: r.icon || 'layers',
      value: `${r.match}/${r.total}`,
      sub: c.name !== r.label ? c.name : 'up / 总数',
      unit: 'up',
    })
  }
  for (const c of rates) {
    const r = c.rate
    // 单位为 % 时按百分比展示：比率 ×100 并带上 % 后缀（Grafana percent unit 惯例）
    const isPct = (r.unit || '').trim() === '%'
    const dec = Math.min(Math.max(r.decimals ?? 2, 0), 6)
    const v = r.value != null
      ? (isPct ? (r.value * 100).toFixed(dec) : r.value.toFixed(dec)) + (isPct ? '%' : '')
      : '-'
    out.push({
      label: r.label || c.name,
      icon: r.icon || 'percent',
      value: v,
      sub: r.numerator != null && r.denominator != null
        ? `${fmtCompact(r.numerator)} / ${fmtCompact(r.denominator)}`
        : '分子 / 分母',
      unit: isPct ? '' : (r.unit || ''),
      plain: true,
    })
  }
  return out.length > 0 ? out : null
})

// isInfoCard：stat/ratio/rate 信息卡——查看态不渲染标题栏，卡内 label 即描述
// （模板创建时都会命名卡片，标题栏与卡内文字必然重复）；编辑态保留标题便于拖拽识别。
function isInfoCard(card) {
  return !!card && ['stat', 'ratio', 'rate'].includes(card.type)
}

// 内置回退：if-table 兼容的接口统计（仅当模板未定义 stat 卡时显示）。
const fallbackStatCards = computed(() => {
  if (templateStatCards.value) return null
  const idx = flowCardSelectedIdx.value
  const selected = idx >= 0 ? interfaces.value[idx] : null
  const upCount = interfaces.value.filter((i) => i.status === 'up').length
  if (interfaces.value.length === 0) return null
  return [
    { label: '入流量', value: selected ? fmtBps(selected.inBps) : '-', sub: selected?.ifname || '', plain: true },
    { label: '出流量', value: selected ? fmtBps(selected.outBps) : '-', sub: selected ? `利用率 ${fmtPct(selected.inUtil)}/${fmtPct(selected.outUtil)}` : '', plain: true },
    { label: '接口状态', value: `${upCount}/${interfaces.value.length}`, sub: 'up / 总数', plain: true },
    { label: '运行时间', value: systemInfo.value.sysUptime || '-', sub: device.value?.host || '', plain: true },
  ]
})

// 模板定义的 stat/ratio/rate 卡在网格内渲染（见 GridItem 分支）；
// statCards 旧顶部聚合已由网格接管，仅保留 fallbackStatCards 供无模板卡时回退。

// ---- 数据加载与实时刷新 ----

async function loadAll() {
  error.value = ''
  try {
    const [devices, ts, gs, cardsResp, neighResp] = await Promise.all([
      api.listDevices(), api.listTemplates(), api.listGroups(), api.deviceCards(props.id),
      api.deviceNeighbors(props.id).catch(() => null), // 邻居快照缺失不阻塞页面（旧 hub 未部署该接口时静默）
    ])
    device.value = devices.find((d) => String(d.id) === props.id) || null
    templates.value = ts
    groups.value = gs
    cardView.value = cardsResp
    neighbors.value = neighResp?.neighbors || []
    neighborsAt.value = neighResp?.updated_at || null
    seriesList.value = await api.listSeries(props.id)
    // 预取设备默认布局快照（重置恢复点；未设置时回退出厂默认）。
    defaultLayoutRaw.value = await api.getDefaultCardLayout(props.id).catch(() => null)
    // 布局选择：用户自定义 card_layout 优先（手动保存过就以手动为准）；
    // 为空时回退设备的默认布局快照（host 设备为出厂播种的 beszel 版式）；
    // 两者皆无时再走系统出厂默认。自动尺寸设备在非手动路径下高度按内容重算。
    const manualLayout = !!(cardsResp.card_layout && cardsResp.card_layout.length)
    syncLayout(manualLayout ? cardsResp.card_layout : (defaultLayoutRaw.value || []), !manualLayout && autoSizeOn.value)
    loadUptime()
    loadSparklines() // 模板定义了 Spark 列时自动拉取趋势数据
    if (!defaultApplied.value) {
      // 首次进入：为每张 per-instance 卡初始化选中实例。
      // 优先级：localStorage 记忆的上次选择 > 流量最大的接口（避免落在管理口）> 第 0 个。
      // 存接口名而非索引：接口增删/重排后仍能命中，不会错位到别的接口数据。
      const picks = {}
      chartCards.value.forEach((c) => {
        if (!isPerInstance(c)) return
        const names = cardInstanceNames(c)
        let best = 0
        const savedName = localStorage.getItem(`go-mon-inst-${props.id}-${cardKey(c)}`)
        if (savedName) {
          const hit = names.indexOf(savedName)
          if (hit >= 0) best = hit
        }
        if (best === 0 && c.series?.[0]?.keys) {
          let bestVal = -1
          names.forEach((_, i) => {
            const v = interfaces.value[i]?.inBps || 0
            if (v > bestVal) { bestVal = v; best = i }
          })
        }
        picks[cardKey(c)] = best
      })
      selectedByCard.value = picks
      defaultApplied.value = true
    }
  } catch (e) {
    error.value = e.message
  }
}

async function submitEdit(payload) {
  formError.value = ''
  try {
    await api.updateDevice(props.id, payload)
    showEdit.value = false
    await loadAll()
    await loadCharts(true) // 编辑保存（卡片结构可能变化）：播放显现动画
  } catch (e) {
    formError.value = e.message
  }
}

function connectSSE() {
  sse = new EventSource('/api/stream') // 断线由 EventSource 内建自动重连
  sse.addEventListener('samples', (ev) => {
    // 坏帧/截断帧解析失败时忽略本帧（不中断连接与后续处理，整改 D-5）
    let payload
    try { payload = JSON.parse(ev.data) } catch { return }
    if (String(payload.device_id) !== props.id) return
    applyRealtime(payload.samples)
  })
  sse.addEventListener('status', (ev) => {
    let payload
    try { payload = JSON.parse(ev.data) } catch { return }
    if (device.value && String(payload.device_id) === props.id) {
      device.value.status = payload.status
      device.value.last_error = payload.last_error || ''
    }
  })
}

function applyRealtime(samples) {
  if (!Array.isArray(samples)) return
  const latest = new Map()
  for (const s of samples) latest.set(s.series_key, s)
  for (const iface of interfaces.value) {
    const get = (symbol) => latest.get(`d${props.id}/interfaces/${symbol}/${iface.instance}`)
    const inBps = get('ifHCInOctets')
    const outBps = get('ifHCOutOctets')
    const inUtil = get('ifInUtilPct')
    const outUtil = get('ifOutUtilPct')
    const status = get('ifOperStatus')
    if (inBps) iface.inBps = inBps.value
    if (outBps) iface.outBps = outBps.value
    if (inUtil) iface.inUtil = inUtil.value
    if (outUtil) iface.outUtil = outUtil.value
    if (status) iface.status = status.text_value
  }
}

// onDocKey：Esc 优先关闭图表放大浮层（时间面板的外点/Esc 关闭已收进 TimeRangeFab 组件）
function onDocKey(e) {
  if (e.key === 'Escape' && enlargedCardKey.value) closeEnlarge()
}
// syncDeviceBar 判断网格设备卡是否已完全滚过 app-header（54px 顶栏）
function syncDeviceBar() {
  const el = document.querySelector(".grid-panel[data-type='device']")
  if (!el) {
    showDeviceBar.value = false
    return
  }
  showDeviceBar.value = el.getBoundingClientRect().bottom <= 58
}

onMounted(() => {
  loadAll().then(() => loadCharts(true)) // 首次载入：播放显现动画
  connectSSE()
  setupRefresh()
  document.addEventListener('keydown', onDocKey)
  document.addEventListener('scroll', syncDeviceBar, { capture: true, passive: true })
})

onBeforeUnmount(() => {
  sse?.close()
  clearTimeout(refreshTimer)
  document.removeEventListener('keydown', onDocKey)
  document.removeEventListener('scroll', syncDeviceBar, true)
})

watch(selectedByCard, loadCharts, { deep: true })
</script>

<template>
  <div class="page">
    <p v-if="error" class="error-text">{{ error }}</p>

    <!-- 设备名置顶条：网格设备卡滚出视口后常驻页首，名称/状态/操作随处可用 -->
    <div v-show="showDeviceBar" class="device-fixed-bar">
      <div class="device-id">
        <h1>{{ device?.name || '-' }}</h1>
        <span class="mono hint">{{ deviceLine }}</span>
      </div>
      <DeviceActions :device="device" :editable="editable" @edit="showEdit = true" @toggle-edit="toggleEdit" @save-default="saveAsDefault" @reset="resetLayout" />
    </div>

    <!-- 全局时间悬浮控件（Grafana 风格）：右上角胶囊 + 展开面板，滚动时始终可调 -->
    <ChartLens v-if="enlargedCard" :card="enlargedCard" :series="chartData[cardKey(enlargedCard)] || []"
      :tr="tr" :reveal-tick="revealTick" :selected-idx="cardSelectedIdx(enlargedCard)"
      :per-instance="isPerInstance(enlargedCard)" :instance-names="cardInstanceNames(enlargedCard)" :y-format="yFormatOf(enlargedCard)"
      @close="closeEnlarge" @set-inst="(idx) => setSelectedInst(enlargedCard, idx)" @zoom="applyZoom" />

    <TimeRangeFab :tr="tr" :refresh-sec="refreshSec" :refreshing="refreshing"
      @custom-from="(v) => (tr.customFrom = v)" @custom-to="(v) => (tr.customTo = v)"
      @reset-zoom="applyZoom(null)" @set-refresh="setRefresh" @refresh-now="refreshNow" />

    <!-- 内置回退统计卡：仅当模板未定义 stat/ratio/rate 卡时显示（模板定义的进网格） -->
    <div v-if="fallbackStatCards" class="stat-grid">
      <div v-for="card in fallbackStatCards" :key="card.label" class="stat-card">
        <div class="stat-label"><IconGlyph v-if="card.icon" :name="card.icon" :size="13" />{{ card.label }}</div>
        <div class="stat-value">{{ card.value }}</div>
        <div class="stat-sub">{{ card.sub }}</div>
      </div>
    </div>

    <div class="panel" :class="{ editing: editable }">
      <!-- 统一用 GridLayout 渲染：查看态只读定位，编辑态可拖拽缩放 -->
      <!-- 两态共用同一 layout，保证退出编辑后卡片仍在编辑时的位置 -->
      <GridLayout
        v-if="layoutReady && gridCards.length > 0"
        :layout="layout"
        :col-num="COLS"
        :row-height="ROW_H"
        :margin="[8, 8]"
        :is-draggable="editable"
        :is-resizable="editable"
        :vertical-compact="true"
        :use-css-transforms="true"
        @layout-updated="onLayoutUpdated"
        @resized="onItemResized"
        class="card-grid"
      >
        <GridItem
          v-for="item in layout"
          :key="item.i"
          :x="item.x"
          :y="item.y"
          :w="item.w"
          :h="item.h"
          :min-w="item.minW"
          :min-h="item.minH"
          :i="item.i"
          :static="cardOf(item.i).type === 'device'"
          drag-allow-from=".grid-panel-head"
          drag-ignore-from="select, button, input, a, textarea, canvas, .uplot, .uplot-wrap"
        >
          <!-- 统一面板外观（Grafana 风格）：标题栏 + 内容区，各类型共用骨架 -->
          <!-- chart 卡查看态整卡可点放大（延迟调度排除拖选/双击手势），编辑态点击留给布局操作 -->
          <div v-if="cardOf(item.i)" class="grid-panel" :data-type="cardOf(item.i).type"
            @click="cardOf(item.i).type === 'chart' && scheduleEnlarge(cardOf(item.i))"
            @dblclick="cardOf(item.i).type === 'chart' && cancelEnlarge()"
          >
            <!-- 设备信息卡：名称/地址 + 状态徽标与操作按钮（编辑设备、编辑布局同排） -->
            <template v-if="cardOf(item.i).type === 'device' && device">
              <div class="device-main grid-panel-head">
                <!-- 常驻置顶卡（static）：不可拖动/缩放，无拖柄 -->
                <div class="device-id">
                  <h1>{{ device.name }}</h1>
                  <span class="mono hint">{{ deviceLine }}</span>
                </div>
              </div>
              <DeviceActions :device="device" :editable="editable" @edit="showEdit = true" @toggle-edit="toggleEdit" @save-default="saveAsDefault" @reset="resetLayout" />
            </template>
            <!-- 系统信息卡：主机设备 = Beszel 式静态系统信息；SNMP 设备 = 原 sys* 四字段 -->
            <template v-else-if="cardOf(item.i).type === 'sysinfo'">
              <div class="grid-panel-head">
                <span class="grid-panel-title">系统信息</span>
              </div>
              <div class="grid-panel-body">
                <CardSysInfo :device="device" :is-host="isHostDevice" :system-info="systemInfo" :host-sys-info="hostSysInfo" />
              </div>
            </template>
            <!-- LLDP 邻居卡（F-3 重构）：LibreNMS Device → Neighbors 式信息表。
                 对端在本系统内显示为跳转链接，系统外设备灰色显示对端原始标识；
                 快照时间标注在标题栏右侧。 -->
            <template v-else-if="cardOf(item.i).type === 'neighbors'">
              <div class="grid-panel-head">
                <span class="grid-panel-title">LLDP 邻居</span>
                <span v-if="neighborsAt" class="hint neighbors-snap-at" :title="'agent 快照上报时间（轮询周期默认 5 分钟）'">快照 {{ fmtDateTime(neighborsAt) }}</span>
              </div>
              <div class="grid-panel-body">
                <CardNeighbors :neighbors="neighbors" :neighbors-at="neighborsAt" />
              </div>
            </template>
            <!-- 模板卡片：标准标题栏 -->
            <!-- stat/ratio/rate 信息卡查看态不渲染标题栏（卡内 label 即卡片描述，避免双份文字）；
                 编辑态保留标题 + 拖柄，便于识别与拖拽 -->
            <template v-else>
              <div v-if="editable || !isInfoCard(cardOf(item.i))" class="grid-panel-head">
                <span v-if="editable" class="grid-panel-grip" title="拖拽移动卡片">⠿</span>
                <span class="grid-panel-title" :title="cardOf(item.i).type === 'chart' ? '拖选图表区域可放大到该时间段查看细节数据，双击图表重置' : cardOf(item.i).name">{{ cardOf(item.i).name }}</span>
                <!-- per-instance chart 卡：平铺展开按钮（跳转全屏页，每实例一张图，可拖拽排布） -->
                <router-link
                  v-if="cardOf(item.i).type === 'chart' && isPerInstance(cardOf(item.i))"
                  :to="`/devices/${props.id}/cards/${item.i}`"
                  class="card-toggle-multi"
                  :title="`平铺全部 ${cardInstanceNames(cardOf(item.i)).length} 个实例到全屏页（可拖拽排布）`"
                  @click.stop
                >⊞</router-link>
                <DropdownSelect
                  v-if="cardOf(item.i).type === 'chart' && isPerInstance(cardOf(item.i))"
                  :model-value="cardSelectedIdx(cardOf(item.i))"
                  @change="setSelectedInst(cardOf(item.i), Number($event))"
                  @click.stop
                  class="card-instance-select"
                  :options="cardInstanceNames(cardOf(item.i)).map((name, k) => ({ value: k, label: name }))"
                />
              </div>
            <div class="grid-panel-body">
              <!-- chart -->
              <template v-if="cardOf(item.i).type === 'chart'">
                <UPlotChart :reveal-key="revealTick" :series="chartData[item.i] || []" :y-format="yFormatOf(cardOf(item.i))" :area="cardOf(item.i).name !== '运行状态'" :fill="true" @zoom="applyZoom" />
              </template>
              <!-- table：Spark 列在模板列定义里配置（非页面开关），每列各画一条迷你趋势 + 较上次变化 -->
              <CardTable v-else-if="cardOf(item.i).type === 'table'" :card="cardOf(item.i)" :sparkline-data="sparklineData" />
              <!-- stat/ratio/rate：beszel 卡形态信息卡（三分支在 CardStat 内按卡类型分流渲染） -->
              <CardStat v-else-if="cardOf(item.i).type === 'stat' || cardOf(item.i).type === 'ratio' || cardOf(item.i).type === 'rate'" :card="cardOf(item.i)" :sparkline-data="sparklineData" />
              <!-- uptime -->
              <div v-else-if="cardOf(item.i).type === 'uptime'" class="panel-uptime">
                <UptimeHeatmap :data="uptimeData[item.i]" :days="cardOf(item.i).days || 90" />
              </div>
            </div>
            </template>
          </div>
        </GridItem>
      </GridLayout>
      <p v-if="gridCards.length <= PSEUDO_CARDS.length" class="hint">
        设备挂载的模板未定义展示卡片；在模板编辑页为模板添加"展示卡片"后自动显示。
      </p>
    </div>

    <Dialog :open="showEdit" width="wide" title="编辑设备" persistent @close="showEdit = false">
      <DeviceForm
        :device="device"
        :templates="templates"
        :groups="groups"
        :error="formError"
        @submit="submitEdit"
        @cancel="showEdit = false"
      />
    </Dialog>
  </div>
</template>

<style scoped>
/* 设备信息卡：手柄+名称/地址居左（拖拽区），状态与操作按钮（编辑设备/编辑布局）居右 */
.grid-panel[data-type="device"] { flex-direction: row; align-items: center; gap: 16px; padding: 0 14px; }
.device-main { display: flex; flex-direction: row; align-items: center; gap: 10px; min-width: 0; flex: 1; }
.device-id { display: flex; flex-direction: column; min-width: 0; }
.device-id h1 { margin: 0 0 2px; font-size: 18px; }
.device-id .hint { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
/* 全局时间悬浮控件（Grafana 风格）：右下角固定胶囊，面板向上展开，滚动时始终可调。
   bottom 抬高避让全局返回顶部浮标（BackToTop，28px+40px 高），两者纵向堆叠 */
/* 设备名置顶条：粘在 app-header（54px）之下，滑过设备卡后常驻 */
.device-fixed-bar {
  position: sticky; top: 54px; z-index: 45;
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
  padding: 8px 14px; margin-bottom: 10px;
  background: var(--bg-panel);
  border-radius: var(--radius);
  box-shadow: 0 0 0 1px var(--border), 0 4px 14px rgba(0, 0, 0, 0.14);
}
.device-fixed-bar .device-id h1 { font-size: 15px; margin: 0; }
.device-fixed-bar .device-id .hint { font-size: 11.5px; }
/* 时间悬浮控件样式已收进 components/TimeRangeFab.vue（R-2 抽取） */

/* 查看态 chart 卡整卡可点放大：光标暗示 + 悬停描边 */
.grid-panel[data-type="chart"] { cursor: zoom-in; }
.chart-block { margin: 16px 0; }
/* grid-layout-plus 网格（参考 Grafana/React-Grid-Layout 的交互体验）*/
.card-grid { min-height: 100px; --vgl-placeholder-bg: var(--accent-soft); --vgl-placeholder-opacity: 0.7; }

/* 网格容器 */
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

/* 卡片项：查看态扁平面板（Grafana 风格），编辑态才加交互反馈 */
.vgl-item {
  background: var(--bg-panel);
  border-radius: var(--radius);
  box-shadow: var(--shadow);
  overflow: hidden;
  transition: box-shadow 0.15s ease;
}
/* 编辑态：悬停高亮边框提示可拖拽（拖拽手柄为面板标题栏） */
.editing .vgl-item {
  box-shadow: 0 0 0 1px var(--border-strong);
}
.editing .vgl-item:hover {
  box-shadow: 0 0 0 1px var(--accent), 0 4px 12px rgba(0, 0, 0, 0.12);
}

/* 拖拽中：浮起 + 强阴影 + 强调环 */
.vgl-item--dragging {
  box-shadow: 0 0 0 1px var(--accent), 0 12px 32px rgba(0, 0, 0, 0.22) !important;
}
/* 缩放中：环高亮 */
.vgl-item--resizing {
  box-shadow: 0 0 0 1px var(--accent), 0 8px 20px rgba(0, 0, 0, 0.18) !important;
}

/* 拖拽占位符：醒目虚线框（React-Grid-Layout 风格） */
.vgl-item--placeholder {
  background: var(--accent-soft) !important;
  border: 2px dashed var(--accent) !important;
  border-radius: var(--radius);
  box-shadow: none;
}

/* 缩放手柄：右下角拖拽点（grid-layout-plus 默认 ::before 画 L 形边框） */
.editing .vgl-item:hover .vgl-item__resizer { --vgl-resizer-border-color: var(--accent); }

/* 卡片内内容容器 */
/* 统一面板骨架（Grafana 风格）：标题栏 + 内容区，扁平边框 */
.grid-panel { height: 100%; display: flex; flex-direction: column; min-height: 0; }
/* 编辑态禁用卡片内文字选择：拖拽手柄在标题栏，正文拖动不应拉出选区 */
.editing .vgl-item { user-select: none; }
.editing .vgl-item input,
.editing .vgl-item select,
.editing .vgl-item textarea { user-select: text; }
.grid-panel-head {
  flex: none;
  display: flex; align-items: center; gap: 6px;
  padding: 7px 12px 5px;
}
/* 拖拽手柄（Grafana 风格）：编辑态在标题栏左侧显示点阵，提示可拖拽 */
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
.grid-panel-body { flex: 1; min-height: 0; padding: 0 12px 10px; display: flex; }
.grid-panel-body > * { flex: 1; min-width: 0; min-height: 0; }

/* 图表面板：UPlotChart 撑满内容区 */
.grid-panel[data-type="chart"] .grid-panel-body { flex-direction: column; }

.neighbors-snap-at { font-size: 11.5px; font-weight: 400; text-transform: none; letter-spacing: 0; }

/* stat/ratio/rate 查看态无标题栏：内容在面板内垂直居中（编辑态标题栏回归后同样居中） */
.grid-panel[data-type="stat"] .grid-panel-body,
.grid-panel[data-type="ratio"] .grid-panel-body,
.grid-panel[data-type="rate"] .grid-panel-body { align-items: center; }

/* 在线热图面板：热图撑满并垂直居中 */
.grid-panel[data-type="uptime"] .grid-panel-body { align-items: center; }

.card-instance-select {
  flex: none; max-width: 55%; height: 24px; font-size: 12px; padding: 0 6px;
  border: 1px solid var(--border-strong); border-radius: calc(var(--radius) - 4px);
  background: var(--bg-input); color: var(--text);
}
/* 多实例平铺开关：router-link 跳全屏页（Grafana solo view 入口按钮风格） */
.card-toggle-multi {
  flex: none; width: 24px; height: 24px; font-size: 14px; line-height: 22px; text-align: center;
  border: 1px solid var(--border-strong); border-radius: calc(var(--radius) - 4px);
  background: var(--bg-input); color: var(--text-dim); text-decoration: none;
}
.card-toggle-multi:hover { border-color: var(--accent); color: var(--accent); }
tr.active td { background: var(--accent-soft); }

@media (max-width: 768px) {
  .grid-panel[data-type="device"] { flex-direction: column; align-items: flex-start; gap: 8px; }
  .time-fab-panel { width: calc(100vw - 32px); max-width: 320px; }
  .custom-range { width: 100%; }
  .custom-range input[type="datetime-local"] { width: 100%; flex: 1; }
}
</style>
