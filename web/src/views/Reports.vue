<script setup>
// 报表页：参考设备信息面板的图形选择（设备 → 时序图 → 实例图形两级），支持跨设备
// 组装发送清单（可预览/删除），最后选渠道发送（邮件附合并图形与数据表，IM 发文本摘要）。
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import UPlotChart from '../components/UPlotChart.vue'
import Dialog from '../components/Dialog.vue'
import Hint from '../components/Hint.vue'

const WINDOWS = [
  { label: '近 1 小时', value: '1h' },
  { label: '近 6 小时', value: '6h' },
  { label: '近 24 小时', value: '24h' },
  { label: '近 7 天', value: '168h' },
]

function fmtValue(v, unit) {
  if (v == null) return '-'
  const abs = Math.abs(v)
  if (unit === '%') return `${v.toFixed(1)}%`
  if (abs >= 1e9) return `${(v / 1e9).toFixed(2)}G${unit}`
  if (abs >= 1e6) return `${(v / 1e6).toFixed(2)}M${unit}`
  if (abs >= 1e3) return `${(v / 1e3).toFixed(1)}K${unit}`
  return `${Math.round(v)}${unit ? ' ' + unit : ''}`
}
const LINE_COLORS = ['#3b82f6', '#10b981', '#f59e0b', '#8b5cf6', '#ef4444', '#06b6d4']

// ---- 添加图形（设备 → 时序图 → 实例图形） ----
const devices = ref([])
const selDevice = ref(0)
const cards = ref([])        // 设备的 chart 卡（时序图）：{name, mode, series}
const selCard = ref('')
const instances = ref([])    // 选中时序图的实例图形：{idx, label, lines:[{label,color,keys}]}
const instChosen = ref([])

// ---- 发送清单 ----
const cart = ref([])         // {did, dname, card, instance, lines}
const cartSel = ref([])      // 勾选的清单索引

// ---- 预览 / 发送 ----
const win = ref('1h')
const previewCharts = ref([]) // {label, lines:[{label,color,points}]}
const previewing = ref(false)
const previewError = ref('')
const channels = ref([])
const chosen = ref([])
const note = ref('')
const sending = ref(false)
const results = ref(null)
const sendError = ref('')
const sendLogs = ref([])

onMounted(async () => {
  try {
    devices.value = (await api.listDevices()) || []
    if (devices.value.length) selDevice.value = devices.value[0].id
  } catch { /* 登录态由全局处理 */ }
  try {
    channels.value = ((await api.listAlertChannels()) || []).filter((c) => c.enabled)
  } catch { /* 渠道加载失败仍可操作 */ }
  loadLogs()
  loadAvailability()
  loadSchedules()
})

async function loadLogs() {
  try {
    sendLogs.value = (await api.listReportLogs()) || []
  } catch { /* 日志加载失败不阻塞 */ }
}

// 设备变更 → 拉取时序图列表
watch(selDevice, async (id) => {
  cards.value = []
  selCard.value = ''
  instances.value = []
  instChosen.value = []
  if (!id) return
  try {
    const res = await api.deviceCards(id)
    cards.value = (res.cards || []).filter(
      (c) => c.type === 'chart' && !c.unsupported && (c.series || []).length > 0)
  } catch { /* 卡片加载失败时下拉为空 */ }
}, { immediate: true })

// 时序图变更 → 构建实例图形列表（per-instance：key_labels 为实例名；aggregate：单条）
// lines 透传模板 series 配置（smooth/stats/minmax/unit），预览图按模板渲染。
watch(selCard, (name) => {
  instances.value = []
  instChosen.value = []
  instPreview.value = []
  const c = cards.value.find((x) => x.name === name)
  if (!c) return
  if (c.mode === 'aggregate' || !(c.series[0]?.key_labels || []).length) {
    instances.value = [{
      idx: 0,
      label: c.name,
      lines: c.series.map((s) => ({ label: s.label, color: s.color, keys: s.keys || [], smooth: s.smooth, stats: s.stats, minmax: s.minmax, unit: s.unit })),
    }]
  } else {
    const n = c.series[0].key_labels.length
    for (let i = 0; i < n; i++) {
      const lines = c.series.map((s) => ({
        label: s.label, color: s.color, keys: [s.keys?.[i]].filter(Boolean),
        smooth: s.smooth, stats: s.stats, minmax: s.minmax, unit: s.unit,
      })).filter((l) => l.keys.length > 0)
      if (lines.length === 0) continue
      instances.value.push({ idx: i, label: c.series[0].key_labels[i] || `实例${i + 1}`, lines })
    }
  }
  instChosen.value = instances.value.map((x) => x.idx)
  loadInstPreview()
})

