<script setup>
// TopoMapView.vue：单张拓扑图的查看与编辑（Zabbix Map / Cacti Weathermap 模式）。
//   查看模式：设备元素按保存坐标静态呈现（不自动重排），连线显示配置的实时指标值，
//             点击节点下钻设备详情；定时刷新+SSE 状态变化即时刷新。
//   编辑模式（topology:manage）：拖拽节点移动（松手即存坐标）、添加设备、连线模式
//             （点两台设备连线）、点节点改标签/图标/删除、点连线配置线上指标/删除。
//   （整改 R-7：渲染纯函数/悬停交互/画布居中/四个对话框抽到 components/topo/ 共用）
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Graph } from '@antv/g6'
import { api } from '../api/index.js'
import { auth } from '../store/auth.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import { fmtMetric } from '../macros.js' // 全局指标宏（{设备名:组/指标[/实例]}）共用工具：统一数值格式化（含 uptime 时长）
import DropdownSelect from '../components/DropdownSelect.vue'
import Dialog from '../components/Dialog.vue'
import TopoIconPicker from '../components/TopoIconPicker.vue'
import { edgeLabel, utilColorOf, metricBrief, metricDisplay, nodeName, topoNodeCard } from '../components/topo/topoRender.js'
import { useTopoInteractions, centerCanvas } from '../components/topo/useTopoInteractions.js'
import TopoNodeDialog from '../components/topo/TopoNodeDialog.vue'
import TopoLinkDialog from '../components/topo/TopoLinkDialog.vue'
import TopoLinkInfoDialog from '../components/topo/TopoLinkInfoDialog.vue'
import TopoExtDeviceDialog from '../components/topo/TopoExtDeviceDialog.vue'
import '../components/topo/topoNodeStyles.css' // 节点卡片/tooltip 公共全局样式（编辑器专有规则见文件底部）

const props = defineProps({ id: { type: String, required: true } })

const error = ref('')
const loading = ref(false)
const g = ref(null) // /graph 响应
const editing = ref(false)
const connecting = ref(false)
const infoDlg = ref(null) // 查看态连线详情 { label, a:{name,util,rows:[{key,name,val}]}, b:{...} }
const refreshSec = ref(30)
const uploadedIcons = ref([]) // 导入图标（resolveTopoIcon 用）
const devices = ref([]) // 添加设备用

const showAdd = ref(false)
const addDeviceId = ref(null)
const showAddImg = ref(false) // 添加图片元素对话框
const addImageIcon = ref('') // 图片元素图标（拓扑图标库名，preset:xxx 或导入图标 name）
const addImageLabel = ref('')
const nodeDlg = ref(null) // { id, name, host, label, icon, x, y }
const extDlg = ref(null) // 未纳管设备面板 { name, host }（图上未纳管邻居元素点击弹出）
const linkDlg = ref(null) // { id, label, metrics[]（'A:key'/'B:key' 编码归属端）, bwA/B, style, nodeA/B, devA/B, seriesA/B, saving }
let nodeDlgHidden = null // 连线配置打开期间被收起的元素属性对话框（关闭连线配置后恢复，避免两对话框叠加）
const mapDlg = ref(null) // { name, description, width, height }

let graph = null
let refreshTimer = null
let resizeObs = null
let sse = null
let sseReloading = false
let sseDirty = false // 编辑态期间收到的状态变化（退出编辑后统一同步，避免画布被重绘打断）

const canManage = computed(() => auth.hasPerm('topology:manage'))
const mapInfo = computed(() => g.value?.map || {})
const zoomPct = ref(100) // 当前缩放百分比（aftertransform 更新，工具栏展示画布比例）

// 连线标签宏渲染（linkVals/edgeLabel 等）、节点卡片 HTML（topoNodeCard）、连线 tooltip
// （edgeTipHTML）与状态文案/利用率着色等纯函数：整改 R-7 抽到 components/topo/topoRender.js
// （TopoCanvas 只读小组件共用），本文件导入使用

// ---- 连线 tooltip + 悬停高亮（DOM 层自算命中，绕开 G6 hit testing）----
// G6 5.1 相机缩放后（fitCanvas → zoom<1）边命中区域与视觉渲染错位：命中点偏离线体、
// 偏移随布局/缩放漂移，标签处更是命中不到——边悬停事件（pointerover/move/out）均不可靠。
// 改为容器 DOM pointermove 自算命中（clientToWorld 仿射映射 + 点到线段距离判定）：
// 实现抽到 useTopoInteractions（整改 R-7，与只读小组件 TopoCanvas 共用）；tooltip 弹层/
// 悬停高亮/动画 rAF 的状态与卸载清理均在 composable 内。样式 .topo-tip 在 topoNodeStyles.css
const { clientToWorld, onTopoHoverMove, onTopoHoverLeave, refreshEdgeAnims } = useTopoInteractions({
  getGraph: () => graph,
  getG: () => g,
  getEl: () => document.getElementById('topo-canvas'),
  isEditing: () => editing.value,
})

// ---- 双指捏合缩放（移动端）----
let pinchBase = 0
function onTopoTouchStart(e) {
  if (e.touches.length !== 2) return
  pinchBase = Math.hypot(e.touches[0].clientX - e.touches[1].clientX, e.touches[0].clientY - e.touches[1].clientY)
}
function onTopoTouchMove(e) {
  if (e.touches.length !== 2 || !pinchBase || !graph) return
  e.preventDefault()
  const d = Math.hypot(e.touches[0].clientX - e.touches[1].clientX, e.touches[0].clientY - e.touches[1].clientY)
  const ratio = d / pinchBase
  if (Math.abs(ratio - 1) < 0.01) return // 微抖过滤，避免 zoomBy 高频抖动
  pinchBase = d
  // 缩放中心取两指中点（client → 世界坐标；转换失败回退画布中心缩放）
  const origin = clientToWorld((e.touches[0].clientX + e.touches[1].clientX) / 2, (e.touches[0].clientY + e.touches[1].clientY) / 2)
  const z = graph.getZoom()
  const nz = Math.min(8, Math.max(0.05, z * ratio)) // 与 fitView zoom 上下限一致
  graph.zoomBy(nz / z, false, origin || undefined).catch(() => {})
}
function onTopoTouchEnd() { pinchBase = 0 }

