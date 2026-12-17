<script setup>
// 最新数据：跨设备查看全部 series 的最新采集值（对标 Zabbix Latest data）。
// 过滤器：设备多选 / 指标组多选 / 名称模糊 / 隐藏 30 分钟未更新；支持自动刷新。
// 每行带 1 小时迷你趋势（Sparkline），仅数值型 series 绘制；前端分页每页 100 行。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import { stripDevKey } from '../macros.js' // 全局指标宏（{设备名:组/指标[/实例]}）共用工具：去 d{id}/ 前缀
import MultiSelectDropdown from '../components/MultiSelectDropdown.vue'
import Sparkline from '../components/Sparkline.vue'
import { naturalSort } from '../lib/natsort.js'

const PAGE_SIZE = 100
const SPARK_WINDOW_SEC = 3600 // 趋势窗口：1 小时
const SPARK_CHUNK = 512       // 单次批量查询 keys 上限（与服务端 POST /metrics/query 一致）

// ---- 过滤器 ----
const devices = ref([])
const groups = ref([])
const selDevices = ref([])
const selGroups = ref([])
const q = ref('')
const hideStale = ref(false)
const autoSec = ref(30)

// ---- 数据 ----
const rows = ref([])        // latestView: {key, device_id, device_name, group, symbol, instance, label, name, unit, value, text_value, ts}
const sparks = ref({})      // series_key -> [{ts,v}]
const issues = ref([])      // 采集异常登记：到期采集却持续无样本产出的指标（统一警示横幅）
const loading = ref(false)
const error = ref('')
const page = ref(0)
const reachedLimit = ref(false)

const deviceOpts = computed(() => devices.value.map((d) => ({ value: d.id, label: d.name })))
const groupOpts = computed(() => (groups.value || []).map((g) => ({ value: g, label: g })))
const totalPages = computed(() => Math.max(1, Math.ceil(rows.value.length / PAGE_SIZE)))
const pageRows = computed(() => rows.value.slice(page.value * PAGE_SIZE, (page.value + 1) * PAGE_SIZE))

// refreshGroups 拉取指标组下拉选项（级联过滤：已选设备时仅取这些设备拥有的组），
// 并清理已不在选项集合中的已选指标组（避免留下永远查不出数据的失效选择）。
async function refreshGroups() {
  const params = new URLSearchParams()
  if (selDevices.value.length) params.set('devices', selDevices.value.join(','))
  try {
    groups.value = (await api.latestGroups(params)) || []
  } catch {
    groups.value = []
  }
  const available = new Set(groups.value)
  selGroups.value = selGroups.value.filter((g) => available.has(g))
}

// ---- 加载 ----
async function load() {
  loading.value = true
  error.value = ''
  loadIssues() // 采集异常横幅异步刷新（失败静默，不阻塞列表）
  try {
    const params = new URLSearchParams()
    if (selDevices.value.length) params.set('devices', selDevices.value.join(','))
    if (selGroups.value.length) params.set('groups', selGroups.value.join(','))
    if (q.value) params.set('q', q.value)
    if (hideStale.value) params.set('stale_min', '30')
    const list = await api.latestData(params)
    // 自然排序：组序保持后端（字母序），同键前缀内实例数字段按数值排
    // （GigabitEthernet1/0/2 在 1/0/10 之前），接口类指标按物理序展示
    rows.value = naturalSort(list || [], (r) => r.key)
    reachedLimit.value = rows.value.length >= 2000
    if (page.value >= totalPages.value) page.value = totalPages.value - 1
    loadSparks()
  } catch (e) {
    error.value = e.message || '加载失败'
  } finally {
    loading.value = false
  }
}

// loadIssues 拉取采集异常登记（设备可达但指标持续静默，如流量类指标零输出），
// 横幅统一展示便于排查；与列表同一刷新节奏，恢复后登记自动清除。
async function loadIssues() {
  try {
    issues.value = (await api.collectionIssues()) || []
  } catch {
    issues.value = []
  }
}

// loadSparks 为当前页的数值行拉取 1 小时迷你趋势：按设备分组（每设备一次批量请求，
// keys 超过 512 分块），失败静默跳过（趋势列留空，不影响列表呈现）。
async function loadSparks() {
  const to = Math.floor(Date.now() / 1000)
  const from = to - SPARK_WINDOW_SEC
  const byDev = new Map()
  for (const r of pageRows.value) {
    if (r.value === null || r.value === undefined) continue // 文本型无趋势
    if (!byDev.has(r.device_id)) byDev.set(r.device_id, [])
    byDev.get(r.device_id).push(r.key)
  }
  const jobs = []
  for (const [dev, keys] of byDev) {
    for (let i = 0; i < keys.length; i += SPARK_CHUNK) {
      jobs.push(
        api.queryMetricsBatch(dev, { from, to, keys: keys.slice(i, i + SPARK_CHUNK), max: 60 })
          .then((resp) => Object.assign(sparks.value, resp.series || {}))
          .catch(() => {})
      )
    }
  }
  await Promise.all(jobs)
}