// 时间段变化：清空预览并重新拉取实时预览
watch(win, () => {
  previewCharts.value = []
  loadInstPreview()
})

// 指标实时预览：选完时序图后自动拉取全部实例小图（一次拉取缓存，勾选变化即时过滤显示）
const instPreview = ref([])
const shownInstPreview = computed(() => instPreview.value.filter((pv) => instChosen.value.includes(pv.idx)))
async function loadInstPreview() {
  instPreview.value = []
  if (!selDevice.value || !selCard.value || instances.value.length === 0) return
  const keys = []
  for (const inst of instances.value) for (const l of inst.lines) keys.push(...l.keys)
  if (keys.length === 0) return
  try {
    const res = await api.deviceReportPreview(selDevice.value, win.value, [...new Set(keys)])
    const byKey = new Map(res.series?.map((s) => [s.key, s]) || [])
    instPreview.value = instances.value.map((inst) => ({
      idx: inst.idx,
      label: inst.label,
      lines: inst.lines.map((l, i) => ({
        label: l.label, color: l.color || LINE_COLORS[i % LINE_COLORS.length],
        smooth: l.smooth, stats: l.stats, minmax: l.minmax,
        points: (byKey.get(l.keys[0])?.points || []).map((p) => ({ ts: p.ts, v: p.v })),
      })).filter((l) => l.points.length > 0),
    })).filter((c) => c.lines.length > 0)
  } catch { /* 预览失败不阻塞选择 */ }
}

function addToList() {
  const d = devices.value.find((x) => x.id === selDevice.value)
  for (const idx of instChosen.value) {
    const inst = instances.value.find((x) => x.idx === idx)
    if (!inst) continue
    const sig = `${selDevice.value}|${selCard.value}|${inst.label}`
    if (cart.value.some((it) => it.sig === sig)) continue // 去重
    cart.value.push({
      sig, did: selDevice.value, dname: d?.name || String(selDevice.value),
      card: selCard.value, instance: inst.label, lines: inst.lines,
    })
  }
  cartSel.value = cart.value.map((_, i) => i)
}

function removeItem(i) {
  cart.value.splice(i, 1)
  cartSel.value = cart.value.map((_, j) => j)
  previewCharts.value = []
}

function keysOfItems(items) {
  const keys = []
  for (const it of items) for (const l of it.lines) keys.push(...l.keys)
  return [...new Set(keys)]
}

const allLinesOfItem = (it) => it.lines.map((l, i) => ({ ...l, color: l.color || LINE_COLORS[i % LINE_COLORS.length] }))

// unitToFormat：模板 series 的 unit → UPlotChart y-format（跟随模板配置渲染值轴）
function unitToFormat(u) {
  if (u === '%') return 'percent'
  if (u === 'bps') return 'bps'
  return 'auto'
}

// 预览：勾选条目按设备分组拉取，每条目一张多线图
async function doPreview() {
  const items = cart.value.filter((_, i) => cartSel.value.includes(i))
  if (items.length === 0) return
  previewing.value = true
  previewError.value = ''
  try {
    const byKey = new Map()
    const byDevice = new Map()
    for (const it of items) {
      if (!byDevice.has(it.did)) byDevice.set(it.did, [])
      byDevice.get(it.did).push(it)
    }
    for (const [did] of byDevice) {
      const res = await api.deviceReportPreview(did, win.value, keysOfItems(byDevice.get(did)))
      if (res.error) {
        previewError.value = res.error
        continue
      }
      for (const s of res.series) byKey.set(s.key, s)
    }
    previewCharts.value = items.map((it) => ({
      label: `${it.dname} · ${it.card} · ${it.instance}`,
      lines: allLinesOfItem(it).map((l) => ({
        label: l.label, color: l.color,
        smooth: l.smooth, stats: l.stats, minmax: l.minmax,
        points: (byKey.get(l.keys[0])?.points || []).map((p) => ({ ts: p.ts, v: p.v })),
      })).filter((l) => l.points.length > 0),
    })).filter((c) => c.lines.length > 0)
    if (previewCharts.value.length === 0 && !previewError.value) {
      previewError.value = '勾选图形暂无数据点'
    }
  } catch (e) {
    previewError.value = e.message
  } finally {
    previewing.value = false
  }
}

