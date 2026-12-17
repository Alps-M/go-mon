<script setup>
// 设备页：Beszel 风格卡片网格（默认）+ 表格视图切换。
// 卡片内容由设备挂载模板的 cards 定义驱动（stat 卡实时值 + SVG 迷你趋势）。
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/index.js'
import DeviceForm from '../components/DeviceForm.vue'
import Dialog from '../components/Dialog.vue'
import Pagination from '../components/Pagination.vue'
import { toast } from '../toast.js'
import IconGlyph from '../components/IconGlyph.vue'
import { confirm } from '../components/confirm.js'
import { useBatchDelete } from '../composables/useBatchDelete.js'
import { markInvalidFields } from '../composables/useFormErrors.js'

const devices = ref([])
const deviceCards = ref([])   // /api/devices/cards 视图
// 整卡点击进入详情（卡片模式）：卡片本身可点，操作按钮单独阻断冒泡
const router = useRouter()
function openDevice(id) {
  router.push(`/devices/${id}`)
}
const templates = ref([])
const cardTemplates = ref([])
const groups = ref([])
const showGroupForm = ref(false)
const showGroupMenu = ref(false)
const editingGroup = ref(null)
const groupName_ = ref('')
const groupError = ref('')
const agents = ref([])
const error = ref('')
const formError = ref('')
const showForm = ref(false)
const editingDevice = ref(null)
// prefill 新建预填（路由 query 触发：拓扑/邻居页对未纳管设备的「添加设备」入口
// 跳 /devices?add=1&host=x&name=y，打开新建表单并预填，仅对新建生效）
const prefill = ref(null)
const testing = ref(0)
const testResults = reactive({})
const filterGroupId = ref('all')
const viewMode = ref(localStorage.getItem('go-mon-view') || 'cards')

let pollTimer = null
// relativeTick 驱动卡页「最近采集」相对时间的即时刷新（每 5s 重算一次，
// 与 15s 的整卡数据轮询独立——新采集落库前也能看到时间读数的推进）。
const relativeTick = ref(Date.now())

const filteredCards = computed(() => {
  const cards = deviceCards.value || []
  if (filterGroupId.value === 'all') return cards
  if (filterGroupId.value === 'none') return cards.filter((d) => !d.group_name)
  return cards.filter((d) => d.group_name === groupName(filterGroupId.value))
})

function groupName(id) {
  const g = groups.value.find((x) => String(x.id) === String(id))
  return g ? g.name : ''
}

const filteredDevices = computed(() => {
  const devs = devices.value || []
  if (filterGroupId.value === 'all') return devs
  if (filterGroupId.value === 'none') return devs.filter((d) => !d.group_id)
  return devs.filter((d) => d.group_id === Number(filterGroupId.value))
})

function statusClass(status) {
  return status === 'available' ? 'ok' : status === 'unreachable' ? 'err' : 'dim'
}
function statusText(status) {
  return status === 'available' ? '在线' : status === 'unreachable' ? '不可达' : '未知'
}

function statItems(card) {
  return card.type === 'stat' ? card.items || [] : []
}

function allStatItems(dc) {
  return (dc.cards || []).flatMap((c) => statItems(c))
}

// ratio 卡片：提取全部 ratio 卡的渲染数据
function ratioItems(dc) {
  return (dc.cards || []).filter((c) => c.type === 'ratio' && c.ratio)
}