function buildGraph() {
  const el = document.getElementById('topo-canvas')
  if (!el) return
  // 画布 DOM 恒=视口（沉浸式全屏）；mapInfo.width/height 是逻辑画布（坐标系 + fitCanvas 适配目标），
  // 通过相机缩放呈现——与 Zabbix Maps 固定地图尺寸 + auto-scaling 同模型
  graph = new Graph({
    container: el,
    width: el.clientWidth,
    height: el.clientHeight,
    data: { nodes: [], edges: [] },
    node: {
      // type 回调分流：G6 5.1 解析序为 options.type || datum.type（isOverridable 时），静态 'html'
      // 会把逻辑画布边界（数据级 type:'rect'）压成空幽灵卡片；getElementType 支持 type 回调
      type: (d) => (d?.data?.boundary ? 'rect' : 'html'),
      // html 节点 = Zabbix 式无框图标（72×72 逻辑盒），标签内嵌节点溢出显示，不再用 G6 label。
      // options 级 style 同样覆盖数据级 style（getElementComputedStyle 合并序），边界尺寸必须回调给出
      style: {
        size: (d) => (d?.data?.boundary ? [mapInfo.value.width || 1600, mapInfo.value.height || 900] : [72, 72]),
        innerHTML: (d) => topoNodeCard(g.value, d.data || {}, uploadedIcons.value, { allowExt: true }),
      },
    },
    edge: {
      style: {
        // 着色优先级：利用率（配置了带宽上限）> 有值蓝 > 无值灰
        stroke: (d) => d.data?.color || (d.data?.hasVal ? '#38bdf8' : '#64748b'),
        lineWidth: (d) => (d.data?.style === 'thick' ? 4 : 2),
        // 命中区加宽：2px 虚线/点线太难悬停（tooltip 点不中），命中测试按 12px 宽计算
        increasedLineWidthForHitTesting: 12,
        // 线条样式（连线配置可选）：静态线型在此渲染；flow/antline 给出基础虚线段，
        // 偏移由动画驱动（refreshEdgeAnims）。solid/pulse/blink/rainbow 返回空数组=实线
        // （返回 undefined 会被 G6 样式合并当覆盖值丢弃，不可用）
        lineDash: (d) => {
          const s = d.data?.style
          if (s === 'dashed') return [10, 6]
          if (s === 'dotted') return [2, 6]
          if (s === 'dashdot') return [12, 4, 2, 4]
          if (s === 'longdash') return [16, 8]
          if (s === 'flow') return [12, 8]
          if (s === 'antline') return [4, 6]
          return []
        },
        endArrow: false,
        labelText: (d) => d.data?.label || '',
        labelFill: '#cbd5e1',
        labelFontSize: 10.5,
        labelBackground: true,
        labelBackgroundFill: 'rgba(11,18,32,0.85)',
        labelBackgroundRadius: 4,
        labelPadding: [2, 6],
      },
      state: { active: { stroke: '#fbbf24', lineWidth: 3 } },
    },
    // 连线悬停高亮不走 hover-activate behavior：其依赖 G6 边命中事件（与视觉错位，
    // 见 tooltip 函数区注释），改由 DOM 层 onTopoHoverMove 手动 setElementState 实现
    behaviors: ['zoom-canvas', 'drag-canvas'],
    // 逻辑画布网格背景：跟随相机平移/缩放（Zabbix/Weathermap 网格辅助惯例）
    // 连线 tooltip 不用 G6 内置 tooltip 插件——其把 event.client（视口坐标）当容器内坐标定位，
    // 画布容器不在视口原点时弹层必然错位，改为自实现跟随鼠标的 tooltip（见 edgeTipHTML 附近）
    plugins: [{
      type: 'grid-line',
      size: 40,
      stroke: 'rgba(128, 150, 180, 0.13)',
      border: false,
      follow: { translate: true, zoom: true },
    }],
  })
  // G6 5.1.1 html 节点渲染为真实 DOM 卡片（.tnode，自带 data-node-id），覆盖在 canvas
  // 之上并截获 pointer 事件——g 层收不到 pointerdown/pointermove，node:dragstart 永不
  // 触发 → drag-element / create-edge 均失效。故卡片交互全部走 DOM 事件委托：
  // click=属性对话框（编辑态连线时=点选连线），pointerdown=编辑态拖拽移动
  const canvasEl = document.getElementById('topo-canvas')
  canvasEl?.addEventListener('click', onCardDomClick)
  canvasEl?.addEventListener('pointerdown', onTopoPointerDown)
  // 连线悬停/tooltip：DOM 层自算命中（G6 边命中事件与视觉错位，见 tooltip 函数区注释）
  canvasEl?.addEventListener('pointermove', onTopoHoverMove)
  canvasEl?.addEventListener('pointerleave', onTopoHoverLeave)
  // 触摸捏合缩放（移动端）：单指拖动/编辑由 pointer 事件覆盖，双指捏合 G6 不内置
  // → 原生 touch 手势接 zoomBy（origin=两指中点）。preventDefault 需 passive:false
  canvasEl?.addEventListener('touchstart', onTopoTouchStart, { passive: true })
  canvasEl?.addEventListener('touchmove', onTopoTouchMove, { passive: false })
  canvasEl?.addEventListener('touchend', onTopoTouchEnd, { passive: true })
  canvasEl?.addEventListener('touchcancel', onTopoTouchEnd, { passive: true })
  graph.on('edge:click', (e) => onEdgeClick(e.target?.id))
  graph.on('aftertransform', () => {
    // aftertransform 在图初始化期（viewport 运行时挂载前）即会触发，
    // 此时 getZoom() 内部取 context.viewport 抛 TypeError，须判空回退 1
    const z = graph.context?.viewport ? graph.getZoom() : 1
    zoomPct.value = Math.round(z * 100)
    // --topo-invz = 1/zoom：节点标签字号反缩放（CSS calc 引用），画布缩放时屏显字号恒定可读
    document.getElementById('topo-canvas')?.style.setProperty('--topo-invz', String(z > 0 ? 1 / z : 1))
    // 平移/缩放后旧的悬停命中失效，立即收起（无悬停时为幂等空操作）
    onTopoHoverLeave()
  })
  graph.on('afterrender', refreshEdgeAnims) // render 重建图形实例后重新抓取动画边
  window.__topoGraph = graph // 调试/E2E：暴露图实例（坐标换算、渲染数据断言）
}