// ---- 格式化 ----
function fmtNum(v) {
  const abs = Math.abs(v)
  if (abs >= 1e9) return (v / 1e9).toFixed(2) + 'G'
  if (abs >= 1e6) return (v / 1e6).toFixed(2) + 'M'
  if (abs >= 1e3) return (v / 1e3).toFixed(1) + 'K'
  if (abs >= 100) return v.toFixed(0)
  if (abs >= 10) return v.toFixed(1)
  if (abs > 0 && abs < 0.01) return v.toExponential(1)
  return v.toFixed(2)
}
function fmtBps(v) {
  const abs = Math.abs(v)
  if (abs >= 1e9) return (v / 1e9).toFixed(2) + ' Gbps'
  if (abs >= 1e6) return (v / 1e6).toFixed(2) + ' Mbps'
  if (abs >= 1e3) return (v / 1e3).toFixed(1) + ' Kbps'
  return v.toFixed(0) + ' bps'
}
function fmtVal(r) {
  if (r.value === null || r.value === undefined) return r.text_value || '-'
  const u = r.unit || ''
  if (u === '%') return r.value.toFixed(1) + '%'
  if (u === 'bps') return fmtBps(r.value)
  return fmtNum(r.value) + (u ? ' ' + u : '')
}
function fmtAgo(ts) {
  if (!ts) return '-'
  const sec = Math.max(0, Math.floor((Date.now() - new Date(ts).getTime()) / 1000))
  if (sec < 60) return sec + ' 秒前'
  if (sec < 3600) return Math.floor(sec / 60) + ' 分钟前'
  if (sec < 86400) return Math.floor(sec / 3600) + ' 小时前'
  return Math.floor(sec / 86400) + ' 天前'
}
function isStale(ts) {
  if (!ts) return true
  return Date.now() - new Date(ts).getTime() > 30 * 60 * 1000
}
function fmtSince(ts) {
  return fmtAgo(ts)
}

// ---- 联动 ----
watch([selDevices, selGroups, hideStale], () => { page.value = 0; load() })
watch(selDevices, () => refreshGroups()) // 设备变化 → 指标组选项级联收窄
let qTimer = 0
watch(q, () => {
  clearTimeout(qTimer)
  qTimer = setTimeout(() => { page.value = 0; load() }, 400)
})
watch(page, () => loadSparks()) // 翻页后补当前页趋势

let timer = 0
watch(autoSec, () => {
  clearInterval(timer)
  timer = 0
  if (autoSec.value > 0) timer = setInterval(load, autoSec.value * 1000)
})

onMounted(async () => {
  try {
    devices.value = (await api.listDevices()) || []
  } catch (e) {
    error.value = e.message || '加载失败'
  }
  await refreshGroups()
  load()
})
// ---- 指标宏复制：点击指标名复制拓扑连线设备名宏（{设备名:group/symbol[/instance]}） ----
// r.key 带 d{id}/ 前缀（current_value 表格式），拓扑连线宏用无前缀指标键；设备须为连线端点且指标已在该侧勾选
const copiedKey = ref('')
let copyTimer = 0
const macroOf = (r) => `{${r.device_name}:${stripDevKey(r.key)}}`
async function copyMetric(r) {
  const text = macroOf(r)
  try {
    await navigator.clipboard.writeText(text)
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    document.execCommand('copy')
    document.body.removeChild(ta)
  }
  copiedKey.value = r.key
  clearTimeout(copyTimer)
  copyTimer = setTimeout(() => { copiedKey.value = '' }, 1500)
}

