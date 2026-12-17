<script setup>
// 日志管理页：操作日志 / Agent 事件 / 通知日志三 tab 查看。
// 过滤能力对齐同类监控平台（Grafana/Zabbix 日志页惯例）：
// 时间范围 + 类型过滤 + 关键字搜索 + 条数上限 + 自动刷新 + 结果计数。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'

const activeTab = ref('operation')
const logs = ref([])
const error = ref('')
const loading = ref(false)
const search = ref('')
const filterAction = ref('')   // 操作类型 / Agent 事件
const filterSource = ref('')   // 通知日志：来源 alert|report
const filterOk = ref('')       // 通知日志：发送结果 ok|fail
const viewLog = ref(null)      // 通知日志点开查看的发送内容（标题/正文）
const rangeSec = ref('')       // 时间范围（秒），空 = 全部
const limit = ref(200)
const autoMs = ref(0)          // 自动刷新间隔（毫秒），0 = 关闭

const RANGES = [
  { value: '', label: '全部时间' },
  { value: '3600', label: '近 1 小时' },
  { value: '86400', label: '近 24 小时' },
  { value: '604800', label: '近 7 天' },
  { value: '2592000', label: '近 30 天' },
]
const LIMITS = [100, 200, 500, 1000].map((n) => ({ value: String(n), label: `${n} 条` }))
const AUTO_OPTIONS = [
  { value: '0', label: '自动刷新：关' },
  { value: '15000', label: '每 15 秒' },
  { value: '30000', label: '每 30 秒' },
  { value: '60000', label: '每 60 秒' },
]

const operationActions = ['', 'login', 'create', 'update', 'delete', 'test']
const agentEvents = ['', 'connect', 'disconnect', 'plan_sent', 'plan_applied', 'heartbeat_timeout', 'collect_status']

// 当前 tab 的类型过滤选项（operation → 操作类型，agent → 事件）
const actionOptions = computed(() => {
  const all = activeTab.value === 'agent' ? agentEvents : operationActions
  const ph = activeTab.value === 'agent' ? '全部事件' : '全部操作'
  return [{ value: '', label: ph }, ...all.filter(Boolean).map((a) => ({ value: a, label: a }))]
})

// 是否有过滤条件（空态文案区分「无日志」与「无匹配」）
const hasFilter = computed(() => !!(search.value || filterAction.value || filterSource.value || filterOk.value || rangeSec.value))

