<script setup>
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/index.js'
import { router } from '../router.js'
import { toast } from '../toast.js'
import { discoverStore } from '../store/discover.js'
import AutoInput from '../components/AutoInput.vue'
import DiscoverWalk from '../components/DiscoverWalk.vue'

const target = ref('192.168.1.0/24')
const community = ref('public')
const port = ref(161)
const timeoutMs = ref(1000)
const templates = ref([])
const agents = ref([])
const groupId = ref(null)
const templateIds = ref([])
const groups = ref([])
const agentId = ref(null)
const selected = ref(new Set())

const allAgents = computed(() => [
  { id: null, name: 'Hub 内置采集器', region: '本机网络' },
  ...agents.value,
])

const ds = discoverStore.state
const activeCount = computed(() => discoverStore.getActiveCount())
const allDevices = computed(() => discoverStore.getAllDevices())
const selectedDevices = computed(() => allDevices.value.filter((d) => selected.value.has(d.ip)))

async function loadStatic() {
  try {
    const [ts, ags, gs] = await Promise.all([api.listTemplates(), api.listAgents(), api.listGroups()])
    templates.value = Array.isArray(ts) ? ts : []
    agents.value = Array.isArray(ags) ? ags.filter((a) => a.kind !== 'builtin') : []
    groups.value = Array.isArray(gs) ? gs : []
  } catch {}
}

async function scan() {
  selected.value = new Set()
  try {
    const resp = await api.discover(agentId.value, target.value, community.value, Number(port.value) || 161, Number(timeoutMs.value) || 1000)
    const taskIDs = resp.task_ids || (resp.task_id ? [resp.task_id] : [])
    if (taskIDs.length === 0) { toast.error('未创建扫描任务'); return }
    const agentName = allAgents.value.find((a) => a.id === agentId.value)?.name || 'Hub 内置'
    discoverStore.start(taskIDs, target.value, agentName)
    toast.info(`已启动 ${taskIDs.length} 个扫描任务，后台运行中`)
  } catch (e) {
    toast.error('启动扫描失败：' + e.message)
  }
}

function toggle(ip) {
  if (selected.value.has(ip)) selected.value.delete(ip)
  else selected.value.add(ip)
  selected.value = new Set(selected.value)
}

async function batchAdd() {
  let ok = 0, fail = 0
  const addedTaskIDs = new Set()
  for (const d of selectedDevices.value) {
    try {
      await api.createDevice({
        name: d.sys_name || d.ip,
        host: d.ip,
        port: Number(port.value) || 161,
        agent_id: agentId.value,
        group_id: groupId.value,
        template_ids: templateIds.value.map(Number),
        auth: { version: '2c', community: community.value },
      })
      ok++
      // 记录这些设备所属的扫描任务
      const task = discoverStore.state.tasks.find((t) => (t.devices || []).some((dev) => dev.ip === d.ip))
      if (task) addedTaskIDs.add(task.taskID)
    } catch { fail++ }
  }
  if (ok > 0) {
    toast.success(`成功添加 ${ok} 台设备${fail > 0 ? `，失败 ${fail} 台` : ''}`)
    // 添加完设备后自动删除已完成的扫描任务（不再保留在任务列表）
    for (const tid of addedTaskIDs) {
      await discoverStore.removeTask(tid)
    }
    selected.value = new Set()
    setTimeout(() => router.push('/devices'), 1200)
  } else toast.error('添加失败（设备可能已存在）')
}

onMounted(() => {
  loadStatic()
  discoverStore.restore()
})
</script>

