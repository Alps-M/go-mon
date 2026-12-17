// 后端 API 封装：统一 JSON 处理、401 跳登录（登录请求自身除外）。
import { natCompare } from '../lib/natsort.js'

// naturalizeCards 将卡片视图的逐实例卡按实例 key 自然排序（接口 1/0/2 < 1/0/10
// 按物理序展示）：所有 series 的 keys 与首 series 的 key_labels 同步重排，保持
// 位置索引对齐——实例下拉（value=索引）、图表取数（keys[idx]）、报表实例图共用。
function naturalizeCards(resp) {
  for (const c of resp?.cards || []) {
    const ss = c.series || []
    const base = ss[0]?.keys || []
    if (!base.length) continue
    const idx = base.map((_, i) => i).sort((a, b) => natCompare(base[a], base[b]))
    if (idx.every((v, i) => v === i)) continue // 已有序，免重排
    for (const s of ss) {
      if (s.keys?.length === base.length) s.keys = idx.map((i) => s.keys[i])
      if (s.key_labels?.length === base.length) s.key_labels = idx.map((i) => s.key_labels[i])
    }
  }
  return resp
}

async function request(path, options = {}) {
  const resp = await fetch(path, {
    // CSRF 防护头（后端写方法校验）：跨站表单无法携带自定义头。
    headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'go-mon' },
    ...options,
  })
  // 401 时：登录请求原样抛错（登录页要显示"密码错误"），其他请求跳登录页。
  if (resp.status === 401) {
    if (path.startsWith('/api/auth/login')) {
      const body = await resp.json().catch(() => ({}))
      throw new Error(body.error || '用户名或密码错误')
    }
    if (!location.pathname.startsWith('/login')) {
      location.href = '/login'
    }
    throw new Error('unauthorized')
  }
  const body = await resp.json().catch(() => ({}))
  if (!resp.ok) {
    throw new Error(body.error || `HTTP ${resp.status}`)
  }
  return body
}

