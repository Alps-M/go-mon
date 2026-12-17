<script setup>
// 问题 Tab 视图（对齐 Zabbix Monitoring→Problems）：从 Alerts.vue 拆出的列表子组件。
// 承载：活跃/历史子页签、筛选/排序/分组、批量确认、手动关闭/认领、历史删除、
// 静默窗口列表展示、触发器入口卡片。
// 契约（数据在主视图，行为事件回主视图）：
// - props：activeAlerts / historyAlerts（主视图加载的列表数据）、historyLoading / historyLoaded /
//   historyCount（主视图历史加载状态）、problemView（v-model:problem-view，主视图轮询与懒加载依赖它）、
//   maintenances / rules / devices / templates（展示与候选数据）
// - emits：update:problem-view（切换子页签）、reload（整页重载）、refresh-problems（轻量刷新活跃问题）、
//   reload-history（重载历史列表）、error（页面级错误文案，'' = 清除）、
//   create-maint（打开静默窗口对话框）、remove-maint（删除静默窗口，主视图执行）
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../../api/index.js'
import { auth } from '../../store/auth.js'
import { confirm } from '../confirm.js'
import { toast } from '../../toast.js'
import { formatSeriesRef } from '../../macros.js'
import Pagination from '../Pagination.vue'

const props = defineProps({
  activeAlerts: { type: Array, default: () => [] },
  historyAlerts: { type: Array, default: () => [] },
  historyLoading: { type: Boolean, default: false },
  historyLoaded: { type: Boolean, default: false },
  historyCount: { type: Number, default: 0 },
  problemView: { type: String, default: 'active' }, // active | history（主视图持有）
  maintenances: { type: Array, default: () => [] },
  rules: { type: Array, default: () => [] },
  devices: { type: Array, default: () => [] },
  templates: { type: Array, default: () => [] },
})
const emit = defineEmits(['update:problem-view', 'reload', 'refresh-problems', 'reload-history', 'error', 'create-maint', 'remove-maint'])

const router = useRouter()

// historyCount：历史事件总数（页面加载时预取，无需先加载 200 条列表才有数字）。
// 懒加载历史后以列表长度覆盖（< 200 时两者一致；达到上限时保留预取的准确总数）。
const historyDisplayCount = computed(() =>
  props.historyLoaded && props.historyAlerts.length < 200 ? props.historyAlerts.length : props.historyCount,
)

// 问题行的触发器信息（名称/级别/模板入口）
const ruleById = computed(() => {
  const m = {}
  for (const r of props.rules) m[r.id] = r
  return m
})

function problemRule(a) {
  return ruleById.value[a.rule_id] || null
}

function canManualClose(a) {
  const r = ruleById.value[a.rule_id]
  return !!r && (r.manual_close || r.recovery_mode === 'none')
}

function deviceName(id) {
  const d = props.devices.find((x) => x.id === id)
  return d ? d.name : '已删除设备'
}

// metricDisplay 按项目统一声明格式显示问题指标（README「展示指标宏」）：
// {设备名:组/指标}（formatSeriesRef 全局唯一实现）+ 实例标签后缀
// （后端 metric_label 的方括号段，如 [GigabitEthernet1/0/18]）。悬浮 title 保留原始 series_key。
function metricDisplay(a) {
  const ref = formatSeriesRef(deviceName(a.device_id), a.series_key)
  const m = /\[(.+)\]$/.exec(a.metric_label || '')
  return m ? `${ref} [${m[1]}]` : ref
}

// metricParts 拆分指标展示为两段：实例标签（主行）与宏引用（副行弱化）——
// 表格列内两行式排版，避免一整串等宽字体拥挤（历史/活跃表共用）。
function metricParts(a) {
  const ref = formatSeriesRef(deviceName(a.device_id), a.series_key)
  const m = /\[(.+)\]$/.exec(a.metric_label || '')
  return { ref, inst: m ? m[1] : '' }
}

function fmtTime(t) {
  return t ? new Date(t).toLocaleString() : '-'
}

function stateBadge(state) {
  return state === 'firing' ? 'err' : state === 'pending' ? 'warn' : 'ok'
}

function stateText(state) {
  return state === 'firing' ? '触发中' : state === 'pending' ? '待确认' : '已恢复'
}

function sevBadge(sev) {
  if (!sev) return 'dim'
  return sev === 'critical' || sev === 'high' ? 'err' : 'warn'
}

// 问题是否处于静默窗口内（设备级或规则级命中；仅展示提示，引擎侧为权威判定）。
function silenced(a) {
  const now = Date.now()
  return props.maintenances.some((m) =>
    new Date(m.start_at).getTime() <= now && new Date(m.end_at).getTime() > now &&
    ((m.scope_type === 'device' && m.scope_id === a.device_id) ||
      (m.scope_type === 'rule' && m.scope_id === a.rule_id)))
}

