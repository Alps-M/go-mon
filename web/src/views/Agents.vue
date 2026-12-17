<script setup>
// Agent 管理页：远程采集代理的注册、令牌签发、状态与删除。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import StatusToggle from '../components/StatusToggle.vue'
import { toast } from '../toast.js'
import { copyText } from '../utils/clipboard.js'
import { useBatchDelete } from '../composables/useBatchDelete.js'
import { markInvalidFields } from '../composables/useFormErrors.js'
import Pagination from '../components/Pagination.vue'
import Dialog from '../components/Dialog.vue'

const agents = ref([])
// agent 列表分页（C-4 前端分页；桌面表格与移动卡片两个视图共用同一页码，
// 分页控件在两个视图容器内各放一份；批量全选仍按全集语义）
const AGENTS_PAGE_SIZE = 50
const listPage = ref(1)
const pagedAgents = computed(() =>
  agents.value.slice((listPage.value - 1) * AGENTS_PAGE_SIZE, listPage.value * AGENTS_PAGE_SIZE))
watch(agents, () => { listPage.value = 1 })
const error = ref('')
const retention = ref(null) // /api/retention：全局保留策略（生命周期说明用）
const formError = ref('')
const showCreate = ref(false)
const form = ref({ name: '', region: '' })
const issuedToken = ref('') // 一次性令牌（创建后展示）
const issuedName = ref('')
const rotateTarget = ref(null)
const rotatedToken = ref('')
// 编辑表单（agent 页管理配置：区域说明 / 主机自监控开关 / 采集间隔）。
const editTarget = ref(null) // 当前编辑的 agent（行对象）
const editForm = ref({ region: '', host_monitor: true, host_interval_sec: 0 })
const editError = ref('')
const editSaving = ref(false)
let refreshTimer = null // 30s 轮询 agent 列表（心跳/统计周期一致）

// agent 互联端口由 /api/health 下发（hub 双端口：web 8090 / agent 8091），
// 主机名沿用浏览器地址、协议跟随页面（https 环境自动生成 wss/https 链接）。
const agentPort = ref('')
const agentBase = computed(() => `${location.protocol}//${location.hostname}:${agentPort.value || '8091'}`)
const agentDownloadURL = computed(() => `${agentBase.value}/download/agent`)

async function load() {
  try {
    agents.value = await api.listAgents()
  } catch (e) {
    error.value = e.message
  }
}

// rawDaysText：所辖指标 raw 有效保存期（单值或 min~max）。
function rawDaysText(a) {
  if (a.raw_min_days == null) return ''
  return a.raw_min_days === a.raw_max_days ? `${a.raw_max_days} 天` : `${a.raw_min_days}~${a.raw_max_days} 天`
}

const rawDaysTip = computed(() =>
  `所辖指标 raw 原始数据的有效保存期（模板 history_days / 全局默认 ${retention.value?.raw_days ?? 90} 天，显式配置即生效无硬上限），到期由保留策略后台任务删除`)

// lifecycleHint：页面底部的全局数据生命周期说明。
const lifecycleHint = computed(() => {
  if (!retention.value) return ''
  const r = retention.value
  return `数据生命周期：raw 原始数据保留 ${r.raw_days} 天（压缩起始 ${r.compression_days} 天）；5 分钟聚合 ${r.five_min_days} 天、1 小时聚合 ${r.one_hour_days} 天。到期由 TimescaleDB 保留策略后台任务自动清理，超期数据不可恢复。`
})

function openCreate() {
  formError.value = ''
  form.value = { name: '', region: '' }
  issuedToken.value = ''
  showCreate.value = true
}

async function create() {
  formError.value = ''
  // 本地校验（与全站表单统一）：名称必填，红框定位 + 吸底汇总条
  if (!(form.value.name || '').trim()) {
    markInvalidFields([{ selector: '#ag-name', msg: '请填写 Agent 名称' }])
    formError.value = '共 1 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存'
    return
  }
  try {
    const resp = await api.createAgent(form.value.name, form.value.region)
    issuedToken.value = resp.token
    issuedName.value = form.value.name
    await load()
  } catch (e) {
    formError.value = e.message
  }
}