// 发送：全部勾选项合并为一次调用（所有设备的图形合并进同一封邮件/同一消息）
async function send() {
  const items = cart.value.filter((_, i) => cartSel.value.includes(i))
  if (items.length === 0 || chosen.value.length === 0) return
  sending.value = true
  results.value = null
  sendError.value = ''
  try {
    // 按设备分组组装 series_meta（模板卡序列元数据：label/color/smooth）
    const devices = buildDevicesPayload(items)
    const res = await api.reportSend({
      window: win.value, devices,
      channel_ids: chosen.value, note: note.value,
    })
    results.value = {
      ok: !!res.ok, sent: res.sent || 0, graphs: res.graphs || items.length,
      results: (res.results || []).map((r) => ({ ...r, device: devices.length > 1 ? `${devices.length}台设备合并` : '' })),
    }
  } catch (e) {
    sendError.value = e.message
  } finally {
    sending.value = false
    loadLogs()
  }
}

// ---- 定时报表（F-6）：把勾选清单配置存为排程，hub 每分钟检查到点自动发送 ----
const WD = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']
const schedules = ref([])
const schedLoading = ref(false)
const schedError = ref('')
const schedDialog = ref(false)
const schedSaving = ref(false)
const schedForm = ref({ id: 0, name: '', frequency: 'daily', day_of_week: 1, hour: 8, minute: 0, enabled: true })

async function loadSchedules() {
  schedLoading.value = true
  try {
    schedules.value = (await api.listReportSchedules()) || []
  } catch (e) {
    schedError.value = e.message
  } finally {
    schedLoading.value = false
  }
}

// 按设备分组组装发送规格（手动发送与定时保存共用）：did → {series_keys, series_meta}
function buildDevicesPayload(items) {
  const byDevice = new Map()
  for (const it of items) {
    if (!byDevice.has(it.did)) byDevice.set(it.did, [])
    byDevice.get(it.did).push(it)
  }
  const devices = []
  for (const [did, its] of byDevice) {
    const seriesMeta = []
    for (const it of its) {
      it.lines.forEach((l, i) => {
        if (!l.keys[0]) return
        seriesMeta.push({
          key: l.keys[0], label: l.label,
          color: l.color || LINE_COLORS[i % LINE_COLORS.length],
          smooth: !!l.smooth,
        })
      })
    }
    devices.push({ device_id: did, series_keys: keysOfItems(its), series_meta: seriesMeta })
  }
  return devices
}

const channelName = (id) => channels.value.find((c) => c.id === id)?.name || '已删除渠道'

function windowLabel(sec) {
  if (sec >= 86400) return `${sec / 86400}天`
  if (sec >= 3600) return `${sec / 3600}小时`
  return `${Math.round(sec / 60)}分钟`
}
// 秒数 → duration 字符串（后端 time.ParseDuration 解析；整小时用 h，其余用 s）
const windowSecToLabel = (sec) => (sec % 3600 === 0 ? `${sec / 3600}h` : `${sec}s`)

function schedDesc(sc) {
  const hm = `${String(sc.hour).padStart(2, '0')}:${String(sc.minute).padStart(2, '0')}`
  return sc.frequency === 'weekly' ? `每周${WD[sc.day_of_week]} ${hm}` : `每天 ${hm}`
}
const schedContent = (sc) => `${(sc.devices || []).length} 台设备 · 近 ${windowLabel(sc.window_seconds)} · ${(sc.devices || []).reduce((n, d) => n + (d.series_meta || []).length, 0)} 序列`

