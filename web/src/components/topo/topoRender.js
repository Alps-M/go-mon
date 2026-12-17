// topoRender.js：拓扑渲染纯函数模块（整改 R-7 从 TopoMapView.vue / TopoCanvas.vue 抽出去重）。
// 内容：连线标签宏模板渲染（linkVals / renderLinkTemplate / edgeLabel…）、节点卡片 HTML
// （topoNodeCard）、连线 tooltip HTML（edgeTipHTML）、利用率着色（utilColorOf / utilClass）。
// 以 TopoMapView（全页编辑器）版本为基准；TopoCanvas（只读小组件）的差异参数化：
// - opts.allowExt（默认 true）：是否渲染 external 未纳管元素分支（灰态虚线框 + 「未纳管」徽标）；
//   false = 只读小组件简化版（external 元素不进小组件视图）
// - opts.emptyEndpoints（edgeTipHTML）：无标签且无指标的连线是否回退显示两端设备名行
//   （小组件 true 保证连线身份可辨识；编辑器 false，此类连线 tooltip 直接不弹出，
//   见 useTopoInteractions.showEdgeTipAt 的配套守卫）
// 所有函数无状态：g 为 /graph 响应对象（即 g.value），uploadedIcons 为导入图标数组。
import { stripDevKey, fmtMetric } from '../../macros.js' // 全局指标宏共用工具：去 d{id}/ 前缀 / 统一数值格式化（含 uptime 时长）
import { resolveTopoIcon, EMPTY_IMAGE_URL } from '../../topoIcons.js'

const STATUS_COLOR = { available: '#34d399', unreachable: '#f87171' }
export function statusColor(s) {
  return STATUS_COLOR[s] || '#9ca3af'
}
// 状态文案（元素属性对话框状态行）
export function statusText(s) {
  if (s === 'available') return '在线'
  if (s === 'unreachable') return '不可达'
  return '未知'
}

// series key 去 d{id}/ 设备前缀：全局宏工具 macros.js 提供（stripDevKey）

// ---- 连线标签渲染（Zabbix 宏模板思路的简化版：设备名命名宏） ----
// 宏语法：{设备名}=该端点设备名，{设备名:指标键}=该端点已选指标实时值（格式化值+单位）。
// 指标键即连线对话框指标多选存储值（group/symbol[/instance]，无设备前缀），须先在该侧勾选才有值；
// 设备名以连线两端节点名匹配（label 优先），非端点名的 {…} 片段按字面原样保留。
// 渲染三分支：① label 含宏 → 渲染模板结果（纯模板，不再追加默认指标行）
//            ② label 无宏 → label 行 + 默认指标行
//            ③ label 空 → 仅默认指标行（每侧每指标一行「→ 值 单位」，weathermap 方向惯例）
export function linkVals(g, l) {
  return g?.values?.[String(l.id)] || { a: {}, b: {} }
}
export function nodeName(g, nid) {
  const n = (g?.nodes || []).find((x) => x.id === nid)
  return n ? (n.label || n.name) : ''
}
// 连线标签上下文：以端点设备名索引两侧实时数据
export function linkCtx(g, l) {
  const v = linkVals(g, l)
  const nameA = nodeName(g, l.node_a), nameB = nodeName(g, l.node_b)
  const byName = {}
  if (nameA) byName[nameA] = v.a
  if (nameB && nameB !== nameA) byName[nameB] = v.b
  return byName
}
// label 是否含有效宏（{设备名} 或 {设备名:指标键}，设备名须为连线端点之一）
export function hasMacro(label, byName) {
  const names = Object.keys(byName)
  if (!names.length) return false
  return [...label.matchAll(/\{([^{}]+)\}/g)].some((m) => {
    const i = m[1].indexOf(':')
    return names.includes(i < 0 ? m[1] : m[1].slice(0, i))
  })
}
export function renderLinkTemplate(label, byName) {
  return label.replace(/\{([^{}]+)\}/g, (whole, body) => {
    const i = body.indexOf(':')
    const name = i < 0 ? body : body.slice(0, i)
    const side = byName[name]
    if (!side) return whole // 非端点设备名，原样保留
    if (i < 0) return name
    const mi = (side.metrics || []).indexOf(stripDevKey(body.slice(i + 1)))
    if (mi < 0) return '–'
    const v = side.values?.[mi]
    return v == null ? '–' : fmtMetric(v, side.units?.[mi], body.slice(i + 1))
  })
}
// 默认指标行：每侧每个已选指标一行（方向箭头 + 格式化值），单位取模板配置
export function defaultMetricLines(v) {
  const lines = []
  const side = (dir, s) => (s?.metrics || []).forEach((_, i) => {
    lines.push(`${dir} ${fmtMetric(s.values?.[i], s.units?.[i], s.metrics?.[i])}`)
  })
  side('→', v.a)
  side('←', v.b)
  return lines.join('\n')
}
export function edgeLabel(g, l) {
  const v = linkVals(g, l)
  if (l.label) {
    const byName = linkCtx(g, l)
    if (hasMacro(l.label, byName)) return renderLinkTemplate(l.label, byName)
    const def = defaultMetricLines(v)
    return def ? `${l.label}\n${def}` : l.label
  }
  return defaultMetricLines(v)
}