export const api = {
  // ---- 会话 ----
  login: (username, password) =>
    request('/api/auth/login', { method: 'POST', body: JSON.stringify({ username, password }) }),
  logout: () => request('/api/auth/logout', { method: 'POST' }),
  me: () => request('/api/auth/me'),
  // 构建版本（需登录端点）：hub 版本 + 构建时间，顶栏徽标展示（F-7）
  version: () => request('/api/version'),
  changePassword: (oldPassword, newPassword) =>
    request('/api/auth/password', {
      method: 'POST',
      body: JSON.stringify({ old_password: oldPassword, new_password: newPassword }),
    }),

  // ---- 设备 ----
  listDevices: () => request('/api/devices'),
  createDevice: (payload) =>
    request('/api/devices', { method: 'POST', body: JSON.stringify(payload) }),
  updateDevice: (id, payload) =>
    request(`/api/devices/${id}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deleteDevice: (id) => request(`/api/devices/${id}`, { method: 'DELETE' }),
  testDevice: (id) => request(`/api/devices/${id}/test`, { method: 'POST' }),
  // 按表单载荷探测未创建设备的 sysName/sysDescr（新建设备「获取名称」用）
  probeDevice: (payload) => request('/api/devices/probe', { method: 'POST', body: JSON.stringify(payload) }),
  // OID 子树遍历（F-14 Walk 浏览器，功能位于发现页）：root 为起始 OID（1.3.6.1 默认 internet
  // 子树），limit 限结果行数（1..2000）；远程 agent 采集的设备由 agent 代为执行
  deviceWalk: (id, root, limit) =>
    request(`/api/devices/${id}/walk?root=${encodeURIComponent(root)}&limit=${limit}`),

  // ---- Agent ----
  listAgents: () => request('/api/agents'),
  createAgent: (name, region) =>
    request('/api/agents', { method: 'POST', body: JSON.stringify({ name, region }) }),
  deleteAgent: (id) => request(`/api/agents/${id}`, { method: 'DELETE' }),
  rotateAgentToken: (id) => request(`/api/agents/${id}/rotate`, { method: 'POST' }),
  // 自升级指令（F-7）：agent 下载 hub 分发二进制并原子替换，同步等待回报（最长 60s）
  upgradeAgent: (id) => request(`/api/agents/${id}/upgrade`, { method: 'POST' }),
  // 批量自升级（F-8）：ids 非空仅升级指定 agent；空 = 全部候选（在线+有升级能力+版本落后）。
  // 后端并行下发并汇总结果（upgraded/failed/skipped），等待时长 ≈ 最慢 agent（≤65s）。
  upgradeAllAgents: (ids) =>
    request('/api/agents/upgrade-all', { method: 'POST', body: JSON.stringify({ ids: ids || [] }) }),
  // 保存 agent 页“编辑”表单（区域说明 / 主机自监控开关 / 采集间隔）。
  updateAgent: (id, payload) =>
    request(`/api/agents/${id}`, { method: 'PUT', body: JSON.stringify(payload) }),

  // ---- 发现 ----
  discover: (agentId, target, community, port, timeoutMs) =>
    request('/api/discover', { method: 'POST', body: JSON.stringify({ agent_id: agentId, target, community, port, timeout_ms: timeoutMs }) }),
  discoverProgress: (taskID) => request(`/api/discover/progress/${taskID}`),
  // 发现页 Walk 遍历（F-14 迁入发现页）：body 可传 device_id（已添加设备，agent 采集设备
  // 由 agent 代执行）或 host+auth（临时设备直接遍历，仅 hub 直连不落库）；root/limit 同设备 walk
  discoverWalk: (payload) => request('/api/discover/walk', { method: 'POST', body: JSON.stringify(payload) }),
  listDiscoverTasks: () => request('/api/discover/tasks'),
  deleteDiscoverTask: (taskID) => request(`/api/discover/${taskID}`, { method: 'DELETE' }),
  clearDiscoverTasks: () => request('/api/discover', { method: 'DELETE' }),

  // ---- 告警 ----
  listActiveAlerts: () => request('/api/alerts/active'),
  // 历史告警（已恢复事件，?limit=N 默认 200，最近恢复在前）
  listAlertHistory: (limit) => request(`/api/alerts/history${limit ? `?limit=${limit}` : ''}`),
  historyAlertCount: () => request('/api/alerts/history/count'),
  deleteHistoryAlert: (id) => request(`/api/alerts/history/${id}`, { method: 'DELETE' }),
  // 触发器只读概览（全部在模板中定义，编辑走 /templates/:id/triggers）
  listAlertRules: () => request('/api/alerts/rules'),
  closeAlertEvent: (id) => request(`/api/alerts/events/${id}/close`, { method: 'POST' }),
  // 人工确认（Zabbix acknowledge）：记录认领人与备注，不改变事件状态
  ackAlertEvent: (id, note) => request(`/api/alerts/events/${id}/ack`, { method: 'POST', body: JSON.stringify({ note }) }),
  // 静默窗口（Zabbix maintenance 简化版）：窗口期内通知被抑制、事件照常记录
  listMaintenances: () => request('/api/alerts/maintenances'),
  createMaintenance: (m) => request('/api/alerts/maintenances', { method: 'POST', body: JSON.stringify(m) }),
  deleteMaintenance: (id) => request(`/api/alerts/maintenances/${id}`, { method: 'DELETE' }),
  // 总览统计快照与可用性报表
  dashboard: () => request('/api/dashboard'),
  availability: (hours = 24) => request(`/api/reports/availability?hours=${hours}`),
  // 总览页自定义布局（per-user；未自定义时 GET 返回 null；可选 screenId 指定多大屏）
  getDashLayout: (screenId = '') => request(`/api/dashboard/layout${screenId ? `?screen=${encodeURIComponent(screenId)}` : ''}`),
  saveDashLayout: (layout, screenId = '') => request(`/api/dashboard/layout${screenId ? `?screen=${encodeURIComponent(screenId)}` : ''}`, { method: 'PUT', body: JSON.stringify(layout) }),
  // 多大屏管理：列表/新建/重命名/删除
  listDashScreens: () => request('/api/dashboard/screens'),
  createDashScreen: (name = '') => request('/api/dashboard/screens', { method: 'POST', body: JSON.stringify({ name }) }),
  // 重命名/更新大屏属性：name/bg/glass 至少传一项（bg = 背景动效 key，glass = 卡片不透明度 0-1，0 视为默认）
  renameDashScreen: (id, name, bg, glass) => request(`/api/dashboard/screens/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify({ name, bg, glass }) }),
  deleteDashScreen: (id) => request(`/api/dashboard/screens/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  // 告警渠道与动作
  listAlertChannels: () => request('/api/alerts/channels'),
  createAlertChannel: (ch) => request('/api/alerts/channels', { method: 'POST', body: JSON.stringify(ch) }),
  updateAlertChannel: (id, ch) => request(`/api/alerts/channels/${id}`, { method: 'PUT', body: JSON.stringify(ch) }),
  deleteAlertChannel: (id) => request(`/api/alerts/channels/${id}`, { method: 'DELETE' }),
  // 测试渠道：body 透传完整载荷（message/title_tpl/body_tpl/device_id/window/send）。
  // 旧签名 (id, message) 曾把整个参数对象误包进 message 字段——send:true 丢失，
  // 后端一律按 dry_run 处理（不发、无 ok 字段），前端显示"未知错误"。
  testAlertChannel: (id, body) => request(`/api/alerts/channels/${id}/test`, { method: 'POST', body: JSON.stringify(body || {}) }),
  listAlertActions: () => request('/api/alerts/actions'),
  createAlertAction: (act) => request('/api/alerts/actions', { method: 'POST', body: JSON.stringify(act) }),
  updateAlertAction: (id, act) => request(`/api/alerts/actions/${id}`, { method: 'PUT', body: JSON.stringify(act) }),
  deleteAlertAction: (id) => request(`/api/alerts/actions/${id}`, { method: 'DELETE' }),

  // ---- 日志 ----
  queryLogs: (params) => request(`/api/logs?${params.toString()}`),
  listNotificationLogs: (params = new URLSearchParams()) => request(`/api/notifications/logs?${params.toString()}`),
  // 多拓扑图（Zabbix Map 模式：图→元素(固定坐标+图标)→连线(线上指标)）
  topoMaps: () => request('/api/topology/maps'),
  createTopoMap: (m) => request('/api/topology/maps', { method: 'POST', body: JSON.stringify(m) }),
  updateTopoMap: (id, m) => request(`/api/topology/maps/${id}`, { method: 'PUT', body: JSON.stringify(m) }),
  deleteTopoMap: (id) => request(`/api/topology/maps/${id}`, { method: 'DELETE' }),
  topoGraph: (id) => request(`/api/topology/maps/${id}/graph`),
  createTopoNode: (mapId, n) => request(`/api/topology/maps/${mapId}/nodes`, { method: 'POST', body: JSON.stringify(n) }),
  updateTopoNode: (id, n) => request(`/api/topology/nodes/${id}`, { method: 'PUT', body: JSON.stringify(n) }),
  deleteTopoNode: (id) => request(`/api/topology/nodes/${id}`, { method: 'DELETE' }),
  createTopoLink: (mapId, l) => request(`/api/topology/maps/${mapId}/links`, { method: 'POST', body: JSON.stringify(l) }),
  // 依据 LLDP 邻居快照一键生成图内设备连线（返回 created/skipped/unmatched 计数）
  autoTopoLinks: (mapId) => request(`/api/topology/maps/${mapId}/links/auto`, { method: 'POST' }),
  updateTopoLink: (id, l) => request(`/api/topology/links/${id}`, { method: 'PUT', body: JSON.stringify(l) }),
  deleteTopoLink: (id) => request(`/api/topology/links/${id}`, { method: 'DELETE' }),
  topoIcons: () => request('/api/topology/icons'),
  createTopoIcon: (ic) => request('/api/topology/icons', { method: 'POST', body: JSON.stringify(ic) }),
  updateTopoIcon: (id, p) => request(`/api/topology/icons/${id}`, { method: 'PUT', body: JSON.stringify(p) }),
  deleteTopoIcon: (id) => request(`/api/topology/icons/${id}`, { method: 'DELETE' }),

  // ---- 分组 ----
  listGroups: () => request('/api/groups'),
  createGroup: (name) => request('/api/groups', { method: 'POST', body: JSON.stringify({ name }) }),
  updateGroup: (id, name) => request(`/api/groups/${id}`, { method: 'PUT', body: JSON.stringify({ name }) }),
  deleteGroup: (id) => request(`/api/groups/${id}`, { method: 'DELETE' }),

  // ---- 用户与角色（RBAC，服务端要求 users:manage） ----
  listUsers: () => request('/api/users'),
  createUser: (payload) =>
    request('/api/users', { method: 'POST', body: JSON.stringify(payload) }),
  updateUser: (id, payload) =>
    request(`/api/users/${id}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deleteUser: (id) => request(`/api/users/${id}`, { method: 'DELETE' }),
  listRoles: () => request('/api/roles'),
  createRole: (r) => request('/api/roles', { method: 'POST', body: JSON.stringify(r) }),
  updateRole: (id, r) => request(`/api/roles/${id}`, { method: 'PUT', body: JSON.stringify(r) }),
  deleteRole: (id) => request(`/api/roles/${id}`, { method: 'DELETE' }),
  // 用户组与数据面授权
  listUserGroups: () => request('/api/user-groups'),
  createUserGroup: (g) => request('/api/user-groups', { method: 'POST', body: JSON.stringify(g) }),
  updateUserGroup: (id, g) => request(`/api/user-groups/${id}`, { method: 'PUT', body: JSON.stringify(g) }),
  deleteUserGroup: (id) => request(`/api/user-groups/${id}`, { method: 'DELETE' }),
  getUserGroupMembers: (id) => request(`/api/user-groups/${id}/members`),
  setUserGroupMembers: (id, userIds) => request(`/api/user-groups/${id}/members`, { method: 'PUT', body: JSON.stringify({ user_ids: userIds }) }),
  listDataPerms: (principalType, principalId) =>
    request(`/api/data-perms?principal_type=${principalType}&principal_id=${principalId}`),
  setDataPerms: (payload) => request('/api/data-perms', { method: 'PUT', body: JSON.stringify(payload) }),
  // TODO(backend): 设备组级授权接口（GET /api/users/{id}/scope → { groups: [{ group_id, mode }] }、
  // PUT /api/users/{id}/scope）后端未实现，暂不提供 getUserScope/updateUserScope 封装；
  // 就绪后在此补充，并在 Users.vue 恢复设备组勾选 + read/rw 授权区（见该页 TODO）。

  // ---- 全局宏与正则 ----
  listGlobalMacros: () => request('/api/global-macros'),
  upsertGlobalMacro: (name, value, description) =>
    request('/api/global-macros', { method: 'POST', body: JSON.stringify({ name, value, description }) }),
  deleteGlobalMacro: (name) => request(`/api/global-macros/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  listGlobalRegexes: () => request('/api/global-regexes'),
  upsertGlobalRegex: (name, description, expressions) =>
    request('/api/global-regexes', { method: 'POST', body: JSON.stringify({ name, description, expressions }) }),
  deleteGlobalRegex: (name) => request(`/api/global-regexes/${encodeURIComponent(name)}`, { method: 'DELETE' }),

  // ---- 全局预处理模板（发现列文本变换，按名引用） ----
  listGlobalTransforms: () => request('/api/global-transforms'),
  upsertGlobalTransform: (name, kind, description, params) =>
    request('/api/global-transforms', { method: 'POST', body: JSON.stringify({ name, kind, description, params }) }),
  deleteGlobalTransform: (name) => request(`/api/global-transforms/${encodeURIComponent(name)}`, { method: 'DELETE' }),

  // ---- 模板 ----
  listTemplates: () => request('/api/templates'),
  getTemplate: (id) => request(`/api/templates/${id}`),
  retention: () => request('/api/retention'),
  updateRetention: (cfg) =>
    request('/api/retention', { method: 'PUT', body: JSON.stringify(cfg) }),

  // ---- 全局设置（settings 表持久化；settings:manage 权限）----
  // 全局 LLDP 邻居采集开关（与设备级 devices.lldp_enabled 两级联动）
  lldpSetting: () => request('/api/settings/lldp'),
  updateLLDPSetting: (enabled) =>
    request('/api/settings/lldp', { method: 'PUT', body: JSON.stringify({ enabled }) }),

  // ---- 通知已读/已清除水位线（服务端 settings 持久化，跨浏览器生效）----
  // 必须走统一 request：自动携带 CSRF 头（裸 fetch POST 会被 403 拦截且曾因
  // 静默 catch 长期未被发现——水位线从未写入，历史通知反复重现）。
  notifReadState: () => request('/api/notifications/read-state'),
  setNotifReadState: (body) =>
    request('/api/notifications/read-state', { method: 'POST', body: JSON.stringify(body) }),

  // ---- 数据导入导出 ----
  // 导出走 blob 下载（响应是文件流，不能走统一 JSON request）；selection 为各类条目名单（空 = 全选）
  exportData: async (selection = {}) => {
    const resp = await fetch('/api/export', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'go-mon' },
      body: JSON.stringify(selection),
    })
    if (resp.status === 401) {
      if (!location.pathname.startsWith('/login')) location.href = '/login'
      throw new Error('unauthorized')
    }
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
    const blob = await resp.blob()
    const name = (resp.headers.get('Content-Disposition') || '').match(/filename="?([^";]+)"?/)?.[1] || 'go-mon-export.json'
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = name
    a.click()
    URL.revokeObjectURL(url)
  },
  importData: (payload) =>
    request('/api/import', { method: 'POST', body: JSON.stringify(payload) }),
  health: () => request('/api/health'),

  // ---- 卡片模板 ----
  listCardTemplates: () => request('/api/card-templates'),
  createCardTemplate: (name, template_ids, cards) =>
    request('/api/card-templates', { method: 'POST', body: JSON.stringify({ name, template_ids, cards }) }),
  updateCardTemplate: (id, name, template_ids, cards) =>
    request(`/api/card-templates/${id}`, { method: 'PUT', body: JSON.stringify({ name, template_ids, cards }) }),
  deleteCardTemplate: (id) => request(`/api/card-templates/${id}`, { method: 'DELETE' }),
  createTemplate: (name, yaml) =>
    request('/api/templates', { method: 'POST', body: JSON.stringify({ name, yaml }) }),
  copyTemplate: (id, name) =>
    request(`/api/templates/${id}/copy`, { method: 'POST', body: JSON.stringify({ name }) }),
  updateTemplate: (id, yaml) =>
    request(`/api/templates/${id}`, { method: 'PUT', body: JSON.stringify({ yaml }) }),
  validateTemplateTrigger: (id, payload) =>
    request(`/api/templates/${id}/triggers/validate`, { method: 'POST', body: JSON.stringify(payload) }),
  validateTemplateTriggerInputs: (id, payload) =>
    request(`/api/templates/${id}/triggers/inputs`, { method: 'POST', body: JSON.stringify(payload) }),
  deleteTemplate: (id) => request(`/api/templates/${id}`, { method: 'DELETE' }),
  // 模板分享包（F-15）：导出（ids 缺省 = 全部，blob 触发下载；format: 'json'|'yaml'）；
  // 导入默认同名跳过。后端容器解析兼容 JSON/YAML（JSON 是 YAML 子集）
  exportTemplates: async (ids, format = 'json') => {
    const qs = new URLSearchParams()
    if (ids && ids.length) qs.set('ids', ids.join(','))
    if (format === 'yaml') qs.set('format', 'yaml')
    const resp = await fetch(`/api/templates/export${qs.toString() ? '?' + qs.toString() : ''}`)
    if (resp.status === 401) {
      if (!location.pathname.startsWith('/login')) location.href = '/login'
      throw new Error('unauthorized')
    }
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
    const blob = await resp.blob()
    const name = (resp.headers.get('Content-Disposition') || '').match(/filename="?([^";]+)"?/)?.[1] || 'go-mon-templates.json'
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = name
    a.click()
    URL.revokeObjectURL(url)
  },
  importTemplates: (payload, overwrite) =>
    request(`/api/templates/import${overwrite ? '?overwrite=true' : ''}`, { method: 'POST', body: JSON.stringify(payload) }),

  // ---- 最新数据（跨设备实时采集值） ----
  latestData: (params) => request(`/api/latest-data?${params.toString()}`),
  // params 可选（URLSearchParams）：传 devices=1,2 时仅返回这些设备的指标组
  latestGroups: (params) => request(params ? `/api/latest-data/groups?${params.toString()}` : '/api/latest-data/groups'),
  // 采集异常登记：到期采集却持续无样本产出的指标（最新数据页统一警示横幅）
  collectionIssues: () => request('/api/collection-issues'),

  // ---- 指标 ----
  devicesCards: () => request('/api/devices/cards'),
  // deviceCards：卡片视图统一在出口做实例维度自然排序（接口 1/0/2 < 1/0/10 按
  // 物理序展示）；keys 与 key_labels 同步重排保持索引对齐，详情页实例下拉、
  // 报表实例图、平铺页卡片三类消费方共享此顺序。
  deviceCards: (deviceId) => request(`/api/devices/${deviceId}/cards`).then(naturalizeCards),
  deviceUptime: (deviceId, days = 90) => request(`/api/devices/${deviceId}/uptime?days=${days}`),
  // LLDP 邻居快照（F-3 重构）：{ device_id, updated_at, neighbors: [...] }
  deviceNeighbors: (deviceId) => request(`/api/devices/${deviceId}/neighbors`),
  deviceReportPreview: (deviceId, window, series = []) => {
    const q = new URLSearchParams({ window })
    for (const k of series) q.append('series', k)
    return request(`/api/devices/${deviceId}/report/preview?${q}`)
  },
  // 单设备直接发送端点（POST /api/devices/{id}/report）已被合并发送 reportSend 取代，不再封装
  reportSend: (payload) => request('/api/report/send', {
    method: 'POST', body: JSON.stringify(payload),
  }),
  listReportLogs: () => request('/api/report/logs'),
  // ---- 定时报表（排程 CRUD + 立即执行，F-6） ----
  listReportSchedules: () => request('/api/report/schedules'),
  createReportSchedule: (payload) => request('/api/report/schedules', { method: 'POST', body: JSON.stringify(payload) }),
  updateReportSchedule: (id, payload) => request(`/api/report/schedules/${id}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deleteReportSchedule: (id) => request(`/api/report/schedules/${id}`, { method: 'DELETE' }),
  runReportSchedule: (id) => request(`/api/report/schedules/${id}/run`, { method: 'POST' }),
  listSeries: (deviceId) => request(`/api/devices/${deviceId}/series`),
  queryMetrics: (deviceId, { from, to, keys, max = 600 }) => {
    const qs = new URLSearchParams({ from: String(from), to: String(to), keys: keys.join(','), max: String(max) })
    return request(`/api/devices/${deviceId}/metrics?${qs}`)
  },
  // 批量查询历史区间：POST body 携带 keys（无 URL 长度限制），单请求上限 512，
  // 供 spark 列、卡片网格等单页大批量 keys 的场景一次请求完成；响应结构与 queryMetrics 一致。
  queryMetricsBatch: (deviceId, { from, to, keys, max = 600 }) =>
    request(`/api/devices/${deviceId}/metrics/query`, { method: 'POST', body: JSON.stringify({ from, to, keys, max }) }),
  // 卡片布局持久化：读取随 deviceCards 响应返回（card_layout 字段），仅保存需单独调用
  saveCardLayout: (deviceId, layout) => request(`/api/devices/${deviceId}/card-layout`, {
    method: 'PUT', body: JSON.stringify(layout),
  }),
  // 未存过默认布局时后端返回 200 + null（前端回退出厂默认）
  getDefaultCardLayout: (deviceId) => request(`/api/devices/${deviceId}/card-layout/default`),
  saveDefaultCardLayout: (deviceId, layout) => request(`/api/devices/${deviceId}/card-layout/default`, {
    method: 'PUT', body: JSON.stringify(layout),
  }),
}