async function rotate(agent) {
  if (!await confirm({ title: '轮换接入令牌', message: `轮换 ${agent.name} 的接入令牌？当前令牌将立即失效。`, confirmText: '轮换', danger: true })) return
  try {
    const resp = await api.rotateAgentToken(agent.id)
    rotateTarget.value = agent
    rotatedToken.value = resp.token
  } catch (e) {
    error.value = e.message
  }
}

// ---- 自升级（F-7）：hub 版本与 agent 上报版本比对，不一致时可一键升级 ----
// agent 收到指令后从 hub 下载同批构建的二进制（与 hub 版本一致）、原子替换自身
// 并退出重启（由 systemd 等进程管理器拉起），期间该 agent 采集短暂中断。
const hubVersion = ref('')
const upgradingId = ref(0) // 升级指令等待中的 agent id：按钮 loading + 防重复下发

// needsUpgrade：仅远程 agent 且两端版本都有值且不一致时显示（内置 agent 与
// hub 同进程天然同版本；旧 agent 未上报 version 时走手动重新部署）。
function needsUpgrade(a) {
  return a.kind !== 'builtin' && !!hubVersion.value && !!a.version && a.version !== hubVersion.value
}

// 批量升级（F-8）：较多 agent 时逐个手点效率低。候选 = 在线 + 已声明升级能力 +
// 版本落后；后端并行下发、单个失败不影响其他，一次等待（≈最慢 agent）拿到汇总。
const upgradable = computed(() => agents.value.filter(needsUpgrade))
const upgradingAll = ref(false)

async function upgradeAll() {
  if (upgradable.value.length === 0) return
  const names = upgradable.value.map((a) => a.name).join('、')
  if (!await confirm({
    title: '批量升级 Agent',
    message: `向 ${upgradable.value.length} 个 agent（${names}）并行下发升级指令？各 agent 独立下载替换并重启，单个失败不影响其他；批量等待上限约 65 秒。`,
    confirmText: '全部升级',
  })) return
  upgradingAll.value = true
  toast.info(`已向 ${upgradable.value.length} 个 agent 并行下发升级指令，等待全部回报（最长约 65 秒）…`, 6000)
  try {
    const resp = await api.upgradeAllAgents(upgradable.value.map((a) => a.id))
    const okN = resp.upgraded?.length || 0
    const failN = resp.failed?.length || 0
    if (okN > 0) {
      toast.success(`批量升级完成：${okN}/${resp.total} 个成功，正在重启，稍候自动刷新版本`, 6000)
      setTimeout(() => { load() }, 5000)
    }
    if (failN > 0) {
      const detail = resp.failed.slice(0, 2).map((f) => `${f.name}：${f.error}`).join('；')
      toast.error(`批量升级 ${failN} 个失败（旧版继续运行）：${detail}${failN > 2 ? ' 等' : ''}`, 8000)
      error.value = resp.failed.map((f) => `${f.name}：${f.error}`).join('；')
    }
    if (okN === 0 && failN === 0) toast.info('没有需要升级的 agent（可能已被其他操作升级）')
  } catch (e) {
    toast.error(`批量升级失败：${e.message}`, 6000)
  } finally {
    upgradingAll.value = false
    load()
  }
}

async function upgrade(a) {
  if (!await confirm({
    title: '升级 Agent',
    message: `向 ${a.name} 下发升级指令？agent 将从 hub 下载 ${hubVersion.value} 二进制并原子替换，随后自动重启（由进程管理器拉起），期间该 agent 采集短暂中断。`,
    confirmText: '升级',
  })) return
  // 升级 API 同步等待 agent 回报（最长 60s）：下发即提示，按钮进入 loading 态，
  // 完成/失败再给确定结果，避免等待期无反馈。
  upgradingId.value = a.id
  toast.info(`${a.name} 升级指令已下发，正在下载并替换二进制（最长等待 60 秒）…`, 6000)
  try {
    const resp = await api.upgradeAgent(a.id)
    if (resp.ok) {
      toast.success(`${a.name} 二进制已替换（${resp.version || '新版'}），agent 正在重启，稍候自动刷新版本`, 6000)
      // agent 重连约需几秒（退出 + RestartSec），5s 后主动刷新一次让版本即时可见
      setTimeout(() => { load() }, 5000)
    } else {
      toast.error(`${a.name} 升级失败：${resp.error || '未知原因'}（旧版继续运行，采集未中断）`, 6000)
    }
  } catch (e) {
    toast.error(`${a.name} 升级指令失败：${e.message}`, 6000)
  } finally {
    upgradingId.value = 0
    load()
  }
}