// 卡片概览行（beszel 式）：首行 lead（ratio/利用率）、第二行运行时长（整行）、其余两列。
// 行数上限 MAX_CARD_ROWS，溢出的折叠成「+N 项」提示，完整清单在详情页。
// full 标记的行跨两列独立成行（wide-row）。上限 4 行保证卡片等高（超出走「+N 更多」），
// 与 min-height 配合使所有网格行高度一致（Beszel 固定信息卡形态）。
const MAX_CARD_ROWS = 4
function cardOverview(dc) {
  const rank = (r) => (r.kind === 'ratio' ? 0 : r.unit === '%' ? 1 : r.format === 'duration' ? 2 : 3)
  const ratios = ratioItems(dc).map((c) => ({ kind: 'ratio', name: c.name, ratio: c.ratio }))
  const stats = allStatItems(dc).map((item) => ({ kind: 'stat', label: item.label, icon: item.icon, value: item.value, unit: item.unit, format: item.format }))
  const uptime = stats.find((r) => r.format === 'duration')
  const restStats = stats.filter((r) => r !== uptime).sort((a, b) => rank(a) - rank(b)) // 稳定排序：同优先级保持模板原顺序
  const lead = ratios[0] || restStats[0] || uptime // 首行：ratio 优先，其次最高优先级 stat
  const rest = []
  for (const r of restStats) if (r !== lead) rest.push(r)
  for (const r of ratios.slice(1)) rest.push(r)
  const head = []
  if (lead) head.push({ ...lead, full: true })
  if (uptime && uptime !== lead) head.push({ ...uptime, full: true })
  const capLeft = Math.max(0, MAX_CARD_ROWS - head.length)
  const rows = rest.slice(0, capLeft)
  const extra = Math.max(0, rest.length - rows.length)
  return { rows: head.concat(rows), extra }
}

// 每设备一份概览（模板一次，卡片渲染直接取用）。
const overviewByDevice = computed(() => Object.fromEntries(filteredCards.value.map((dc) => [dc.device_id, cardOverview(dc)])))

function fmtStat(item) {
  if (item.format === 'duration') return formatDuration(item.value)
  if (item.value == null) return '-'
  const n = item.value
  if (item.unit === '%') return `${n.toFixed(1)}%`
  return formatNumber(n)
}

function formatNumber(n) {
  const abs = Math.abs(n)
  if (abs >= 1e9) return `${(n / 1e9).toFixed(1)}G`
  if (abs >= 1e6) return `${(n / 1e6).toFixed(1)}M`
  if (abs >= 1e4) return `${(n / 1e3).toFixed(1)}K`
  return n.toLocaleString(undefined, { maximumFractionDigits: 1 })
}

function formatDuration(seconds) {
  if (seconds == null) return '-'
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  return d > 0 ? `${d}天${h}小时` : `${h}小时`
}

function agentName(id) {
  if (!id) return 'Hub'
  const a = agents.value.find((x) => x.id === id)
  return a ? `Agent·${a.name}` : '—'
}

function fmtTime(t) {
  if (!t) return '-'
  return new Date(t).toLocaleString()
}

// 最近采集的相对时间（读取 relativeTick 使其随 tick 即时刷新）。
// 读 Data.now() 对齐 tick，避免系统毫秒抖动导致负数读数。
function lastSeenAgo(t) {
  if (!t) return '尚未采集'
  const sec = Math.max(0, Math.round((relativeTick.value - new Date(t).getTime()) / 1000))
  if (sec < 10) return '刚刚'
  if (sec < 60) return `${sec}秒前`
  if (sec < 3600) return `${Math.floor(sec / 60)}分钟前`
  if (sec < 86400) return `${Math.floor(sec / 3600)}小时前`
  return `${Math.floor(sec / 86400)}天前`
}

function setView(mode) {
  viewMode.value = mode
  localStorage.setItem('go-mon-view', mode)
}

async function load() {
  try {
    const [devicesResp, cardsResp, problems] = await Promise.all([api.listDevices(), api.devicesCards(), api.listActiveAlerts()])
    devices.value = devicesResp
    deviceCards.value = cardsResp
    activeProblems.value = problems
  } catch (e) {
    error.value = e.message
  } finally {
    // 首屏骨架屏开关：数据到达（或失败）后撤下骨架，避免「没有设备」空态闪现
    loaded.value = true
  }
}

// 首屏加载态：首次 load 完成前显示骨架卡（P2）
const loaded = ref(false)