<template>
  <div class="page">
    <div class="page-head"><h1>网段发现</h1></div>
    <p class="hint" style="margin-top: -8px; margin-bottom: 14px">
      扫描网段/IP 段，对存活主机做 SNMP v2c 探测。支持逗号分隔多目标、多任务并行，后台运行不阻塞其他操作。
    </p>

    <!-- 扫描参数 -->
    <div class="panel">
      <div class="scan-row">
        <label class="field scan-field-agent">
          <span>采集方</span>
          <DropdownSelect v-model="agentId" :options="allAgents.map((a) => ({ value: a.id, label: a.name + (a.region ? '（' + a.region + '）' : '') }))" />
        </label>
        <label class="field scan-field-target">
          <span>目标（逗号分隔多个 CIDR / IP段 / 单IP）</span>
          <AutoInput v-model="target" placeholder="192.168.1.0/24, 10.0.0.1-50, 172.16.0.5" />
        </label>
        <label class="field scan-field-sm"><span>SNMP Community</span><input v-model="community" /></label>
        <label class="field scan-field-xs"><span>端口</span><input v-model="port" type="number" /></label>
        <label class="field scan-field-xs">
          <span>单IP超时(ms)</span>
          <input v-model="timeoutMs" type="number" min="100" max="10000" step="100" title="全局默认 1000ms，可在创建任务时修改" />
        </label>
        <button class="primary scan-btn" @click="scan">开始扫描</button>
      </div>
    </div>

    <!-- 活跃任务列表 -->
    <div v-if="ds.tasks.length > 0" class="panel">
      <div class="result-head">
        <h3>扫描任务（{{ activeCount }} 个进行中）</h3>
        <button v-if="activeCount === 0" @click="discoverStore.clearCompleted()">清理全部</button>
      </div>
      <div v-for="task in ds.tasks" :key="task.taskID" class="task-item">
        <div class="task-head">
          <span class="badge" :class="task.done ? (task.devices.length > 0 ? 'ok' : 'dim') : 'warn'">
            {{ task.done ? (task.devices.length > 0 ? '完成' : '无结果') : '进行中' }}
          </span>
          <span class="mono">{{ task.target }}</span>
          <span class="hint">{{ task.agentName }}</span>
          <span v-if="!task.done" class="progress-pct">{{ task.total ? Math.round(task.scanned / task.total * 100) : 0 }}%</span>
          <span class="hint" style="margin-left: auto">发现 {{ task.devices.length }} 台</span>
          <button v-if="task.done" class="task-del" title="删除此任务" @click="discoverStore.removeTask(task.taskID)">删除</button>
        </div>
        <div v-if="!task.done" class="task-progress">
          <div class="progress-fill" :style="{ width: (task.total ? Math.round(task.scanned / task.total * 100) : 0) + '%' }" />
        </div>
      </div>
    </div>

    <!-- 全部发现设备 -->
    <div v-if="allDevices.length > 0">
      <div class="result-head">
        <h3>发现 {{ allDevices.length }} 台设备</h3>
        <div class="actions">
          <button @click="selected = new Set(allDevices.map(d => d.ip))">全选</button>
          <button @click="selected = new Set()">取消</button>
          <button v-if="ds.tasks.some(t => t.done)" class="danger" @click="discoverStore.clearCompleted()">清除已完成任务</button>
        </div>
      </div>
      <div class="discover-grid">
        <div v-for="d in allDevices" :key="d.ip" class="discover-card" :class="{ selected: selected.has(d.ip) }" @click="toggle(d.ip)">
          <div class="discover-head">
            <input type="checkbox" :checked="selected.has(d.ip)" @click.stop="toggle(d.ip)" @change.stop />
            <span class="discover-ip mono">{{ d.ip }}</span>
            <span class="badge ok">SNMP</span>
          </div>
          <div class="discover-body">
            <div class="info-row"><span class="info-label">名称</span><span class="info-value">{{ d.sys_name || '—' }}</span></div>
            <div class="info-row"><span class="info-label">描述</span><span class="info-value mono">{{ (d.sys_descr || '').slice(0, 50) || '—' }}</span></div>
            <div class="info-row"><span class="info-label">ObjectID</span><span class="info-value mono">{{ d.sys_object_id || '—' }}</span></div>
          </div>
        </div>
      </div>
    </div>

    <!-- 批量添加 -->
    <div v-if="selectedDevices.length > 0" class="panel">
      <h3>批量添加 {{ selectedDevices.length }} 台设备</h3>
      <div class="add-row">
        <label class="field" style="max-width: 180px">
          <span>分组</span>
          <DropdownSelect v-model="groupId" :options="[
            { value: null, label: '未分组' },
            ...groups.map((g) => ({ value: g.id, label: g.name })),
          ]" />
        </label>
        <div class="field" style="flex: 1">
          <span>监控模板</span>
          <div class="template-picker">
            <label v-for="t in templates" :key="t.id" class="template-chip" :class="{ checked: templateIds.includes(t.id) }">
              <input type="checkbox" :value="t.id" v-model="templateIds" />
              <span>{{ t.name }}</span>
              <span v-if="t.builtin" class="chip-tag">内置</span>
            </label>
          </div>
        </div>
      </div>
      <div class="dialog-actions"><button class="primary" @click="batchAdd">添加 {{ selectedDevices.length }} 台设备</button></div>
    </div>

    <!-- SNMP Walk（F-14 迁入发现页）：OID 定位工具，支持已添加设备与临时设备遍历 -->
    <DiscoverWalk :initial-community="community" style="margin-top: 16px" />
  </div>
