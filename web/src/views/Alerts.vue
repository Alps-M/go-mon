<script setup>
// 告警管理页：活跃问题 + 触发器/渠道/动作 三 Tab 管理（对齐 Zabbix 菜单）。
// 触发器全部在模板 YAML 中定义（只读概览）；渠道=通知传输；动作=命中后编排。
//
// 本页拆分约定（组件化重构 R-7）：数据加载与列表状态留在主视图；
// 问题 Tab 视图 → components/alerts/ProblemsView.vue；四个对话框（媒介编辑 /
// 动作编辑 / 媒介测试 / 静默窗口）→ components/alerts/ 下同名组件；
// 共用常量与纯函数 → components/alerts/shared.js。子组件通过 props 收数据、
// defineEmits 回传行为事件（reload / refresh-problems / error 等）。
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import StatusToggle from '../components/StatusToggle.vue'
import ProblemsView from '../components/alerts/ProblemsView.vue'
import ChannelFormDialog from '../components/alerts/ChannelFormDialog.vue'
import ActionFormDialog from '../components/alerts/ActionFormDialog.vue'
import ChannelTestDialog from '../components/alerts/ChannelTestDialog.vue'
import MaintFormDialog from '../components/alerts/MaintFormDialog.vue'
import { channelTypeLabel, calcJoin, condTypeLabel, effectiveConditions, effectiveOperations, fmtSeconds, opGlyph, parseSeconds, severityLabel } from '../components/alerts/shared.js'

const tab = ref('actions') // actions | problems | channels（对齐 Zabbix：告警→动作/媒介，问题=Monitoring→Problems）
const actionSource = ref('trigger') // 动作事件源子 Tab（对齐 Zabbix 动作页事件源标签页）：trigger | discovery

// sourceActions 按事件源过滤动作列表
const sourceActions = computed(() => actions.value.filter((a) => (a.event_source || 'trigger') === actionSource.value))

const activeAlerts = ref([])
const rules = ref([])
const channels = ref([])
const actions = ref([])
const maintenances = ref([]) // 静默窗口列表（problems tab 管理 + 问题行「已静默」徽章）
const togglingKey = ref('') // 列表原地启/停切换中的对象 key（防抖）
const error = ref('')
const devices = ref([])
const templates = ref([])

async function load() {
  error.value = ''
  try {
    const [alerts, rulesResp, devs, chs, acts, tpls, maintains, histCount] = await Promise.all([
      api.listActiveAlerts(), api.listAlertRules(), api.listDevices(), // rules：手动关闭权限判定 + 触发器入口卡片
      api.listAlertChannels(), api.listAlertActions(),
      api.listTemplates().catch(() => []), // 模板加载失败不阻塞整页
      api.listMaintenances().catch(() => []), // 静默窗口：加载失败不阻塞整页
      api.historyAlertCount().catch(() => null), // 历史页签计数预取（懒加载历史前先显示真实数量）
    ])
    activeAlerts.value = alerts
    if (histCount?.count != null) historyCount.value = histCount.count
    rules.value = rulesResp
    devices.value = devs
    channels.value = Array.isArray(chs) ? chs : []
    actions.value = Array.isArray(acts) ? acts : []
    templates.value = Array.isArray(tpls) ? tpls : []
    maintenances.value = Array.isArray(maintains) ? maintains : []
  } catch (e) {
    error.value = e.message
  }
}

// 轻量刷新活跃问题（只拉列表与静默窗口，不动整页数据）：
// 问题被引擎恢复后没有实时推送（引擎不接 SSE），列表靠此兜底纠偏。
async function refreshProblems() {
  try {
    const [alerts, maintains] = await Promise.all([
      api.listActiveAlerts(),
      api.listMaintenances().catch(() => maintenances.value),
    ])
    activeAlerts.value = alerts
    maintenances.value = Array.isArray(maintains) ? maintains : maintenances.value
  } catch { /* 静默：轻量刷新失败不打扰用户 */ }
}

// 问题子页签与历史数据由主视图持有（轮询/懒加载依赖），ProblemsView 通过 v-model 回传切换。
const problemView = ref('active') // active | history
const historyAlerts = ref([])
const historyLoaded = ref(false)
const historyLoading = ref(false)
// historyCount：历史事件总数（页面加载时预取，无需先加载 200 条列表才有数字）。
// 懒加载历史后以列表长度覆盖（< 200 时两者一致；达到上限时保留预取的准确总数）。
const historyCount = ref(0)