// ---- 设备卡片问题徽标（对齐 Zabbix Problems 列：计数 + 最高级别着色） ----
const activeProblems = ref([])

// 每台设备的活跃问题汇总：数量 + 最高级别（critical>high>average>warning>info）。
const problemsByDevice = computed(() => {
  const rank = { critical: 5, high: 4, average: 3, warning: 2, info: 1 }
  const m = {}
  for (const a of activeProblems.value) {
    const cur = (m[a.device_id] ||= { count: 0, worst: '' })
    cur.count++
    if (!cur.worst || (rank[a.severity] || 0) > (rank[cur.worst] || 0)) cur.worst = a.severity || 'info'
  }
  return m
})

// 徽标配色复用全局 badge 色板：高危 err / 中低 warn / info dim。
function probBadge(sev) {
  if (sev === 'critical' || sev === 'high') return 'err'
  return sev === 'info' ? 'dim' : 'warn'
}

async function loadStatic() {
  try {
    const [ts, cts, gs, ags] = await Promise.all([api.listTemplates(), api.listCardTemplates(), api.listGroups(), api.listAgents()])
    templates.value = ts
    cardTemplates.value = cts
    groups.value = gs
    agents.value = ags
  } catch {
    /* 静态数据加载失败不阻断页面 */
  }
}

function openCreate() {
  formError.value = ''
  editingDevice.value = null
  showForm.value = true
}

function openEdit(device) {
  formError.value = ''
  editingDevice.value = device
  prefill.value = null // 编辑态不注入预填
  showForm.value = true
}

async function submitForm(payload) {
  formError.value = ''
  try {
    if (editingDevice.value) {
      await api.updateDevice(editingDevice.value.id, payload)
    } else {
      await api.createDevice(payload)
    }
    showForm.value = false
    editingDevice.value = null
    await load()
  } catch (e) {
    formError.value = e.message
  }
}

// ---- 分组管理 ----

function openGroupCreate() {
  editingGroup.value = null
  groupName_.value = ''
  groupError.value = ''
  showGroupForm.value = true
}

function openGroupEdit(g) {
  editingGroup.value = g
  groupName_.value = g.name
  groupError.value = ''
  showGroupForm.value = true
}

async function saveGroup() {
  const name = groupName_.value.trim()
  if (!name) {
    markInvalidFields([{ selector: '#dg-name', msg: '请填写分组名称' }])
    groupError.value = '共 1 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存'
    return
  }
  try {
    if (editingGroup.value) {
      await api.updateGroup(editingGroup.value.id, name)
      toast.success('分组已更新')
    } else {
      await api.createGroup(name)
      toast.success('分组已创建')
    }
    showGroupForm.value = false
    await loadStatic()
  } catch (e) {
    groupError.value = e.message
  }
}