async function closeAlert(a) {
  if (!await confirm({ title: '手动关闭问题', message: `关闭 ${a.metric_label || a.series_key} 上的告警问题？关闭后条件恢复为 false 前不会重新触发。`, confirmText: '关闭', danger: true })) return
  try {
    await api.closeAlertEvent(a.id)
    toast.success('问题已关闭')
    emit('reload') // 整页重载（主视图 load）
  } catch (e) {
    if (isStaleProblem(e)) { emit('error', ''); toast.info('该问题已恢复或已被关闭，列表已自动刷新'); emit('refresh-problems') }
    else { emit('error', e.message); toast.error(`关闭失败：${e.message}`) }
  }
}

// 事件已被引擎恢复（resolved）/关闭后，确认与关闭接口返回 404——属数据时效竞态而非故障。
function isStaleProblem(e) {
  const msg = String(e?.message || '')
  return msg.includes('already resolved') || msg.includes('not found')
}

// 人工确认（Zabbix acknowledge）：记录认领人与备注，不改变事件状态（与「关闭」不同）。
// 统一弹窗（带备注输入）替代原 window.prompt；单条与批量共用一套交互。
async function ackAlert(a) {
  const rule = problemRule(a)
  const note = await confirm({
    title: '确认告警',
    message: `${rule?.name || '已删除触发器'} · ${deviceName(a.device_id)}\n${metricDisplay(a)}`,
    input: { placeholder: '备注（可空，留空直接确定）' },
    confirmText: '确认认领',
    danger: false,
  })
  if (note === null) return
  try {
    await api.ackAlertEvent(a.id, note.trim())
    toast.success('已确认认领')
    emit('reload')
  } catch (e) {
    if (isStaleProblem(e)) { emit('error', ''); toast.info('该问题已被确认或已恢复，列表已自动刷新'); emit('refresh-problems') }
    else { emit('error', e.message); toast.error(`确认失败：${e.message}`) }
  }
}

// ---- 批量确认：多选未确认问题，一次备注应用到全部（Zabbix mass acknowledge） ----
const selProblems = ref(new Set())

// ---- 问题筛选 / 搜索 / 排序 / 分组（活跃与历史共用同一套控件与逻辑） ----
const problemQuery = ref('')
const problemSev = ref(new Set()) // 选中的级别集合，空 = 不过滤
const problemAck = ref(new Set()) // 'acked' | 'unacked'，空 = 不过滤
const problemGroup = ref('device') // 'device' = 按设备收纳折叠，'flat' = 平铺
const collapsedGroups = ref(new Set())
const sortKey = ref('') // 平铺模式表头排序键（空 = 默认序：严重在前 + 最新在前）
const sortDir = ref(-1)

const SEV_RANK = { critical: 0, high: 1, average: 2, warning: 3, info: 4 }
const SEV_FILTERS = [
  ['critical', '严重'], ['high', '高'], ['average', '一般'], ['warning', '警告'], ['info', '信息'],
]

function toggleSet(setRef, val) {
  const next = new Set(setRef.value)
  if (next.has(val)) next.delete(val)
  else next.add(val)
  setRef.value = next
}

function problemMatches(a) {
  const sev = problemRule(a)?.severity || 'info'
  if (problemSev.value.size && !problemSev.value.has(sev)) return false
  if (problemAck.value.size && !problemAck.value.has(a.ack_by ? 'acked' : 'unacked')) return false
  const q = problemQuery.value.trim().toLowerCase()
  if (q) {
    const rule = problemRule(a)
    const hay = [
      rule?.name, rule?.key, deviceName(a.device_id),
      metricParts(a).inst, metricParts(a).ref, a.series_key,
    ].join(' ').toLowerCase()
    if (!hay.includes(q)) return false
  }
  return true
}

// sortValue：排序取值（数值/字符串统一比较；时间取负毫秒使「降序=最新在前」与级别排序方向一致）
function sortValue(a, key) {
  switch (key) {
    case 'severity': return SEV_RANK[problemRule(a)?.severity] ?? 9
    case 'device': return deviceName(a.device_id)
    case 'trigger': return problemRule(a)?.name || ''
    case 'state': return a.state
    case 'value': return a.value ?? Number.NEGATIVE_INFINITY
    case 'started_at': return -new Date(a.started_at).getTime()
    case 'resolved_at': return a.resolved_at ? -new Date(a.resolved_at).getTime() : Number.POSITIVE_INFINITY
    default: return ''
  }
}

