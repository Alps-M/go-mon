<script setup>
// NotificationBell：右上角通知铃铛。
// 通知来源：Agent 事件（断连/心跳超时/设备状态变化）、扫描完成。
//
// 已读状态设计（参考 Beszel/Grafana）：
// - 服务器端存储 last_read_log_id（agent 事件水位线），跨浏览器/会话生效
// - 扫描通知：后端任务删除即清除（不再出现在通知列表）
// - 打开面板：显示通知内容 + 标记已读（角标清零，通知仍可见直到下次刷新）
// - 清除：agent 事件推水位线到最大（下次轮询不再显示为未读）；扫描任务后端删除
// - 持久化：last_read_log_id 存 settings 表（server-side），readTaskIds 存 localStorage（仅角标用）
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/index.js'
import { auth } from '../store/auth.js'
import { discoverStore } from '../store/discover.js'

const router = useRouter()
const open = ref(false)
const logs = ref([])
// agents 快照：用于判断断链事件是否已恢复（agent 当前在线 = 断链已恢复，
// 不再作为通知显示）。对应 agent 已删除（不在列表）的孤儿事件同理不显示——
// 只有 agent 存在且当前离线的断链才是真实需要关注的通知。
const agentsOnline = ref(new Set())
const agentsExists = ref(new Set())
// 服务器端持久化的已读水位线（控制角标计数：id > 此值的才算未读）
const lastReadLogId = ref(0)
// 服务器端持久化的已清除水位线（控制显示：id ≤ 此值的不出现在面板）
const clearedLogId = ref(0)
// 扫描任务的已读标记（localStorage，仅影响角标计数）
const readTaskIds = ref(new Set(JSON.parse(localStorage.getItem('go-mon-read-tasks') || '[]')))
let pollTimer = null
let watermarkLoaded = false

const agentNotifications = computed(() => {
  const items = []
  for (const l of logs.value) {
    if (!l || !['disconnect', 'heartbeat_timeout', 'collect_status'].includes(l.event)) continue
    // 已清除的日志不显示（id ≤ clearedLogId）
    if (l.id && l.id <= clearedLogId.value) continue
    // 断链/心跳超时事件的生命周期判定：仅当 agent 存在且当前离线时才显示——
    // agent 已重连上线（断链已恢复）或已被删除（孤儿事件）均不显示，避免
    // 过时的断链通知长期挂在通知铃里（用户反馈「一直有断链通知但刷新后消失」）。
    // collect_status（设备状态变化）不受此约束，它本身不含恢复语义。
    if (l.event === 'disconnect' || l.event === 'heartbeat_timeout') {
      const name = l.agent_name || ''
      // agent 已删除 → 孤儿事件，不显示
      if (name && !agentsExists.value.has(name)) continue
      // agent 当前在线 → 断链已恢复，不显示
      if (name && agentsOnline.value.has(name)) continue
    }
    const unread = !l.id || l.id > lastReadLogId.value
    items.push({
      id: `log-${l.id}`,
      category: 'agent',
      severity: (l.detail || '').includes('available') ? 'ok' : 'err',
      title: eventTitle(l.event),
      detail: l.agent_name ? `${l.agent_name}: ${l.detail}` : (l.detail || ''),
      time: l.created_at,
      unread,
      route: '/logs',
    })
  }
  return items
})

const scanNotifications = computed(() => {
  const items = []
  for (const t of discoverStore.state.tasks) {
    if (!t || !t.done) continue
    const found = (t.devices || []).length
    items.push({
      id: `scan-${t.taskID}`,
      category: 'scan',
      severity: found > 0 ? 'ok' : 'dim',
      title: found > 0 ? '扫描完成' : '扫描无结果',
      detail: found > 0 ? `${t.target}: 发现 ${found} 台设备` : `${t.target}: 未发现 SNMP 设备`,
      time: t.finished || new Date().toISOString(),
      unread: !readTaskIds.value.has(t.taskID),
      route: '/discover',
    })
  }
  return items
})