// since 统一换算为 unix 秒
function sinceParam() {
  return rangeSec.value ? String(Math.floor(Date.now() / 1000) - Number(rangeSec.value)) : ''
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    if (activeTab.value === 'notification') {
      const params = new URLSearchParams({ limit: String(limit.value) })
      if (filterSource.value) params.set('source', filterSource.value)
      if (filterOk.value) params.set('ok', filterOk.value === 'ok' ? 'true' : 'false')
      if (rangeSec.value) params.set('since', sinceParam())
      logs.value = await api.listNotificationLogs(params)
    } else {
      const params = new URLSearchParams({
        type: activeTab.value,
        search: search.value,
        limit: String(limit.value),
      })
      if (filterAction.value) params.set('action', filterAction.value)
      if (rangeSec.value) params.set('since', sinceParam())
      logs.value = await api.queryLogs(params)
    }
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

// tab 切换重置类型过滤：两 tab 过滤语义不同（login 不是合法事件），残留会导致错误过滤出空结果
watch(activeTab, () => { filterAction.value = '' })
watch([activeTab, filterAction, filterSource, filterOk, rangeSec, limit], load)
onMounted(load)

// 自动刷新：间隔变化时重置定时器
let autoTimer = null
watch(autoMs, (v) => {
  clearInterval(autoTimer)
  if (Number(v) > 0) autoTimer = setInterval(load, Number(v))
})
onBeforeUnmount(() => clearInterval(autoTimer))

// 紧凑时间（同类平台惯例：当年省略年份），悬停 title 显示完整本地时间
function fmtTime(t) {
  if (!t) return '-'
  const d = new Date(t)
  const pad = (n) => String(n).padStart(2, '0')
  const y = d.getFullYear() === new Date().getFullYear() ? '' : `${d.getFullYear()}-`
  return `${y}${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}
function fmtTimeFull(t) {
  return t ? new Date(t).toLocaleString() : ''
}

function actionBadge(action) {
  const map = {
    login: 'dim', create: 'ok', update: 'warn', delete: 'err', test: 'dim',
    connect: 'ok', disconnect: 'err', register: 'ok',
    plan_sent: 'dim', plan_applied: 'ok', heartbeat_timeout: 'err', collect_status: 'warn',
  }
  return map[action] || 'dim'
}

// 通知来源徽章：告警橙 / 报表与测试灰（fallback 灰，兼容未知来源）
const SOURCE_LABEL = { alert: '告警', report: '报表', test: '测试' }
function sourceBadge(source) {
  return source === 'alert' ? 'warn' : 'dim'
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>日志</h1>
      <div class="actions">
        <!-- 全 tab 统一刷新入口（通知日志不再单设重复按钮） -->
        <button :disabled="loading" @click="load">{{ loading ? '刷新中…' : '刷新' }}</button>
      </div>
    </div>

    <div class="tab-group">
      <button :class="{ on: activeTab === 'operation' }" @click="activeTab = 'operation'">操作日志</button>
      <button :class="{ on: activeTab === 'agent' }" @click="activeTab = 'agent'">Agent 事件</button>
      <button :class="{ on: activeTab === 'notification' }" @click="activeTab = 'notification'">通知日志</button>
    </div>

    <div class="filter-bar">
      <!-- 操作日志 / Agent 事件：类型过滤 + 关键字 -->
      <template v-if="activeTab !== 'notification'">
        <DropdownSelect v-model="filterAction" style="width: 150px" :options="actionOptions" />
        <input v-model="search" placeholder="搜索关键字…" style="flex: 1; max-width: 280px" @keyup.enter="load" />
        <button @click="load">搜索</button>
      </template>
      <!-- 通知日志：来源 + 发送结果 -->
      <template v-else>
        <DropdownSelect v-model="filterSource" style="width: 140px" :options="[
          { value: '', label: '全部来源' },
          { value: 'alert', label: '告警' },
          { value: 'report', label: '报表' },
        ]" />
        <DropdownSelect v-model="filterOk" style="width: 140px" :options="[
          { value: '', label: '全部结果' },
          { value: 'ok', label: '仅成功' },
          { value: 'fail', label: '仅失败' },
        ]" />
      </template>
      <!-- 通用：时间范围 / 条数 / 自动刷新（右对齐计数） -->
      <DropdownSelect v-model="rangeSec" style="width: 130px" :options="RANGES" />
      <DropdownSelect v-model="limit" style="width: 100px" :options="LIMITS" />
      <DropdownSelect v-model="autoMs" style="width: 130px" :options="AUTO_OPTIONS" />
      <span class="hint count-hint">{{ loading ? '加载中…' : `共 ${logs.length} 条` }}</span>
    </div>

    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="panel">
      <table class="data">
        <thead>
          <tr v-if="activeTab === 'operation'">
            <th>时间</th><th>用户</th><th>操作</th><th>资源</th><th>详情</th><th>IP</th>
          </tr>
          <tr v-else-if="activeTab === 'agent'">
            <th>时间</th><th>Agent</th><th>事件</th><th>详情</th>
          </tr>
          <tr v-else>
            <th>时间</th><th>来源</th><th>渠道</th><th>规则</th><th>设备</th><th>状态</th><th>结果</th><th>内容</th>
          </tr>
        </thead>
        <tbody>
          <template v-if="activeTab === 'operation'">
            <tr v-for="l in logs" :key="l.id">
              <td class="mono" :title="fmtTimeFull(l.created_at)">{{ fmtTime(l.created_at) }}</td>
              <td>{{ l.username }}</td>
              <td><span class="badge" :class="actionBadge(l.action)">{{ l.action }}</span></td>
              <td class="mono">{{ l.resource }}{{ l.resource_id ? '#' + l.resource_id : '' }}</td>
              <td class="wrap">{{ l.detail }}</td>
              <td class="mono">{{ l.ip }}</td>
            </tr>
          </template>
          <template v-else-if="activeTab === 'agent'">
            <tr v-for="l in logs" :key="l.id">
              <td class="mono" :title="fmtTimeFull(l.created_at)">{{ fmtTime(l.created_at) }}</td>
              <td class="mono">{{ l.agent_name || '已删除 Agent' }}</td>
              <td><span class="badge" :class="actionBadge(l.event)">{{ l.event }}</span></td>
              <td class="wrap">{{ l.detail }}</td>
            </tr>
          </template>
          <template v-else>
            <tr v-for="l in logs" :key="l.id">
              <td class="mono" :title="fmtTimeFull(l.sent_at)">{{ fmtTime(l.sent_at) }}</td>
              <td><span class="badge" :class="sourceBadge(l.source)">{{ SOURCE_LABEL[l.source] || l.source }}</span></td>
              <td>{{ l.channel_name }}<span class="hint">{{ l.channel_type }}</span></td>
              <td class="mono">{{ l.rule_name }}</td>
              <td class="mono">{{ l.device_name }}</td>
              <td><span class="badge" :class="l.state === 'firing' ? 'err' : l.state === 'resolved' ? 'ok' : 'dim'">{{ l.state }}</span></td>
              <!-- 结果徽章化（去 emoji），失败原因以小字随行展示，悬停完整可见 -->
              <td>
                <span class="badge" :class="l.ok ? 'ok' : 'err'" :title="l.ok ? '' : l.error">{{ l.ok ? '成功' : '失败' }}</span>
                <span v-if="!l.ok && l.error" class="fail-reason">{{ l.error }}</span>
              </td>
              <!-- 发送内容查看（历史旧记录无内容字段时不显示入口） -->
              <td>
                <button v-if="l.msg_title || l.msg_body" class="mini" @click="viewLog = l">查看</button>
                <span v-else class="hint">—</span>
              </td>
            </tr>
          </template>
          <tr v-if="logs.length === 0 && !loading">
            <td :colspan="activeTab === 'operation' ? 6 : activeTab === 'agent' ? 4 : 8" class="hint">
              {{ hasFilter ? '无匹配日志，可放宽过滤条件。' : '暂无日志。' }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 发送内容弹窗：渲染后的标题/正文（与实际发出的消息一致） -->
    <div v-if="viewLog" class="log-view-overlay" @click.self="viewLog = null">
      <div class="log-view panel">
        <div class="log-view-head">
          <h3>发送内容</h3>
          <button @click="viewLog = null">关闭</button>
        </div>
        <p class="hint">{{ fmtTimeFull(viewLog.sent_at) }} · {{ viewLog.channel_name }} · {{ viewLog.rule_name }}{{ viewLog.device_name ? ' · ' + viewLog.device_name : '' }}</p>
        <div class="log-view-title mono">{{ viewLog.msg_title || '（无标题）' }}</div>
        <pre class="log-view-body mono">{{ viewLog.msg_body || '（无正文）' }}</pre>
      </div>
    </div>
  </div>
</template>

<style scoped>
.tab-group { display: inline-flex; gap: 4px; margin-bottom: 12px; }
.tab-group button { padding: 6px 16px; border-radius: 8px; font-size: 13px; }
.tab-group button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.filter-bar { display: flex; gap: 8px; margin-bottom: 14px; flex-wrap: wrap; align-items: center; }
/* 计数右对齐（margin-left:auto 推到过滤栏最右），与过滤条件同栏不打断视线 */
.count-hint { margin-left: auto; flex: none; }
/* 失败原因小字：与徽章同行，超长省略（悬停结果徽章看完整 error） */
.fail-reason { margin-left: 6px; font-size: 12px; color: var(--err); word-break: break-all; }
/* 发送内容查看弹窗：居中面板 + 标题行 + 正文块（等宽换行，限高滚动） */
.log-view-overlay { position: fixed; inset: 0; background: rgba(0,0,0,.4); display: flex; align-items: center; justify-content: center; z-index: 60; }
.log-view { width: min(680px, 92vw); max-height: 80vh; overflow: auto; }
.log-view-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 4px; }
.log-view-head h3 { margin: 0; font-size: 15px; }
.log-view-title { font-weight: 600; margin: 8px 0 6px; }
.log-view-body { margin: 0; white-space: pre-wrap; word-break: break-word; background: var(--bg-muted, rgba(127,127,127,.08)); padding: 10px 12px; border-radius: 8px; max-height: 50vh; overflow: auto; font-size: 12.5px; line-height: 1.6; }
</style>
