<script setup>
// TopoCanvas.vue：拓扑图只读查看组件（供总览页等嵌入复用）。
// 从 TopoMapView.vue 抽取查看态渲染核心（G6 5.x）：固定视图范围（= 编辑器逻辑画布
// 矩形，整框内容 contain 适配呈现）+ 连线实时指标 + 连线 tooltip + 悬停高亮 +
// 线型动画 + 定时刷新；编辑态（拖拽/连线/对话框）与自由平移缩放留在拓扑页。
// G6 5.1.1 的怪癖适配注释全部保留（样式合并序、id 命名空间、DOM 事件委托、相机 API 等）。
// （整改 R-7：连线标签宏渲染/节点卡片/tooltip 纯函数与悬停交互/画布居中抽到
// components/topo/，与拓扑编辑器共用；公共全局样式见 topoNodeStyles.css）
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Graph } from '@antv/g6'
import { api } from '../api/index.js'
import { edgeLabel, utilColorOf, topoNodeCard } from './topo/topoRender.js'
import { useTopoInteractions, centerCanvas } from './topo/useTopoInteractions.js'
import './topo/topoNodeStyles.css' // 节点卡片/tooltip 公共全局样式（编辑器专有规则在 TopoMapView.vue）

const props = defineProps({
  mapId: { type: Number, required: true }, // 拓扑图 id（topo_maps.id）
  interval: { type: Number, default: 30 }, // 自动刷新秒数（0 = 不自动刷新）
})
const emit = defineEmits(['node-click'])

const error = ref('')
const loading = ref(false)
const loaded = ref(false)
const rootEl = ref(null)
const canvasEl = ref(null)
const g = ref(null) // /graph 响应
const nodeCount = ref(0) // 节点数（0 时显示"该拓扑图暂无节点"）
const uploadedIcons = ref([]) // 导入图标（resolveTopoIcon 用）

let graph = null
let refreshTimer = null
let resizeObs = null

const mapInfo = () => g.value?.map || {}

// ---- 连线 tooltip + 悬停高亮（DOM 层自算命中）+ 线型动画：整改 R-7 抽到 useTopoInteractions ----
// 实现细节（G6 5.1 边命中与视觉错位、DOM 事实校准仿射映射）与卸载清理均在 composable 内。
// TopoCanvas 只读无编辑态（isEditing 恒 false）；无标签且无指标的连线也弹出
// （tipOpts.emptyEndpoints：两端设备名回退行，LibreNMS netmap 风格），编辑器不弹
const { onTopoHoverMove, onTopoHoverLeave, refreshEdgeAnims } = useTopoInteractions({
  getGraph: () => graph,
  getG: () => g,
  getEl: () => canvasEl.value,
  isEditing: () => false,
  tipOpts: { emptyEndpoints: true },
})