function cmpSort(a, b, key, dir) {
  const va = sortValue(a, key)
  const vb = sortValue(b, key)
  const c = typeof va === 'number' && typeof vb === 'number'
    ? va - vb
    : String(va).localeCompare(String(vb), 'zh')
  return c * dir
}

function defaultSort(list) {
  return list.sort((x, y) => {
    const sx = SEV_RANK[problemRule(x)?.severity] ?? 9
    const sy = SEV_RANK[problemRule(y)?.severity] ?? 9
    if (sx !== sy) return sx - sy
    return new Date(y.started_at).getTime() - new Date(x.started_at).getTime()
  })
}

const filteredActive = computed(() => {
  const list = props.activeAlerts.filter(problemMatches)
  return sortKey.value ? list.sort((x, y) => cmpSort(x, y, sortKey.value, sortDir.value)) : defaultSort(list)
})
const filteredHistory = computed(() => {
  const list = props.historyAlerts.filter(problemMatches)
  return sortKey.value ? list.sort((x, y) => cmpSort(x, y, sortKey.value, sortDir.value)) : defaultSort(list)
})

// buildGroups：按设备收纳——组内行 + 组间按最严重级别/最新时间排序。
function buildGroups(list) {
  const map = new Map()
  for (const a of list) {
    let g = map.get(a.device_id)
    if (!g) {
      g = { id: a.device_id, name: deviceName(a.device_id), items: [], worst: 9, latest: 0 }
      map.set(a.device_id, g)
    }
    g.items.push(a)
    g.worst = Math.min(g.worst, SEV_RANK[problemRule(a)?.severity] ?? 9)
    g.latest = Math.max(g.latest, new Date(a.started_at).getTime())
  }
  return [...map.values()].sort((x, y) =>
    x.worst - y.worst || y.latest - x.latest || x.name.localeCompare(y.name, 'zh'))
}

// activeRows / historyRows：把分组头扁平化进行列表，模板里单行循环即可
// 同时支持「分组收纳」与「平铺」两种形态，避免行模板复制两份。
function flattenRows(list, groups) {
  if (problemGroup.value !== 'device') return list.map((a) => ({ kind: 'item', a }))
  const rows = []
  for (const g of groups) {
    rows.push({ kind: 'group', g })
    if (!collapsedGroups.value.has(g.id)) {
      for (const a of g.items) rows.push({ kind: 'item', a })
    }
  }
  return rows
}
const groupedActive = computed(() => buildGroups(filteredActive.value))
const groupedHistory = computed(() => buildGroups(filteredHistory.value))
const activeRows = computed(() => flattenRows(filteredActive.value, groupedActive.value))
const historyRows = computed(() => flattenRows(filteredHistory.value, groupedHistory.value))

// 历史视图分页（C-4）：仅平铺形态生效（分组收纳本身已压缩行数，折叠可控制体量）；
// 筛选/排序/形态切换时回到第 1 页。
const HISTORY_PAGE_SIZE = 50
const historyPage = ref(1)
const pagedHistoryRows = computed(() =>
  problemGroup.value !== 'flat'
    ? historyRows.value
    : historyRows.value.slice((historyPage.value - 1) * HISTORY_PAGE_SIZE, historyPage.value * HISTORY_PAGE_SIZE))
watch([filteredHistory, problemGroup, sortKey, sortDir], () => { historyPage.value = 1 })

function groupWorstBadge(worst) {
  const sev = Object.keys(SEV_RANK).find((k) => SEV_RANK[k] === worst)
  return sevBadge(sev)
}
function groupWorstLabel(worst) {
  const sev = Object.keys(SEV_RANK).find((k) => SEV_RANK[k] === worst)
  return sev || ''
}
function sortBy(key) {
  if (problemGroup.value !== 'flat') problemGroup.value = 'flat' // 表头排序隐含平铺视角
  if (sortKey.value === key) sortDir.value = -sortDir.value
  else { sortKey.value = key; sortDir.value = -1 }
}
function sortMark(key) {
  if (sortKey.value !== key) return ''
  return sortDir.value === -1 ? ' ↓' : ' ↑'
}
function toggleGroup(id) {
  toggleSet(collapsedGroups, id)
}

// 筛选 chips 必须经 script 函数包装再调 toggleSet：模板内联 handler 会把 ref
// 自动解包成 Set 本体传参，toggleSet 里 setRef.value = next 就赋到了 Set 对象上，
// ref 永不更新（按钮点了没反应）；toggleGroup 走 script 作用域则不受影响。
function toggleSev(sv) { toggleSet(problemSev, sv) }
function toggleAck(v) { toggleSet(problemAck, v) }

