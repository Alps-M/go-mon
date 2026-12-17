// 告警页共享常量与纯函数（从 Alerts.vue 原样迁移）：
// 渠道/动作编辑对话框、媒介测试对话框与列表摘要（condSummary/opsSummary）共用，
// 拆分后由主视图与各子组件分别引入，避免常量在多个文件里复制。
export const CHANNEL_TYPES = [
  { value: 'webhook', label: 'Webhook' },
  { value: 'dingtalk', label: '钉钉' },
  { value: 'feishu', label: '飞书' },
  { value: 'wechat', label: '企业微信' },
  { value: 'email', label: '邮件' },
]

// 渠道类型 → 显示名（媒介列表、测试对话框标题、动作操作步骤勾选共用）
export function channelTypeLabel(t) {
  const o = CHANNEL_TYPES.find((x) => x.value === t)
  return o ? o.label : t
}

export const SEVERITIES = [
  { value: 'info', label: 'info' },
  { value: 'warning', label: 'warning' },
  { value: 'average', label: 'average' },
  { value: 'high', label: 'high' },
  { value: 'critical', label: 'critical' },
]

// 条件操作符（对齐 Zabbix action condition：equals / not equals / greater than or equals / like）
export const CONDITION_OPS = [
  { value: 'eq', label: '＝ 等于' },
  { value: 'neq', label: '≠ 不等于' },
  { value: 'ge', label: '≥ 大于等于' },
  { value: 'like', label: '包含 (like)' },
]

// 条件类型（按事件源区分，对齐 Zabbix 条件类型子集）
export const TRIGGER_COND_TYPES = [
  { value: 'severity', label: '触发器严重级别' },
  { value: 'device_group', label: '设备组' },
  { value: 'group_name', label: '采集组' },
  { value: 'template_name', label: '关联模板' },
  { value: 'rule_name', label: '触发器名称' },
]
export const DISCOVERY_COND_TYPES = [
  { value: 'target', label: '发现目标（网段）' },
  { value: 'agent', label: '执行 Agent' },
  { value: 'host', label: '发现设备' },
]
export const condTypeLabel = (type) => (TRIGGER_COND_TYPES.find((x) => x.value === type) || DISCOVERY_COND_TYPES.find((x) => x.value === type) || {}).label || type

// 内置默认模板（参考 Zabbix 默认媒介模板，用于动作编辑页预览与留空回退）
export const DEFAULT_MSG_TEMPLATES = {
  problem_title: '🔥 {{TRIGGER.NAME}}: {{ITEM.NAME}} 异常',
  problem_body: '严重级别: {{EVENT.SEVERITY}}\n{{EVENT.STATUS}}: {{TRIGGER.NAME}}\n设备: {{HOST.NAME}}\n实例: {{ITEM.NAME}}\n当前值: {{ITEM.VALUE}} (阈值 {{TRIGGER.OPERATOR}} {{TRIGGER.THRESHOLD}})\n时间: {{EVENT.DATE}} {{EVENT.TIME}}\n图表: {{EVENT.GRAPHURL}}',
  recovery_title: '✅ {{TRIGGER.NAME}}: {{ITEM.NAME}} 已恢复',
  recovery_body: '严重级别: {{EVENT.SEVERITY}}\n{{EVENT.STATUS}}: {{TRIGGER.NAME}}\n设备: {{HOST.NAME}}\n实例: {{ITEM.NAME}}\n告警持续: {{EVENT.AGE}}\n恢复时间: {{EVENT.DATE}} {{EVENT.TIME}}\n图表: {{EVENT.GRAPHURL}}',
  update_title: '⚠️ {{TRIGGER.NAME}} 持续告警 ({{EVENT.AGE}})',
  update_body: '严重级别: {{EVENT.SEVERITY}}\n{{EVENT.STATUS}}: {{TRIGGER.NAME}}\n设备: {{HOST.NAME}}\n实例: {{ITEM.NAME}}\n当前值: {{ITEM.VALUE}} (阈值 {{TRIGGER.OPERATOR}} {{TRIGGER.THRESHOLD}})\n已持续: {{EVENT.AGE}}\n更新时间: {{EVENT.DATE}} {{EVENT.TIME}}\n图表: {{EVENT.GRAPHURL}}',
}

// 可用宏参考（JS 字符串里可直接写 {{ }}，避免模板解析冲突；一行展示）
export const MACRO_HINTS = '{{TRIGGER.NAME}} {{EVENT.SEVERITY}} {{EVENT.STATUS}} {{EVENT.AGE}} {{EVENT.DATE}} {{EVENT.TIME}} {{HOST.NAME}} {{HOST.IP}} {{ITEM.NAME}} {{ITEM.KEY}} {{ITEM.VALUE}} {{TRIGGER.THRESHOLD}} {{TRIGGER.OPERATOR}} {{EVENT.GRAPHURL}}'
// 自动发现事件专用宏提示
export const discoveryMacroHint = '{{DISCOVERY.TARGET}} {{DISCOVERY.AGENT}} {{DISCOVERY.DEVICES}}'

// 渠道级场景消息模板字段（与动作级 msg_* 字段同名，留空用内置默认）
export const CHANNEL_MSG_FIELDS = ['msg_problem_title', 'msg_problem_body', 'msg_recovery_title', 'msg_recovery_body', 'msg_update_title', 'msg_update_body']

export function effectiveConditions(a) {
  if (Array.isArray(a.conditions) && a.conditions.length) return a.conditions
  const conds = []
  const m = a.match || {}
  if (m.severity) conds.push({ type: 'severity', op: 'eq', value: m.severity })
  if (m.device_group) conds.push({ type: 'device_group', op: 'eq', value: m.device_group })
  if (m.group_name) conds.push({ type: 'group_name', op: 'eq', value: m.group_name })
  return conds
}

export function effectiveOperations(a) {
  if (Array.isArray(a.operations) && a.operations.length) return a.operations
  const ops = []
  const ids = a.channel_ids || []
  if (ids.length) ops.push({ channel_ids: ids, interval: a.send_interval || '', delay: '' })
  if (a.escalate_after && (a.escalate_channel_ids || []).length) {
    ops.push({ channel_ids: a.escalate_channel_ids, interval: a.send_interval || '', delay: a.escalate_after })
  }
  return ops
}

export function parseSeconds(s) {
  if (!s) return 0
  const m = String(s).trim().match(/^(\d+(?:\.\d+)?)(s|m|h|d)?$/)
  if (!m) return 0
  const mult = { s: 1, m: 60, h: 3600, d: 86400 }[m[2] || 's']
  return Math.round(parseFloat(m[1]) * mult)
}

export function fmtSeconds(sec) {
  if (sec % 86400 === 0) return `${sec / 86400} 天`
  if (sec % 3600 === 0) return `${sec / 3600} 小时`
  if (sec % 60 === 0) return `${sec / 60} 分钟`
  return `${sec} 秒`
}

export function opGlyph(op) {
  return { eq: ' = ', neq: ' ≠ ', ge: ' ≥ ', like: ' 包含 ' }[op] || ` ${op} `
}

export function severityLabel(v) {
  return (SEVERITIES.find((s) => s.value === v) || { label: v }).label
}

export function calcJoin(calcType) {
  return calcType === 'any' ? ' 或 ' : ' 且 '
}