// ---- G6 构建（无布局：坐标即数据里的 x/y，静态呈现） ----
function buildGraph() {
  const el = canvasEl.value
  if (!el) return
  // DOM 尺寸即组件可视区；mapInfo.width/height 是逻辑画布（坐标系 + fitCanvas 适配目标）
  graph = new Graph({
    container: el,
    width: el.clientWidth,
    height: el.clientHeight,
    data: { nodes: [], edges: [] },
    node: {
      type: 'html',
      // options 级 style 覆盖数据级 style（getElementComputedStyle 合并序）：
      // html 节点尺寸必须在 options 层给出（卡片按 72×72 锚点渲染）
      style: {
        size: [72, 72],
        innerHTML: (d) => topoNodeCard(g.value, d.data || {}, uploadedIcons.value, { allowExt: false }),
      },
    },
    edge: {
      style: {
        // 着色优先级：利用率（配置了带宽上限）> 有值蓝 > 无值灰
        stroke: (d) => d.data?.color || (d.data?.hasVal ? '#38bdf8' : '#64748b'),
        lineWidth: (d) => (d.data?.style === 'thick' ? 4 : 2),
        increasedLineWidthForHitTesting: 12,
        // 静态线型在此渲染；flow/antline 给出基础虚线段，偏移由动画驱动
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
    // 固定视图范围（总览小组件）：视野恒等于逻辑画布矩形（编辑器虚线框内区域），
    // 不开放平移/缩放——细节查看走全页拓扑；编辑器内卡片移动/缩放后，刷新即
    // 在同一固定范围内呈现（Zabbix dashboard 地图小组件惯例）
    behaviors: [],
    // 逻辑画布网格背景：跟随相机平移/缩放（Zabbix/Weathermap 网格辅助惯例）
    plugins: [{
      type: 'grid-line',
      size: 40,
      stroke: 'rgba(128, 150, 180, 0.13)',
      border: false,
      follow: { translate: true, zoom: true },
    }],
  })
  // G6 5.1.1 html 节点渲染为真实 DOM 卡片（.tnode），覆盖在 canvas 之上并截获 pointer
  // 事件——节点点击走 DOM 事件委托（查看态：emit node-click 供宿主页下钻设备详情）
  el.addEventListener('click', onCardDomClick)
  el.addEventListener('pointermove', onTopoHoverMove)
  el.addEventListener('pointerleave', onTopoHoverLeave)
  graph.on('aftertransform', () => {
    // aftertransform 在图初始化期即会触发，此时 getZoom() 可能抛 TypeError，判空回退 1
    const z = graph.context?.viewport ? graph.getZoom() : 1
    // --topo-invz = 1/zoom：节点标签字号反缩放（CSS calc 引用），缩放时屏显字号恒定可读
    canvasEl.value?.style.setProperty('--topo-invz', String(z > 0 ? 1 / z : 1))
    // 平移/缩放后旧的悬停命中失效，立即收起（无悬停时为幂等空操作）
    onTopoHoverLeave()
  })
  graph.on('afterrender', refreshEdgeAnims) // render 重建图形实例后重新抓取动画边
}

// 卡片 DOM 点击委托：设备节点 emit node-click(deviceId)，图片元素忽略
function onCardDomClick(e) {
  const card = e.target?.closest?.('.tnode')
  if (!card?.dataset.nodeId) return
  const node = (g.value?.nodes || []).find((n) => String(n.id) === card.dataset.nodeId)
  if (node?.device_id) emit('node-click', node.device_id)
}

function applyData(data) {
  if (!graph) return
  // 逻辑画布边界（虚线框）不在查看态渲染：总览小组件只呈现设备/图片/连线，
  // 编辑辅助参考线留在全页编辑器（Zabbix 惯例：边界/网格仅编辑器显示）
  const w = mapInfo().width || 1600, h = mapInfo().height || 900
  // 只读组件：越界节点仅本地钳制显示，不回写坐标（写操作留在拓扑编辑页）
  const margin = 80
  const nodes = (data?.nodes || []).map((n) => {
    let { x, y } = n
    if (Number.isFinite(x) && Number.isFinite(y) && (x < margin || x > w - margin || y < margin || y > h - margin)) {
      x = Math.min(Math.max(x, margin), w - margin)
      y = Math.min(Math.max(y, margin), h - margin)
    }
    return {
      id: String(n.id),
      data: { id: n.id, deviceId: n.device_id, nodeType: n.node_type || 'device', name: n.name, host: n.host, status: n.status, label: n.label, icon: n.icon, subLabel: n.sub_label },
      style: { x, y },
    }
  })
  const edges = (data?.links || []).map((l) => {
    const v = data?.values?.[String(l.id)] || {}
    const vals = [...(v.a?.values || []), ...(v.b?.values || [])]
    return {
      // G6 节点/边共用 id 命名空间：边 id 加 l 前缀，避免与节点自增 id 撞号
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
  graph.setData({ nodes, edges })
  graph.render()
}

// ---- 数据加载 ----
async function load() {
  loading.value = true
  error.value = ''
  try {
    g.value = await api.topoGraph(String(props.mapId))
    nodeCount.value = (g.value?.nodes || []).length
    applyData(g.value)
    loaded.value = true
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

// fitCanvas：把逻辑画布矩形（= 编辑器虚线框范围）缩放居中适配视口——固定视图范围，
// 整框内容完整呈现（contain 适配，Zabbix dashboard 地图小组件惯例），边缘内容不裁剪、
// 视野不随内容分布漂移；弃用 fitView（其按内容 bbox 适配，卡片增删/移动会改变视野）。
// zoom 上下限防极端比例
let fitting = false
async function fitCanvas() {
  if (!graph || fitting) return
  fitting = true
  try {
    const el = canvasEl.value
    if (!el || !el.clientWidth) return
    const w = mapInfo().width || 1600, h = mapInfo().height || 900
    // contain 适配：zoom = 容器/画布 取小者，逻辑画布矩形完整落入视口并居中，
    // 长边方向留白（网格背景），编辑器内卡片移动/缩放不影响该固定范围
    const zoom = Math.min(8, Math.max(0.05, Math.min(el.clientWidth / w, el.clientHeight / h)))
    // 显式禁用动画：默认动画的视口操作会被后续 setData（定时刷新）打断，缩放停在起点失效
    graph.zoomTo(zoom, false)
    el.style.setProperty('--topo-invz', String(1 / zoom))
    await centerCanvas(graph, el, w, h)
  } finally {
    fitting = false
  }
}

function setupRefresh() {
  clearTimeout(refreshTimer)
  if (props.interval > 0) {
    refreshTimer = setTimeout(function tick() {
      load().finally(() => {
        if (props.interval > 0) refreshTimer = setTimeout(tick, props.interval * 1000)
      })
    }, props.interval * 1000)
  }
}

function restartTimer() {
  clearTimeout(refreshTimer)
  setupRefresh()
}

watch(() => props.mapId, () => { load().then(fitCanvas) })
watch(() => props.interval, restartTimer)

onMounted(async () => {
  buildGraph()
  try { uploadedIcons.value = await api.topoIcons() } catch { /* 图标列表失败不阻塞 */ }
  await load()
  // 首次渲染后按逻辑画布矩形适配视野（后续刷新保持用户当前缩放/平移）
  setTimeout(() => fitCanvas(), 60)
  setupRefresh()
  // 容器尺寸变化（网格卡片拖拽缩放/窗口缩放）→ 同步图尺寸并重新适配
  resizeObs = new ResizeObserver(() => {
    const el = canvasEl.value
    if (!graph || !el) return
    if (el.clientWidth && el.clientHeight) graph.setSize(el.clientWidth, el.clientHeight)
    fitCanvas()
  })
  if (canvasEl.value) resizeObs.observe(canvasEl.value)
})

onBeforeUnmount(() => {
  // 动画 rAF 与 tooltip 弹层清理在 useTopoInteractions 内部（整改 R-7）
  clearTimeout(refreshTimer)
  resizeObs?.disconnect()
  const el = canvasEl.value
  el?.removeEventListener('click', onCardDomClick)
  el?.removeEventListener('pointermove', onTopoHoverMove)
  el?.removeEventListener('pointerleave', onTopoHoverLeave)
  graph?.destroy()
  graph = null
})
</script>

<template>
  <div ref="rootEl" class="topo-widget">
    <div ref="canvasEl" class="topo-widget-canvas"></div>
    <div v-if="error" class="topo-widget-note">加载失败：{{ error }}</div>
    <div v-else-if="loading && !loaded" class="topo-widget-note">拓扑加载中…</div>
    <div v-else-if="loaded && nodeCount === 0" class="topo-widget-note">该拓扑图暂无节点</div>
  </div>
</template>

<style scoped>
.topo-widget { position: relative; width: 100%; height: 100%; overflow: hidden; background: var(--bg); }
.topo-widget-canvas { position: absolute; inset: 0; background: var(--bg); overflow: hidden; }
.topo-widget-note {
  position: absolute; top: 50%; left: 50%; transform: translate(-50%, -50%);
  color: var(--text-dim); font-size: 12.5px; pointer-events: none;
  background: var(--glass-bg, rgba(11,18,32,0.6)); padding: 6px 14px; border-radius: var(--radius);
}
</style>