function clearProblemFilters() {
  problemQuery.value = ''
  problemSev.value = new Set()
  problemAck.value = new Set()
}

// 当前视图（活跃/历史）的分组列表 + 全部展开/折叠（按设备收纳模式下可用）
const currentGroups = computed(() => (props.problemView === 'active' ? groupedActive : groupedHistory).value)
function expandAllGroups() { collapsedGroups.value = new Set() }
function collapseAllGroups() { collapsedGroups.value = new Set(currentGroups.value.map((g) => g.id)) }

// 可参与批量确认的问题：有管理权限且尚未被认领（基于筛选后的可见列表）。
const ackableProblems = computed(() =>
  auth.hasPerm('alerts:manage') ? filteredActive.value.filter((a) => !a.ack_by) : [],
)
const allProblemsSelected = computed(
  () => ackableProblems.value.length > 0 && ackableProblems.value.every((a) => selProblems.value.has(a.id)),
)

function toggleProblemSel(a, checked) {
  const next = new Set(selProblems.value)
  checked ? next.add(a.id) : next.delete(a.id)
  selProblems.value = next
}

function toggleAllProblems(checked) {
  selProblems.value = checked ? new Set(ackableProblems.value.map((a) => a.id)) : new Set()
}

async function ackSelected() {
  const ids = [...selProblems.value]
  if (ids.length === 0) return
  const note = await confirm({
    title: `批量确认（${ids.length} 个问题）`,
    message: '对所选问题统一记录确认认领（不改变问题状态），备注将应用到全部所选问题。',
    input: { placeholder: '备注（可空，留空直接确定）' },
    confirmText: '批量确认',
    danger: false,
  })
  if (note === null) return
  let ok = 0
  let fail = 0
  let stale = 0
  await Promise.all(ids.map((id) =>
    api.ackAlertEvent(id, note.trim())
      .then(() => { ok++ })
      .catch((e) => { isStaleProblem(e) ? stale++ : fail++ }),
  ))
  if (ok + stale === ids.length) {
    toast.success(stale > 0
      ? `批量确认完成：成功 ${ok} 个；${stale} 个在确认前已恢复，已自动跳过`
      : `批量确认完成：成功 ${ok} 个`)
    if (stale > 0) emit('refresh-problems')
  } else {
    toast.error(`批量确认完成：成功 ${ok} 个，失败 ${fail} 个${stale ? `，${stale} 个已恢复自动跳过` : ''}`)
    if (stale > 0) emit('refresh-problems')
  }
  selProblems.value = new Set()
  emit('reload')
}

// 历史表列数（管理权限多一列「操作」）：分组头 colspan 与空态行共用
const historyColspan = computed(() => (auth.hasPerm('alerts:manage') ? 9 : 8))

// 手动删除一条历史记录（历史管理功能，需 alerts:manage）：确认弹窗防误删，
// 删除后重载列表与计数（主视图 loadHistory 已同步刷新 historyAlertCount）。
async function deleteHistory(a) {
  if (!await confirm({
    title: '删除历史记录',
    message: `${problemRule(a)?.name || '已删除触发器'} · ${deviceName(a.device_id)}\n${metricDisplay(a)}\n删除后不可恢复，确定删除？`,
    confirmText: '删除',
    danger: true,
  })) return
  try {
    await api.deleteHistoryAlert(a.id)
    toast.success('历史记录已删除')
    emit('reload-history')
  } catch (e) {
    toast.error(`删除失败：${e.message}`)
  }
}

// 有触发器的模板（触发器入口卡片：每模板一个跳转链接）
const templatesWithTriggers = computed(() => {
  const counts = new Map()
  for (const r of props.rules) {
    if (!r.template_id) continue
    counts.set(r.template_id, (counts.get(r.template_id) || 0) + 1)
  }
  return [...counts.entries()]
    .map(([id, n]) => {
      const t = props.templates.find((x) => x.id === id)
      return { id, count: n, name: (t && t.name) || '已删除模板' }
    })
    .sort((a, b) => a.name.localeCompare(b.name))
})

// 窗口是否处于静默期（仅展示提示，引擎侧为权威判定）：一次性窗口直接区间判定；
// 循环窗口按重复周期近似判定（repeat_until 已过 = 结束；未过 = 视为静默中，
// 不精确到当日时刻，避免在前端复刻锚点算法）。
function maintActive(m) {
  const now = Date.now()
  if (m.repeat_mode) {
    if (m.repeat_until && new Date(m.repeat_until).getTime() <= now) return false
    return new Date(m.start_at).getTime() <= now
  }
  return new Date(m.start_at).getTime() <= now && new Date(m.end_at).getTime() > now
}
// 循环窗口的重复标签（列表展示）
const maintRepeatLabel = (m) => ({ daily: '每天', weekly: '每周' }[m.repeat_mode] || '')
function maintScopeLabel(m) { return m.scope_type === 'rule' ? '触发器' : '设备' }
</script>