// 打开排程对话框：无 id=用当前勾选清单新建；有 id=把排程内容回填主表单后编辑（PUT 全量）
function openScheduleDialog(editId = 0) {
  if (!editId) {
    if (cartSel.value.length === 0) { schedError.value = '请先在发送清单中勾选要定时发送的图形'; return }
    if (chosen.value.length === 0) { schedError.value = '请先选择发送渠道'; return }
    schedForm.value = { id: 0, name: '', frequency: 'daily', day_of_week: 1, hour: 8, minute: 0, enabled: true }
    schedError.value = ''
    schedDialog.value = true
    return
  }
  const sc = schedules.value.find((x) => x.id === editId)
  if (!sc) return
  schedForm.value = {
    id: sc.id, name: sc.name, frequency: sc.frequency, day_of_week: sc.day_of_week,
    hour: sc.hour, minute: sc.minute, enabled: sc.enabled,
  }
  const winMatch = WINDOWS.find((w) => w.value.endsWith('h') && Number.parseFloat(w.value) * 3600 === sc.window_seconds)
  win.value = winMatch ? winMatch.value : windowSecToLabel(sc.window_seconds)
  chosen.value = [...(sc.channel_ids || [])]
  note.value = sc.note || ''
  // devices JSONB → 清单项重建（lines 从 series_meta 还原，预览/再保存均可继续）
  const items = (sc.devices || []).map((d, di) => {
    const dev = devices.value.find((x) => x.id === d.device_id)
    const lines = (d.series_meta || []).map((m) => ({ label: m.label || m.key, color: m.color, keys: [m.key], smooth: !!m.smooth }))
    return {
      did: d.device_id, dname: dev ? dev.name : '已删除设备',
      card: '定时报表', instance: lines.map((l) => l.label).join(' / '),
      sig: `sched|${sc.id}|${d.device_id}|${di}`, lines,
    }
  })
  cart.value = items
  cartSel.value = items.map((_, i) => i)
  schedError.value = ''
  schedDialog.value = true
}

async function saveSchedule() {
  const f = schedForm.value
  if (!f.name.trim()) { schedError.value = '请填写排程名称'; return }
  const items = cart.value.filter((_, i) => cartSel.value.includes(i))
  if (items.length === 0) { schedError.value = '请先在发送清单中勾选图形'; return }
  if (chosen.value.length === 0) { schedError.value = '请先选择发送渠道'; return }
  schedSaving.value = true
  schedError.value = ''
  try {
    const payload = {
      name: f.name.trim(), window: win.value, devices: buildDevicesPayload(items),
      channel_ids: chosen.value, note: note.value,
      frequency: f.frequency, day_of_week: f.day_of_week, hour: f.hour, minute: f.minute,
      enabled: f.enabled,
    }
    if (f.id) await api.updateReportSchedule(f.id, payload)
    else await api.createReportSchedule(payload)
    schedDialog.value = false
    loadSchedules()
  } catch (e) {
    schedError.value = e.message
  } finally {
    schedSaving.value = false
  }
}

// 行内启用开关：原值原样 PUT，仅翻转 enabled
async function toggleSchedule(sc) {
  try {
    await api.updateReportSchedule(sc.id, {
      name: sc.name, window: windowSecToLabel(sc.window_seconds), devices: sc.devices,
      channel_ids: sc.channel_ids, note: sc.note, frequency: sc.frequency,
      day_of_week: sc.day_of_week, hour: sc.hour, minute: sc.minute, enabled: !sc.enabled,
    })
    loadSchedules()
  } catch (e) {
    schedError.value = e.message
  }
}

async function removeSchedule(id) {
  if (!window.confirm('确定删除该定时报表？')) return
  try {
    await api.deleteReportSchedule(id)
    loadSchedules()
  } catch (e) {
    schedError.value = e.message
  }
}

// 立即执行一次：结果复用主发送结果块展示（同链路同返回结构）
async function runScheduleNow(id) {
  sendError.value = ''
  results.value = null
  try {
    const res = await api.runReportSchedule(id)
    if (res.error) {
      sendError.value = `立即执行失败：${res.error}`
    } else {
      results.value = { ok: !!res.ok, sent: res.sent || 0, graphs: res.graphs || 0, results: res.results || [] }
    }
    loadSchedules()
    loadLogs()
  } catch (e) {
    sendError.value = e.message
  }
}

