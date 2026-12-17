// cardLayout：设备详情页卡片网格布局的纯函数与常量（R-7 从 DeviceDetail.vue 抽出）。
// 只依赖入参，不读组件状态：原实现读组件内 ref（neighbors/gridCards/pseudoDeviceKey）
// 的地方统一改为传参，行为等价。

export const COLS = 12
export const ROW_H = 30

// 各类型默认尺寸（格数）：统计类小卡一排放多个，chart 半宽，table/热图全宽。
// 设备详情页卡片默认尺寸表（行高 30px 量化）。
export const CARD_SIZES = {
  device: { w: 12, h: 3,  minW: 6, minH: 2 },
  sysinfo:{ w: 12, h: 6,  minW: 4, minH: 3 },
  chart:  { w: 6,  h: 11, minW: 3, minH: 6 },
  table:  { w: 12, h: 10, minW: 4, minH: 4 },
  stat:   { w: 3,  h: 4,  minW: 2, minH: 3 },
  ratio:  { w: 3,  h: 4,  minW: 2, minH: 3 },
  rate:   { w: 3,  h: 4,  minW: 2, minH: 3 },
  uptime: { w: 12, h: 7,  minW: 6, minH: 4 },
  neighbors: { w: 12, h: 8, minW: 6, minH: 4 },
}

// ---- 卡片内容自然高度（自动尺寸）----
// 表格卡高度由行数驱动：td 上下 padding 9×2 + 行文字 ≈36px，表头 ≈35px，
// 面板标题 + body 底部边距 ≈40px；封顶 12 数据行（超出内部滚动，防单卡吃满页面），
// 下限 CARD_SIZES.table.minH。其余类型内容形态稳定，沿用 CARD_SIZES 固定值。
export const TABLE_ROW_H = 36
export const TABLE_HEAD_H = 35
export const TABLE_CHROME_H = 40
export const TABLE_MAX_ROWS = 12

// cardKey 生成卡片唯一 key：同名不同类型卡片允许共存，
// 运行时按 name+type 索引数据，避免同名 chart/table 互相覆盖。
export function cardKey(card) {
  return `${card.name}|${card.type}`
}

// cardNaturalH(card, neighborsCount)：内容自然高度（自动尺寸模式）。
// neighborsCount 为 LLDP 邻居行数（邻居卡高度按行数驱动），由调用方传入。
export function cardNaturalH(card, neighborsCount = 0) {
  const size = CARD_SIZES[card?.type] || CARD_SIZES.chart
  // 表格类内容（table 卡 rows / LLDP 邻居行）按行数驱动高度
  const rowCount = card?.type === 'table' ? (card.rows || []).length
    : card?.type === 'neighbors' ? neighborsCount : 0
  if (rowCount === 0) return size.h
  const rows = Math.min(rowCount, TABLE_MAX_ROWS)
  const px = TABLE_HEAD_H + rows * TABLE_ROW_H + TABLE_CHROME_H
  return Math.max(size.minH, Math.min(14, Math.ceil(px / ROW_H)))
}

// flowLayout：流式默认布局：按卡片顺序从左到右摆放，放不下换行（Grafana 面板风格）。
export function flowLayout(cards, startY = 0, autoH = false, neighborsCount = 0) {
  const out = []
  let x = 0
  let y = startY
  let rowH = 0
  for (const c of cards) {
    const size = CARD_SIZES[c.type] || CARD_SIZES.chart
    const w = Math.min(size.w, COLS)
    // 自动尺寸模式：高度取内容自然值（表格行数驱动），否则用类型固定值
    const h = autoH ? cardNaturalH(c, neighborsCount) : size.h
    if (x + w > COLS) { // 换行
      y += rowH
      x = 0
      rowH = 0
    }
    out.push({ i: cardKey(c), x, y, w, h, minW: size.minW, minH: size.minH })
    x += w
    rowH = Math.max(rowH, h)
  }
  return { items: out, bottom: y + rowH }
}

// originalOrder 原始版式的卡片顺序（可编辑功能加入前的页面视觉顺序）：
// 设备信息 → 统计类一排 → 系统信息 → 图表全宽堆叠 → 表格 → 热图。
export function originalOrder(cards) {
  const list = Array.isArray(cards) ? cards : [] // 兜底：入参异常（如误传布尔）时不炸
  const pick = (t) => list.filter((c) => c.type === t)
  return [
    ...pick('device'),
    ...pick('stat'), ...pick('ratio'), ...pick('rate'),
    ...pick('sysinfo'),
    ...pick('chart'),
    ...pick('table'),
    ...pick('neighbors'),
    ...pick('uptime'),
  ]
}

// byWeight 组内按卡片权重降序（weight 越大越靠前，同权重保持模板定义顺序）。
export function byWeight(cards) {
  return [...cards].sort((a, b) => (b.weight || 0) - (a.weight || 0)) // 稳定排序：同权重保序
}