<template>
  <div>
    <!-- 子页签：活跃 / 历史 -->
    <div class="subtabs">
      <button :class="{ on: problemView === 'active' }" @click="emit('update:problem-view', 'active')">活跃问题（{{ activeAlerts.length }}）</button>
      <button :class="{ on: problemView === 'history' }" @click="emit('update:problem-view', 'history')">历史（{{ historyDisplayCount }}{{ historyDisplayCount >= 200 ? '+' : '' }}）</button>
    </div>

    <!-- 问题筛选工具栏：搜索 + 级别/确认筛选 + 分组形态（活跃/历史共用） -->
    <div class="problem-toolbar">
      <input v-model="problemQuery" type="search" placeholder="搜索触发器 / 设备 / 指标…" />
      <span class="filter-chips">
        <button v-for="[sv, label] in SEV_FILTERS" :key="sv" :class="{ on: problemSev.has(sv) }" @click="toggleSev(sv)">{{ label }}</button>
      </span>
      <span class="filter-chips">
        <button :class="{ on: problemAck.has('unacked') }" @click="toggleAck('unacked')">未确认</button>
        <button :class="{ on: problemAck.has('acked') }" @click="toggleAck('acked')">已确认</button>
      </span>
      <span class="filter-chips">
        <button :class="{ on: problemGroup === 'device' }" title="按设备收纳，可折叠" @click="problemGroup = 'device'">按设备</button>
        <button :class="{ on: problemGroup === 'flat' }" title="平铺列表，点击表头排序" @click="problemGroup = 'flat'">平铺</button>
      </span>
      <span v-if="problemGroup === 'device' && currentGroups.length > 1" class="filter-chips">
        <button title="展开所有设备分组" @click="expandAllGroups">全部展开</button>
        <button title="折叠所有设备分组" @click="collapseAllGroups">全部折叠</button>
      </span>
      <button v-if="problemQuery || problemSev.size || problemAck.size" class="mini-link" @click="clearProblemFilters">清除筛选</button>
    </div>

    <!-- 活跃问题（对齐 Zabbix Monitoring→Problems：手动关闭入口 + 批量确认） -->
    <template v-if="problemView === 'active'">
    <div class="panel" v-if="activeAlerts.length > 0">
      <h3 style="display: flex; align-items: center; justify-content: space-between">
        活跃问题（{{ filteredActive.length }}/{{ activeAlerts.length }}）
        <button
          v-if="ackableProblems.length > 0"
          style="padding: 4px 14px"
          :disabled="selProblems.size === 0"
          :title="selProblems.size === 0 ? '先勾选要确认的问题' : `对所选 ${selProblems.size} 个问题统一记录确认`"
          @click="ackSelected"
        >
