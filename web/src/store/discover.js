// discoverStore.js：全局发现任务状态管理（支持多任务并行）。
// 任务记录在 hub 后端保留，刷新页面后经 restore() 恢复；前端删除已完成任务
// 或单个任务会同步调用后端接口，确保通知铃铛不会因任务残留而反复提醒。
import { reactive } from 'vue'
import { api } from '../api/index.js'
import { toast } from '../toast.js'

const state = reactive({
  tasks: [],  // [{ taskID, target, agentName, scanned, total, found, done, devices, error }]
})

let pollTimer = null

function findTask(taskID) {
  return state.tasks.find((t) => t.taskID === taskID)
}

function upsert(t) {
  const existing = findTask(t.task_id)
  if (!existing) return
  if (typeof t.scanned === 'number') existing.scanned = t.scanned
  if (typeof t.total === 'number') existing.total = t.total
  if (typeof t.found === 'number') existing.found = t.found
  if (typeof t.done === 'boolean') existing.done = t.done
  if (Array.isArray(t.devices)) existing.devices = t.devices
}

function start(taskIDs, target, agentName) {
  for (const tid of taskIDs) {
    state.tasks.push({
      taskID: tid,
      target,
      agentName,
      scanned: 0,
      total: 0,
      found: 0,
      done: false,
      devices: [],
      error: '',
    })
  }
  ensurePolling()
}

// restore 从后端拉取任务列表（活跃 + 近期完成），合并进本地状态。
// 页面刷新后调用即可恢复扫描进度与结果。
async function restore() {
  let tasks
  try {
    tasks = await api.listDiscoverTasks()
  } catch {
    return
  }
  if (!Array.isArray(tasks)) return
  const known = new Set(state.tasks.map((t) => t.taskID))
  for (const t of tasks) {
    if (!t.task_id || known.has(t.task_id)) continue
    state.tasks.push({
      taskID: t.task_id,
      target: t.target || t.task_id,
      agentName: t.agent_id > 0 ? `Agent #${t.agent_id}` : 'Hub 内置',
      scanned: t.scanned || 0,
      total: t.total || 0,
      found: t.found || 0,
      done: !!t.done,
      devices: Array.isArray(t.devices) ? t.devices : [],
      error: '',
    })
  }
  ensurePolling()
}

function ensurePolling() {
  if (!pollTimer) poll()
}

function poll() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = setInterval(async () => {
    if (state.tasks.length === 0) {
      clearInterval(pollTimer)
      pollTimer = null
      return
    }
    for (const task of state.tasks) {
      if (task.done) continue
      try {
        const p = await api.discoverProgress(task.taskID)
        task.scanned = p.scanned
        task.total = p.total
        task.found = p.found
        if (Array.isArray(p.devices)) task.devices = p.devices
        if (p.done) {
          task.done = true
          task.devices = Array.isArray(p.devices) ? p.devices : []
          if (task.devices.length > 0) {
            toast.success(`扫描完成：${task.target} 发现 ${task.devices.length} 台设备`)
          } else {
            toast.info(`扫描完成：${task.target} 未发现 SNMP 设备`)
          }
        }
      } catch (e) {
        task.done = true
        task.error = e.message
      }
    }
  }, 1500)
}

function getActiveCount() {
  return state.tasks.filter((t) => !t.done).length
}

function getAllDevices() {
  return state.tasks.flatMap((t) => t.devices || [])
}

// removeTask 删除单个任务（前后端同步）。
async function removeTask(taskID) {
  state.tasks = state.tasks.filter((t) => t.taskID !== taskID)
  try {
    await api.deleteDiscoverTask(taskID)
  } catch { /* 任务可能已被后端清理，忽略 */ }
}

// clearCompleted 清除全部已完成任务（前后端同步）。
async function clearCompleted() {
  const done = state.tasks.filter((t) => t.done)
  state.tasks = state.tasks.filter((t) => !t.done)
  if (done.length === 0) return
  try {
    await api.clearDiscoverTasks()
  } catch { /* 忽略：前端已清，后端兜底超时清理 */ }
}

export const discoverStore = {
  state,
  start,
  restore,
  removeTask,
  clearCompleted,
  getActiveCount,
  getAllDevices,
}