// ---- 编辑表单：区域说明（仅远程 agent 生效）+ 主机自监控开关 + 采集间隔 ----
function openEdit(agent) {
  editTarget.value = agent
  editForm.value = {
    region: agent.region || '',
    host_monitor: agent.host_monitor !== false, // 后端默认 true
    host_interval_sec: agent.host_interval_sec || 0,
  }
  editError.value = ''
}

async function saveEdit() {
  const t = editTarget.value
  if (!t) return
  const iv = Number(editForm.value.host_interval_sec)
  if (!Number.isInteger(iv) || iv < 0 || iv > 86400) {
    editError.value = '采集间隔应为 0~86400 的整数（0 = 沿用全局默认 15 秒）'
    return
  }
  editSaving.value = true
  try {
    await api.updateAgent(t.id, {
      region: editForm.value.region,
      host_monitor: !!editForm.value.host_monitor,
      host_interval_sec: iv,
    })
    const name = t.name
    editTarget.value = null
    await load()
    toast(`${name} 配置已保存，在线 agent 将即时生效`)
  } catch (e) {
    editError.value = e.message
  } finally {
    editSaving.value = false
  }
}

// hostBadge 主机自监控徽标：开启 = 绿标（agent 在线时呼吸点），采集间隔直接并入
// 徽标文字（0 = 沿用全局默认 15s，显示「默认」）；关闭 = 红标。不再在徽标下方
// 单独显示采集频率行——开关状态靠颜色区分，徽标中间只留间隔一个信息。
function hostBadge(agent) {
  if (!agent.host_monitor) return { cls: 'err', text: '关闭', tip: '主机自监控已关闭，不采集本机指标' }
  const custom = agent.host_interval_sec > 0
  return {
    cls: agent.status === 'online' ? 'ok pulse' : 'ok',
    text: custom ? `${agent.host_interval_sec}s` : '默认',
    tip: custom ? `主机自监控开启 · 采集间隔 ${agent.host_interval_sec} 秒` : '主机自监控开启 · 采集间隔沿用全局默认（15 秒）',
  }
}

// statusBadge 状态徽标与主机徽标同构：颜色表达在线/离线（在线呼吸点），徽标中间
// 显示最近心跳相对时间——在线时心跳老化（采集停滞）一眼可见，离线显示状态字样；
// 绝对时间与中断时长放 title 悬浮，不再在徽标下方单独显示时间行。
function statusBadge(agent) {
  if (agent.status === 'online') {
    return { cls: 'ok pulse', text: fmtRelTime(agent.last_heartbeat), tip: `在线 · 最近心跳 ${fmtTime(agent.last_heartbeat)}` }
  }
  return { cls: 'err', text: '离线', tip: `离线 · 最后心跳 ${agent.last_heartbeat ? fmtTime(agent.last_heartbeat) + '（' + fmtRelTime(agent.last_heartbeat) + '）' : '无记录'}` }
}