async function loadHistory() {
  historyLoading.value = true
  try {
    historyAlerts.value = await api.listAlertHistory(200)
    historyLoaded.value = true
    const c = await api.historyAlertCount().catch(() => null)
    if (c?.count != null) historyCount.value = c.count
  } catch (e) {
    error.value = e.message
  } finally {
    historyLoading.value = false
  }
}

watch(problemView, (v) => {
  if (v === 'history' && !historyLoaded.value && !historyLoading.value) loadHistory()
})

// 活跃问题视图轻轮询（30s）：页面停留期间问题被引擎恢复时自动从列表移除，
// 避免确认/关闭早已恢复的问题报 404。仅页面可见且停留在活跃问题视图时轮询。
let pollTimer = null
watch([tab, problemView], () => {
  const active = tab.value === 'problems' && problemView.value === 'active'
  if (active && pollTimer === null) {
    pollTimer = setInterval(() => {
      if (document.visibilityState === 'visible') refreshProblems()
    }, 30000)
  } else if (!active && pollTimer !== null) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}, { immediate: true })
onUnmounted(() => { if (pollTimer !== null) clearInterval(pollTimer) })

// 问题子视图的行内操作（关闭/确认/批量确认/删历史）在 ProblemsView 内完成，
// 这里只接它的数据刷新与页面级错误事件。
function onPageError(msg) { error.value = msg }

// ============== 静默窗口 ==============
const showMaintForm = ref(false) // 新建静默窗口对话框（表单态在 MaintFormDialog 内）

async function onMaintSaved() {
  showMaintForm.value = false
  await load()
}