批量确认{{ selProblems.size ? `（${selProblems.size}）` : '' }}
</button>
      </h3>
      <p class="hint" style="margin: -6px 0 8px">触发器在模板中定义（对齐 Zabbix）；问题达到恢复条件自动关闭，开放手动关闭的触发器可在此人工关闭。勾选未确认问题可批量确认。</p>
      <table class="data">
        <thead>
          <tr>
            <th v-if="ackableProblems.length > 0" style="width: 32px">
              <input type="checkbox" :checked="allProblemsSelected" :title="allProblemsSelected ? '取消全选' : '全选（当前筛选可见的未确认问题）'" @change="toggleAllProblems($event.target.checked)" />
            </th>
            <th class="sortable" @click="sortBy('severity')">级别{{ sortMark('severity') }}</th>
            <th class="sortable" @click="sortBy('trigger')">触发器{{ sortMark('trigger') }}</th>
            <th class="sortable" @click="sortBy('device')">设备{{ sortMark('device') }}</th>
            <th>指标</th>
            <th class="sortable" @click="sortBy('state')">状态{{ sortMark('state') }}</th>
            <th>当前值</th>
            <th class="sortable" @click="sortBy('started_at')">开始时间{{ sortMark('started_at') }}</th>
            <th>确认</th>
            <th style="width: 150px">操作</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="row in activeRows" :key="row.kind === 'group' ? `g${row.g.id}` : `a${row.a.id}`">
            <!-- 分组头：设备名 + 问题数 + 最高级别徽标，点击折叠/展开 -->
            <tr v-if="row.kind === 'group'" class="group-row" @click="toggleGroup(row.g.id)">
              <td :colspan="ackableProblems.length > 0 ? 10 : 9">
                <span :style="{ display: 'inline-block', transform: collapsedGroups.has(row.g.id) ? 'rotate(-90deg)' : 'none', transition: 'transform .15s' }">▸</span>
                {{ row.g.name }}
                <span class="badge" :class="groupWorstBadge(row.g.worst)" style="margin-left: 6px">{{ groupWorstLabel(row.g.worst) }}</span>
                <span class="hint" style="margin-left: 6px">{{ row.g.items.length }} 个问题</span>
              </td>
            </tr>
            <tr v-else>
              <td v-if="ackableProblems.length > 0">
                <input v-if="!row.a.ack_by" type="checkbox" :checked="selProblems.has(row.a.id)" @change="toggleProblemSel(row.a, $event.target.checked)" />
                <span v-else class="hint">—</span>
              </td>
              <td><span class="badge" :class="sevBadge(problemRule(row.a)?.severity)">{{ problemRule(row.a)?.severity || '-' }}</span></td>
              <td>
                <template v-if="problemRule(row.a)">
                  <button class="trig-link" @click="router.push(`/templates/${problemRule(row.a).template_id}/triggers`)">{{ problemRule(row.a).name }}</button>
                </template>
                <span v-else class="hint">已删除规则</span>
              </td>
              <td>{{ deviceName(row.a.device_id) }}</td>
              <!-- 指标两行式：实例标签主行 + 宏引用副行弱化；悬浮 title 保留原始 series_key -->
              <td class="metric-cell" :title="row.a.series_key">
                <div class="metric-main">{{ metricParts(row.a).inst || metricParts(row.a).ref }}</div>
                <div v-if="metricParts(row.a).inst" class="metric-sub">{{ metricParts(row.a).ref }}</div>
              </td>
              <td>
                <span class="badge" :class="stateBadge(row.a.state)">{{ stateText(row.a.state) }}</span>
                <span v-if="silenced(row.a)" class="badge dim" title="该对象处于静默窗口内，通知被抑制（事件照常记录）">已静默</span>
              </td>
              <td class="mono">{{ row.a.value != null ? row.a.value.toFixed(1) : '-' }}</td>
              <td class="mono time-cell">{{ fmtTime(row.a.started_at) }}</td>
              <td>
                <!-- 确认状态对齐 Zabbix Ack 列：绿色已确认（悬浮认领人/时间/备注）、橙色未确认 -->
                <span v-if="row.a.ack_by" class="badge ok"
                  :title="`${row.a.ack_by} 确认于 ${new Date(row.a.ack_at).toLocaleString()}${row.a.ack_note ? '\n备注：' + row.a.ack_note : ''}`">✓ {{ row.a.ack_by }}</span>
                <span v-else class="badge warn" title="该问题尚未被任何人确认认领">未确认</span>
              </td>
              <td>
                <button v-if="auth.hasPerm('alerts:manage')" style="padding: 2px 10px" :disabled="!!row.a.ack_by" :title="row.a.ack_by ? `${row.a.ack_by} 已确认` : '记录认领人与备注，不改变事件状态'" @click="ackAlert(row.a)">确认</button>
                <button v-if="canManualClose(row.a)" class="danger" style="padding: 2px 10px; margin-left: 4px" @click="closeAlert(row.a)">关闭</button>
                <span v-if="!canManualClose(row.a) && !auth.hasPerm('alerts:manage')" class="hint">—</span>
              </td>
            </tr>
          </template>
          <tr v-if="filteredActive.length === 0">
            <td :colspan="ackableProblems.length > 0 ? 10 : 9" class="hint" style="text-align: center">
              当前筛选条件下没有匹配的活跃问题（共 {{ activeAlerts.length }} 条被筛除），可清除筛选或调整条件。
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="panel" v-else>
      <h3>活跃问题</h3>
      <p class="hint" style="margin: 0">当前没有活跃问题。触发器条件满足时问题会出现在这里。</p>
    </div>
    </template>

    <!-- 历史告警（已恢复事件，最近恢复在前；复用活跃表样式，无操作列） -->
    <div class="panel" v-else>
      <h3>历史告警（{{ filteredHistory.length }}/{{ historyAlerts.length }}{{ historyAlerts.length >= 200 ? '+' : '' }}）</h3>
      <p class="hint" style="margin: -6px 0 8px">已恢复的告警事件（最多展示 200 条）。问题恢复后触发条件不再满足时自动归入此处；设备删除或移除模板时其告警记录直接清除，不在此残留。</p>
      <table v-if="historyAlerts.length" class="data">
        <thead>
          <tr>
            <th class="sortable" @click="sortBy('severity')">级别{{ sortMark('severity') }}</th>
            <th class="sortable" @click="sortBy('trigger')">触发器{{ sortMark('trigger') }}</th>
            <th class="sortable" @click="sortBy('device')">设备{{ sortMark('device') }}</th>
            <th>指标</th>
            <th class="sortable" @click="sortBy('value')">当前值{{ sortMark('value') }}</th>
            <th class="sortable" @click="sortBy('started_at')">开始时间{{ sortMark('started_at') }}</th>
            <th class="sortable" @click="sortBy('resolved_at')">恢复时间{{ sortMark('resolved_at') }}</th>
            <th>确认</th>
            <th v-if="auth.hasPerm('alerts:manage')" style="width: 64px">操作</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="row in pagedHistoryRows" :key="row.kind === 'group' ? `hg${row.g.id}` : `ha${row.a.id}`">
            <tr v-if="row.kind === 'group'" class="group-row" @click="toggleGroup(row.g.id)">
              <td :colspan="historyColspan">
                <span :style="{ display: 'inline-block', transform: collapsedGroups.has(row.g.id) ? 'rotate(-90deg)' : 'none', transition: 'transform .15s' }">▸</span>
                {{ row.g.name }}
                <span class="badge" :class="groupWorstBadge(row.g.worst)" style="margin-left: 6px">{{ groupWorstLabel(row.g.worst) }}</span>
                <span class="hint" style="margin-left: 6px">{{ row.g.items.length }} 条</span>
              </td>
            </tr>
            <tr v-else>
              <td><span class="badge" :class="sevBadge(problemRule(row.a)?.severity)">{{ problemRule(row.a)?.severity || '-' }}</span></td>
              <td>
                <template v-if="problemRule(row.a)">
                  <button class="trig-link" @click="router.push(`/templates/${problemRule(row.a).template_id}/triggers`)">{{ problemRule(row.a).name }}</button>
                </template>
                <span v-else class="hint">已删除规则</span>
              </td>
              <td>{{ deviceName(row.a.device_id) }}</td>
              <td class="metric-cell" :title="row.a.series_key">
                <div class="metric-main">{{ metricParts(row.a).inst || metricParts(row.a).ref }}</div>
                <div v-if="metricParts(row.a).inst" class="metric-sub">{{ metricParts(row.a).ref }}</div>
              </td>
              <td class="mono">{{ row.a.value != null ? row.a.value.toFixed(1) : '-' }}</td>
              <td class="mono time-cell">{{ fmtTime(row.a.started_at) }}</td>
              <td class="mono time-cell">{{ fmtTime(row.a.resolved_at) }}</td>
              <td>
                <span v-if="row.a.ack_by" class="badge ok"
                  :title="`${row.a.ack_by} 确认于 ${new Date(row.a.ack_at).toLocaleString()}${row.a.ack_note ? '\n备注：' + row.a.ack_note : ''}`">✓ {{ row.a.ack_by }}</span>
                <span v-else class="hint">—</span>
              </td>
              <td v-if="auth.hasPerm('alerts:manage')">
                <button class="danger" style="padding: 2px 10px" title="删除这条历史记录（不可恢复）" @click="deleteHistory(row.a)">删除</button>
              </td>
            </tr>
          </template>
          <tr v-if="filteredHistory.length === 0">
            <td :colspan="historyColspan" class="hint" style="text-align: center">
              当前筛选条件下没有匹配的历史事件（共 {{ historyAlerts.length }} 条被筛除），可清除筛选或调整条件。
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="hint" style="margin: 0">
        {{ historyLoading ? '加载中…' : '暂无历史告警。问题恢复后事件会归档到这里。' }}
      </p>
      <Pagination v-if="problemGroup === 'flat'" v-model:page="historyPage" :total="filteredHistory.length" :page-size="HISTORY_PAGE_SIZE" />
    </div>

    <!-- 静默窗口（Zabbix maintenance 语义：窗口期内通知被抑制、事件照常记录，恢复后可回溯） -->
    <div class="panel">
      <h3 style="display: flex; align-items: center; justify-content: space-between">
        静默窗口（{{ maintenances.length }}）
        <button v-if="auth.hasPerm('alerts:manage')" style="padding: 4px 14px" @click="emit('create-maint')">新建静默</button>
      </h3>
      <p class="hint" style="margin: -6px 0 8px">静默期内命中对象的通知被抑制（告警事件照常记录），适用于维护窗口、变更停机等场景。</p>
      <table v-if="maintenances.length" class="data">
        <thead>
          <tr><th>对象</th><th>类型</th><th>开始</th><th>结束</th><th>状态</th><th>备注</th><th>创建人</th><th style="width: 80px">操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="m in maintenances" :key="m.id">
            <td>{{ m.scope_name || '未知对象' }}</td>
            <td><span class="badge dim">{{ maintScopeLabel(m) }}</span></td>
            <td class="mono">{{ fmtTime(m.start_at) }}</td>
            <td class="mono">{{ fmtTime(m.end_at) }}</td>
            <td>
              <span class="badge" :class="maintActive(m) ? 'warn' : 'dim'">{{ maintActive(m) ? '静默中' : '已结束' }}</span>
              <span v-if="maintRepeatLabel(m)" class="badge dim" style="margin-left: 4px">{{ maintRepeatLabel(m) }}</span>
            </td>
            <td class="wrap">{{ m.note || '—' }}</td>
            <td>{{ m.created_by }}</td>
            <td>
              <button v-if="auth.hasPerm('alerts:manage')" class="danger" style="padding: 2px 10px" @click="emit('remove-maint', m)">删除</button>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="hint" style="margin: 0">暂无静默窗口。</p>
    </div>

    <!-- 触发器入口（对齐 Zabbix：触发器配置在模板下，这里只留跳转） -->
    <div class="panel">
      <h3>触发器入口</h3>
      <p class="hint" style="margin: -6px 0 8px">触发器全部在模板中定义与编辑（YAML <code>triggers:</code> 段）；告警页不再保留触发器管理选项。</p>
      <div v-if="templatesWithTriggers.length > 0" class="tg-links">
        <button v-for="t in templatesWithTriggers" :key="t.id" class="tg-link" @click="router.push(`/templates/${t.id}/triggers`)">
          <span class="tg-link-name">{{ t.name }}</span>
          <span class="badge dim">{{ t.count }} 触发器</span>
        </button>
      </div>
      <p v-else class="hint" style="margin: 0">还没有模板触发器。请进入 <b>模板 → 触发器</b> 定义，保存后自动生效。</p>
    </div>
  </div>