</template>

<style scoped>
.scan-row { display: flex; gap: 12px; align-items: flex-end; flex-wrap: wrap; }
.scan-row .field { margin-bottom: 0; }
.scan-field-agent { flex: 0 0 224px; }
.scan-field-target { flex: 3 1 300px; min-width: 260px; }
.scan-field-sm { flex: 0 0 130px; }
.scan-field-xs { flex: 0 0 90px; }
.scan-btn { flex: none; }
.result-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 14px; }
.result-head h3 { margin: 0; }
.result-head .actions { display: flex; gap: 6px; }
.add-row { display: flex; gap: 16px; flex-wrap: wrap; align-items: flex-start; margin-bottom: 14px; }

/* 任务列表 */
.task-item { margin-bottom: 12px; padding: 10px 14px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg-input); }
.task-head { display: flex; align-items: center; gap: 8px; font-size: 13px; }
.task-head .mono { font-weight: 600; }
.task-del { margin-left: 8px; font-size: 11px; padding: 2px 8px; color: var(--err); background: none; border: 1px solid var(--border); border-radius: 4px; cursor: pointer; }
.task-del:hover { background: var(--err); color: #fff; border-color: var(--err); }
.task-progress { height: 6px; background: var(--bg-muted); border-radius: 999px; overflow: hidden; margin-top: 8px; }
.progress-pct { font-weight: 700; color: var(--accent); font-variant-numeric: tabular-nums; }
.progress-fill { height: 100%; background: linear-gradient(90deg, var(--accent), color-mix(in srgb, var(--accent) 62%, #fff)); border-radius: 999px; transition: width 0.4s ease; }

/* 进度条（主进度面板用） */
.progress-bar { height: 24px; background: var(--bg-muted); border-radius: 999px; overflow: hidden; border: 1px solid var(--border); }

/* 设备卡片 */
.discover-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 14px; }
.discover-card { background: var(--bg-panel); border-radius: var(--radius); box-shadow: var(--shadow); overflow: hidden; cursor: pointer; transition: box-shadow 0.15s; }
.discover-card:hover { box-shadow: var(--shadow-md); }
.discover-card.selected { box-shadow: 0 0 0 1px var(--accent), var(--shadow-md); }
.discover-head { display: flex; align-items: center; gap: 8px; padding: 8px 12px; background: var(--bg-muted); border-bottom: 1px solid var(--border); }
.discover-head input { width: auto; height: auto; margin: 0; accent-color: var(--accent); }
.discover-ip { font-weight: 600; flex: 1; }
.discover-body { padding: 10px 14px; display: flex; flex-direction: column; gap: 7px; }
.discover-body .info-row { display: grid; grid-template-columns: 70px 1fr; gap: 8px; font-size: 13px; }
.discover-body .info-label { color: var(--text-dim); }
.discover-body .info-label::after { content: ':'; }
.discover-body .info-value { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

@media (max-width: 768px) { .discover-grid { grid-template-columns: 1fr; } .scan-row { flex-direction: column; align-items: stretch; } .scan-field-agent, .scan-field-sm, .scan-field-xs { flex: none; } }
</style>