// 利用率着色（Weathermap USESCALE 简化版）：连线配置带宽上限后，
// 取两侧利用率较大值映射颜色 绿<60% / 60~85%黄 / ≥85%红；未配置带宽回退原色
export function utilColorOf(v) {
  const u = Math.max(v?.a?.util ?? -1, v?.b?.util ?? -1)
  if (u < 0) return null
  if (u >= 85) return '#f87171'
  if (u >= 60) return '#fbbf24'
  return '#34d399'
}
export function utilClass(u) {
  return u >= 85 ? 'bad' : u >= 60 ? 'warn' : 'ok'
}

// esc HTML 转义：设备名/标签/主机来自用户输入，防止注入破坏卡片 DOM
export function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]))
}

// 节点下方文字渲染：宏语法与连线标签一致 {设备名:指标键}（设备名=图上节点显示名或任意受管
// 设备名，图片元素亦可引用）；{指标键}（无冒号）兼容旧格式 = 本节点设备指标。查 node_values
//（后端按宏提取查询下发，按设备名索引），命中槽位 → 实时值（格式化+单位，无值 –），
// 设备未知/键非法等未命中片段字面保留
export function nodeSubText(g, d) {
  if (!d.subLabel) return ''
  const ctx = g?.node_values?.[String(d.id)] || {}
  return d.subLabel.replace(/\{([^{}]+)\}/g, (whole, body) => {
    const i = body.indexOf(':')
    const name = i < 0 ? (d.label || d.name || '') : body.slice(0, i)
    const side = ctx[name]
    if (!side) return whole
    const key = i < 0 ? body : body.slice(i + 1)
    const mi = (side.metrics || []).indexOf(stripDevKey(key))
    if (mi < 0) return whole
    const v = side.values?.[mi]
    return v == null ? '–' : fmtMetric(v, side.units?.[mi], key)
  })
}

