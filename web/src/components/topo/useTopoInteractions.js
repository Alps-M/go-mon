// useTopoInteractions.js：拓扑连线 tooltip + 悬停高亮 + 线型动画 composable
// （整改 R-7 从 TopoMapView.vue / TopoCanvas.vue 抽出去重，实现以 TopoMapView 为基准）。
// 另导出独立函数 centerCanvas（两宿主完全一致的画布平移居中）。
import { onBeforeUnmount } from 'vue'
import { edgeTipHTML } from './topoRender.js'

// ---- 连线 tooltip + 悬停高亮（DOM 层自算命中，绕开 G6 hit testing）----
// G6 5.1 相机缩放后（fitCanvas → zoom<1）边命中区域与视觉渲染错位：命中点偏离线体、
// 偏移随布局/缩放漂移，标签处更是命中不到——边悬停事件（pointerover/move/out）均不可靠。
// 改为容器 DOM pointermove 自算命中：鼠标 client 坐标先经 clientToWorld 转世界坐标，
// 再对每条连线做点到线段距离判定（阈值 10/zoom，屏幕上恒为 10px）。
// tooltip 仍挂 body 的 fixed 弹层用原生 clientX/Y 跟随鼠标；高亮走 setElementState 手动切换
// （state.active 样式见宿主 Graph edge.state）。样式 .topo-tip 见 topoNodeStyles.css
//
// 参数（均为 getter/函数，避免耦合宿主组件具体形态）：
// - getGraph()：G6 Graph 实例 getter（宿主的 let graph 变量）
// - getG()：/graph 响应 ref getter（g.value.nodes/links/values）
// - getEl()：画布容器元素 getter（编辑器 = #topo-canvas；小组件 = 自身 ref）
// - isEditing()：是否编辑态（编辑/拖拽中不显示 tooltip；只读小组件传 () => false）
// - tipOpts：传给 edgeTipHTML 的 opts（TopoCanvas 传 { emptyEndpoints: true }：
//   无标签且无指标的连线也显示两端设备名回退行；编辑器不传，此类连线不弹出）
export function useTopoInteractions({ getGraph, getG, getEl, isEditing = () => false, tipOpts = null }) {
  const emptyEndpoints = !!(tipOpts && tipOpts.emptyEndpoints)
  let tipEl = null
  let tipEdgeId = null
  let hoverEdgeId = null
  function hideEdgeTip() {
    tipEl?.remove()
    tipEl = null
    tipEdgeId = null
  }
  // 鼠标 client → 世界坐标。G6 5.1.1 的 getCanvasByClient 走 camera landmark 机制：运行时
  // 相机 position 读数为 null，viewport2Canvas 用的相机逆变换与实际渲染矩阵系统性脱节
  // （centerCanvas 注释同证：相机平移 API 全部失效，只能 setPosition + DOM 实测渲染原点），
  // 故弃用之，改用「DOM 事实校准」的仿射映射——节点卡片盒中心即节点锚点（centerCanvas 实测），
  // 配合 getNodeData 世界坐标与 getZoom（与渲染一致，centerCanvas 公式同源），每次
  // pointermove 实时解算：world = (client − 卡片DOM中心) / zoom + 卡片世界坐标
  function clientToWorld(clientX, clientY) {
    const graph = getGraph()
    if (!graph || !graph.context?.canvas) return null
    const card = getEl()?.querySelector('.tnode[data-node-id]')
    if (!card) return null
    try {
      const z = graph.getZoom?.() || 1
      const datum = graph.getNodeData(card.dataset.nodeId)
      const wx = datum?.style?.x, wy = datum?.style?.y
      if (wx == null || wy == null) return null
      const r = card.getBoundingClientRect()
      return { x: (clientX - r.left - r.width / 2) / z + wx, y: (clientY - r.top - r.height / 2) / z + wy }
    } catch { /* 初始化窗口期 getZoom/getNodeData 可能异常，静默跳过 */ }
    return null
  }
  function distToSegment(px, py, a, b) {
    const dx = b[0] - a[0], dy = b[1] - a[1]
    const len2 = dx * dx + dy * dy
    const t = len2 ? Math.max(0, Math.min(1, ((px - a[0]) * dx + (py - a[1]) * dy) / len2)) : 0
    return Math.hypot(a[0] + t * dx - px, a[1] + t * dy - py)
  }
  function pickEdge(wx, wy) {
    // getElementPosition 返回 [x, y, z]（世界坐标），与 clientToWorld 输出同一坐标系；
    // getZoom 依赖 context.viewport（初始化期同样未挂载），判空回退 1（同 aftertransform 先例）
    const graph = getGraph()
    const g = getG()
    const z = graph?.context?.viewport ? (graph.getZoom?.() || 1) : 1
    let best = null, bestD = Infinity
    for (const l of g.value?.links || []) {
      const a = graph?.getElementPosition?.(String(l.node_a))
      const b = graph?.getElementPosition?.(String(l.node_b))
      if (!a || !b) continue
      const d = distToSegment(wx, wy, a, b)
      if (d < bestD) { bestD = d; best = l }
    }
    return bestD <= 10 / z ? best : null
  }
  function setEdgeHover(l) {
    const graph = getGraph()
    const id = `l${l.id}`
    if (hoverEdgeId === id) return
    clearEdgeHover()
    hoverEdgeId = id
    try { graph?.setElementState?.(id, ['active']) } catch { /* 图重建后旧元素可能已不存在 */ }
  }
  function clearEdgeHover() {
    const graph = getGraph()
    if (!hoverEdgeId) return
    try { graph?.setElementState?.(hoverEdgeId, []) } catch { /* 同上 */ }
    hoverEdgeId = null
  }
  function showEdgeTipAt(l, e) {
    // 无标签且未配置任何指标的连线没有可展示内容，不弹出（emptyEndpoints 模式例外：
    // 显示两端设备名回退行，见 edgeTipHTML，TopoCanvas 只读小组件行为）
    if (!l || (!emptyEndpoints && !l.label && !(l.metrics_a || []).length && !(l.metrics_b || []).length)) { hideEdgeTip(); return }
    // 换线才重建 DOM（Network Weathermap NG 同款优化）：pointermove 高频触发，
    // hover 同一条线期间只更新位置不重排内容，避免每次移动都重建
    const g = getG()
    const id = `l${l.id}`
    if (tipEdgeId !== id || !tipEl) {
      const v = g.value?.values?.[String(l.id)] || {}
      const find = (nid) => (g.value?.nodes || []).find((n) => n.id === nid)
      if (!tipEl) {
        tipEl = document.createElement('div')
        tipEl.className = 'topo-tip'
        document.body.appendChild(tipEl)
      }
      tipEl.innerHTML = edgeTipHTML(g.value, l, v, find(l.node_a), find(l.node_b), tipOpts || {})
      tipEdgeId = id
    }
    moveEdgeTipAt(e)
  }
  function moveEdgeTipAt(e) {
    if (!tipEl) return
    const r = tipEl.getBoundingClientRect()
    // 默认右下角跟随鼠标（14px 偏移），近视口右/下边缘时翻到左/上侧防裁切
    const x = e.clientX + 14 + r.width > window.innerWidth - 8 ? e.clientX - r.width - 14 : e.clientX + 14
    const y = e.clientY + 14 + r.height > window.innerHeight - 8 ? e.clientY - r.height - 14 : e.clientY + 14
    tipEl.style.left = `${Math.max(8, x)}px`
    tipEl.style.top = `${Math.max(8, y)}px`
  }
  // 容器 pointermove 处理（具名以便卸载时解绑）。节点卡片是覆盖在 canvas 上的真实 DOM
  // 且事件不冒泡回 canvas（e.target 停在 .tnode），编辑态/按住拖拽（平移画布或节点）时
  // 一律清除，避免拖拽中 tooltip/高亮闪烁
  function onTopoHoverMove(e) {
    if (isEditing() || e.buttons || e.target?.closest?.('.tnode')) { clearEdgeHover(); hideEdgeTip(); return }
    // 初始化窗口期（render 未完成 / 无节点卡片）无法校准，静默跳过，完成后自然恢复
    const c = clientToWorld(e.clientX, e.clientY)
    if (!c) { clearEdgeHover(); hideEdgeTip(); return }
    const l = pickEdge(c.x, c.y)
    if (l) { setEdgeHover(l); showEdgeTipAt(l, e) }
    else { clearEdgeHover(); hideEdgeTip() }
  }
  function onTopoHoverLeave() {
    clearEdgeHover()
    hideEdgeTip()
  }

  // ---- 动态连线样式（动画样式集合，其余样式为静态线型） ----
  // G6 5.1 无稳定的边动画公开 API，用 rAF tick 直接改 keyShape 属性（setAttribute 自动标脏重绘）。
  // render 会重建图形实例，afterrender 事件里重新抓取（refreshEdgeAnims）
  const ANIM_STYLES = new Set(['flow', 'antline', 'pulse', 'blink', 'rainbow'])
  let animEdges = new Map() // edgeId -> { key, style }
  let animRAF = 0
  let animT0 = 0
  function edgeAnimTick(t) {
    if (!animT0) animT0 = t
    const sec = (t - animT0) / 1000
    animEdges.forEach(({ key, style }) => {
      if (style === 'flow') key.setAttribute('lineDashOffset', -((sec * 30) % 20))
      else if (style === 'antline') key.setAttribute('lineDashOffset', -((sec * 45) % 10))
      else if (style === 'blink') key.setAttribute('opacity', (sec * 2.5) % 1 < 0.5 ? 0.15 : 1)
      else if (style === 'rainbow') key.setAttribute('stroke', `hsl(${(sec * 36) % 360} 85% 60%)`)
      else key.setAttribute('opacity', 0.55 + 0.45 * Math.sin(sec * 2.4)) // pulse
    })
    animRAF = animEdges.size ? requestAnimationFrame(edgeAnimTick) : 0
  }
  function refreshEdgeAnims() {
    const graph = getGraph()
    const g = getG()
    animEdges.clear()
    for (const l of g.value?.links || []) {
      const st = l.style || 'solid'
      if (!ANIM_STYLES.has(st)) continue
      // G6 5.1 内部 API：ElementController 挂在 context.element（非 elementController）
      const ele = graph?.context?.element?.getElement(`l${l.id}`)
      const key = ele?.shapeMap?.key
      if (key) animEdges.set(String(l.id), { key, style: st })
    }
    if (animEdges.size && !animRAF) { animT0 = 0; animRAF = requestAnimationFrame(edgeAnimTick) }
  }

  // 卸载清理：动画 rAF 与 tooltip 弹层（宿主 onBeforeUnmount 不再重复处理）
  onBeforeUnmount(() => {
    if (animRAF) cancelAnimationFrame(animRAF)
    animRAF = 0
    animEdges.clear()
    hideEdgeTip()
  })

  return {
    hideEdgeTip, showEdgeTipAt, moveEdgeTipAt,
    clientToWorld, pickEdge, setEdgeHover, clearEdgeHover,
    onTopoHoverMove, onTopoHoverLeave,
    ANIM_STYLES, refreshEdgeAnims,
  }
}