// defaultLayoutAll 原始版式默认布局（重置按钮与无保存布局时使用）：
// 统计类小卡一排等宽铺满，其余卡片全宽纵向堆叠——与最初不可编辑页面的排布一致。
// 设备默认版式（对齐主机 beszel 概览版式，重置按钮与无保存布局时使用）：
// 统计类小卡一排等宽 → 系统信息 → 图表卡**双列两行成对铺排**（孤张尾图全宽）→
// 表格与在线热图全宽收尾。组内按卡片权重降序，实现"负载/CPU/内存 → 进程/磁盘 →
// 网络接口 → 容器"的习惯顺序。autoH=true 时高度取内容自然值。
export function defaultLayoutAll(cards, autoH = false, neighborsCount = 0) {
  const list = Array.isArray(cards) ? cards : [] // 兜底：调用方漏传 cards 时不炸（历史 bug：布尔被当 cards）
  const ordered = byWeight(originalOrder(list))
  const out = []
  let y = 0
  const statLike = ordered.filter((c) => ['stat', 'ratio', 'rate'].includes(c.type))
  if (statLike.length) {
    // 一排等宽：每卡 12/n 格，末卡兜底余数；高度统一取行内最大自然值——
    // stat(5行内容) 与 ratio/rate(4行) 并排时不会出现参差（内容也不会被遮挡）
    const w = Math.floor(COLS / statLike.length)
    const hs = statLike.map((c) => Math.max(CARD_SIZES[c.type].minH, autoH ? cardNaturalH(c, neighborsCount) : CARD_SIZES[c.type].h))
    const rowH = Math.max(...hs)
    statLike.forEach((c, i) => {
      const isLast = i === statLike.length - 1
      out.push({
        i: cardKey(c), x: i * w, y,
        w: isLast ? COLS - w * (statLike.length - 1) : w,
        h: rowH, minW: CARD_SIZES[c.type].minW, minH: CARD_SIZES[c.type].minH,
      })
    })
    y += rowH
  }
  // 图表双列成对：左半张 x=0、右半张 x=6；奇数张的尾图全宽收行。
  // 在线热图（uptime）与系统信息同优先级：紧跟 sysinfo 之下、图表之前全宽，
  // 不再沉底——设备在线情况是概览信息，不是长尾内容。
  let chartIdx = 0
  const chartCount = ordered.filter((c) => c.type === 'chart').length
  const uptimeCards = ordered.filter((c) => c.type === 'uptime')
  let uptimeDone = false
  for (const c of ordered) {
    if (['stat', 'ratio', 'rate'].includes(c.type)) continue
    if (c.type === 'uptime') continue // 统一在系统信息之后插入
    const size = CARD_SIZES[c.type] || CARD_SIZES.chart
    const h = autoH ? cardNaturalH(c, neighborsCount) : size.h
    if (c.type === 'chart') {
      const soloTail = chartCount % 2 === 1 && chartIdx === chartCount - 1 // 奇数尾图全宽
      out.push({
        i: cardKey(c), x: soloTail ? 0 : chartIdx % 2 === 0 ? 0 : Math.min(size.w, 6),
        y, w: soloTail ? COLS : size.w, h, minW: size.minW, minH: size.minH,
      })
      chartIdx++
      if (soloTail || chartIdx % 2 === 0) y += h // 成对闭合或尾图后换行
    } else {
      // 图表行未闭合（奇数已放左半）却遇到非图表卡：先吸收该行高度
      if (chartIdx % 2 === 1) y += h
      out.push({ i: cardKey(c), x: 0, y, w: COLS, h, minW: size.minW, minH: size.minH })
      y += h
    }
    // 系统信息卡刚放下：紧跟插入在线热图（同优先级，全宽）
    if (c.type === 'sysinfo' && !uptimeDone) {
      for (const u of list.filter((x) => x.type === 'uptime')) {
        const us = CARD_SIZES.uptime
        const uh = autoH ? cardNaturalH(u, neighborsCount) : us.h
        out.push({ i: cardKey(u), x: 0, y, w: COLS, h: uh, minW: us.minW, minH: us.minH })
        y += uh
      }
      uptimeDone = uptimeCards.length > 0
    }
  }
  // 兜底：无系统信息卡（理论不发生，伪卡常驻）时热图追加到末尾
  if (!uptimeDone) {
    for (const u of uptimeCards) {
      const us = CARD_SIZES.uptime
      const uh = autoH ? cardNaturalH(u, neighborsCount) : us.h
      out.push({ i: cardKey(u), x: 0, y, w: COLS, h: uh, minW: us.minW, minH: us.minH })
      y += uh
    }
  }
  return out
}

// pinDeviceCard 把设备信息卡从布局中摘出重排到 y=0/全宽（保留用户可能自定义
// 的高度），顶部侵入的卡片整体下移其高；布局纵向压缩（verticalCompact）会
// 自动吸收产生的临时重叠。
export function pinDeviceCard(items, pseudoDeviceKey) {
  const dev = items.find((it) => it.i === pseudoDeviceKey)
  if (!dev) return items // 伪卡未注入（理论不发生）时保持原布局
  const devH = Math.max(dev.h || CARD_SIZES.device.h, CARD_SIZES.device.minH)
  // 与设备信息卡同高处（y < devH）的卡整体下移到设备卡之下；
  // 只动 y 不动 x——统计一排等宽卡的横向位置必须保留（x 归零会把整行摞成竖排）。
  const rest = items
    .filter((it) => it.i !== pseudoDeviceKey)
    .map((it) => (it.y < devH ? { ...it, y: it.y + devH } : it))
  return [{ ...dev, x: 0, y: 0, w: COLS }, ...rest]
}

// layoutCoordsEqual 仅比较四元坐标（x/y/w/h），用于 layout-updated 回防抖。
export function layoutCoordsEqual(a, b) {
  if (!a || !b || a.length !== b.length) return a === b
  const byKey = new Map(b.map((it) => [it.i, it]))
  for (const it of a) {
    const o = byKey.get(it.i)
    if (!o) return false
    for (const k of ['x', 'y', 'w', 'h']) {
      if ((it[k] ?? 0) !== (o[k] ?? 0)) return false
    }
  }
  return true
}

// 缩放结束的比例吸附（Grafana 面板风格）：接近常用列比例时自动精确对齐，
// 拖拽定位仍由网格原生整格吸附处理。
export const SNAP_W = [3, 4, 6, 8, 9, 12] // 1/4、1/3、1/2、2/3、3/4、全宽