onBeforeUnmount(() => {
  clearInterval(timer)
  clearTimeout(qTimer)
  clearTimeout(copyTimer)
})
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>最新数据</h1>
      <div class="actions">
        <select v-model.number="autoSec" title="自动刷新间隔">
          <option :value="0">不自动刷新</option>
          <option :value="10">每 10 秒</option>
          <option :value="30">每 30 秒</option>
          <option :value="60">每 1 分钟</option>
          <option :value="300">每 5 分钟</option>
        </select>
        <button class="primary" :disabled="loading" @click="load">{{ loading ? '加载中…' : '刷新' }}</button>
      </div>
    </div>

    <div class="panel filter-bar">
      <MultiSelectDropdown v-model="selDevices" :options="deviceOpts" placeholder="全部设备" search-placeholder="搜索设备…" style="width: 230px" />
      <MultiSelectDropdown v-model="selGroups" :options="groupOpts" placeholder="全部指标组" search-placeholder="搜索指标组…" style="width: 200px" />
      <input v-model="q" class="search" type="text" placeholder="按名称过滤…" />
      <label class="check-item"><input type="checkbox" v-model="hideStale" /> 隐藏 30 分钟未更新</label>
      <span class="hint">{{ rows.length }} 行</span>
    </div>

    <p v-if="error" class="error-text">{{ error }}</p>

    <!-- 采集异常统一警示横幅：设备可达但指标持续静默（到期采集却零产出） -->
    <div v-if="issues.length" class="issues-banner">
      <div class="issues-head">
        <span class="issues-icon">!</span>
        <strong>采集异常（{{ issues.length }}）</strong>
        <span class="hint">设备可达但以下指标到期采集却持续无样本产出，最新值将停留在旧值或缺失</span>
      </div>
      <ul class="issues-list">
        <li v-for="iss in issues" :key="iss.device_id + '/' + iss.group_name + '/' + iss.symbol">
          <span class="mono">{{ iss.device_name }}</span>
          <span class="badge dim">{{ iss.group_name }}</span>
          <span class="mono">{{ iss.symbol }}</span>
          <span class="issue-reason">{{ iss.reason }}</span>
          <span class="hint">持续 {{ fmtSince(iss.since) }}</span>
        </li>
      </ul>
    </div>

    <div class="panel">
      <table class="data">
        <thead>
          <tr>
            <th style="width: 140px">设备</th>
            <th style="width: 110px">指标组</th>
            <th>指标</th>
            <th class="val-col" style="width: 130px">最新值</th>
            <th style="width: 110px">更新时间</th>
            <th class="trend-col" style="width: 110px">趋势（1 小时）</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in pageRows" :key="r.key">
            <td class="mono">{{ r.device_name }}</td>
            <td><span class="badge dim">{{ r.group }}</span></td>
            <td class="wrap">
              <div class="metric-copy" title="点击复制拓扑连线宏（粘贴到连线标签，保存后自动关联）" @click="copyMetric(r)">
                {{ r.symbol || r.name }}{{ r.instance ? '/' + r.instance : '' }}<span v-if="copiedKey === r.key" class="copied-tip">已复制</span>
              </div>
              <div v-if="r.label || r.instance" class="hint metric-sub">{{ r.label || r.instance }}</div>
            </td>
            <td class="mono val-col">{{ fmtVal(r) }}</td>
            <td :class="{ stale: isStale(r.ts) }" :title="r.ts ? new Date(r.ts).toLocaleString() : ''">{{ fmtAgo(r.ts) }}</td>
            <td class="trend-col">
              <Sparkline v-if="r.value !== null && r.value !== undefined" :points="sparks[r.key] || []" :width="90" :height="22" :unit="r.unit || ''" :show-delta="false" />
              <span v-else class="hint">—</span>
            </td>
          </tr>
          <tr v-if="!pageRows.length">
            <td colspan="6" class="hint">{{ loading ? '加载中…' : '无匹配数据' }}</td>
          </tr>
        </tbody>
      </table>
      <div v-if="rows.length" class="tbl-foot">
        <span class="hint">
          共 {{ rows.length }} 行<span v-if="reachedLimit">（已达单次上限，可缩小过滤范围）</span>
        </span>
        <span class="pager">
          <button class="ghost" :disabled="page === 0" @click="page--">上一页</button>
          <span>第 {{ page + 1 }} / {{ totalPages }} 页</span>
          <button class="ghost" :disabled="page >= totalPages - 1" @click="page++">下一页</button>
        </span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.filter-bar {
  display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin-bottom: 14px;
  /* 覆盖 .panel 的 overflow-x:auto（会使 overflow-y 同为 auto 裁剪下拉弹层） */
  overflow: visible;
}
/* 全局 select 的 width:100% 会让页头 actions 里的刷新按钮被挤压竖排 */
.page-head .actions select { width: auto; }
.page-head .actions button { white-space: nowrap; }
.filter-bar .search { width: 200px; }
.metric-sub { font-size: 11.5px; }
.metric-copy { cursor: pointer; display: inline-block; }
.metric-copy:hover { color: var(--accent); }
.copied-tip { font-size: 11px; color: var(--ok); margin-left: 6px; }
.val-col { text-align: right; white-space: nowrap; }
/* 采集异常警示横幅（琥珀色，与告警页 danger 区分：异常 ≠ 告警，先于数据表出现） */
.issues-banner {
  border: 1px solid color-mix(in srgb, #b45309 35%, transparent);
  background: color-mix(in srgb, #b45309 8%, transparent);
  border-radius: 10px;
  padding: 10px 14px;
  margin-bottom: 14px;
}
.issues-head { display: flex; align-items: center; gap: 8px; }
.issues-icon {
  display: inline-flex; align-items: center; justify-content: center;
  width: 18px; height: 18px; border-radius: 50%;
  background: #b45309; color: #fff; font-size: 12px; font-weight: 700; flex: none;
}
.issues-list { margin: 8px 0 0; padding: 0 0 0 26px; list-style: none; max-height: 180px; overflow-y: auto; }
.issues-list li { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 3px 0; font-size: 12.5px; }
.issue-reason { color: #b45309; }
.trend-col { text-align: center; }
.stale { color: var(--text-dim); }
.tbl-foot { display: flex; justify-content: space-between; align-items: center; padding-top: 10px; }
.pager { display: inline-flex; gap: 10px; align-items: center; font-size: 12.5px; color: var(--text-dim); }
</style>