</template>

<style scoped>
/* 事件源子 Tab（问题页活跃/历史切换，层级低于顶层 tabs） */
.subtabs { display: inline-flex; gap: 4px; margin-bottom: 10px; margin-left: 12px; }
.subtabs button { border-radius: 999px; padding: 3px 14px; font-size: 12px; }
.subtabs button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }

/* 触发器入口卡片（问题页）：每模板一个跳转块 */
.tg-links { display: flex; gap: 8px; flex-wrap: wrap; }
.tg-link {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  padding: 8px 14px;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--bg-input, transparent);
  cursor: pointer;
}
.tg-link:hover { border-color: var(--accent); }
.tg-link-name { font-weight: 600; font-size: 13px; }

/* ---- 问题筛选工具栏 + 表内分组头（活跃/历史共用，Zabbix Problems 视图语义） ---- */
.problem-toolbar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 10px; padding: 8px 12px; background: var(--bg-panel); border: 1px solid var(--border); border-radius: 8px; }
.problem-toolbar input[type='search'] { min-width: 220px; flex: 0 1 280px; }
.filter-chips { display: inline-flex; gap: 4px; }
.filter-chips button { font-size: 12px; padding: 3px 10px; border-radius: 999px; color: var(--text-dim); }
.filter-chips button.on { background: var(--accent); border-color: var(--accent); color: #fff; }
.mini-link { background: none; border: none; color: var(--accent); font-size: 12px; padding: 3px 6px; cursor: pointer; }
.mini-link:hover { text-decoration: underline; }
th.sortable { cursor: pointer; user-select: none; white-space: nowrap; }
th.sortable:hover { color: var(--accent); }
.group-row td { background: var(--bg-muted); font-weight: 600; cursor: pointer; }
.group-row:hover td { color: var(--accent); }

/* 问题表排版（活跃/历史共用，Apple 列表式：链接化触发器 + 指标两行式 + 时间弱化） */
.trig-link {
  height: auto; padding: 0; border: 0; background: none;
  color: var(--accent); font-size: 13px; cursor: pointer;
  display: inline-flex; align-items: center;
}
.trig-link:hover { text-decoration: underline; }
.metric-cell { white-space: normal; min-width: 200px; line-height: 1.4; }
.metric-main { font-size: 13px; color: var(--text); }
.metric-sub {
  font-size: 11px; color: var(--text-dim); margin-top: 2px;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  word-break: break-all;
}
.time-cell { color: var(--text-dim); font-size: 12px; }
</style>