// ---- 可用性统计（设备状态历史 → SLA） ----
const AVAIL_WINDOWS = [
  { label: '近 24 小时', value: 24 },
  { label: '近 7 天', value: 168 },
  { label: '近 30 天', value: 720 },
]
const AVAIL_STATE = {
  available: { label: '可用', cls: 'ok' },
  unreachable: { label: '不可达', cls: 'err' },
  unknown: { label: '未知', cls: 'dim' },
}
const availHours = ref(24)
const availItems = ref([])
const availLoading = ref(false)
const availError = ref('')

// 平均可用率：按时长加权（总可用时长 / 总统计时长），比简单算术平均更真实
const availAvg = computed(() => {
  let up = 0, total = 0
  for (const it of availItems.value) { up += it.up_sec || 0; total += it.total_sec || 0 }
  return total > 0 ? up / total : null
})

async function loadAvailability() {
  availLoading.value = true
  availError.value = ''
  try {
    const res = await api.availability(availHours.value)
    availItems.value = (res.items || []).sort((a, b) => b.up_ratio - a.up_ratio)
  } catch (e) {
    availError.value = e.message
  } finally {
    availLoading.value = false
  }
}
watch(availHours, loadAvailability)

function fmtRatio(r) {
  return r == null ? '-' : (r * 100).toFixed(2) + '%'
}
function fmtDuration(sec) {
  if (sec == null) return '-'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}天${h}小时`
  if (h > 0) return `${h}小时${m}分`
  return `${m}分`
}
function ratioCls(r) {
  if (r == null) return 'dim'
  if (r >= 0.999) return 'ok'
  if (r >= 0.95) return 'warn'
  return 'err'
}
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h1>报表<Hint>选择设备的时序图与图形加入发送清单（可多设备多图形），预览后经渠道推送（邮件附合并图形与数据表）</Hint></h1>
    </div>

    <!-- 可用性统计（设备状态历史 → SLA） -->
    <div class="panel" style="padding: 16px">
      <h2 style="margin-top: 0">可用性统计<Hint>（按设备状态历史计算，历史自部署时开始积累）</Hint></h2>
      <div class="filter-bar" style="margin-bottom: 8px">
        <DropdownSelect v-model="availHours" style="width: auto; min-width: 130px" :options="AVAIL_WINDOWS" />
        <button :disabled="availLoading" @click="loadAvailability">{{ availLoading ? '统计中…' : '刷新' }}</button>
        <span v-if="availAvg != null" class="hint">
          平均可用率 <b class="avail-ratio" :class="ratioCls(availAvg)">{{ fmtRatio(availAvg) }}</b>
          （{{ availItems.length }} 台设备按时长加权）
        </span>
      </div>
      <table v-if="availItems.length" class="graph-table">
        <thead><tr><th>设备</th><th>Host</th><th>可用率</th><th>可用时长</th><th>统计时长</th><th>当前状态</th></tr></thead>
        <tbody>
          <tr v-for="it in availItems" :key="it.device_id">
            <td>{{ it.device_name }}</td>
            <td class="mono">{{ it.host }}</td>
            <td><b class="avail-ratio" :class="ratioCls(it.up_ratio)">{{ fmtRatio(it.up_ratio) }}</b></td>
            <td>{{ fmtDuration(it.up_sec) }}</td>
            <td>{{ fmtDuration(it.total_sec) }}</td>
            <td><span class="badge" :class="AVAIL_STATE[it.current]?.cls || 'dim'">{{ AVAIL_STATE[it.current]?.label || it.current }}</span></td>
          </tr>
        </tbody>
      </table>
      <p v-else-if="!availLoading" class="hint" style="margin: 6px 0">暂无设备数据</p>
      <p v-if="availError" class="error-banner">{{ availError }}</p>
    </div>

    <!-- 添加图形 -->
    <div class="panel" style="padding: 16px">
      <h2 style="margin-top: 0">添加图形</h2>
      <!-- 选择框水平内联（与设备页筛选一致）：select 平级排列，无标签堆叠 -->
      <div class="filter-bar" style="flex-wrap: wrap; gap: 8px; align-items: center">
        <DropdownSelect v-model="selDevice" style="width: auto; min-width: 190px" :options="devices.map((d) => ({ value: d.id, label: d.name + '（' + d.host + '）' }))" />
        <DropdownSelect v-model="selCard" style="width: auto; min-width: 170px" placeholder="请选择时序图" :options="[
          { value: '', label: '请选择时序图', dim: true },
          ...cards.map((c) => ({ value: c.name, label: c.name })),
        ]" />
        <DropdownSelect v-model="win" style="width: auto; min-width: 130px" @change="previewCharts = []" :options="WINDOWS" />
        <button class="primary" :disabled="instChosen.length === 0" @click="addToList">
          添加到发送清单（{{ instChosen.length }}）
        </button>
      </div>

      <div v-if="instances.length" class="field" style="margin-top: 12px">
        <span>图形（勾选后添加；共 {{ instances.length }} 个）</span>
        <div class="graph-table-wrap">
          <table class="graph-table">
            <thead>
<tr>
              <th class="col-check"><input type="checkbox" :checked="instances.length > 0 && instChosen.length === instances.length" @change="instChosen = $event.target.checked ? instances.map((x) => x.idx) : []" /></th>
              <th>图形</th>
            </tr>
</thead>
            <tbody>
              <tr v-for="x in instances" :key="x.idx" :class="{ picked: instChosen.includes(x.idx) }" @click.prevent="(() => { const i = instChosen.indexOf(x.idx); i >= 0 ? instChosen.splice(i, 1) : instChosen.push(x.idx) })">
                <td class="col-check"><input v-model="instChosen" type="checkbox" :value="x.idx" @click.stop /></td>
                <td class="graph-name">{{ x.label }}<span class="hint">　{{ x.lines.map(l => l.label).join(' / ') }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
      <p v-else-if="selDevice && cards.length === 0" class="hint" style="margin: 10px 0 0">该设备模板中没有可用的时序图卡片</p>

      <!-- 指标实时预览（跟随勾选即时过滤：勾选哪个实例就显示哪个，参考设备详情页的即时预览） -->
      <div v-if="shownInstPreview.length" class="inst-preview-grid">
        <div v-for="pv in shownInstPreview" :key="pv.label" class="inst-preview-cell">
          <span class="hint">{{ pv.label }}</span>
          <UPlotChart :series="pv.lines" :height="120" :y-format="unitToFormat(pv.lines[0]?.unit)" @zoom="() => {}" />
        </div>
      </div>
    </div>

    <!-- 发送清单 -->
    <div class="panel" style="padding: 16px; margin-top: 14px">
      <h2 style="margin-top: 0">发送清单 <span class="hint">（{{ cart.length }} 项）</span></h2>
      <table v-if="cart.length" class="graph-table">
        <thead>
<tr>
          <th class="col-check"><input type="checkbox" :checked="cartSel.length === cart.length" @change="cartSel = $event.target.checked ? cart.map((_, i) => i) : []" /></th>
          <th>设备</th><th>时序图</th><th>图形</th><th style="width: 60px">操作</th>
        </tr>
</thead>
        <tbody>
          <tr v-for="(it, i) in cart" :key="it.sig" :class="{ picked: cartSel.includes(i) }" @click.prevent="(() => { const j = cartSel.indexOf(i); j >= 0 ? cartSel.splice(j, 1) : cartSel.push(i) })">
            <td class="col-check"><input v-model="cartSel" type="checkbox" :value="i" @click.stop /></td>
            <td>{{ it.dname }}</td>
            <td>{{ it.card }}</td>
            <td class="graph-name">{{ it.instance }}<span class="hint">　{{ it.lines.map(l => l.label).join(' / ') }}</span></td>
            <td><button class="ghost danger" style="padding: 2px 8px" @click.stop="removeItem(i)">删除</button></td>
          </tr>
        </tbody>
      </table>
      <p v-else class="hint" style="margin: 6px 0">清单为空：在上方选择时序图与图形后点击「添加到发送清单」，可切换设备继续添加</p>

      <div v-if="cart.length" class="rule-row" style="flex-wrap: wrap; gap: 14px; align-items: flex-end; margin-top: 14px">
        <div class="field" style="flex: 1; min-width: 260px">
          <span>发送渠道</span>
          <div class="check-list">
            <label v-for="c in channels" :key="c.id" class="check-item">
              <input v-model="chosen" type="checkbox" :value="c.id" />
              <span class="check-name">{{ c.name }}</span><span class="hint">{{ c.type }}</span>
            </label>
          </div>
          <p v-if="channels.length === 0" class="hint" style="margin: 6px 0 0">暂无启用中的渠道，请先在告警页创建</p>
        </div>
        <label class="field" style="flex: 1; min-width: 200px">
          <span>备注（可空）</span>
          <input v-model="note" placeholder="如：早班巡检数据" />
        </label>
        <button :disabled="previewing || cartSel.length === 0" @click="doPreview">{{ previewing ? '获取中…' : '预览' }}</button>
        <button class="primary" :disabled="sending || cartSel.length === 0 || chosen.length === 0" @click="send">
          {{ sending ? '发送中…' : `发送 ${cartSel.length} 项` }}
        </button>
      </div>
      <p v-if="previewError" class="error-banner" style="margin-top: 8px">{{ previewError }}</p>
      <p v-if="sendError" class="error-banner" style="margin-top: 8px">{{ sendError }}</p>
      <div v-if="results" class="test-result" :class="results.ok ? 'ok' : 'fail'">
        <h3><span>{{ results.ok ? `✅ 已发送 ${results.sent} 个渠道（${results.graphs} 个图形）` : '❌ 发送失败' }}</span></h3>
        <pre class="test-logs">{{ (results.results || []).map(r => `${r.device || ''} ${r.channel_name || r.channel_id}: ${r.ok ? '成功' : r.error}`).join('\n') }}</pre>
      </div>
    </div>

    <!-- 预览 -->
    <div v-if="previewCharts.length" class="panel" style="padding: 16px; margin-top: 14px">
      <h2 style="margin-top: 0">预览（{{ previewCharts.length }} 个图形）</h2>
      <div v-for="c in previewCharts" :key="c.label" style="margin-bottom: 14px">
        <p style="margin: 0 0 4px; font-size: 13px"><b>{{ c.label }}</b></p>
        <UPlotChart :series="c.lines" :height="180" :y-format="unitToFormat(c.lines[0]?.unit)" />
      </div>
    </div>

    <!-- 定时报表（F-6）：排程列表 + 新建入口 -->
    <div class="panel" style="padding: 16px; margin-top: 14px">
      <h2 style="margin-top: 0">
        定时报表
        <Hint>（将勾选的清单按周期自动发送；错过触发点补跑一次，结果见发送记录）</Hint>
      </h2>
      <div class="filter-bar" style="margin-bottom: 8px">
        <button class="primary" :disabled="!cartSel.length" @click="openScheduleDialog()">将勾选清单存为定时报表</button>
        <button :disabled="schedLoading" @click="loadSchedules()">刷新</button>
      </div>
      <table v-if="schedules.length" class="graph-table">
        <thead>
          <tr><th>名称</th><th>内容</th><th>周期</th><th>渠道</th><th>启用</th><th>上次运行</th><th style="width: 200px">操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="sc in schedules" :key="sc.id">
            <td>{{ sc.name }}<p v-if="sc.note" class="hint" style="margin: 2px 0 0">{{ sc.note }}</p></td>
            <td class="hint">{{ schedContent(sc) }}</td>
            <td class="nowrap">{{ schedDesc(sc) }}</td>
            <td class="hint">{{ (sc.channel_ids || []).map(channelName).join('、') }}</td>
            <td><label style="cursor: pointer"><input type="checkbox" :checked="sc.enabled" @change="toggleSchedule(sc)" /> 启用</label></td>
            <td class="nowrap">
              <template v-if="sc.last_run_at">
                {{ new Date(sc.last_run_at).toLocaleString() }}
                <span>{{ sc.last_ok ? '✅' : '❌' }}</span>
              </template>
              <span v-else class="hint">未运行</span>
            </td>
            <td>
              <button style="padding: 2px 8px" @click="runScheduleNow(sc.id)">立即执行</button>
              <button class="ghost" style="padding: 2px 8px" @click="openScheduleDialog(sc.id)">编辑</button>
              <button class="ghost danger" style="padding: 2px 8px" @click="removeSchedule(sc.id)">删除</button>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="hint" style="margin: 6px 0">暂无排程：在上方发送清单中勾选图形、选好渠道后点击「将勾选清单存为定时报表」</p>
      <p v-if="schedError" class="error-banner" style="margin-top: 8px">{{ schedError }}</p>
    </div>

    <!-- 发送记录 -->
    <div class="panel" style="padding: 16px; margin-top: 14px">
      <h2 style="margin-top: 0">发送记录</h2>
      <table class="graph-table" v-if="sendLogs.length">
        <thead><tr><th>时间</th><th>设备</th><th>时间段</th><th>图形数</th><th>渠道</th><th>结果</th></tr></thead>
        <tbody>
          <tr v-for="l in sendLogs" :key="l.id">
            <td class="nowrap">{{ new Date(l.ts).toLocaleString() }}</td>
            <td>{{ l.device_name }}</td>
            <td>{{ l.window }}</td>
            <td>{{ l.graph_count }}</td>
            <td>{{ l.channels }}</td>
            <td :class="l.ok ? 'ok-text' : 'fail-text'">{{ l.ok ? `✅ ${l.sent_count}` : `❌ ${l.error}` }}</td>
          </tr>
        </tbody>
      </table>
      <p v-else class="hint" style="margin: 6px 0">暂无发送记录</p>
    </div>

    <!-- 定时报表排程对话框 -->
    <Dialog :open="schedDialog" :title="schedForm.id ? '编辑定时报表' : '新建定时报表'" @close="schedDialog = false">
      <p class="hint" style="margin-top: 0">
        内容取自当前主表单：勾选清单（{{ cartSel.length }} 项图形）+ 时间窗 + 渠道 + 备注。
      </p>
      <div style="display: flex; flex-direction: column; gap: 10px">
        <label class="field"><span>名称</span><input v-model="schedForm.name" placeholder="如：核心链路周报" /></label>
        <div style="display: flex; gap: 10px">
          <label class="field" style="flex: 1">
            <span>频率</span>
            <select v-model="schedForm.frequency">
              <option value="daily">每天</option>
              <option value="weekly">每周</option>
            </select>
          </label>
          <label v-if="schedForm.frequency === 'weekly'" class="field" style="flex: 1">
            <span>星期</span>
            <select v-model.number="schedForm.day_of_week">
              <option v-for="(w, i) in WD" :key="i" :value="i">{{ w }}</option>
            </select>
          </label>
        </div>
        <div style="display: flex; gap: 10px">
          <label class="field" style="flex: 1"><span>时（0-23）</span><input v-model.number="schedForm.hour" type="number" min="0" max="23" /></label>
          <label class="field" style="flex: 1"><span>分（0-59）</span><input v-model.number="schedForm.minute" type="number" min="0" max="59" /></label>
        </div>
        <label style="display: flex; align-items: center; gap: 6px; font-size: 13px">
          <input v-model="schedForm.enabled" type="checkbox" />
          <span>启用（关闭后暂停发送但保留配置）</span>
        </label>
      </div>
      <template #actions>
        <button @click="schedDialog = false">取消</button>
        <button class="primary" :disabled="schedSaving" @click="saveSchedule()">
          {{ schedSaving ? '保存中…' : (schedForm.id ? '保存修改' : '创建排程') }}
        </button>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
/* 选择框水平内联条（与日志页/设备页筛选一致） */
.filter-bar { display: flex; gap: 8px; margin-bottom: 14px; flex-wrap: wrap; align-items: center; }
/* 指标实时预览网格（选完时序图自动拉取小图，参考设备详情页平铺） */
.inst-preview-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 10px;
  margin-top: 12px;
}
.inst-preview-cell {
  background: var(--bg-panel);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 6px 10px;
  overflow: hidden;
}
.inst-preview-cell .hint { font-size: 11px; }
/* 可用率文本配色（≥99.9% 绿 / ≥95% 黄 / 其余红） */
.avail-ratio.ok { color: var(--ok); }
.avail-ratio.warn { color: var(--warn); }
.avail-ratio.err { color: var(--err); }
.avail-ratio.dim { color: var(--text-dim); }
</style>