function applyData(data) {
  if (!graph) return
  // 逻辑画布边界（虚线矩形）：让「图信息」配置的宽高可见可感（Zabbix 地图边界惯例）。
  // 纯视觉元素——不进节点对话框/落点计算；编辑态拖拽在 applyEditBehaviors 中按 id 过滤。
  // pointerEvents:'none' 关键：boundary 是覆盖全画布的 rect 节点，若截事件则
  // ① 空白处 dragstart 的 targetType='node'≠'canvas'，drag-canvas 平移失效；
  // ② 节点层 z 序高于边层，edge:click 被吞 → 连线无法点开配置/删除
  const w = mapInfo.value.width || 1600, h = mapInfo.value.height || 900
  const boundary = {
    id: '__boundary',
    type: 'rect',
    data: { boundary: true },
    style: {
      x: w / 2, y: h / 2, size: [w, h],
      fill: 'rgba(125, 150, 190, 0.04)',
      stroke: 'rgba(125, 150, 190, 0.45)',
      lineWidth: 1.5,
      lineDash: [7, 7],
      radius: 8,
      pointerEvents: 'none',
      cursor: 'default',
    },
  }
  // 越界节点自动归位：历史拖拽可能把节点存到逻辑画布外（渲染被视口裁剪不可见）。
  // 钳制回画布内（留出图标+呼吸边距）并持久化；幂等——归位保存后后续 load 无越界即无动作
  const margin = 80
  let clamped = 0
  const nodes = (data?.nodes || []).map((n) => {
    let { x, y } = n
    // 越界归位仅对落库元素生效（全部节点均为正 ID；负 ID 只存在于
    // 动态虚线连线，不参与节点归位）
    if (
      Number(n.id) >= 0 && Number.isFinite(x) && Number.isFinite(y) &&
      (x < margin || x > w - margin || y < margin || y > h - margin)
    ) {
      x = Math.min(Math.max(x, margin), w - margin)
      y = Math.min(Math.max(y, margin), h - margin)
      clamped++
      x += (clamped - 1) * 36 // 多个节点同时归位时水平错开，避免堆叠在同一点
      api.updateTopoNode(Number(n.id), { x, y }).catch(() => { /* 保存失败下次 load 重试 */ })
    }
    return {
      id: String(n.id),
      data: { id: n.id, deviceId: n.device_id, nodeType: n.node_type || 'device', name: n.name, host: n.host, status: n.status, label: n.label, icon: n.icon, subLabel: n.sub_label },
      style: { x, y },
    }
  })
  if (clamped) toast.info(`已将 ${clamped} 个画布外节点移回图内`)
  const edges = (data?.links || []).map((l) => {
    const v = data?.values?.[String(l.id)] || {}
    const vals = [...(v.a?.values || []), ...(v.b?.values || [])]
    return {
      // G6 节点/边共用 id 命名空间：边 id 加 l 前缀，避免与节点自增 id 撞号
      // （撞号时节点 datum 被边数据覆盖，render 以 node.getPorts is not a function 中断）
      id: `l${l.id}`,
      source: String(l.node_a),
      target: String(l.node_b),
      data: {
        label: edgeLabel(g.value, l),
        hasVal: vals.some((x) => x != null),
        color: utilColorOf(v),
        style: l.style || '',
      },
    }
  })
  graph.setData({ nodes: [boundary, ...nodes], edges })
  graph.render()
}