async function removeMaint(m) {
  if (!await confirm({ title: '删除静默窗口', message: `删除「${m.scope_name}」的静默窗口？删除后该对象的通知立即恢复。`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteMaintenance(m.id)
    toast.success('静默窗口已删除')
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// ============== 渠道 ==============
// 列表原地启/停（统一 StatusToggle 组件，与触发器列表同一交互）：
// 乐观更新，失败回滚 + toast 报错；单个对象切换中禁用对应按钮（togglingKey 防抖）。

async function toggleChannel(c) {
  const key = 'channel:' + c.id
  if (togglingKey.value === key) return
  const prev = c.enabled
  const next = !(prev !== false)
  const label = `媒介「${c.name}」`
  togglingKey.value = key
  c.enabled = next
  try {
    await api.updateAlertChannel(c.id, { ...c, enabled: next })
    toast.success(`已${next ? '启用' : '禁用'}${label}；引用它的动作按此状态生效`)
  } catch (e) {
    c.enabled = prev
    toast.error(`切换失败：${e.message}`)
  } finally {
    togglingKey.value = ''
  }
}

async function removeChannel(ch) {
  if (!await confirm({ title: '删除告警渠道', message: `删除告警渠道 ${ch.name}？引用它的动作将不再经此渠道发送。`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteAlertChannel(ch.id)
    toast.success('渠道已删除')
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// 渠道编辑对话框：表单态在 ChannelFormDialog 内，主视图只持有开关与编辑对象。
const showChannelForm = ref(false)
const editingChannel = ref(null) // null = 新建

function openCreateChannel() {
  editingChannel.value = null
  showChannelForm.value = true
}

function openEditChannel(ch) {
  editingChannel.value = ch
  showChannelForm.value = true
}

async function onChannelSaved() {
  showChannelForm.value = false
  await load()
}

// 渠道测试对话框：channel 传待测对象（null = 关闭），编辑/预览态都在对话框内。
const testChannel = ref(null)

function openTestChannel(ch) {
  testChannel.value = ch
}

// ============== 动作 ==============
function channelName(id) {
  const c = channels.value.find((x) => x.id === id)
  return c ? c.name : '已删除渠道'
}

function channelNames(ids) {
  if (!Array.isArray(ids) || ids.length === 0) return '—'
  return ids.map(channelName).join(', ')
}

// 条件列表摘要（表格展示用）
function condSummary(a) {
  const conds = effectiveConditions(a)
  if (!conds.length) return '全部事件'
  return conds.map((c) => condTypeLabel(c.type) + opGlyph(c.op) + (c.type === 'severity' ? severityLabel(c.value) : c.value)).join(calcJoin(a))
}

// 操作步骤摘要（表格展示用）：立即步骤→渠道+重复间隔；延迟步骤→「N 后 → 渠道」
function opsSummary(a) {
  const ops = effectiveOperations(a)
  if (!ops.length) return '—'
  return ops
    .map((op) => {
      const chs = channelNames(op.channel_ids)
      const delay = parseSeconds(op.delay)
      const iv = op.interval ? `，每 ${op.interval} 重复` : ''
      if (delay > 0) return `${fmtSeconds(delay)} 后 → ${chs}${iv}`
      return `${chs}${iv}`
    })
    .filter(Boolean)
    .join('；') || '—'
}

async function toggleAction(a) {
  const key = 'action:' + a.id
  if (togglingKey.value === key) return
  const prev = a.enabled
  const next = !(prev !== false)
  const src = (a.event_source || 'trigger') === 'discovery' ? '自动发现动作' : '触发器动作'
  const label = `${src}「${a.name}」`
  togglingKey.value = key
  a.enabled = next
  try {
    await api.updateAlertAction(a.id, { ...a, enabled: next })
    toast.success(`已${next ? '启用' : '禁用'}${label}`)
  } catch (e) {
    a.enabled = prev
    toast.error(`切换失败：${e.message}`)
  } finally {
    togglingKey.value = ''
  }
}

async function removeAction(a) {
  if (!await confirm({ title: '删除告警动作', message: `删除告警动作 ${a.name}？`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteAlertAction(a.id)
    toast.success('动作已删除')
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// 动作编辑对话框：表单态在 ActionFormDialog 内，主视图只持有开关与编辑对象。
const showActionForm = ref(false)
const editingAction = ref(null) // null = 新建

function openCreateAction() {
  editingAction.value = null
  showActionForm.value = true
}

function openEditAction(a) {
  editingAction.value = a
  // 编辑动作时同步事件源子 Tab（对齐原 openEditAction 行为：列表跳到对应事件源分组）
  actionSource.value = a.event_source || 'trigger'
  showActionForm.value = true
}

async function onActionSaved() {
  showActionForm.value = false
  await load()
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>告警</h1>
      <button class="primary" @click="openCreateAction()" v-if="tab === 'actions'">新建{{ actionSource === 'discovery' ? '自动发现动作' : '触发器动作' }}</button>
      <button class="primary" @click="openCreateChannel" v-if="tab === 'channels'">新建媒介</button>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>

    <!-- 顶层 Tab 对齐 Zabbix：动作 / 问题 / 媒介（触发器在模板中，不再作为告警页标签） -->
    <div class="tabs">
      <button :class="{ on: tab === 'actions' }" @click="tab = 'actions'">动作（{{ actions.length }}）</button>
      <button :class="{ on: tab === 'problems' }" @click="tab = 'problems'">问题（{{ activeAlerts.length }}）</button>
      <button :class="{ on: tab === 'channels' }" @click="tab = 'channels'">媒介（{{ channels.length }}）</button>
    </div>

    <!-- ============== 动作 Tab（事件源子 Tab：触发器动作 / 自动发现动作） ============== -->
    <template v-if="tab === 'actions'">
      <div class="subtabs">
        <button :class="{ on: actionSource === 'trigger' }" @click="actionSource = 'trigger'">触发器动作</button>
        <button :class="{ on: actionSource === 'discovery' }" @click="actionSource = 'discovery'">自动发现动作</button>
      </div>
      <div class="panel">
        <h3>{{ actionSource === 'discovery' ? '自动发现动作' : '触发器动作' }}（{{ sourceActions.length }}）</h3>
        <table class="data">
          <thead>
            <tr>
              <th>名称</th><th>条件</th><th>操作</th><th>状态</th><th style="width: 130px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="a in sourceActions" :key="a.id">
              <td>{{ a.name }}</td>
              <td class="wrap">{{ condSummary(a) }}</td>
              <td class="wrap">{{ opsSummary(a) }}</td>
              <td><StatusToggle :on="a.enabled !== false" :name="a.name" :disabled="togglingKey === 'action:' + a.id" @toggle="toggleAction(a)" /></td>
              <td>
                <button @click="openEditAction(a)">编辑</button>
                <button class="danger" style="margin-left: 6px" @click="removeAction(a)">删除</button>
              </td>
            </tr>
            <tr v-if="sourceActions.length === 0">
              <td colspan="5" class="hint">
                还没有{{ actionSource === 'discovery' ? '自动发现' : '触发器' }}动作，点击右上角创建{{ actionSource === 'discovery' ? '（发现新设备 / Agent 自注册时触发）' : '' }}。
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <!-- ============== 问题 Tab（子页签：活跃 / 历史，视图在 ProblemsView 子组件） ============== -->
    <ProblemsView
      v-else-if="tab === 'problems'"
      v-model:problem-view="problemView"
      :active-alerts="activeAlerts"
      :history-alerts="historyAlerts"
      :history-loading="historyLoading"
      :history-loaded="historyLoaded"
      :history-count="historyCount"
      :maintenances="maintenances"
      :rules="rules"
      :devices="devices"
      :templates="templates"
      @reload="load"
      @refresh-problems="refreshProblems"
      @reload-history="loadHistory"
      @error="onPageError"
      @create-maint="showMaintForm = true"
      @remove-maint="removeMaint"
    />

    <!-- ============== 媒介 Tab ============== -->
    <template v-else-if="tab === 'channels'">
      <div class="panel">
        <h3>媒介（{{ channels.length }}）</h3>
        <table class="data">
          <thead>
            <tr>
              <th>名称</th><th>类型</th><th>启用</th><th style="width: 220px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="c in channels" :key="c.id">
              <td>{{ c.name }}</td>
              <td><span class="badge dim">{{ channelTypeLabel(c.type) }}</span></td>
              <td><StatusToggle :on="c.enabled !== false" :name="c.name" :disabled="togglingKey === 'channel:' + c.id" @toggle="toggleChannel(c)" /></td>
              <td>
                <button @click="openTestChannel(c)" title="打开测试弹窗：可编辑测试内容与宏模板，发送测试消息并查看过程日志">
                  测试
                </button>
                <button style="margin-left: 6px" @click="openEditChannel(c)">编辑</button>
                <button class="danger" style="margin-left: 6px" @click="removeChannel(c)">删除</button>
              </td>
            </tr>
            <tr v-if="channels.length === 0">
              <td colspan="4" class="hint">还没有媒介，点击右上角创建。</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <!-- ============== 渠道编辑对话框（媒介编辑表单，含场景消息模板） ============== -->
    <ChannelFormDialog :open="showChannelForm" :channel="editingChannel" @close="showChannelForm = false" @saved="onChannelSaved" />

    <!-- ============== 动作编辑对话框（条件 → 操作 → 消息模板） ============== -->
    <ActionFormDialog
      :open="showActionForm"
      :action="editingAction"
      :source="actionSource"
      :channels="channels"
      :devices="devices"
      :templates="templates"
      @close="showActionForm = false"
      @saved="onActionSaved"
    />

    <!-- ============== 渠道测试对话框（Zabbix 媒介测试：实时预览 + 发送日志） ============== -->
    <ChannelTestDialog :channel="testChannel" :devices="devices" @close="testChannel = null" />

    <!-- ============== 新建静默窗口对话框 ============== -->
    <MaintFormDialog :open="showMaintForm" :devices="devices" :rules="rules" @close="showMaintForm = false" @saved="onMaintSaved" />
  </div>
</template>

<style scoped>
/* tab 切换条：与 GlobalVars.vue 一致的按钮组（.tabs / .on 在各页 scoped 内复刻） */
.tabs { display: flex; gap: 4px; align-items: center; margin-bottom: 12px; }
.tabs button { border-radius: 0; }
.tabs button:first-of-type { border-radius: 8px 0 0 8px; }
.tabs button:nth-of-type(2) { border-radius: 0; }
.tabs button:nth-of-type(3) { border-radius: 0 8px 8px 0; }
.tabs button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }

/* 事件源子 Tab（动作页内，层级低于顶层 tabs；问题页同款样式在 ProblemsView 内） */
.subtabs { display: inline-flex; gap: 4px; margin-bottom: 10px; margin-left: 12px; }
.subtabs button { border-radius: 999px; padding: 3px 14px; font-size: 12px; }
.subtabs button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
</style>