const notifications = computed(() => {
  return [...agentNotifications.value, ...scanNotifications.value]
    .sort((a, b) => new Date(b.time) - new Date(a.time))
})

const grouped = computed(() => {
  const map = new Map()
  for (const n of notifications.value) {
    const key = n.category
    if (!map.has(key)) {
      map.set(key, { category: n.category, label: categoryLabel(n.category), items: [], expanded: true })
    }
    map.get(key).items.push(n)
  }
  return [...map.values()]
})

function categoryLabel(cat) {
  return cat === 'agent' ? 'Agent 事件' : cat === 'scan' ? '扫描结果' : '其他'
}

function eventTitle(event) {
  const map = { disconnect: 'Agent 断连', heartbeat_timeout: '心跳超时', collect_status: '设备状态变化' }
  return map[event] || event
}

const unreadCount = computed(() => {
  let n = 0
  for (const a of agentNotifications.value) { if (a.unread) n++ }
  for (const s of scanNotifications.value) { if (s.unread) n++ }
  return n
})

async function load() {
  if (!auth.loggedIn) return
  try {
    const [l, ag] = await Promise.all([
      api.queryLogs(new URLSearchParams({ type: 'agent', limit: 20 })),
      api.listAgents(),
    ])
    logs.value = Array.isArray(l) ? l : []
    // 更新 agent 在线/存在快照：断链事件的生命周期判定依据（在线=已恢复，不显示）
    const online = new Set()
    const exists = new Set()
    if (Array.isArray(ag)) {
      for (const a of ag) {
        exists.add(a.name)
        if (a.status === 'online') online.add(a.name)
      }
    }
    agentsOnline.value = online
    agentsExists.value = exists
    // 首次加载时从服务器读取已读/已清除水位线（走统一 api：自动带 CSRF 头）
    if (!watermarkLoaded) {
      try {
        const data = await api.notifReadState()
        lastReadLogId.value = data.last_read_log_id || 0
        clearedLogId.value = data.cleared_log_id || 0
      } catch (e) {
        console.warn('通知水位线读取失败', e) // 失败可见，不再静默
      }
      watermarkLoaded = true
    }
  } catch {}
}

function onDocClick() { open.value = false; document.removeEventListener('click', onDocClick) }

function toggle() {
  open.value = !open.value
  if (open.value) {
    setTimeout(() => {
      markRead()
      document.addEventListener('click', onDocClick)
    }, 150)
  } else {
    document.removeEventListener('click', onDocClick)
  }
}

async function markRead() {
  const maxId = logs.value.reduce((m, l) => (l && l.id && l.id > m ? l.id : m), lastReadLogId.value)
  if (maxId > lastReadLogId.value) {
    lastReadLogId.value = maxId
    try {
      await api.setNotifReadState({ last_read_log_id: maxId })
    } catch (e) {
      console.warn('通知已读水位线写入失败', e) // 写失败下次轮询会重试同样数据
    }
  }
  for (const t of discoverStore.state.tasks) {
    if (t && t.done) readTaskIds.value.add(t.taskID)
  }
  persistReadTasks()
}

function persistReadTasks() {
  const live = new Set(discoverStore.state.tasks.map((t) => t.taskID))
  const next = new Set()
  for (const id of readTaskIds.value) {
    if (live.has(id)) next.add(id)
  }
  readTaskIds.value = next
  localStorage.setItem('go-mon-read-tasks', JSON.stringify([...next]))
}

async function clearAll() {
  // Agent 事件：推已读+已清除水位线到最大 id，持久化到服务器
  const maxId = logs.value.reduce((m, l) => (l && l.id && l.id > m ? l.id : m), clearedLogId.value)
  if (maxId > 0) {
    clearedLogId.value = maxId
    lastReadLogId.value = Math.max(lastReadLogId.value, maxId)
    try {
      await api.setNotifReadState({ last_read_log_id: lastReadLogId.value, cleared_log_id: maxId })
    } catch (e) {
      console.warn('通知清除水位线写入失败', e)
    }
  }
  // 扫描任务：后端删除
  const done = discoverStore.state.tasks.filter((t) => t && t.done)
  for (const t of done) readTaskIds.value.add(t.taskID)
  persistReadTasks()
  await discoverStore.clearCompleted()
  // 清空日志缓存，面板立即响应
  logs.value = []
}

