// ---- 全局指标宏（项目统一声明，单一事实来源） ----
// 语法与拓扑连线标签 / 节点文字 / 总览文字卡共用（TopoMapView、LatestData、Dashboard 同源）：
//   {设备名:组/指标[/实例]}   引用指定设备的指标最新值，如 {alps:system/sysUptime}、{alps:ifHCInOctets/3}
//   {设备名}                  拓扑连线标签专用的设备名宏（仅拓扑使用，文字卡不支持）
// 约定：
//   - 设备名 = 设备管理中的设备名称（第一个冒号前），不含空格 / 冒号 / 花括号
//   - 指标键 = 干净序列键（不带 d{id}/ 设备前缀），与最新数据页「点击指标名复制宏」产出一致
//   - 指标键匹配顺序：指标/实例 → 组/指标 → 指标（容错省写组名，见 Dashboard.findSeries）
//   - 未命中的宏按 Grafana 惯例显示 --（设备不存在 / 指标不存在 / 暂无数据）

// MACRO_RE 全局匹配正则（g 标志，配合 exec 循环切分使用；勿直接用于 test，有 lastIndex 陷阱）
export const MACRO_RE = /\{([^\s:{}]+):([^\s{}]+)\}/g

// MACRO_LINE_RE 单行宏存在性检测（非全局，可安全反复 test）
export const MACRO_LINE_RE = /\{[^\s:{}]+:[^\s{}]+\}/

// stripDevKey 去掉序列键的 d{id}/ 设备前缀，得到宏引用用的干净指标键
// （current_value 原始键带设备前缀，宏存储与匹配统一用去前缀键，两端一致才能命中）。
export function stripDevKey(key) {
  return String(key || '').replace(/^d\d+\//, '')
}

// splitMacroText 把一行文本切分为文本段/宏段：
// '负载 {alps:cpu/load/1} %' → [{md:'负载 '}, {dev:'alps', key:'cpu/load/1', raw:'{alps:cpu/load/1}'}, {md:' %'}]
export function splitMacroText(line) {
  const parts = []
  let last = 0
  MACRO_RE.lastIndex = 0
  let m
  while ((m = MACRO_RE.exec(line))) {
    if (m.index > last) parts.push({ md: line.slice(last, m.index) })
    parts.push({ dev: m[1], key: m[2].trim(), raw: m[0] })
    last = m.index + m[0].length
  }
  if (last < line.length) parts.push({ md: line.slice(last) })
  return parts
}

// extractMacroDevices 提取文本中引用的设备名集合（去重，保持出现顺序）。
export function extractMacroDevices(text) {
  const names = []
  MACRO_RE.lastIndex = 0
  let m
  while ((m = MACRO_RE.exec(String(text || '')))) {
    if (!names.includes(m[1])) names.push(m[1])
  }
  return names
}

// formatSeriesRef 由序列键反向生成统一宏引用文本（全局唯一实现，勿在视图内自行拼格式）。
// 适用：总览图表图例默认名（未手动配置图例时）、后续一切「按 key 显示为宏格式」的场景。
// 'd9/interfaces/ifHCInOctets/3' + 设备名 'alps' → '{alps:interfaces/ifHCInOctets/3}'。
// 设备名缺失时回退用键首段（d{id}）原样显示，保证图例不空。
export function formatSeriesRef(deviceName, key) {
  const parts = String(key || '').split('/')
  return `{${deviceName || parts[0]}:${stripDevKey(key)}}`
}

// fmtUptime uptime 类指标值（后端存秒数）→ 人类可读时长（在线时间）。
// 全局统一格式：拓扑节点文字 / 连线标签 / 总览文字卡共用（fmtVal / fmtMetricVal 同规则）。
export function fmtUptime(sec) {
  const v = Math.max(0, Math.floor(Number(sec) || 0))
  const d = Math.floor(v / 86400)
  const h = Math.floor((v % 86400) / 3600)
  const m = Math.floor((v % 3600) / 60)
  if (d > 0) return `${d}天${h}小时`
  if (h > 0) return `${h}小时${m}分`
  if (m > 0) return `${m}分${Math.floor(v % 60)}秒`
  return `${v}秒`
}

// isUptimeKey 指标键是否 uptime 类（sysUptime 等；后端存秒数而非速率/计数）
export const isUptimeKey = (key) => /uptime/i.test(String(key || ''))

// fmtMetric 监控数值统一格式化（全局唯一入口）：SI 词缀缩放（K/M/G/T）+ 模板单位
//（% 紧贴数值，其余单位空格分隔）；uptime 类指标（后端存秒数）→ fmtUptime 时长。
// 拓扑页 / 拓扑画布（总览小卡片）/ 连线标签 / 节点文字 全局同规则，勿在视图内复制本逻辑。
export function fmtMetric(v, unit, key) {
  if (v == null) return '-'
  if (!unit && isUptimeKey(key)) return fmtUptime(v)
  let i = 0, n = v
  const units = ['', 'K', 'M', 'G', 'T']
  while (Math.abs(n) >= 1000 && i < units.length - 1) { n /= 1000; i++ }
  const num = n.toFixed(Math.abs(n) >= 100 || i === 0 ? 0 : 1)
  if (unit === '%') return `${num}${units[i]}%`
  return unit ? `${num} ${units[i]}${unit}` : `${num} ${units[i]}`.trim()
}