// 画布平移居中。G6 5.1.1 常规平移 API 均不可用（实测）：translateTo 走 landmark 流程，而运行时
// 相机 position x/y 读数为 null 致其静默无效；pan 因 vec3.clone(null) 直接抛错。唯一可靠写入是
// 相机 setPosition，其渲染原点满足 origin = C − position×zoom（C 为本页常数）——故两步定位：
// ① setPosition(0,0) 令 origin=C，等一帧渲染后用任一节点卡片 DOM 实测 C（卡片盒中心=节点锚点）；
// ② 解 position* 使 origin = 视口中心 − 画布半尺寸×zoom，画布矩形精确居中。
// 空图无卡片锚点时仅缩放不平移
export async function centerCanvas(graph, el, w, h) {
  const cam = graph.context?.viewport?.camera
  const z = graph.getZoom()
  if (!cam || !z) return
  const card = [...el.querySelectorAll('.tnode[data-node-id]')].find((c) => c.dataset.nodeId)
  let datum = null
  if (card) {
    try { datum = graph.getNodeData(card.dataset.nodeId) } catch { /* 锚点失效则跳过平移 */ }
  }
  if (!datum?.style || datum.style.x == null || datum.style.y == null) return
  const raf = () => new Promise((r) => requestAnimationFrame(() => r()))
  cam.setPosition(0, 0, 500) // 渲染原点 → C
  await raf()
  await raf()
  const cr = card.getBoundingClientRect()
  const er = el.getBoundingClientRect()
  const cx = cr.x + cr.width / 2 - er.x - datum.style.x * z
  const cy = cr.y + cr.height / 2 - er.y - datum.style.y * z
  const px = (cx + (w / 2) * z - el.clientWidth / 2) / z
  const py = (cy + (h / 2) * z - el.clientHeight / 2) / z
  cam.setPosition(px, py, 500) // 渲染原点 → 视口中心 − 画布半尺寸×zoom
  await raf()
}