async function remove(agent) {
  if (!await confirm({ title: '删除 Agent', message: `删除 agent ${agent.name}？请先确保没有设备分配给它。`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteAgent(agent.id)
    await load()
  } catch (e) {
    error.value = e.message
  }
}

function copyToken() {
  copyText(issuedToken.value)
}

// 批量管理（Zabbix 风格）：全选/单选 + 批量删除，内置 agent（kind=builtin）复选框禁用
const {
  selected, selectedCount, allChecked, someChecked,
  toggleAll, toggleSelect, clearSelection, batchRemove,
} = useBatchDelete({
  items: agents,
  keyOf: (a) => a.id,
  labelOf: (a) => `Agent「${a.name}」`,
  isProtected: (a) => a.kind === 'builtin',
  removeOne: (a) => api.deleteAgent(a.id),
  reload: load,
  confirmTitle: '批量删除 Agent',
  note: '请先确保没有设备分配给它们。',
})

// installCmdFor 生成可直接复制执行的完整部署命令（下载与 WS 均走 agent 互联端口）。
// 使用 Web 注册时签发的一次性 WebSocket 令牌（非注册令牌）。
function installCmdFor(name, token) {
  const hubWS = `${agentBase.value.replace(/^http/, 'ws')}/api/agent/ws`
  return [
    `curl -fsSL ${agentDownloadURL.value} -o go-mon-agent`,
    `chmod +x go-mon-agent`,
    `./go-mon-agent -hub ${hubWS} -token ${token}`,
  ].join(' && ')
}

function rotateShow(token) {
  rotatedToken.value = token
}

function fmtTime(t) {
  return t ? new Date(t).toLocaleString() : '—'
}

// fmtRelTime 心跳相对时间（列表内省宽度），完整时间放 title 悬浮。
function fmtRelTime(t) {
  if (!t) return '—'
  const d = new Date(t)
  const min = Math.floor((Date.now() - d.getTime()) / 60000)
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  if (min < 60 * 24) return `${Math.floor(min / 60)} 小时前`
  return `${Math.floor(min / 60 / 24)} 天前`
}

// 格式化 agent 统计数据
function fmtNum(n) {
  if (n == null) return '—'
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`
  if (n >= 1e3) return `${(n / 1e3).toFixed(1)}K`
  return String(n)
}

function fmtSize(kb) {
  if (!kb) return '—'
  if (kb >= 1048576) return `${(kb / 1048576).toFixed(1)} GB`
  if (kb >= 1024) return `${(kb / 1024).toFixed(1)} MB`
  return `${kb.toFixed(0)} KB`
}

function fmtEarliest(ts) {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  const agoMin = Math.floor((Date.now() - d.getTime()) / 60000)
  if (agoMin < 60) return `${agoMin} 分钟前`
  if (agoMin < 1440) return `${Math.floor(agoMin / 60)} 小时前`
  return `${Math.floor(agoMin / 1440)} 天前`
}

function fmtMB(mb) {
  if (!mb) return '—'
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GB`
  return `${mb.toFixed(1)} MB`
}

function fmtUptime(sec) {
  if (!sec) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}天${h}小时`
  if (h > 0) return `${h}小时${m}分`
  return `${m}分`
}

function fmtLastCollect(ts) {
  if (!ts) return '—'
  const ago = Math.floor(Date.now() / 1000) - ts
  if (ago < 60) return `${ago}秒前`
  if (ago < 3600) return `${Math.floor(ago / 60)}分钟前`
  return `${Math.floor(ago / 3600)}小时前`
}

function statsAt(t) {
  if (!t) return '—'
  return new Date(t).toLocaleTimeString()
}

onMounted(() => {
  load()
  api.retention().then((r) => { retention.value = r }).catch(() => {})
  // agent 互联端口（/api/health 下发）用于一键部署命令
  api.health().then((h) => { agentPort.value = h.agent_ws_port || '' }).catch(() => {})
  // hub 版本（需登录端点）：与 agent 上报版本比对出「可升级」标记
  api.version().then((v) => { hubVersion.value = v.version || '' }).catch(() => {})
  // 心跳/统计每 30 秒随 agent 上报，列表同步轮询保持状态与相对时间新鲜
  refreshTimer = setInterval(load, 30000)
})
onBeforeUnmount(() => clearInterval(refreshTimer))
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>采集 Agent</h1>
      <div class="actions">
        <!-- 批量升级（F-8）：存在版本落后的远程 agent 时显示，与「注册 Agent」成组右置 -->
        <button v-if="upgradable.length > 0" :disabled="upgradingAll" @click="upgradeAll">{{ upgradingAll ? '批量升级中…' : `全部升级（${upgradable.length}）` }}</button>
        <button class="primary" @click="openCreate">注册 Agent</button>
      </div>
    </div>
    <p class="hint" style="margin-top: -8px; margin-bottom: 14px">
      Agent 部署在能 SNMP 可达目标设备的网络区域（跳板/管理节点），出站连接 hub、就地采集并回传。
      注册后在目标节点运行：
      <span class="mono">go-mon-agent -hub ws://hub:8091/api/agent/ws -token &lt;令牌&gt;</span>
    </p>
    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="panel">
      <div class="agent-table-wrap">
      <div v-if="selectedCount > 0" class="batch-bar">
        <span>已选 <b>{{ selectedCount }}</b> 项</span>
        <span class="spacer" />
        <button class="danger" @click="batchRemove">批量删除</button>
        <button @click="clearSelection">取消选择</button>
      </div>
      <table class="data agent-table">
        <thead>
          <tr>
            <th class="col-check">
              <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" title="全选/取消全选" @change="toggleAll" />
            </th>
            <th>名称</th>
            <th>类型</th>
            <th title="主机自监控：采集 agent 所在机器的系统指标（编辑表单开关）">主机</th>
            <th>区域</th>
            <th>状态</th>
            <th>设备数</th>
            <th>指标数</th>
            <th title="所辖指标 raw 原始数据的有效保存期（模板 history_days / 全局默认，显式配置即生效）">raw 保存</th>
            <th>采集速率</th>
            <th>累计采集</th>
            <th>内存</th>
            <th>队列</th>
            <th>缓冲大小</th>
            <th>缓冲最早</th>
            <th>运行时长</th>
            <th>最近采集</th>
            <th style="width: 120px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="a in pagedAgents" :key="a.id">
            <td class="col-check">
              <input type="checkbox" :disabled="a.kind === 'builtin'" :title="a.kind === 'builtin' ? '内置 Agent 不可删除' : ''" :checked="selected.has(a.id)" @change="toggleSelect(a)" />
            </td>
            <td class="mono">
              {{ a.name }}
              <span v-if="a.version" class="hint block" :class="{ 'ver-stale': needsUpgrade(a) }" :title="needsUpgrade(a) ? `与 hub 版本 ${hubVersion} 不一致，可一键升级` : ''">
                {{ a.version }}{{ needsUpgrade(a) ? '（可升级）' : '' }}
              </span>
            </td>
            <td><span class="badge" :class="a.kind === 'builtin' ? 'dim' : 'ok'">{{ a.kind === 'builtin' ? '内置' : '远程' }}</span></td>
            <td>
              <span class="badge" :class="hostBadge(a).cls" :title="hostBadge(a).tip">{{ hostBadge(a).text }}</span>
            </td>
            <td>{{ a.region || '—' }}</td>
            <td>
              <span class="badge" :class="statusBadge(a).cls" :title="statusBadge(a).tip">{{ statusBadge(a).text }}</span>
            </td>
            <td>{{ a.device_count }}</td>
            <td>{{ a.series_count || '—' }}</td>
            <td class="mono" :title="rawDaysTip">
              <template v-if="a.raw_min_days != null">{{ rawDaysText(a) }}</template>
              <span v-else class="hint">—</span>
            </td>
            <td>
              <span v-if="a.values_per_sec > 0" class="mono">{{ a.values_per_sec.toFixed(1) }}/s</span>
              <span v-else class="hint">—</span>
            </td>
            <td class="mono">{{ fmtNum(a.items_collected) }}</td>
            <td class="mono">{{ fmtMB(a.mem_alloc_mb) }}</td>
            <td>
              <span v-if="a.queue_size > 0" class="badge warn">{{ a.queue_size }}</span>
              <span v-else class="hint">0</span>
            </td>
            <td class="mono">{{ a.spool_size_kb > 0 ? fmtSize(a.spool_size_kb) : '—' }}</td>
            <td class="mono">{{ a.spool_earliest_at ? fmtEarliest(a.spool_earliest_at) : '—' }}</td>
            <td>{{ fmtUptime(a.uptime_sec) }}</td>
            <td class="mono">{{ fmtLastCollect(a.last_collect_at) }}</td>
            <td>
              <button @click="openEdit(a)">编辑</button>
              <button v-if="needsUpgrade(a)" :disabled="upgradingId === a.id" style="margin-left: 4px" @click="upgrade(a)">{{ upgradingId === a.id ? '升级中…' : '升级' }}</button>
              <button v-if="a.kind !== 'builtin'" style="margin-left: 4px" @click="rotate(a)">轮换</button>
              <button v-if="a.kind !== 'builtin'" class="danger" style="margin-left: 4px" @click="remove(a)">删除</button>
            </td>
          </tr>
        </tbody>
      </table>
      <Pagination v-model:page="listPage" :total="agents.length" :page-size="AGENTS_PAGE_SIZE" />
      </div>

      <!-- 移动端卡片视图 -->
      <div class="agent-cards">
        <div v-for="a in pagedAgents" :key="a.id" class="agent-card">
          <div class="agent-card-head">
            <span class="agent-card-name">{{ a.name }}</span>
            <span class="badge" :class="a.status === 'online' ? 'ok pulse' : 'err'">{{ a.status === 'online' ? '在线' : '离线' }}</span>
          </div>
          <div class="agent-card-stats">
            <span class="label">类型</span><span class="value">{{ a.kind === 'builtin' ? '内置' : '远程' }}</span>
            <span class="label">主机监控</span><span class="value">{{ a.host_monitor ? `开启${a.host_interval_sec > 0 ? ' · ' + a.host_interval_sec + 's' : ''}` : '关闭' }}</span>
            <span class="label">设备数</span><span class="value">{{ a.device_count }}</span>
            <span class="label">指标数</span><span class="value">{{ a.series_count || '—' }}</span>
            <span class="label">raw 保存</span><span class="value">{{ a.raw_min_days != null ? rawDaysText(a) : '—' }}</span>
            <span class="label">采集速率</span><span class="value">{{ a.values_per_sec > 0 ? a.values_per_sec.toFixed(1) + '/s' : '—' }}</span>
            <span class="label">累计</span><span class="value">{{ fmtNum(a.items_collected) }}</span>
            <span class="label">内存</span><span class="value">{{ fmtMB(a.mem_alloc_mb) }}</span>
            <span class="label">队列</span><span class="value">{{ a.queue_size }}</span>
            <span class="label">缓冲</span><span class="value">{{ a.spool_size_kb > 0 ? fmtSize(a.spool_size_kb) : '—' }}</span>
            <span class="label">运行</span><span class="value">{{ fmtUptime(a.uptime_sec) }}</span>
          </div>
          <div class="agent-card-actions">
            <button @click="openEdit(a)">编辑</button>
            <button v-if="needsUpgrade(a)" :disabled="upgradingId === a.id" @click="upgrade(a)">{{ upgradingId === a.id ? '升级中…' : '升级' }}</button>
            <button v-if="a.kind !== 'builtin'" @click="rotate(a)">轮换令牌</button>
            <button v-if="a.kind !== 'builtin'" class="danger" @click="remove(a)">删除</button>
          </div>
        </div>
        <Pagination v-model:page="listPage" :total="agents.length" :page-size="AGENTS_PAGE_SIZE" />
      </div>

      <p class="hint" style="margin-top: 10px">
        统计数据每 30 秒随心跳上报。采集速率 = 最近周期内每秒采集值数；队列 = 断链缓冲积压消息数（0=正常）。
      </p>
      <p v-if="lifecycleHint" class="hint" style="margin-top: 4px">{{ lifecycleHint }}</p>
    </div>

    <Dialog :open="!!editTarget" persistent :title="'编辑 Agent：' + editTarget?.name" @close="editTarget = null">
      <p class="hint">
        <template v-if="editTarget?.kind === 'builtin'">内置 Agent 指 hub 自身所在主机；开关控制本机系统指标采集（进程内直采）。</template>
        <template v-else>远程 Agent 采集其所在机器的系统指标（CPU/内存/磁盘/网络/温度）；关闭即时下发停止指令，host 设备置为未知。</template>
        区域说明仅远程 Agent 可改。
      </p>
      <template v-if="editTarget?.kind !== 'builtin'">
        <label class="field"><span>区域说明（可选）</span><input id="ag-region" v-model="editForm.region" placeholder="办公区B / 机房2" /></label>
      </template>
      <div class="field">
        <span>主机自监控</span>
        <div class="form-row" style="align-items: center; margin-top: 4px">
          <StatusToggle
            :on="!!editForm.host_monitor"
            :name="editTarget?.name + ' 主机自监控'"
            :disabled="editSaving"
            @toggle="editForm.host_monitor = !editForm.host_monitor"
          />
          <span class="hint">关闭后不再采集本机指标</span>
        </div>
      </div>
      <div class="form-row">
        <label class="field" style="width: 180px; flex: none">
          <span>采集间隔（秒）</span>
          <input id="ag-interval" type="number" min="0" max="86400" v-model.number="editForm.host_interval_sec" class="mono" />
        </label>
        <span class="hint" style="align-self: end; margin-bottom: 10px">0 = 沿用全局默认（15 秒）；改动经控制消息即时生效，无需重启 agent</span>
      </div>
      <template #actions>
        <!-- 汇总条在吸底操作栏内（换行占整行），保存失败时滚动全程可见 -->
        <p v-if="editError" class="error-banner">{{ editError }}</p>
        <button type="button" @click="editTarget = null">取消</button>
        <button class="primary" style="margin-left: 8px" :disabled="editSaving" @click="saveEdit">{{ editSaving ? '保存中…' : '保存' }}</button>
      </template>
    </Dialog>

    <Dialog :open="!!rotatedToken" title="令牌已轮换" @close="rotatedToken = ''">
      <p>以下新令牌<b>仅显示一次</b>，旧令牌已失效。目标节点需以新令牌重启 agent：</p>
      <div class="token-box mono">{{ rotatedToken }}</div>
      <template #actions>
        <button @click="copyText(rotatedToken)">复制</button>
        <button class="primary" style="margin-left: 8px" @click="rotatedToken = ''">完成</button>
      </template>
    </Dialog>

    <Dialog :open="showCreate" title="注册 Agent" persistent @close="showCreate = false">
      <template v-if="!issuedToken">
        <label class="field"><span>名称（如 zone-b-agent）</span><input id="ag-name" v-model="form.name" required /></label>
        <label class="field"><span>区域说明（可选）</span><input v-model="form.region" placeholder="办公区B / 机房2" /></label>
      </template>
      <template v-else>
        <p>注册成功！在目标节点执行以下命令即可完成部署：</p>
        <div class="token-box mono install-cmd">{{ installCmdFor(issuedName, issuedToken) }}</div>
        <p class="hint">命令包含一次性接入令牌，<b>仅显示一次</b>。agent 启动后自动连接 hub 并出现在设备列表中。</p>
      </template>
      <template #actions>
        <template v-if="!issuedToken">
          <!-- 汇总条在吸底操作栏内（换行占整行），保存失败时滚动全程可见 -->
          <p v-if="formError" class="error-banner">{{ formError }}</p>
          <button type="button" @click="showCreate = false">取消</button>
          <button class="primary" style="margin-left: 8px" @click="create">注册</button>
        </template>
        <template v-else>
          <button @click="copyText(installCmdFor(issuedName, issuedToken))">复制部署命令</button>
          <button style="margin-left: 8px" @click="copyText(issuedToken)">仅复制令牌</button>
          <button class="primary" style="margin-left: 8px" @click="showCreate = false">完成</button>
        </template>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
.install-cmd { white-space: pre-wrap; word-break: break-all; font-size: 12px; }
.token-box {
  background: var(--bg-input);
  border: 1px solid var(--accent);
  border-radius: 8px;
  padding: 10px 12px;
  word-break: break-all;
  margin: 10px 0;
}

/* agent 表格中单元格内附带的次行信息 */
.block { display: block; margin-top: 2px; font-size: 11px; }
/* 版本落后 hub 时的提示色（自升级 F-7）：warn 色暗示可操作 */
.ver-stale { color: var(--warn); }

/* 在线状态呼吸点（badge::before 为内置圆点），减弱动态效果时禁用 */
.badge.pulse::before { animation: statusPulse 2.4s ease-in-out infinite; }
@keyframes statusPulse {
  0%, 100% { box-shadow: 0 0 0 0 transparent; }
  50% { box-shadow: 0 0 0 3px var(--ok-soft); }
}
@media (prefers-reduced-motion: reduce) {
  .badge.pulse::before { animation: none; }
}

/* 统计表格：列多时允许横向滚动 */
.agent-table { min-width: 1000px; }

/* 移动端：agent 表格切换为卡片布局 */
.agent-cards { display: none; }

@media (max-width: 768px) {
  .agent-table-wrap { display: none; }
  .agent-cards { display: grid; grid-template-columns: 1fr; gap: 10px; }
  .agent-card {
    background: var(--bg-panel);
    border-radius: var(--radius); box-shadow: var(--shadow);
    padding: 12px 14px;
  }
  .agent-card-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 8px; }
  .agent-card-name { font-weight: 600; font-size: 14px; }
  .agent-card-stats { display: grid; grid-template-columns: 1fr 1fr; gap: 6px 12px; font-size: 12px; }
  .agent-card-stats .label { color: var(--text-dim); }
  .agent-card-stats .value { text-align: right; font-variant-numeric: tabular-nums; }
  .agent-card-actions { display: flex; gap: 8px; margin-top: 10px; }
}
</style>