async function dismissOne(id) {
  if (id.startsWith('scan-')) {
    const taskID = id.slice(5)
    readTaskIds.value.add(taskID)
    persistReadTasks()
    await discoverStore.removeTask(taskID)
  } else if (id.startsWith('log-')) {
    const logId = Number(id.slice(4))
    // 从日志缓存中移除该条，面板立即消失
    logs.value = logs.value.filter((l) => l && l.id !== logId)
    // 推已清除水位线到此 id（该条及以下不再显示），同时推已读水位线
    if (logId > clearedLogId.value || logId > lastReadLogId.value) {
      clearedLogId.value = Math.max(clearedLogId.value, logId)
      lastReadLogId.value = Math.max(lastReadLogId.value, logId)
      try {
        await api.setNotifReadState({ last_read_log_id: lastReadLogId.value, cleared_log_id: clearedLogId.value })
      } catch (e) {
        console.warn('通知忽略水位线写入失败', e)
      }
    }
  }
}

function clickNotification(n) {
  open.value = false
  document.removeEventListener('click', onDocClick)
  if (n.route) router.push(n.route)
}

function toggleGroup(g) { g.expanded = !g.expanded }
function goLogs() { open.value = false; router.push('/logs') }

function fmtTime(t) {
  if (!t) return ''
  const d = new Date(t)
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString()
  return d.toLocaleDateString() + ' ' + d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

onMounted(() => { load(); pollTimer = setInterval(load, 15000) })
onBeforeUnmount(() => { clearInterval(pollTimer); document.removeEventListener('click', onDocClick) })
</script>

<template>
  <div class="notif-wrap">
    <button class="icon-btn bell-btn" title="通知" @click="toggle">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
        <path d="M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9" />
        <path d="M13.73 21a2 2 0 0 1-3.46 0" />
      </svg>
      <span v-if="unreadCount > 0" class="notif-badge">{{ unreadCount > 99 ? '99+' : unreadCount }}</span>
    </button>

    <div v-if="open" class="notif-panel" @click.stop>
      <div class="notif-head">
        <span>通知</span>
        <div class="notif-actions">
          <button v-if="unreadCount > 0" class="notif-action" @click="markRead">全部已读</button>
          <button v-if="notifications.length > 0" class="notif-action" @click="clearAll">清除</button>
        </div>
      </div>

      <div v-if="notifications.length === 0" class="notif-empty">暂无通知</div>

      <div v-else class="notif-list">
        <div v-for="g in grouped" :key="g.category" class="notif-group">
          <div class="group-head" @click="toggleGroup(g)">
            <span class="group-label">{{ g.label }}</span>
            <span class="group-count">{{ g.items.length }}</span>
            <span class="group-caret">{{ g.expanded ? '▾' : '▸' }}</span>
          </div>
          <template v-if="g.expanded">
            <div v-for="n in g.items.slice(0, 10)" :key="n.id" class="notif-item clickable" :class="[n.severity, { unread: n.unread }]" @click="clickNotification(n)">
              <span class="notif-dot" :class="n.severity" />
              <div class="notif-content">
                <div class="notif-title-row">
                  <span class="notif-title">{{ n.title }}</span>
                  <span class="notif-time">{{ fmtTime(n.time) }}</span>
                </div>
                <div class="notif-detail">{{ n.detail }}</div>
              </div>
              <button class="notif-dismiss" title="忽略此条" @click.stop="dismissOne(n.id)">×</button>
            </div>
            <div v-if="g.items.length > 10" class="notif-more">还有 {{ g.items.length - 10 }} 条…</div>
          </template>
        </div>
      </div>

      <div class="notif-foot">
        <button class="notif-link" @click="goLogs">查看日志</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.notif-wrap { position: relative; }
.bell-btn { position: relative; display: inline-flex; align-items: center; justify-content: center; }
.notif-badge {
  position: absolute; top: -2px; right: -2px;
  background: var(--err); color: #fff; font-size: 10px; font-weight: 700;
  border-radius: 999px; padding: 1px 5px; min-width: 16px; text-align: center; line-height: 1.3;
}
.notif-panel {
  position: absolute; right: 0; top: calc(100% + 8px);
  width: 360px; max-height: 500px; overflow: hidden;
  background: var(--bg-panel);
  border-radius: var(--radius); box-shadow: var(--shadow-md); z-index: 120;
  display: flex; flex-direction: column;
}
.notif-head {
  display: flex; justify-content: space-between; align-items: center;
  padding: 12px 16px; border-bottom: 1px solid var(--border); font-weight: 600; flex: none;
}
.notif-actions { display: flex; gap: 10px; }
.notif-action {
  background: none; border: none; color: var(--accent); font-size: 12px;
  cursor: pointer; padding: 0; height: auto;
}
.notif-action:hover { text-decoration: underline; }
.notif-empty { padding: 40px 16px; text-align: center; color: var(--text-dim); }
.notif-list { flex: 1; overflow-y: auto; }

.notif-group { border-bottom: 1px solid var(--border); }
.notif-group:last-child { border-bottom: none; }
.group-head {
  display: flex; align-items: center; gap: 8px;
  padding: 8px 16px; cursor: pointer; background: var(--bg-muted);
  font-size: 12px; font-weight: 600; color: var(--text-dim);
  text-transform: uppercase; letter-spacing: 0.5px;
}
.group-head:hover { color: var(--text); }
.group-count {
  background: var(--bg-hover); border-radius: 999px; padding: 0px 7px; font-size: 11px; color: var(--text);
}
.group-caret { margin-left: auto; font-size: 10px; }

.notif-item {
  display: flex; gap: 10px; padding: 10px 16px; border-bottom: 1px solid var(--border); align-items: flex-start;
}
.notif-item:last-child { border-bottom: none; }
.notif-item.clickable { cursor: pointer; }
.notif-item.clickable:hover { background: var(--bg-hover); }
.notif-item.unread { background: var(--accent-soft); }
.notif-dot {
  width: 8px; height: 8px; border-radius: 50%; flex: none; margin-top: 5px;
}
.notif-dot.ok { background: var(--ok); }
.notif-dot.err { background: var(--err); }
.notif-dot.warn { background: var(--warn); }
.notif-dot.dim { background: var(--text-dim); }
.notif-content { flex: 1; min-width: 0; }
.notif-title-row { display: flex; align-items: center; gap: 8px; }
.notif-title { font-size: 13px; font-weight: 500; }
.notif-time { margin-left: auto; font-size: 11px; color: var(--text-dim); flex: none; }
.notif-detail { font-size: 12px; color: var(--text-dim); margin-top: 3px; word-break: break-all; }
.notif-more { padding: 6px 16px; font-size: 11px; color: var(--text-dim); }
.notif-dismiss {
  background: none; border: none; color: var(--text-dim); font-size: 16px;
  cursor: pointer; padding: 0 4px; line-height: 1; flex: none; margin-top: 2px;
}
.notif-dismiss:hover { color: var(--text); }

.notif-foot {
  padding: 10px 16px; border-top: 1px solid var(--border); flex: none;
  display: flex; gap: 16px; justify-content: center;
}
.notif-link {
  background: none; border: none; color: var(--accent); font-size: 13px;
  cursor: pointer; padding: 0; height: auto;
}
.notif-link:hover { text-decoration: underline; }

@media (max-width: 768px) { .notif-panel { width: calc(100vw - 24px); right: -60px; } }
</style>