// 连线 tooltip：两端设备 · 指标（模板指标名 · 实例别名，悬浮显示完整键）· 实时值（weathermap 方向箭头惯例）
export function metricBrief(key) {
  return key ? key.split('/').pop() : ''
}
// 指标展示名：卡片指标名 · 实例别名（如「入流量 · GE0/0/1 (上行)」）；无模板数据时回退 series 简名
export function metricDisplay(name, label) {
  return [name, label].filter(Boolean).join(' · ')
}
// 连线 tooltip：两端设备 · 每侧多指标（模板指标名 · 实例别名，悬浮显示完整键）· 实时值 + 利用率
export function edgeTipHTML(g, l, v, na, nb, opts = {}) {
  const devCell = (dev) => `<span class="ttip-dev">${esc(dev ? dev.label || dev.name || '图片元素' : '')}</span>`
  const sideRows = (dir, dev, side) => {
    const ms = side?.metrics || []
    if (!ms.length) return ''
    let h = ''
    ms.forEach((m, i) => {
      const name = metricDisplay(side.names?.[i], side.labels?.[i]) || metricBrief(m)
      h += `<div class="ttip-row"><span class="ttip-dir">${dir}</span>${devCell(dev)}` +
        `<span class="ttip-metric" title="${esc(m)}">${esc(name)}</span>` +
        `<b>${fmtMetric(side.values?.[i], side.units?.[i], m)}</b></div>`
    })
    if (side.util != null) {
      // 利用率等级着色，与连线详情面板（infoDlg）的 utilClass 同一套阈值
      h += `<div class="ttip-row"><span class="ttip-dir">${dir}</span>${devCell(dev)}` +
        `<span class="ttip-metric">利用率</span>` +
        `<b class="ttip-util ${utilClass(side.util)}">${side.util.toFixed(1)}%</b></div>`
    }
    return h
  }
  const label = l.label ? `<b class="ttip-label">${esc(renderLinkTemplate(l.label, linkCtx(g, l)))}</b>` : ''
  const body = sideRows('→', na, v.a) + sideRows('←', nb, v.b)
  // 无标签且无线上指标的连线（如 LLDP 自动生成，LibreNMS netmap 风格）：
  // 悬停显示两端设备名，保证连线身份可辨识（仅 opts.emptyEndpoints=true 渲染该回退行）
  const endpoints = (opts.emptyEndpoints && !label && !body)
    ? `<div class="ttip-row">${devCell(na)}<span class="ttip-dir">⇄</span>${devCell(nb)}</div>`
    : ''
  return `<div class="ttip">${label}${endpoints}${body}</div>`
}

// 拓扑节点 HTML（G6 html 节点）：Zabbix Maps 风格——无框纯图标 + 图标下方文本标签
// （device.name / host 宏语义），状态以图标右上角小圆点表达；节点盒=72×72 图标，
// 锚点即图标中心，连线端点接图标；标签绝对定位溢出到盒外（G6 html 容器 overflow:visible）。
// 样式见 topoNodeStyles.css（公共）与 TopoMapView.vue 全局样式块（编辑器专有）。
// opts.allowExt=false 为 TopoCanvas 只读小组件简化版（无 external 分支，见文件头注释）
export function topoNodeCard(g, d, uploadedIcons, opts = {}) {
  const allowExt = opts.allowExt !== false
  const isImg = d.nodeType === 'image'
  const isExt = allowExt && d.nodeType === 'external' // 未纳管邻居元素（「LLDP 连线」添加或拖动落库，虚线随邻居快照动态生成）
  const icon = d.icon ? resolveTopoIcon(d.icon, uploadedIcons || []) : ''
  const st = isImg ? '#9ca3af' : isExt ? '#6b7280' : statusColor(d.status)
  // 设备节点：无图标回退状态色圆点；图片元素：图标被删时兜底占位图（无状态语义）
  const ic = icon
    ? `<img class="tn-ic-img" src="${icon}" alt="" />`
    : isImg
      ? `<img class="tn-ic-img" src="${EMPTY_IMAGE_URL}" alt="" />`
      : `<span class="tn-ic-dot" style="background:${st}"></span>`
  const badge = isImg || isExt ? '' : '<span class="tn-badge"></span>'
  const host = isImg ? '' : `<i>${esc(d.host || '')}</i>`
  const extTag = isExt ? '<span class="tn-ext-tag">未纳管</span>' : ''
  // 图标下方自定义文字（含指标宏，整体 esc 防注入；宏替换只产出数值/字面文本）
  const sub = d.subLabel ? `<span class="tn-sub">${esc(nodeSubText(g, d))}</span>` : ''
  return `<div class="tnode${isExt ? ' tn-ext' : ''}" data-node-id="${esc(d.id ?? '')}" style="--st:${st}">` +
    `<span class="tn-ic">${ic}${badge}</span>` +
    `<span class="tn-lb"><b>${esc(d.label || d.name || '')}</b>${host}${extTag}${sub}</span>` +
    `</div>`
}