async function deleteGroup(g) {
  if (!await confirm({ title: '删除分组', message: `删除分组「${g.name}」？组内仍有设备时无法删除。`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteGroup(g.id)
    toast.success('分组已删除')
    await loadStatic()
  } catch (e) {
    toast.error('删除失败：' + e.message)
  }
}

async function remove(device) {
  if (!await confirm({ title: '删除设备', message: `删除设备 ${device.name}？其全部监控数据将一并清除。`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteDevice(device.id)
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// 批量管理（Zabbix 风格）：表格视图复选 + 批量删除
const {
  selected, selectedCount, allChecked, someChecked,
  toggleAll, toggleSelect, clearSelection, batchRemove,
} = useBatchDelete({
  items: filteredDevices,
  keyOf: (d) => d.id,
  labelOf: (d) => `设备「${d.name}」`,
  isProtected: () => false,
  removeOne: (d) => api.deleteDevice(d.id),
  reload: load,
  confirmTitle: '批量删除设备',
  note: '所选设备及其全部监控数据将一并清除。',
})

// 列表视图分页（C-4 前端分页：过滤后数组截取，批量全选仍按过滤全集语义）
const DEVICES_PAGE_SIZE = 50
const listPage = ref(1)
const pagedDevices = computed(() =>
  filteredDevices.value.slice((listPage.value - 1) * DEVICES_PAGE_SIZE, listPage.value * DEVICES_PAGE_SIZE))
watch(filteredDevices, () => { listPage.value = 1 })

async function test(device) {
  testing.value = device.id
  testResults[device.id] = null
  try {
    const result = await api.testDevice(device.id)
    testResults[device.id] = result
    if (result.ok) {
      // 测试成功同步刷新设备状态与卡片数据，状态徽章即时更新。
      await load()
    }
  } catch (e) {
    testResults[device.id] = { ok: false, error: e.message }
  } finally {
    testing.value = 0
  }
}

function closeGroupMenu() { showGroupMenu.value = false }

let tickTimer = null

onMounted(() => {
  load()
  loadStatic()
  pollTimer = setInterval(load, 15000)
  tickTimer = setInterval(() => { relativeTick.value = Date.now() }, 5000)
  document.addEventListener('click', closeGroupMenu)
  // 未纳管设备纳管入口：?add=1 时打开新建表单并预填 host/name，随后清掉
  // query（刷新页面不再重复弹表单）
  if (router.currentRoute.value.query.add === '1') {
    const q = router.currentRoute.value.query
    prefill.value = { host: String(q.host || ''), name: String(q.name || '') }
    openCreate()
    router.replace({ query: {} })
  }
})
onBeforeUnmount(() => { clearInterval(pollTimer); clearInterval(tickTimer); document.removeEventListener('click', closeGroupMenu) })
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>设备</h1>
      <div class="actions">
        <div class="view-toggle">
          <button :class="{ on: viewMode === 'cards' }" @click="setView('cards')">卡片</button>
          <button :class="{ on: viewMode === 'table' }" @click="setView('table')">表格</button>
        </div>
        <div class="group-filter-wrap">
          <DropdownSelect v-model="filterGroupId" style="width: 150px" placeholder="全部分组" :options="[
            { value: 'all', label: '全部分组' },
            ...groups.map((g) => ({ value: String(g.id), label: g.name })),
            { value: 'none', label: '未分组' },
          ]" />
          <button class="icon-btn group-menu-btn" title="分组管理" @click.stop="showGroupMenu = !showGroupMenu">☰</button>
          <div v-if="showGroupMenu" class="group-menu popup-panel" @click.stop>
            <div class="group-menu-head">
              <span>分组管理</span>
              <button class="primary small-btn" @click="openGroupCreate">＋ 新建</button>
            </div>
            <div v-for="g in groups" :key="g.id" class="group-menu-item">
              <span>{{ g.name }}</span>
              <span class="group-menu-actions">
                <button class="small-btn" @click="openGroupEdit(g)">改名</button>
                <button class="small-btn danger" @click="deleteGroup(g)">删除</button>
              </span>
            </div>
            <div v-if="groups.length === 0" class="group-menu-empty hint">暂无分组</div>
          </div>
        </div>
        <button class="primary" @click="openCreate">添加设备</button>
      </div>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>

    <!-- 卡片视图 -->
    <!-- 首屏骨架：8 张骨架卡（复用全局 .skeleton shimmer），数据到达后由 v-else-if 撤下 -->
    <div v-if="!loaded" class="device-grid">
      <div v-for="i in 8" :key="i" class="device-card skel-card">
        <div class="skeleton sk-line w-55"></div>
        <div class="skeleton sk-line w-35"></div>
        <div class="skeleton sk-line w-75"></div>
      </div>
    </div>
    <div v-else-if="viewMode === 'cards'" class="device-grid">
      <div v-for="dc in filteredCards" :key="dc.device_id" class="device-card" @click="openDevice(dc.device_id)">
        <div class="card-head">
          <span class="status-dot" :class="statusClass(dc.status)" :title="statusText(dc.status)" />
          <router-link :to="`/devices/${dc.device_id}`" class="card-title" @click.stop>{{ dc.name }}</router-link>
          <span v-if="dc.kind === 'host'" class="badge kind-host" title="agent 主机自监控设备">主机</span>
          <!-- 活跃问题徽标（对齐 Zabbix Problems 计数）：数量 + 最高级别着色，悬浮提示详情入口 -->
          <span
            v-if="problemsByDevice[dc.device_id]"
            class="badge"
            :class="probBadge(problemsByDevice[dc.device_id].worst)"
            :title="`${dc.name} 有 ${problemsByDevice[dc.device_id].count} 个活跃问题（最高级别 ${problemsByDevice[dc.device_id].worst}），详见告警页`"
          >{{ problemsByDevice[dc.device_id].count }} 问题</span>
          <span class="spacer" />
          <span class="card-actions" @click.stop>
            <button v-if="dc.kind !== 'host'" :disabled="testing === dc.device_id" class="icon-btn" title="连通性测试" @click="test(devices.find((x) => x.id === dc.device_id))"><IconGlyph name="zap" :size="14" /></button>
            <button class="icon-btn" title="编辑" @click="openEdit(devices.find((x) => x.id === dc.device_id))"><IconGlyph name="edit" :size="14" /></button>
            <button class="danger icon-btn" title="删除" @click="remove(devices.find((x) => x.id === dc.device_id))"><IconGlyph name="trash" :size="14" /></button>
          </span>
        </div>
        <div class="card-body">
          <div class="card-sub mono">{{ dc.host }}:{{ dc.port }}<span v-if="dc.group_name"> · {{ dc.group_name }}</span></div>

          <!-- Beszel 卡片形态：首行 lead、第二行运行时长（整行），其余两列 icon + label: value -->
          <div class="info-rows">
            <template v-for="r in (overviewByDevice[dc.device_id]?.rows || [])" :key="r.kind + (r.name || r.label)">
              <!-- ratio 卡：X/Y up 形态 -->
              <div v-if="r.kind === 'ratio'" class="info-row" :class="{ 'wide-row': r.full }">
                <span class="info-icon"><IconGlyph :name="r.ratio.icon || 'layers'" :size="13" /></span>
                <span class="info-label">{{ r.ratio.label }}</span>
                <span class="info-value">
                  <span class="ratio-up">{{ r.ratio.match }}</span>
                  <span class="ratio-sep">/</span>
                  <span class="ratio-total">{{ r.ratio.total }}</span>
                  <span class="stat-unit">up</span>
                </span>
              </div>
              <!-- stat 卡：数值行 -->
              <div v-else class="info-row" :class="{ 'wide-row': r.full }">
                <span class="info-icon"><IconGlyph :name="r.icon || 'info'" :size="13" /></span>
                <span class="info-label">{{ r.label }}</span>
                <span class="info-value">{{ fmtStat(r) }}<span v-if="r.unit && r.format !== 'duration'" class="stat-unit">{{ r.unit }}</span></span>
              </div>
            </template>
            <div v-if="overviewByDevice[dc.device_id]?.extra > 0" class="info-row more-row" :title="`另有 ${overviewByDevice[dc.device_id].extra} 项概览，见设备详情页`">
              <span class="info-icon"><IconGlyph name="eye" :size="13" /></span>
              <span class="info-label">更多</span>
              <span class="info-value hint">+{{ overviewByDevice[dc.device_id].extra }} 项 · 见详情</span>
            </div>
          </div>

          <div v-if="dc.last_error" class="error-text mono card-err">{{ dc.last_error }}</div>
          <div v-if="testResults[dc.device_id]" class="test-result">
            <span v-if="testResults[dc.device_id].ok" class="badge ok">✓ 连通 {{ testResults[dc.device_id].latency_ms }}ms</span>
            <span v-else class="badge err">✗ {{ testResults[dc.device_id].error }}</span>
            <span v-if="testResults[dc.device_id].ok && testResults[dc.device_id].sys_name" class="mono hint">
              {{ testResults[dc.device_id].sys_name }}
            </span>
          </div>
          <!-- 统一页脚：最近采集（相对时间随 tick 即时刷新，悬停出绝对时间） -->
          <div class="card-foot hint mono">
            <span :title="`最近采集 ${fmtTime(dc.last_seen)}`"><IconGlyph name="clock" :size="11" /> 最近采集 {{ lastSeenAgo(dc.last_seen) }}</span>
            <span>{{ agentName(dc.agent_id) }}</span>
          </div>
        </div>
      </div>
      <div v-if="filteredCards.length === 0" class="panel empty-hint">没有设备，点击右上角添加。</div>
    </div>

    <!-- 表格视图（首屏骨架期间不渲染，避免空表闪现） -->
    <div v-else-if="viewMode === 'table'" class="panel">
      <div v-if="selectedCount > 0" class="batch-bar">
        <span>已选 <b>{{ selectedCount }}</b> 项</span>
        <span class="spacer" />
        <button class="danger" @click="batchRemove">批量删除</button>
        <button @click="clearSelection">取消选择</button>
      </div>
      <table class="data">
        <thead>
          <tr>
            <th class="col-check">
              <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" title="全选/取消全选" @change="toggleAll" />
            </th>
            <th>名称</th>
            <th>主机</th>
            <th>分组</th>
            <th>采集方</th>
            <th>状态</th>
            <th>最近采集</th>
            <th>错误</th>
            <th style="width: 250px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="d in pagedDevices" :key="d.id">
            <td class="col-check">
              <input type="checkbox" :checked="selected.has(d.id)" @change="toggleSelect(d)" />
            </td>
            <td>
<router-link :to="`/devices/${d.id}`">{{ d.name }}</router-link>
              <span v-if="d.kind === 'host'" class="badge kind-host" title="agent 主机自监控设备">主机</span>
</td>
            <td class="mono">{{ d.host }}:{{ d.port }}</td>
            <td>{{ d.group_name || '—' }}</td>
            <td>{{ agentName(d.agent_id) }}</td>
            <td><span class="badge" :class="statusClass(d.status)">{{ statusText(d.status) }}</span></td>
            <td>{{ fmtTime(d.last_seen) }}</td>
            <!-- 错误列：测试结果优先显示（带状态徽章），无测试时显示设备采集错误 -->
            <td class="wrap">
              <span v-if="testResults[d.id]" class="test-cell">
                <span v-if="testResults[d.id].ok" class="badge ok">✓ {{ testResults[d.id].latency_ms }}ms</span>
                <span v-else class="badge err">✗ {{ testResults[d.id].error }}</span>
                <span v-if="testResults[d.id].ok && testResults[d.id].sys_name" class="mono hint">{{ testResults[d.id].sys_name }}</span>
              </span>
              <span v-else-if="d.last_error" class="error-text">{{ d.last_error }}</span>
              <span v-else>—</span>
            </td>
            <td>
              <button v-if="d.kind !== 'host'" :disabled="testing === d.id" @click="test(d)">{{ testing === d.id ? '测试中…' : '测试' }}</button>
              <button style="margin-left: 6px" @click="openEdit(d)">编辑</button>
              <button class="danger" style="margin-left: 6px" @click="remove(d)">删除</button>
            </td>
          </tr>
          <tr v-if="filteredDevices.length === 0">
            <td colspan="9" class="hint">没有设备。</td>
          </tr>
        </tbody>
      </table>
      <Pagination v-model:page="listPage" :total="filteredDevices.length" :page-size="DEVICES_PAGE_SIZE" />
    </div>

    <div v-if="showForm" class="dialog-mask" @click.self="showForm = false">
      <div class="dialog fullscreen">
        <div class="fs-header">
          <h2>{{ editingDevice ? '编辑设备' : '添加设备' }}</h2>
          <!-- 汇总条在弹窗固定头部（滚动全程可见），由 DeviceForm 本地校验触发 -->
          <p v-if="formError" class="error-banner">{{ formError }}</p>
        </div>
        <div class="fs-body">
          <DeviceForm
            :device="editingDevice"
            :prefill="prefill"
            :templates="templates"
            :card-templates="cardTemplates"
            :groups="groups"
            :agents="agents"
            @submit="submitForm"
            @invalid="formError = $event"
            @cancel="showForm = false"
          />
        </div>
      </div>
    </div>

    <!-- 分组新建/改名对话框 -->
    <Dialog :open="showGroupForm" :title="editingGroup ? '重命名分组' : '新建分组'" persistent @close="showGroupForm = false">
      <label class="field"><span>分组名称</span><input id="dg-name" v-model="groupName_" placeholder="如：办公区A" @keyup.enter="saveGroup" /></label>
      <template #actions>
        <!-- 汇总条在吸底操作栏内（换行占整行），保存失败时滚动全程可见 -->
        <p v-if="groupError" class="error-banner">{{ groupError }}</p>
        <button @click="showGroupForm = false">取消</button>
        <button class="primary" style="margin-left: 8px" @click="saveGroup">{{ editingGroup ? '保存' : '创建' }}</button>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
.view-toggle { display: inline-flex; }
.view-toggle button { padding: 5px 12px; border-radius: 0; }
.view-toggle button:first-child { border-radius: 8px 0 0 8px; }
.view-toggle button:last-child { border-radius: 0 8px 8px 0; }
.view-toggle button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }

/* 分组筛选 + 管理菜单 */
.group-filter-wrap { position: relative; display: inline-flex; align-items: center; gap: 4px; }
.group-menu-btn { font-size: 14px; padding: 5px 8px; }
.group-menu {
  position: absolute; top: calc(100% + 4px); right: 0;
  min-width: 240px; padding: 0;
}
.group-menu-head {
  display: flex; justify-content: space-between; align-items: center;
  padding: 10px 14px; border-bottom: 1px solid var(--border);
  font-size: 13px; font-weight: 600;
}
.group-menu-item {
  display: flex; justify-content: space-between; align-items: center;
  padding: 7px 14px; font-size: 13px; border-bottom: 1px solid var(--border);
}
.group-menu-item:last-child { border-bottom: none; }
.group-menu-actions { display: flex; gap: 4px; }
.group-menu-empty { padding: 14px; text-align: center; }
.small-btn { padding: 2px 8px; font-size: 11px; height: auto; }

/* 卡片模式：固定 300px 列宽（不加 1fr 上限，避免设备少时卡片拉伸过大） */
/* minmax(300px, 1fr)：卡宽随容器弹性填满整行，消除固定 300px 列在宽屏下右侧的大片空白（与发现页同规格） */
.device-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 16px; }
/* 首屏骨架卡：骨架条竖排（.sk-line 用全局 .skeleton shimmer） */
.skel-card { min-height: 150px; display: flex; flex-direction: column; gap: 14px; justify-content: center; }
.sk-line { height: 12px; border-radius: 6px; }
.w-35 { width: 35%; } .w-55 { width: 55%; } .w-75 { width: 75%; }
/* 卡片拉伸等高：内容区 flex 撑开 + 页脚沉底，同排卡片观感统一。
   min-height 按最大 4 信息行（lead/uptime 独占行 + 两列对）核定，
   行数不足的卡片由弹性区补白，跨行高度一致。 */
.device-card {
  display: flex;
  flex-direction: column;
  background: var(--bg-panel);
  border-radius: var(--radius);
  overflow: hidden;
  cursor: pointer;
  transition: box-shadow 0.2s;
  min-height: 218px;
}
.device-card:hover { box-shadow: var(--shadow-md); }
/* Beszel 卡片头部条带：muted 背景 + 底边框 */
.card-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 12px;
  background: var(--bg-muted);
  border-bottom: 1px solid var(--border);
}
.card-body { padding: 10px 14px 10px; display: flex; flex-direction: column; gap: 8px; flex: 1; }
.status-dot { width: 9px; height: 9px; border-radius: 50%; flex: none; }
.status-dot.ok { background: var(--ok); box-shadow: 0 0 6px var(--ok); }
.status-dot.err { background: var(--err); box-shadow: 0 0 6px var(--err); }
.status-dot.dim { background: var(--text-dim); }
/* Beszel 卡片信息行：两列 icon | label: | value 网格（概览紧凑化） */
.info-rows { display: grid; grid-template-columns: 1fr 1fr; gap: 7px 14px; font-size: 12.5px; }
.info-row {
  display: grid;
  grid-template-columns: 15px minmax(48px, max-content) 1fr;
  gap: 6px;
  align-items: center;
  min-width: 0;
}
.more-row { grid-column: 1 / -1; }
.wide-row { grid-column: 1 / -1; }
.wide-row .info-value { text-align: right; }
.info-icon { display: flex; color: var(--text-dim); }
.info-label { color: var(--text-dim); }
.info-label::after { content: ':'; }
.info-value { min-width: 0; font-variant-numeric: tabular-nums; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.info-value .stat-unit { font-size: 11px; color: var(--text-dim); margin-left: 2px; }
.info-value .ratio-up { color: var(--ok); font-weight: 700; }
.info-value .ratio-sep { color: var(--text-dim); margin: 0 2px; }
.info-value .ratio-total { color: var(--text-dim); }
.card-foot {
  display: flex;
  justify-content: space-between;
  gap: 10px;
  border-top: 1px dashed var(--border);
  padding-top: 7px;
  font-size: 11px;
  margin-top: auto;
}
.card-foot span { display: inline-flex; align-items: center; gap: 4px; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.card-err { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.card-head .card-actions { display: flex; gap: 2px; opacity: 0; transition: opacity 0.15s; }
.device-card:hover .card-actions { opacity: 1; }
/* 操作钮：与拓扑卡片同款 26px 幽灵按钮，SVG 图标居中（悬停浅色晕染，危险操作悬停红） */
.card-head .card-actions .icon-btn {
  width: 26px; height: 26px; min-width: 26px; min-height: 26px;
  padding: 0; border-radius: 7px; color: var(--text-dim);
}
.card-head .card-actions .icon-btn svg { display: block; }
.card-head .card-actions .icon-btn:hover {
  color: var(--text); background: color-mix(in srgb, var(--border-strong) 45%, transparent);
  border-color: transparent; transform: none;
}
.card-head .card-actions .danger.icon-btn:hover {
  color: var(--err); background: color-mix(in srgb, var(--err) 14%, transparent);
}
.card-head .card-actions .icon-btn:disabled { opacity: 0.45; cursor: default; }
.card-title { color: var(--text); font-weight: 600; font-size: 14px; }
.card-title:hover { color: var(--accent); text-decoration: none; }
.spacer { flex: 1; }
.card-sub { color: var(--text-dim); }
.card-block { min-height: 0; }
.stat-items { display: flex; flex-wrap: wrap; gap: 6px 18px; }

.test-line { margin: 4px 0 0; }
.test-result { display: flex; align-items: center; gap: 8px; padding: 4px 0; }
/* 表格模式测试结果内联显示 */
.test-cell { display: flex; align-items: center; gap: 8px; }
.empty-hint { grid-column: 1 / -1; }

@media (max-width: 768px) {
  .device-grid { grid-template-columns: 1fr; }
  .view-toggle button { padding: 4px 10px; font-size: 12px; }
  .card-head .card-actions { opacity: 1; } /* 移动端无 hover，常显操作按钮 */
}
</style>