// ---- 数据加载 ----
async function load() {
  loading.value = true
  error.value = ''
  try {
    g.value = await api.topoGraph(props.id)
    applyData(g.value)
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

// 从 LLDP 邻居一键同步图面（整改 F-3）：hub 按「对端管理地址=设备 host 或
// 对端系统名=设备名」匹配图内设备；同时把对端不在系统内的未纳管邻居作为元素
// 添加到图上（未纳管邻居进图的唯一入口——添加设备后图面保持干净，由用户决定
// 何时引入）。只新增缺失连线/元素，不动已有内容（含手工标签/指标配置与已拖位置）。
const autoBusy = ref(false)
async function autoLldpLinks() {
  const ok = await confirm({
    title: '依据 LLDP 邻居自动连线',
    message:
      '将依据各设备上报的 LLDP 邻居数据：\n' +
      '① 在本图设备之间自动建立连线（已有连线不动）；\n' +
      '② 把对端不在系统内的未纳管邻居作为元素添加到图上（灰色图标 + 虚线自动连线，可拖动定位、可在元素属性中移除）。\n' +
      '连线不显示端口文字，端口明细请在设备详情页「LLDP 邻居」卡查看。继续？',
    confirmText: '生成',
  })
  if (!ok) return
  autoBusy.value = true
  try {
    const res = await api.autoTopoLinks(props.id)
    const parts = []
    if (res.created) parts.push(`新增 ${res.created} 条连线`)
    if (res.skipped) parts.push(`${res.skipped} 条已存在跳过`)
    if (res.elements) parts.push(`添加 ${res.elements} 个未纳管邻居元素`)
    if (res.unmatched) parts.push(`${res.unmatched} 条邻居未匹配到图内设备`)
    const msg = parts.join(' · ') || '没有可生成的连线（请确认设备已开启 LLDP 并已上报邻居）'
    if (res.created || res.elements) toast.success(msg)
    else toast.info(msg)
    await load()
  } catch (e) {
    toast.error(e.message)
  } finally {
    autoBusy.value = false
  }
}

async function loadSidebar() {
  try {
    uploadedIcons.value = await api.topoIcons()
  } catch { /* 图标列表失败不阻塞 */ }
  if (canManage.value) {
    try {
      devices.value = await api.listDevices()
    } catch { /* 添加设备列表失败时再报 */ }
  }
}

// fitCanvas：把逻辑画布矩形（mapInfo.width/height）缩放居中适配视口——「画布大小」设置的直接呈现
// （Zabbix Maps 打开地图 auto-scaling 同惯例）。弃用 fitView：其按内容 bbox 适配，视野随节点
// 数量/分布漂移，画布配置无从体现；zoom 上下限防极端比例（超小/超大画布）
let fitting = false
async function fitCanvas() {
  if (!graph || fitting) return
  fitting = true
  try {
    const el = document.getElementById('topo-canvas')
    if (!el || !el.clientWidth) return
    const w = mapInfo.value.width || 1600, h = mapInfo.value.height || 900
    const pad = 24
    const zoom = Math.min(2, Math.max(0.15, Math.min((el.clientWidth - pad * 2) / w, (el.clientHeight - pad * 2) / h)))
    // 显式禁用动画：默认动画的视口操作会被后续 setData（SSE/定时刷新）打断，缩放停在起点失效（实测）
    graph.zoomTo(zoom, false)
    // 初始标签反缩放变量（zoom 已钳在 0.15~2 不会为 0）；滚轮等后续缩放由 aftertransform 同步
    el.style.setProperty('--topo-invz', String(1 / zoom))
    await centerCanvas(graph, el, w, h)
  } finally {
    fitting = false
  }
}

// 画布平移居中（centerCanvas）：实现抽到 useTopoInteractions.js（整改 R-7，与 TopoCanvas 共用）

function setupRefresh() {
  clearTimeout(refreshTimer)
  if (refreshSec.value > 0) {
    refreshTimer = setTimeout(function tick() {
      load().finally(() => {
        if (refreshSec.value > 0) refreshTimer = setTimeout(tick, refreshSec.value * 1000)
      })
    }, refreshSec.value * 1000)
  }
}

// ---- 编辑模式 ----
// 编辑态仅保留画布行为：html 卡片截获 pointer 事件致 g 层 dragstart 不触发，drag-element /
// create-edge 均失效（见 buildGraph 注释）→ 拖拽走 DOM 层 onTopoPointerDown，连线走点选
// handleConnectClick。画布边界是 rect 节点无 DOM 卡片，不受影响也无需过滤
function applyEditBehaviors() {
  graph?.setBehaviors(['zoom-canvas', 'drag-canvas'])
}

function toggleEdit() {
  editing.value = !editing.value
  if (editing.value) {
    // 编辑态暂停轮询/SSE 重绘：setData 会按后端坐标重置画布，打断拖拽与连线预览
    clearTimeout(refreshTimer)
    applyEditBehaviors()
    toast.info('编辑模式：拖拽移动设备（松手即保存）；连线模式下点击两台设备建立连线')
  } else {
    exitConnecting()
    if (sseDirty) { sseDirty = false; load() }
    setupRefresh()
    graph?.setBehaviors(['zoom-canvas', 'drag-canvas'])
    toast.info('已退出编辑模式')
  }
}

function exitConnecting() {
  cancelLinkFrom()
  if (!connecting.value) return
  connecting.value = false
  if (editing.value) applyEditBehaviors()
}

function toggleConnecting() {
  connecting.value = !connecting.value
  applyEditBehaviors()
  toast.info(connecting.value
    ? '连线模式：先点击起点设备，再点击终点设备建立连接（再次点击起点取消）'
    : '已退出连线模式')
}

// 元素属性对话框的宏选项加载（loadNodeSeries）：迁至 TopoNodeDialog 子组件（watch dlg 触发，整改 R-7）
function onNodeClick(id) {
  if (!id) return
  const nid = Number(id)
  const node = (g.value?.nodes || []).find((n) => n.id === nid)
  // 未纳管邻居元素（external，经「LLDP 连线」添加或拖动落库，均为正 ID）：
  //   编辑态 → 元素属性（改标签/移除）；查看态 → 「未纳管设备」面板（纳管入口保持可用）
  if (node?.node_type === 'external') {
    if (editing.value) {
      nodeDlg.value = { id: nid, nodeType: 'external', deviceId: 0, name: node.name, host: node.host, status: '', label: node.label, icon: node.icon, subLabel: node.sub_label || '', series: [] }
      return
    }
    extDlg.value = { name: node?.label || node?.name || '', host: node?.host || '' }
    return
  }
  if (editing.value) {
    // 连线模式：点击设备 = 选取连线端点（而非开属性对话框）
    if (connecting.value) { handleConnectClick(nid); return }
    if (node) {
      nodeDlg.value = { id: nid, nodeType: node.node_type || 'device', deviceId: node.device_id, name: node.name, host: node.host, status: node.status, label: node.label, icon: node.icon, subLabel: node.sub_label || '', series: [] }
    }
    return
  }
  // 图片元素不关联设备：查看态点击无下钻目标，仅提示编辑入口
  if (node?.node_type === 'image') {
    toast.info('图片元素：仅作图形标注，编辑模式下点击可改属性')
    return
  }
  if (node?.device_id) window.location.assign(`/devices/${node.device_id}`)
}

// 未纳管设备纳管入口：跳设备页新建表单并预填 host（管理地址）与 name（sysName），
// Devices 页 onMounted 读取 ?add=1 query 打开表单
function addExternalDevice() {
  const d = extDlg.value
  extDlg.value = null
  const q = new URLSearchParams({ add: '1' })
  if (d?.host) q.set('host', d.host)
  if (d?.name) q.set('name', d.name)
  window.location.assign(`/devices?${q}`)
}

// 卡片 DOM 点击委托（见 buildGraph 内注释）：编辑态开属性对话框（连线模式=点选连线），
// 查看态下钻设备页
function onCardDomClick(e) {
  if (suppressCardClick) return // 拖拽松手后的 click，不误开属性对话框
  const card = e.target?.closest?.('.tnode')
  if (!card?.dataset.nodeId) {
    // 点击画布空白：连线模式下取消起点选择
    if (connecting.value) cancelLinkFrom()
    return
  }
  onNodeClick(Number(card.dataset.nodeId))
}

function onEdgeClick(id) {
  if (!id) return
  // 边 id 带 l 前缀（避免与节点 id 撞号），还原为数字 id
  const lid = Number(String(id).replace(/^l/, ''))
  const link = (g.value?.links || []).find((l) => l.id === lid)
  if (!link) return
  if (lid < 0) {
    // 未纳管邻居虚线（负 ID，后端动态生成不落库）：无指标可配，仅提示
    toast.info('该连线由 LLDP 邻居自动生成，对端设备未纳管；点击灰色节点可查看并纳管')
    return
  }
  if (editing.value) {
    openLinkDlg(link)
    return
  }
  // 查看态：详情面板（两端设备 · 每侧多指标行 · 当前值/利用率）
  const v = g.value?.values?.[String(lid)] || {}
  const find = (nid) => (g.value?.nodes || []).find((n) => n.id === nid)
  const side = (dir, dev, s) => ({
    dir,
    name: dev ? (dev.label || dev.name || '图片元素') : '',
    util: s?.util ?? null,
    rows: (s?.metrics || []).map((m, i) => ({
      key: m,
      name: metricDisplay(s.names?.[i], s.labels?.[i]) || metricBrief(m),
      val: fmtMetric(s.values?.[i], s.units?.[i], m),
    })),
  })
  infoDlg.value = {
    label: link.label,
    a: side('→', find(link.node_a), v.a || {}),
    b: side('←', find(link.node_b), v.b || {}),
  }
}

async function onNodeDragEnd(id) {
  if (!id || !editing.value || !graph) return
  try {
    // G6 5.x getElementPosition 返回点数组 [x, y]（或 [x, y, z]），解构取坐标；
    // 按对象取 p.x/p.y 恒为 undefined，payload 丢失坐标被后端按 0 存储（拖动保存无效的根因）
    const [x, y] = graph.getElementPosition(id)
    const nid = Number(id)
    await api.updateTopoNode(nid, { x, y })
  } catch (e) {
    toast.error(`保存位置失败：${e.message}`)
  }
}

// ---- 编辑态 DOM 拖拽（html 节点） ----
// html 卡片是真实 DOM 元素，pointerdown 被卡片截获，g 层 dragstart 不触发 → G6 drag-element
// 失效（实测）。故在 DOM 层实现拖拽：命中卡片 → pointermove 按缩放换算逻辑坐标 →
// translateElementTo（与 G6 drag-element 内部同款 API）实时移动 → 松手复用 onNodeDragEnd 保存
let cardDrag = null
let suppressCardClick = false
function onTopoPointerDown(e) {
  if (!editing.value || connecting.value || !graph || e.button !== 0) return
  const card = e.target?.closest?.('.tnode[data-node-id]')
  if (!card?.dataset.nodeId) return
  e.preventDefault() // 阻止图标 <img> 原生拖拽与文本选择
  const [x, y] = graph.getElementPosition(card.dataset.nodeId)
  cardDrag = { id: card.dataset.nodeId, sx: e.clientX, sy: e.clientY, ox: x, oy: y, moved: false }
  window.addEventListener('pointermove', onTopoPointerMove)
  window.addEventListener('pointerup', onTopoPointerUp)
}
function onTopoPointerMove(e) {
  if (!cardDrag || !graph) return
  const dx = e.clientX - cardDrag.sx
  const dy = e.clientY - cardDrag.sy
  if (!cardDrag.moved && Math.abs(dx) < 3 && Math.abs(dy) < 3) return
  cardDrag.moved = true
  const z = graph.getZoom() || 1
  const w = mapInfo.value.width || 1600, h = mapInfo.value.height || 900
  // 钳制在逻辑画布内（40px 边距），避免拖出画布被视口裁剪不可见
  const tx = Math.min(Math.max(cardDrag.ox + dx / z, 40), w - 40)
  const ty = Math.min(Math.max(cardDrag.oy + dy / z, 40), h - 40)
  graph.translateElementTo({ [cardDrag.id]: [tx, ty] }, false)
}
function onTopoPointerUp() {
  window.removeEventListener('pointermove', onTopoPointerMove)
  window.removeEventListener('pointerup', onTopoPointerUp)
  const d = cardDrag
  cardDrag = null
  if (!d?.moved) return
  suppressCardClick = true // 拖拽后的 click 不开属性对话框
  setTimeout(() => { suppressCardClick = false }, 0)
  onNodeDragEnd(d.id)
}

// ---- 连线模式（DOM 点选） ----
// create-edge 的 drag 触发依赖 node:dragstart，html 卡片截获 pointer 事件致其永不触发
// （与拖拽同根因）→ 改为点选：点第一台设备选起点（黄色虚线高亮），点第二台设备建线；
// 再次点击起点或点击空白处取消
let linkFromId = null
function markLinkFrom(nid, on) {
  document.querySelector(`.tnode[data-node-id="${nid}"]`)?.classList.toggle('link-from', on)
}
function cancelLinkFrom() {
  if (linkFromId == null) return
  markLinkFrom(linkFromId, false)
  linkFromId = null
}
function handleConnectClick(nid) {
  if (linkFromId == null) {
    linkFromId = nid
    markLinkFrom(nid, true)
    toast.info('已选起点设备，点击另一台设备完成连线')
    return
  }
  if (linkFromId === nid) {
    exitConnecting()
    toast.info('已取消连线，退出连线模式')
    return
  }
  const a = linkFromId
  linkFromId = null
  markLinkFrom(a, false)
  createLinkChecked(a, nid)
}
// 建线前置校验（自连/重复）→ createLink；原 create-edge onFinish 流程平移至此
async function createLinkChecked(a, b) {
  if (a === b) {
    toast.error('不能连接设备到自身')
    return
  }
  const exists = (g.value?.links || []).some((l) => (l.node_a === a && l.node_b === b) || (l.node_a === b && l.node_b === a))
  if (exists) {
    toast.error('两台设备之间已存在连线')
    return
  }
  await createLink(a, b)
}

// freeSpot 扫描第一个与现有元素无重叠的落点（卡片 200×72：步长 220×150、间距阈值 200）；
// 画布放不下时回退旧网格公式（极端场景兜底）
function freeSpot() {
  const nodes = g.value?.nodes || []
  const w = mapInfo.value.width || 1600, h = mapInfo.value.height || 900
  for (let y = 90; y <= h - 90; y += 150) {
    for (let x = 100; x <= w - 220; x += 220) {
      if (nodes.every((n) => (n.x - x) ** 2 + (n.y - y) ** 2 >= 200 * 200)) return { x, y }
    }
  }
  // 网格扫描全部被占（节点多/分散）时回退网格公式：间距 160×130 须大于节点视觉包络
  // （72px 图标 + 图标下方溢出标签 ~45px），过密会标签压线重叠
  const count = nodes.length
  return { x: 120 + (count % 6) * 160, y: 100 + Math.floor(count / 6) * 130 }
}

async function createLink(a, b) {
  try {
    const created = await api.createTopoLink(props.id, { node_a: a, node_b: b })
    toast.success('连接已建立，可配置线上显示指标')
    await load()
    const link = (g.value?.links || []).find((l) => l.id === Number(created.id))
    openLinkDlg(link || { id: Number(created.id), node_a: a, node_b: b, label: '', metrics_a: [], metrics_b: [], bandwidth_a: 0, bandwidth_b: 0 })
  } catch (e) {
    toast.error(e.message)
  }
}

async function addDevice() {
  if (!addDeviceId.value) {
    toast.error('请选择设备')
    return
  }
  // 已在图中的设备不可重复添加
  if ((g.value?.nodes || []).some((n) => n.device_id === addDeviceId.value)) {
    toast.error('该设备已在本拓扑图中')
    return
  }
  try {
    await api.createTopoNode(props.id, {
      device_id: addDeviceId.value,
      ...freeSpot(),
    })
    toast.success('设备已加入拓扑')
    showAdd.value = false
    addDeviceId.value = null
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

function deviceOptions() {
  return devices.value.map((d) => ({ value: d.id, label: `${d.name}（${d.host}）` }))
}

// 添加图片元素：不关联设备的图形标注（Zabbix image 节点同款思路），仅选图标 + 标签
async function addImage() {
  if (!addImageIcon.value) {
    toast.error('请选择图片')
    return
  }
  try {
    await api.createTopoNode(props.id, {
      node_type: 'image',
      icon: addImageIcon.value,
      label: addImageLabel.value.trim(),
      ...freeSpot(),
    })
    toast.success('图片元素已添加')
    showAddImg.value = false
    addImageIcon.value = ''
    addImageLabel.value = ''
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

// ---- 节点对话框（表单交互/确认/宏选项加载在 TopoNodeDialog 子组件，整改 R-7） ----
// 保存元素：坐标从 graph 实例读取（DOM 表单仅持有标签/图标/下方文字字段）
async function saveNode(dlg) {
  if (!dlg) return
  try {
    // 同 onNodeDragEnd：getElementPosition 返回点数组，解构取坐标（对象取值恒 undefined）
    let x = 0, y = 0
    if (graph) {
      const p = graph.getElementPosition(String(dlg.id))
      x = p[0]; y = p[1]
    }
    await api.updateTopoNode(dlg.id, { x, y, label: dlg.label, icon: dlg.icon, sub_label: (dlg.subLabel || '').trim() })
    // 图标可能是本会话新导入的（TopoIconPicker 独立加载），刷新本页图标缓存保证卡片立即可渲染
    api.topoIcons().then((list) => { uploadedIcons.value = list }).catch(() => {})
    toast.success('元素已保存')
    nodeDlg.value = null
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

async function removeNode(dlg) {
  if (!dlg) return
  try {
    await api.deleteTopoNode(dlg.id)
    toast.success('元素已移除')
    nodeDlg.value = null
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

// ---- 元素属性中的连线管理（连线列表/确认/可连选项在 TopoNodeDialog 子组件，整改 R-7） ----
// 添加连线（对话框「选择对端元素」按钮 emit）：建线（createLinkChecked 查重 + api.createTopoLink）
// 与页面刷新在父级执行；连线列表随 g 联动、newLinkTo 复位随对象引用联动
async function addNodeLink(dlg) {
  if (!dlg) return
  if (!dlg.newLinkTo) {
    toast.error('请选择对端设备')
    return
  }
  const to = dlg.newLinkTo
  dlg.newLinkTo = null
  await createLinkChecked(dlg.id, to)
}

// 删除连线（确认在子组件）：删除 API 与页面刷新在父级执行
async function removeNodeLink(row) {
  try {
    await api.deleteTopoLink(row.id)
    toast.success('连线已删除')
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

// ---- 连线对话框（表单交互/两端指标选项/宏按钮迁至 TopoLinkDialog 子组件，整改 R-7） ----
// 元素属性对话框开着时打开连线配置（连线管理「编辑」/「添加连线」成功后）会两对话框
// 叠加（均为全屏遮罩层）：先收起元素属性（对象暂存 nodeDlgHidden，未保存草稿保留），
// 连线配置关闭时恢复——返回流：从元素属性进来，保存/取消后回到元素属性
async function openLinkDlg(link) {
  if (nodeDlg.value) {
    nodeDlgHidden = nodeDlg.value
    nodeDlg.value = null
  }
  linkDlg.value = {
    id: link.id, label: link.label || '',
    // 两端指标合并为单选列表（前缀 A:/B: 标记归属端，选项在对话框内合并两端指标生成），保存时拆回 metrics_a/metrics_b
    metrics: [
      ...(link.metrics_a || []).map((k) => 'A:' + k),
      ...(link.metrics_b || []).map((k) => 'B:' + k),
    ],
    bwA: link.bandwidth_a || 0, bwB: link.bandwidth_b || 0,
    style: link.style || 'solid',
    devA: link.dev_a, devB: link.dev_b,
    nodeA: link.node_a, nodeB: link.node_b,
    devNameA: nodeName(g.value, link.node_a), devNameB: nodeName(g.value, link.node_b),
    seriesA: [], seriesB: [],
  }
}

// 关闭连线配置：统一出口（取消/保存/删除），关闭后恢复被收起的元素属性对话框
function closeLinkDlg() {
  linkDlg.value = null
  if (nodeDlgHidden) {
    nodeDlg.value = nodeDlgHidden
    nodeDlgHidden = null
  }
}

async function saveLink(dlg) {
  if (!dlg) return
  try {
    await api.updateTopoLink(dlg.id, {
      label: dlg.label,
      metrics_a: dlg.metrics.filter((s) => s.startsWith('A:')).map((s) => s.slice(2)),
      metrics_b: dlg.metrics.filter((s) => s.startsWith('B:')).map((s) => s.slice(2)),
      bandwidth_a: dlg.bwA || 0, bandwidth_b: dlg.bwB || 0,
      style: dlg.style,
    })
    toast.success('连线配置已保存')
    closeLinkDlg()
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

// 宏按钮/光标插入/两端指标选项加载/宏并入（slotBtns/insertMacro/macroText/mergeMacroMetrics/
// loadSeries/linkSeriesMerged）：迁至 TopoLinkDialog 子组件（watch dlg 触发，整改 R-7）

async function removeLink(dlg) {
  if (!dlg) return
  try {
    await api.deleteTopoLink(dlg.id)
    toast.success('连线已删除')
    closeLinkDlg()
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

// ---- 图信息编辑 ----
function openMapDlg() {
  mapDlg.value = {
    name: mapInfo.value.name || '',
    description: mapInfo.value.description || '',
    width: mapInfo.value.width || 1600,
    height: mapInfo.value.height || 900,
  }
}

async function saveMap() {
  const dlg = mapDlg.value
  if (!dlg?.name.trim()) {
    toast.error('名称不能为空')
    return
  }
  try {
    await api.updateTopoMap(props.id, dlg)
    toast.success('拓扑图信息已更新')
    mapDlg.value = null
    await load()
    fitCanvas() // 画布尺寸已变更，重新适配呈现新矩形
  } catch (e) {
    toast.error(e.message)
  }
}

// ---- 生命周期 ----
onMounted(async () => {
  // 沉浸式模式：画布全屏铺底、页面不滚动，导航常显毛玻璃悬浮（styles.css body.topo-immersive 规则）
  document.body.classList.add('topo-immersive')
  if (!auth.hasPerm('topology:read')) {
    error.value = '当前账号没有拓扑查看权限（topology:read）'
    return
  }
  buildGraph()
  await loadSidebar()
  await load()
  // 首次渲染后按逻辑画布矩形适配视野（后续刷新保持用户当前缩放/平移）
  setTimeout(() => fitCanvas(), 60)
  setupRefresh()
  try {
    sse = new EventSource('/api/stream')
    sse.addEventListener('status', (ev) => {
      try {
        const d = JSON.parse(ev.data)
        const node = (g.value?.nodes || []).find((n) => n.device_id === d.device_id)
        if (node && node.status === d.status) return
      } catch { /* 解析失败保守刷新 */ }
      if (editing.value) { sseDirty = true; return } // 编辑态不重绘，退出编辑后统一同步
      if (sseReloading) return
      sseReloading = true
      setTimeout(() => { sseReloading = false; load() }, 1000)
    })
  } catch { /* SSE 不可用退化为定时刷新 */ }
  resizeObs = new ResizeObserver(() => {
    const el = document.getElementById('topo-canvas')
    if (!graph || !el) return
    graph.setSize(el.clientWidth, el.clientHeight)
    fitCanvas() // 视口变化后保持逻辑画布矩形完整可见
  })
  const el = document.getElementById('topo-canvas')
  if (el) resizeObs.observe(el)
})

onBeforeUnmount(() => {
  document.body.classList.remove('topo-immersive')
  sse?.close()
  clearTimeout(refreshTimer)
  resizeObs?.disconnect()
  const el = document.getElementById('topo-canvas')
  el?.removeEventListener('click', onCardDomClick)
  el?.removeEventListener('pointerdown', onTopoPointerDown)
  el?.removeEventListener('pointermove', onTopoHoverMove)
  el?.removeEventListener('pointerleave', onTopoHoverLeave)
  window.removeEventListener('pointermove', onTopoPointerMove)
  window.removeEventListener('pointerup', onTopoPointerUp)
  graph?.destroy()
  graph = null
})

watch(refreshSec, setupRefresh)
</script>

<template>
  <div class="page topo-page" :class="{ editing }">
    <!-- 沉浸式页头：悬浮毛玻璃浮块（pointer-events 容器不拦截画布拖拽） -->
    <div class="page-head topo-head">
      <div class="head-left glass-float">
        <button class="icon-mini" title="返回拓扑图列表" @click="$router.push('/topology')">←</button>
        <h1>{{ mapInfo.name || '拓扑图' }}</h1>
        <span class="hint">{{ mapInfo.description }}</span>
        <button v-if="canManage" class="icon-mini" title="编辑图信息" @click="openMapDlg"><span style="font-size:12px">✎</span></button>
      </div>
      <div class="head-actions glass-float">
        <template v-if="editing">
          <button @click="showAdd = true">＋ 添加设备</button>
          <button @click="showAddImg = true">＋ 添加图片</button>
          <button :class="{ on: connecting }" @click="toggleConnecting">{{ connecting ? '取消连线' : '连线模式' }}</button>
          <button class="primary" @click="toggleEdit">完成编辑</button>
        </template>
        <button v-else-if="canManage" @click="toggleEdit">编辑拓扑</button>
      </div>
    </div>
    <p v-if="error" class="error-text topo-error">{{ error }}</p>

    <div id="topo-canvas" class="topo-canvas">
      <div class="chart-toolbar topo-toolbar glass-float">
        <span class="hint">刷新</span>
        <button v-for="s in [0, 10, 30, 60]" :key="s" :class="{ on: refreshSec === s }" @click="refreshSec = s">
          {{ s === 0 ? '关' : s + 's' }}
        </button>
        <button title="立即刷新" :class="{ spinning: loading }" @click="load">⟳</button>
        <button title="适配画布" @click="fitCanvas">⛶</button>
        <button v-if="canManage" title="依据 LLDP 邻居同步图面：生成设备间连线，并把未纳管邻居元素添加到图上（已有内容不动）" :disabled="autoBusy" @click="autoLldpLinks">LLDP 连线</button>
        <span class="hint">{{ zoomPct }}%</span>
        <span class="toolbar-divider" />
        <span class="legend-dot ok"></span><span>在线</span>
        <span class="legend-dot err"></span><span>不可达</span>
        <span class="legend-dot dim"></span><span>未知</span>
        <span class="hint toolbar-hint">{{ editing ? '拖拽移动（松手保存）· 点设备/图片改属性 · 连线模式点击两个元素建线' : '点击设备查看详情 · 悬停连线看两端指标 · 滚轮缩放 / 拖拽平移' }}</span>
      </div>
      <p v-if="loading && !g" class="hint" style="padding: 24px">拓扑加载中…</p>
      <div v-else-if="g && (g.nodes || []).length === 0" class="topo-empty">
        <p class="hint">画布还是空的</p>
        <div v-if="canManage" style="display: flex; gap: 8px">
          <button class="primary" @click="showAdd = true">＋ 添加第一台设备</button>
          <button @click="showAddImg = true">＋ 添加图片元素</button>
        </div>
        <p v-else class="hint">联系管理员添加设备元素</p>
      </div>
    </div>

    <!-- 添加设备 -->
    <Dialog :open="showAdd" title="添加设备到拓扑" persistent @close="showAdd = false">
      <form id="topo-add-form" novalidate @submit.prevent="addDevice">
        <label class="field"><span>设备</span>
          <DropdownSelect v-model="addDeviceId" :options="deviceOptions()" placeholder="选择要摆放的设备" />
        </label>
        <p class="hint">同一设备在一张图中只能摆放一次；加入后可拖拽到目标位置、指定图标。</p>
      </form>
      <template #actions>
        <button type="button" @click="showAdd = false">取消</button>
        <button type="submit" form="topo-add-form" class="primary" style="margin-left: 8px">添加</button>
      </template>
    </Dialog>

    <!-- 添加图片元素（不关联设备的图形标注，Zabbix image 节点同款思路） -->
    <Dialog :open="showAddImg" title="添加图片元素到拓扑" persistent @close="showAddImg = false">
      <form id="topo-addimg-form" novalidate @submit.prevent="addImage">
        <label class="field"><span>图片</span><TopoIconPicker v-model="addImageIcon" /></label>
        <label class="field"><span>显示标签（选填）</span><input v-model="addImageLabel" placeholder="如：Internet 出口" /></label>
        <p class="hint">图片元素不关联设备、不参与采集，仅作图形标注，可与设备/其他图片互相连线。新图片请先到「设置 → 拓扑图标管理」导入。</p>
      </form>
      <template #actions>
        <button type="button" @click="showAddImg = false">取消</button>
        <button type="submit" form="topo-addimg-form" class="primary" style="margin-left: 8px">添加</button>
      </template>
    </Dialog>

    <!-- 元素属性（连线管理：Zabbix Maps 风格——连线在元素属性中增删改，画布点线仅辅助入口）
         （整改 R-7：迁至 TopoNodeDialog 子组件，保存/移除/连线操作 emit 父级） -->
    <TopoNodeDialog
      :dlg="nodeDlg"
      :nodes="g?.nodes || []"
      :links="g?.links || []"
      @close="nodeDlg = null"
      @save="saveNode"
      @remove="removeNode"
      @open-link="openLinkDlg"
      @add-link="addNodeLink"
      @remove-link="removeNodeLink"
    />

    <!-- 连线配置（线上指标：两端合并多选 + 命名宏标签 + 带宽利用率着色）
         （整改 R-7：迁至 TopoLinkDialog 子组件，宏按钮/系列加载/宏并入随迁） -->
    <TopoLinkDialog :dlg="linkDlg" @close="closeLinkDlg" @save="saveLink" @remove="removeLink" />

    <!-- 连线详情（查看模式，只读）：迁至 TopoLinkInfoDialog 子组件（整改 R-7） -->
    <TopoLinkInfoDialog :info="infoDlg" @close="infoDlg = null" />

    <!-- 未纳管设备面板：图上未纳管邻居元素（「LLDP 连线」添加的灰色元素，
         虚线随邻居快照动态生成）点击卡片弹出；提供一键纳管入口
         （整改 R-7：迁至 TopoExtDeviceDialog 子组件） -->
    <TopoExtDeviceDialog :ext="extDlg" @close="extDlg = null" @add="addExternalDevice" />

    <!-- 图信息 -->
    <Dialog :open="!!mapDlg" title="拓扑图信息" persistent @close="mapDlg = null">
      <form id="topo-map-form" novalidate @submit.prevent="saveMap">
        <label class="field"><span>名称</span><input v-model="mapDlg.name" required /></label>
        <label class="field"><span>描述</span><input v-model="mapDlg.description" placeholder="选填" /></label>
        <div class="field-row">
          <label class="field"><span>画布宽</span><input v-model.number="mapDlg.width" type="number" min="400" max="8000" /></label>
          <label class="field"><span>画布高</span><input v-model.number="mapDlg.height" type="number" min="300" max="8000" /></label>
        </div>
      </form>
      <template #actions>
        <button type="button" @click="mapDlg = null">取消</button>
        <button type="submit" form="topo-map-form" class="primary" style="margin-left: 8px">保存</button>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
.head-left { display: flex; align-items: center; gap: 8px; min-width: 0; }
.head-left h1 { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.head-left .hint { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 300px; }
.head-actions { display: flex; align-items: center; gap: 8px; }
.head-actions button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.icon-mini { padding: 4px 8px; font-size: 14px; line-height: 1; }
/* —— 沉浸式布局：画布全屏铺底，页头/工具条悬浮毛玻璃（背景跟随主题 --bg） —— */
.topo-page { position: fixed; inset: 0; padding: 0; max-width: none; margin: 0; overflow: hidden; background: var(--bg); }
.glass-float {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 8px 12px;
  background: var(--glass-bg);
  backdrop-filter: blur(20px) saturate(1.6);
  -webkit-backdrop-filter: blur(20px) saturate(1.6);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  box-shadow: var(--shadow-md);
}
.topo-head {
  position: absolute; top: 66px; left: 14px; right: 14px; z-index: 5;
  display: flex; align-items: flex-start; justify-content: space-between; gap: 10px;
  pointer-events: none;
}
.topo-head .glass-float { pointer-events: auto; }
.topo-toolbar {
  position: absolute; left: 14px; bottom: 14px; z-index: 2;
  max-width: min(880px, calc(100vw - 28px));
  pointer-events: auto;
}
.chart-toolbar { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
/* 错误提示浮条（load 失败） */
.topo-error {
  position: absolute; top: 66px; left: 50%; transform: translateX(-50%); z-index: 6;
  margin: 0; padding: 7px 14px;
  background: var(--glass-bg); backdrop-filter: blur(20px) saturate(1.6); -webkit-backdrop-filter: blur(20px) saturate(1.6);
  border: 1px solid var(--border); border-radius: var(--radius);
}
@media (max-width: 768px) {
  /* 移动端 header 两行高 ≈88px，浮块整体下移避开 */
  .topo-head { top: 100px; left: 10px; right: 10px; }
  .head-left .hint { display: none; }
  .topo-toolbar { left: 10px; right: 10px; bottom: 10px; max-width: none; }
  .topo-toolbar .toolbar-hint { display: none; }
}
.chart-toolbar button { padding: 2px 10px; font-size: 12px; height: 26px; border-radius: calc(var(--radius) - 4px); }
/* 立即刷新反馈：加载期间图标持续旋转（与设备详情页/平铺卡片页一致） */
.chart-toolbar button.spinning { color: var(--accent); pointer-events: none; animation: refresh-spin 0.8s linear infinite; }
@keyframes refresh-spin { to { transform: rotate(360deg); } }
.chart-toolbar button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.toolbar-divider { width: 1px; height: 16px; background: var(--border); margin: 0 4px; }
.legend-dot { width: 9px; height: 9px; border-radius: 50%; display: inline-block; flex: none; }
.legend-dot.ok { background: #34d399; }
.legend-dot.err { background: #f87171; }
.legend-dot.dim { background: #9ca3af; }
.legend-dot + span { font-size: 12px; color: var(--text-dim); }
/* 画布全屏铺底，背景跟随主题 --bg（用户要求：暂不固定深色） */
.topo-canvas { position: absolute; inset: 0; background: var(--bg); overflow: hidden; }
.topo-empty { position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; }
</style>

<style>
/* 拓扑编辑器专有全局样式。节点卡片/tooltip 公共样式（.tnode/.tn-lb/.ttip/.topo-tip 等）
   已抽到 components/topo/topoNodeStyles.css（整改 R-7，与只读小组件 TopoCanvas 共用）。 */
/* 未纳管邻居元素：灰态语义（虚线描边 + 徽标；连线同为虚线，由后端随邻居快照动态生成） */
.tnode.tn-ext { border: 1px dashed rgba(148, 163, 184, 0.5); border-radius: 12px; opacity: 0.88; }
.tn-ext-tag { font-size: 10px; color: #94a3b8; border: 1px dashed #64748b; border-radius: 4px; padding: 0 5px; line-height: 1.6; background: rgba(148, 163, 184, 0.08); }

/* tooltip 行末 span 弱化（历史规则：原匹配两端设备名回退行的第二设备名；编辑器 tooltip
   不渲染该行，行末 .ttip-metric 已为同色，规则保留兜底） */
.ttip > .ttip-row span:last-child { color: #94a3b8; }

/* 编辑态：DOM 层拖拽（onTopoPointerDown），卡片显示抓手光标并禁用触控默认行为；
   连线模式起点设备以黄色虚线框高亮（markLinkFrom 切换 link-from 类） */
.topo-page.editing .tnode { cursor: grab; touch-action: none; }
.topo-page.editing .tnode:active { cursor: grabbing; }
.tnode.link-from { outline: 2px dashed #fbbf24; outline-offset: 5px; border-radius: 10px; }
</style>
