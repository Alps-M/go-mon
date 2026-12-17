// shared.js：Dashboard 主视图与 dashboard/ 子组件共享的常量（纯数据，无响应式状态）。

// 组件类型注册表：label=默认标题；w/h=默认尺寸（格）；minW/minH=缩放下限；configurable=有配置弹窗
export const WIDGET_META = {
  device:   { label: '设备',         w: 3,  h: 6, minW: 2, minH: 5, configurable: false },
  agent:    { label: 'Agent',        w: 3,  h: 6, minW: 2, minH: 5, configurable: false },
  alerts:   { label: '活跃告警',     w: 3,  h: 6, minW: 2, minH: 5, configurable: false },
  severity: { label: '严重度分布',   w: 3,  h: 6, minW: 2, minH: 5, configurable: false },
  recent:   { label: '最近活跃告警', w: 12, h: 8, minW: 4, minH: 5, configurable: false },
  text:     { label: '文字卡片',     w: 4,  h: 4, minW: 2, minH: 2, configurable: true },
  topo:     { label: '拓扑图',       w: 6,  h: 8, minW: 3, minH: 5, configurable: true },
  chart:    { label: '指标图表',     w: 6,  h: 6, minW: 3, minH: 4, configurable: true },
  table:    { label: 'LLD 表格',     w: 6,  h: 8, minW: 4, minH: 4, configurable: true },
}

export const ADD_OPTIONS = Object.entries(WIDGET_META).map(([value, m]) => ({ value, label: m.label }))

// 严重度排序（critical→info），severityRows 生成与展示共用
export const SEV_ORDER = ['critical', 'high', 'average', 'warning', 'info']

// 图表曲线配色：图表卡与文字卡宏值着色同源，配置弹窗色板共用
export const LINE_COLORS = ['#2e8dff', '#22c55e', '#f59e0b', '#ef4444', '#a855f7', '#06b6d4', '#ec4899', '#84cc16']
