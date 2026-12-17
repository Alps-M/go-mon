<script setup>
// UPlotChart 封装 uPlot，对齐 Beszel 的图表形态：
// 渐变面积填充、右侧 y 轴、淡网格、联动式图例（色点 + 名称 + 实时值）、
// hover 光标联动、主题配色跟随。
// props.series 元素：{ label, color?, points: [{ts(unix 秒), v}] }
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import uPlot from 'uplot'

const props = defineProps({
  series: { type: Array, default: () => [] },
  // revealKey：绘制显现动画触发器。父组件在主动刷新（首载/手动刷新/切时间段/缩放）后递增，
  // 本组件播放 0.4s 从左到右擦除显现；自动刷新不递增则静默 setData（避免持续闪烁干扰判读）
  revealKey: { type: Number, default: 0 },
  yFormat: { type: String, default: 'auto' }, // auto | bps | percent | count
  height: { type: Number, default: 240 },
  // fill：填满模式——画布高度取容器实测高度（flex 撑满卡片内容区），
  // 而非固定 props.height。用于详情页图表卡：卡片多高图表就多高，
  // 消除固定 240px 画布在更高卡片下方的空白带（ResizeObserver 跟随重设）。
  fill: { type: Boolean, default: false },
  area: { type: Boolean, default: true }, // 渐变面积填充
})
// zoom: 图表内拖选一段后触发 {from, to}（unix 秒）；双击图表触发 null（重置）
const emit = defineEmits(['zoom'])
const container = ref(null)
const empty = ref(true)
const initError = ref('')
const hoverIdx = ref(null) // 光标所在数据点索引（null=未悬停，显示 last 值）
let chart = null
let resizeObserver = null
let builtXs = [] // 最近一次构建的共享 x 数组（hover 时间取值用）
let builtVals = [] // 每个 series 对齐到共享 x 的值数组（hover 取值用，索引 = hoverIdx）
let builtSig = '' // 最近一次实例构建时的结构签名（见 seriesSig）
const SERIES_COLORS = ['#3b82f6', '#34d399', '#fbbf24', '#f87171', '#a78bfa', '#22d3ee']

// 平滑曲线：uPlot 官方内置 paths.spline（monotoneCubic，Fritsch-Carlson 单调
// 三次插值），Grafana 的 smooth 线型即同源同款（grafana-ui UPlotSeriesBuilder
// 直接引用 uPlot.paths.spline）。单调插值在局部极值点强制水平切线，数学上保证
// 曲线不过冲——不画出超出数据范围的假峰/鼓包，这正是 Catmull-Rom 系算法在
// 尖峰流量数据上"显示不自然"的根源；官方实现还自动处理：spanGaps:true 时跳过
// null 点硬连线，series.fill 渐变面积由内部 Path2D(stroke) 生成。
function seriesSig() {
  return props.series
    .map((s) => `${s.label}|${s.color || ''}|${s.smooth ? 1 : 0}|${s.stats ? 1 : 0}|${s.minmax ? 1 : 0}`)
    .join(';') + `#${props.yFormat}#${props.height}#${props.area ? 1 : 0}`
}

// hoverTime：悬停时图例"当前"列头显示光标时间
const hoverTime = computed(() => {
  if (hoverIdx.value == null || builtXs.length === 0) return ''
  const ts = builtXs[hoverIdx.value]
  return ts != null ? fmtHoverTime(ts) : ''
})

// legendRows：自绘表格图例（Grafana 风格）。
// 每行一条 series：名称 | 当前值（悬停时为光标值，否则 last）| min | max | avg | last。
// max/avg/last 列仅在任一 series 配置 stats 时显示；
// minmax 开启且数据为趋势源（点带 lo/hi）时，min/max 展示底层样本极值（不绘制走带）。
const legendRows = computed(() => {
  const showStats = props.series.some((s) => s.stats)
  const showMin = props.series.some((s) => s.minmax && (s.points || []).some((p) => p.lo != null))
  return {
    showStats,
    showMin,
    rows: props.series.map((s, i) => {
      const vals = (s.points || []).map((p) => p.v).filter((v) => v != null && !Number.isNaN(v))
      const last = vals.length > 0 ? vals[vals.length - 1] : null
      // minmax：趋势源的底层样本极值（lo=min/hi=max 聚合列）；无趋势数据时回退折线极值
      const los = s.minmax ? (s.points || []).map((p) => p.lo).filter((v) => v != null) : []
      const his = s.minmax ? (s.points || []).map((p) => p.hi).filter((v) => v != null) : []
      const minVal = los.length > 0 ? Math.min(...los) : (vals.length > 0 ? Math.min(...vals) : null)
      const maxVal = his.length > 0 ? Math.max(...his) : (vals.length > 0 ? Math.max(...vals) : null)
      // 悬停时显示光标处数值，否则显示最新值
      // 悬停时从对齐后的数据数组取光标处的值（hoverIdx 是共享 x 数组的索引）
      let current = last
      if (hoverIdx.value != null && builtVals[i] && hoverIdx.value < builtVals[i].length) {
        const v = builtVals[i][hoverIdx.value]
        if (v != null && !Number.isNaN(v)) current = v
      }
      return {
        label: s.label || `series ${i + 1}`,
        color: s.color || SERIES_COLORS[i % SERIES_COLORS.length],
        current: fmtValue(current),
        min: minVal != null ? fmtValue(minVal) : '-',
        max: maxVal != null ? fmtValue(maxVal) : '-',
        avg: vals.length > 0 ? fmtValue(vals.reduce((a, b) => a + b, 0) / vals.length) : '-',
        last: fmtValue(last),
        stats: s.stats,
        minmax: s.minmax && los.length > 0,
      }
    }),
  }
})

function cssVar(name) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim()
}

function fmtValue(v) {
  if (v == null || Number.isNaN(v)) return '-'
  switch (props.yFormat) {
    case 'bps': {
      const units = ['bps', 'Kbps', 'Mbps', 'Gbps']
      let i = 0
      let n = v
      while (Math.abs(n) >= 1000 && i < units.length - 1) { n /= 1000; i++ }
      return `${n.toFixed(Math.abs(n) >= 100 ? 0 : 1)} ${units[i]}`
    }
    case 'percent':
      return `${v.toFixed(1)}%`
    case 'count':
      return Math.round(v).toLocaleString()
    default: {
      const n = Math.abs(v)
      if (n >= 1e9) return `${(v / 1e9).toFixed(1)}G`
      if (n >= 1e6) return `${(v / 1e6).toFixed(1)}M`
      if (n >= 1e3) return `${(v / 1e3).toFixed(1)}K`
      return v.toFixed(2)
    }
  }
}

// x 轴时间标签：uPlot 原生「边界感知」stamp 配置（time 轴下 values 传二维数组即启用）。
// uPlot 会按刻度字段变化自动切换详略——日常刻度仅显时间，日期/年份变化的边界刻度
// 自动追加第二行日期（\n 多行原生渲染并自动测高），横向不会重叠：
// 例：7d 图表 → 06:00 / 12:00 / 00:00+10-11（日界处带日期行）；90d → 10-01（月界）。
// 该机制即 uPlot 默认时间轴的实现（同类项目 Beszel 直接用默认档），此处仅定制 24h 与中文日期序。
const SEC = 1, MIN = 60, HOUR = 3600, DAY = 86400, MONTH = 28 * DAY
const _ = null
const xTimeStamps = [
  // 阈值    默认标签           年变                        月变  日变                    时变  分变  秒变  mode(1=本地时区)
  [MONTH,  '{MM}-{DD}',       '\n{YYYY}',                 _,    _,                      _,    _,    _, 1],
  [DAY,    '{MM}-{DD}',       '\n{YYYY}',                 _,    _,                      _,    _,    _, 1],
  [HOUR,   '{HH}:{mm}',       '\n{YYYY}-{MM}-{DD}',       _,    '\n{MM}-{DD}',          _,    _,    _, 1],
  [MIN,    '{HH}:{mm}',       '\n{YYYY}-{MM}-{DD}',       _,    '\n{MM}-{DD}',          _,    _,    _, 1],
  [SEC,    '{HH}:{mm}:{ss}',  '\n{YYYY}-{MM}-{DD} {HH}:{mm}', _, '\n{MM}-{DD} {HH}:{mm}', _, '\n{HH}:{mm}', _, 1],
]

// fmtDate 模板缓存：uPlot 导出的 fmtDate 返回 Date → string 格式化器。
const stampFmtCache = new Map()
function stampFmt(tpl) {
  let f = stampFmtCache.get(tpl)
  if (!f) {
    f = uPlot.fmtDate(tpl)
    stampFmtCache.set(tpl, f)
  }
  return f
}

// x 轴 values：复刻 uPlot 内建 timeAxisVals 的「边界感知」选档（按 foundIncr 选
// 模板行、逐刻度检测年/月/日/时/分/秒边界变化切换详略），并支持 filter 置空的
// 边缘刻度输出 null——内建实现无 null 守卫，会把 null 按 1970-01-01 求值并污染
// 年/月边界跟踪（下一个刻度错误地挂上日期行），故自实现。
// 连续重复标签（右端补刻度与前一日期标签同文案，如 7d 窗补 22:14 时前刻度已显
// "10-11"）置 null 跳过，避免同文案标签相邻出现两次。
function timeAxisValues(self, splits, _axisIdx, _foundSpace, foundIncr) {
  const row = xTimeStamps.find((s) => foundIncr >= s[0]) || xTimeStamps[xTimeStamps.length - 1]
  let py, pmo, pd, ph, pmi, ps
  let prevLabel = null
  return splits.map((ts) => {
    if (ts == null) return null
    const d = new Date(ts * 1000)
    const y = d.getFullYear(), mo = d.getMonth(), dd = d.getDate()
    const h = d.getHours(), mi = d.getMinutes(), se = d.getSeconds()
    const tpl =
      (y !== py && row[2]) ||
      (mo !== pmo && row[3]) ||
      (dd !== pd && row[4]) ||
      (h !== ph && row[5]) ||
      (mi !== pmi && row[6]) ||
      (se !== ps && row[7]) ||
      row[1]
    py = y; pmo = mo; pd = dd; ph = h; pmi = mi; ps = se
    const label = stampFmt(tpl)(d)
    if (label === prevLabel) return null
    prevLabel = label
    return label
  })
}

// 右端补刻度：uPlot 内建 timeAxisSplits 只生成 ≤ scaleMax 的对齐刻度，查询窗口
// 末端（如 1h 窗 22:14:59）与最后对齐刻度（22:10）之间的尾差没有标签。参照
// uPlot 自身 DST 段补刻度的阈值（"further than 70% of the min allowed label
// spacing"），尾差超过 70% 刻度距时把 scaleMax 追加为末刻度——其标签渲染在
// 绘图区右缘、延伸进右侧 y 轴留白带（side:1 size:64 预留），不会被画布裁剪。
// 内建生成器未导出：用一次性离屏探针实例取回。注意 uPlot 的 setDefaults 是
// assign({}, defaults, user) 生成**全新轴对象**（不回写用户 opts，源码 L2845），
// 因此必须从探针实例的解析结果 probe.axes[0].splits 读取，读回传入的 opts 拿到的
// 是 undefined（会导致每张图构造抛错、图表全部无法渲染）。
// 捕获失败时退化为 false → edgeAwareTimeSplits 走简易对齐刻度兜底，图表仍可用。
let baseTimeSplits = null
function getBaseTimeSplits() {
  if (baseTimeSplits !== null) return baseTimeSplits
  try {
    const probe = new uPlot(
      { width: 10, height: 10, scales: { x: { time: true } } },
      [[0, 1], [0, 1]],
      document.createElement('div'))
    probe.destroy()
    baseTimeSplits = typeof probe.axes?.[0]?.splits === 'function' ? probe.axes[0].splits : false
  } catch (e) {
    console.error('UPlotChart: capture default time splits failed', e)
    baseTimeSplits = false
  }
  return baseTimeSplits
}

// 兜底：内建生成器捕获失败时的简易对齐刻度（按 incr 对齐、无 DST 微调）。
function fallbackTimeSplits(min, max, incr) {
  const out = []
  for (let t = Math.ceil(min / incr) * incr; t <= max; t += incr) out.push(t)
  return out
}

function edgeAwareTimeSplits(self, axisIdx, min, max, foundIncr, foundSpace, forceMin) {
  const base = getBaseTimeSplits()
  const splits = typeof base === 'function'
    ? base(self, axisIdx, min, max, foundIncr, foundSpace, forceMin)
    : fallbackTimeSplits(min, max, foundIncr)
  if (splits.length > 0 && max - splits[splits.length - 1] > foundIncr * 0.7) {
    splits.push(max)
  }
  return splits
}

// 悬停时图例显示的时间：短范围显示时分秒，长范围带日期。
function fmtHoverTime(ts) {
  const d = new Date(ts * 1000)
  const hh = String(d.getHours()).padStart(2, '0')
  const mm = String(d.getMinutes()).padStart(2, '0')
  const md = `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  const span = rangeSpan()
  if (span <= 3600) return `${md} ${hh}:${mm}:${String(d.getSeconds()).padStart(2, '0')}`
  return `${md} ${hh}:${mm}`
}

function rangeSpan() {
  let span = 0
  for (const s of props.series) {
    if (s.points.length >= 2) {
      span = Math.max(span, s.points[s.points.length - 1].ts - s.points[0].ts)
    }
  }
  return span
}

// hex 颜色附加 alpha（#RRGGBB → #RRGGBBAA）；非 hex 输入返回静态低透明兜底。
function withAlpha(color, hexAlpha) {
  return /^#[0-9a-fA-F]{6}$/.test(color) ? `${color}${hexAlpha}` : color
}

// 渐变面积填充（Beszel 风格：顶部 30% 透明度渐变到底部全透明）。
// uPlot 的 fill 支持函数形态，绘制期调用；异常时回退静态透明色。
function makeFill(color) {
  return (u) => {
    try {
      const grad = u.ctx.createLinearGradient(0, u.bbox.top, 0, u.bbox.top + u.bbox.height)
      grad.addColorStop(0, withAlpha(color, '4D'))
      grad.addColorStop(1, withAlpha(color, '00'))
      return grad
    } catch {
      return withAlpha(color, '14')
    }
  }
}

function buildData(seriesList) {
  // uPlot 要求全部 series 共享 x 数组：取时间戳并集，缺失点置 null。
  // ts 统一 +p.ts 数值化：字符串/数字混型会让 Set 去重与 Map 匹配双双失效。
  const tsSet = new Set()
  for (const s of seriesList) for (const p of s.points) tsSet.add(+p.ts)
  const xs = [...tsSet].sort((a, b) => a - b)
  const data = [xs]
  for (const s of seriesList) {
    const byTs = new Map(s.points.map((p) => [+p.ts, p.v]))
    data.push(xs.map((ts) => (byTs.has(ts) ? byTs.get(ts) : null)))
  }
  return data
}

// drawTimeBands：按时间跨度选择隔线粒度并绘制（参考 Grafana 日界线 / 夜间带）。
// 选档规则：跨度越大粒度越粗，与 x 轴刻度同频避免视觉过密。
//   > 2 年 → 年界线（1 月 1 日）
//   > 30 天 → 月界线（每月 1 日）
//   > 5 天 → 日界线（每天 0 点）
//   > 8 小时 → 日夜带（夜晚 18:00-06:00 半透明背景 + 日界线）
//   > 2 小时 → 小时整点线
// 低于 2 小时不画隔线（刻度已够密）。线/带在数据绘制前层，不遮挡曲线。
function drawTimeBands(u) {
  if (!u.series[0] || !u.scales.x) return
  const xMin = u.scales.x.min, xMax = u.scales.x.max
  if (xMin == null || xMax == null) return
  const span = xMax - xMin
  const ctx = u.ctx
  const top = u.bbox.top
  const bot = top + u.bbox.height
  const left = u.bbox.left
  const width = u.bbox.width
  // x 值（unix 秒）→ 像素 x
  const xPx = (t) => u.valToPos(t, 'x', true) + left

  // 夜晚背景带（跨天时标示昼夜）
  if (span > 8 * 3600 && span <= 5 * 86400) {
    const night = cssVar('--bg-night') || 'rgba(100,120,180,0.06)'
    ctx.save()
    ctx.fillStyle = night
    const d0 = new Date(xMin * 1000)
    // 回退到当日 6:00 前的夜晚起点（18:00）
    let d = new Date(d0.getFullYear(), d0.getMonth(), d0.getDate(), 18, 0, 0)
    if (d.getTime() / 1000 > xMin) d = new Date(d.getTime() - 86400 * 1000)
    while (d.getTime() / 1000 < xMax) {
      const ns = d.getTime() / 1000
      const ne = ns + 12 * 3600 // 18:00 → 次日 6:00
      if (ne > xMin && ns < xMax) {
        const x1 = Math.max(xPx(ns), left)
        const x2 = Math.min(xPx(ne), left + width)
        if (x2 > x1) ctx.fillRect(x1, top, x2 - x1, bot - top)
      }
      d = new Date(d.getTime() + 86400 * 1000)
    }
    ctx.restore()
  }

  // 隔线粒度选择
  const lineColor = cssVar('--border-strong') || 'rgba(120,130,160,0.25)'
  ctx.save()
  ctx.strokeStyle = lineColor
  ctx.lineWidth = 1
  // 生成刻度时间点
  let marks = []
  if (span > 2 * 365 * 86400) {
    marks = yearMarks(xMin, xMax)
  } else if (span > 30 * 86400) {
    marks = monthMarks(xMin, xMax)
  } else if (span > 5 * 86400) {
    marks = dayMarks(xMin, xMax)
  } else if (span > 8 * 3600) {
    marks = dayMarks(xMin, xMax) // 日界线
  } else if (span > 2 * 3600) {
    marks = hourMarks(xMin, xMax)
  }
  for (const t of marks) {
    if (t <= xMin || t >= xMax) continue
    const px = Math.round(xPx(t)) + 0.5
    ctx.beginPath()
    ctx.moveTo(px, top)
    ctx.lineTo(px, bot)
    ctx.stroke()
  }
  ctx.restore()
}

// 生成各粒度的边界时间戳（unix 秒）。
function yearMarks(min, max) {
  const out = []
  const d = new Date(min * 1000)
  for (let y = d.getFullYear(); y <= new Date(max * 1000).getFullYear() + 1; y++) {
    out.push(new Date(y, 0, 1, 0, 0, 0).getTime() / 1000)
  }
  return out
}
function monthMarks(min, max) {
  const out = []
  const d = new Date(min * 1000)
  d.setDate(1); d.setHours(0, 0, 0, 0)
  while (d.getTime() / 1000 < max) {
    out.push(d.getTime() / 1000)
    d.setMonth(d.getMonth() + 1)
  }
  return out
}
function dayMarks(min, max) {
  const out = []
  const d = new Date(min * 1000)
  d.setHours(0, 0, 0, 0)
  while (d.getTime() / 1000 < max) {
    out.push(d.getTime() / 1000)
    d.setDate(d.getDate() + 1)
  }
  return out
}
function hourMarks(min, max) {
  const out = []
  const d = new Date(min * 1000)
  d.setMinutes(0, 0, 0)
  while (d.getTime() / 1000 < max) {
    out.push(d.getTime() / 1000)
    d.setHours(d.getHours() + 1)
  }
  return out
}

// chartH：本次渲染/重设尺寸用的画布高度。fill 模式实测容器高（下限 140 防过扁），
// 其余模式用 props.height。
function chartH() {
  if (!props.fill || !container.value) return props.height
  return Math.max(140, Math.round(container.value.clientHeight))
}

function buildOpts(width) {
  const gridStroke = cssVar('--border')
  const dimStroke = cssVar('--text-dim')
  return {
    width: Math.max(width, 100),
    height: chartH(),
    // uPlot 的 padding 是 [上, 右, 下, 左] 数组（对象会直接导致构造抛错）。
    // 左侧 34px 对齐 uPlot 原生「easements for edge labels」机制（无边轴侧自动
    // 预留 ySize/2≈30px 防贴边裁剪）并按两行中文日期标签宽度加余量——首刻度
    // 标签居中渲染可完整落在画布内；右端由 y 轴（side:1 size:64）自身留白兜底。
    padding: [10, 6, 4, 34],
    // 图例由组件自绘表格渲染（label/当前值/max/avg/last 同表），关闭 uPlot 内建图例
    legend: { show: false },
    cursor: {
      points: {
        size: 6,
        stroke: (u, si) => u.series[si].stroke,
        fill: (u, si) => u.series[si].stroke,
      },
      // x 向拖选缩放（Zabbix/Grafana 交互）：dist=8px 防误触；
      // setScale=false 不做画布内缩放，由 setSelect 钩子上报区间后重新查询
      drag: { x: true, y: false, dist: 8, setScale: false },
      sync: { key: 'go-mon' },
    },
    hooks: {
      // ready：绑定双击重置缩放（uPlot 无内建双击事件）
      ready: [
        (u) => {
          u.over.addEventListener('dblclick', () => emit('zoom', null))
        },
      ],
      // draw：时间隔线（参考 Grafana 日界线/夜间带）
      // 按时间跨度选粒度：多年→年线、年→月线、月→周线、周→日界、日→日夜带、
      // 时内→小时整点线；与坐标轴刻度粒度对齐，避免过密。
      draw: [
        (u) => drawTimeBands(u),
      ],
      // setSelect：拖选结束上报区间（unix 秒），父组件按新区间重新查询
      setSelect: [
        (u) => {
          if (!u.select || u.select.width < 2) return
          const from = Math.round(u.posToVal(u.select.left, 'x'))
          const to = Math.round(u.posToVal(u.select.left + u.select.width, 'x'))
          if (to - from >= 10) emit('zoom', { from, to })
        },
      ],
      // setCursor 在每次鼠标移动后触发，u.cursor.idx 为光标下数据点索引
      // （离开图表时为 null）——自绘图例的"当前值"列据此实时跟随
      setCursor: [
        (u) => {
          hoverIdx.value = u.cursor.idx ?? null
        },
      ],
    },
    focus: { alpha: 0.3 },
    scales: {
      x: { time: true },
      y: {
        range: (_u, dataMin, dataMax) => {
          const max = dataMax ?? 0
          return [Math.min(0, dataMin ?? 0), max <= 0 ? 1 : max * 1.08]
        },
      },
    },
    axes: [
      {
        stroke: dimStroke,
        grid: { stroke: gridStroke, width: 1 },
        ticks: { show: false },
        values: timeAxisValues, // 边界感知时间标签（见上方 timeAxisValues），间距/轴高由 uPlot 自适应
        // 右端补刻度（见上方 edgeAwareTimeSplits）：查询窗口末端与最后对齐刻度
        // 尾差超 70% 刻度距时补 scaleMax，消除"右侧到 22:10 就没有时间轴"。
        splits: edgeAwareTimeSplits,
        // 边缘标签不再用 filter 丢弃：uPlot 原生从不裁切丢失边缘标签（默认
        // filter 恒等），防裁剪靠上方 padding 左侧缓冲与右侧 y 轴留白完成，
        // 首/尾标签始终可见——此前"贴边即置 null"反而造成首尾标签缺失。
      },
      {
        side: 1, // Beszel 风格：y 轴在右侧
        stroke: dimStroke,
        grid: { stroke: gridStroke, width: 1 },
        ticks: { show: false },
        values: (_u, ticks) => ticks.map(fmtValue),
        size: 64,
      },
    ],
    series: [
      {
        // x 轴值行（图例首行显示 hover 时间）
        value: (_u, v) => (v == null ? '-' : fmtHoverTime(v)),
      },
      ...props.series.map((s, i) => {
        const color = s.color || SERIES_COLORS[i % SERIES_COLORS.length]
        return {
          label: s.label,
          stroke: color,
          width: 2,
          // 跨 null 直连（硬连线策略）：线性路径由内建 spanGaps 生效，
          // 官方 spline 在 spanGaps:true 时同样跳过 null 点直接跨接——
          // 共享 x 并集中对方序列独有时刻不再造成断线
          spanGaps: true,
          fill: props.area ? makeFill(color) : undefined,
          points: { show: false },
          // 平滑曲线：uPlot 官方 spline（monotoneCubic，见顶部说明）；
          // 关闭平滑时 undefined → 内建线性路径（spanGaps 生效硬连线）
          paths: s.smooth ? uPlot.paths.spline() : undefined,
          value: (_self, v) => fmtValue(v),
        }
      }),
    ],
  }
}

function render() {
  if (!container.value) return
  const seriesList = props.series
  empty.value = seriesList.length === 0 || seriesList.every((s) => s.points.length === 0)
  if (empty.value) {
    chart?.destroy()
    chart = null
    builtSig = ''
    initError.value = ''
    return
  }
  const width = container.value.clientWidth || 600
  const data = buildData(seriesList)
  builtXs = data[0]
  builtVals = data.slice(1)
  const sig = `${seriesSig()}@${width}`
  // 结构未变：原地 setData 替换数据，不销毁重建实例（消除切换时间段/定时刷新闪白）
  if (chart && sig === builtSig) {
    chart.setData(data)
    // 清除可能残留的拖选框（重建流程靠实例销毁隐式清除，setData 不会）
    if (chart.select && chart.select.width) {
      chart.setSelect({ left: 0, top: 0, width: 0, height: 0 }, false)
    }
    hoverIdx.value = null
    return
  }
  builtSig = sig
  chart?.destroy()
  initError.value = ''
  try {
    chart = new uPlot(buildOpts(width), data, container.value)
  } catch (e) {
    // 构造失败显式暴露（占位 + 控制台），不让配置错误静默变成空白。
    builtSig = ''
    initError.value = String(e)
    console.error('UPlotChart: init failed', e)
  }
}

function onThemeChange() { render() }

onMounted(() => {
  render()
  resizeObserver = new ResizeObserver(() => {
    if (chart && container.value) {
      chart.setSize({ width: container.value.clientWidth, height: chartH() })
    }
  })
  resizeObserver.observe(container.value)
  window.addEventListener('theme-change', onThemeChange)
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  window.removeEventListener('theme-change', onThemeChange)
  chart?.destroy()
})

watch(() => props.series, render, { deep: true })
watch(() => props.yFormat, render)

// 绘制显现动画：对 wrap 重放 reveal 类（remove→reflow→add 保证同帧重复触发也能重播）。
// 类常驻不移除——移除会回落到入场 chartIn 动画造成二次播放。
const wrap = ref(null)
function playReveal() {
  const el = wrap.value
  if (!el) return
  el.classList.remove('reveal')
  void el.offsetWidth
  el.classList.add('reveal')
}
watch(() => props.revealKey, playReveal)
// 首次挂载时 revealKey 已 >0（数据先到、组件后建）watch 不触发，挂载即补播；
// 未主动刷新场景（revealKey=0，如设备列表迷你图）不播
onMounted(() => { if (props.revealKey > 0) playReveal() })
</script>

<template>
  <!-- mousedown/pointerdown.stop：图表内拖选不允许冒泡到 document——grid-layout-plus
       底层 interact.js 在 document 级监听 pointerdown（旧环境退回 mousedown），
       一旦收到即可能启动卡片拖拽，与 uPlot 的框选手势冲突（表现为拖选变拖卡）。
       在容器层截断两种事件序列，双保险于 GridItem 的 drag-ignore-from。
       uPlot 的 over 监听在内层仍先收到事件；uPlot 在 mousedown 时自行把
       mousemove/mouseup 挂到 document，不受本次截断影响；click/dblclick 是
       独立事件序列，照常冒泡（点击放大/双击逻辑不受影响）。 -->
  <div ref="wrap" class="uplot-wrap" :class="{ fill: props.fill }" @mousedown.stop @pointerdown.stop>
    <div ref="container" class="uplot-container">
      <div v-if="initError" class="chart-empty chart-error">图表初始化失败：{{ initError }}</div>
      <div v-else-if="empty" class="chart-empty">暂无数据</div>
    </div>
    <!-- 自绘表格图例（Grafana 风格）：series | 当前值 | min | max | avg | last 同表多列 -->
    <table v-if="legendRows.rows.length > 0" class="chart-legend" :class="{ compact: !legendRows.showStats && !legendRows.showMin }">
      <thead>
        <tr>
          <th class="lg-name">序列</th>
          <th class="lg-val">当前{{ hoverTime ? ` · ${hoverTime}` : '' }}</th>
          <th v-if="legendRows.showMin" class="lg-val">最小</th>
          <th v-if="legendRows.showStats" class="lg-val">最大</th>
          <th v-if="legendRows.showStats" class="lg-val">平均</th>
          <th v-if="legendRows.showStats" class="lg-val">最新</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(r, i) in legendRows.rows" :key="i">
          <td class="lg-name">
            <span class="lg-dot" :style="{ background: r.color }" />
            <span class="lg-label" :title="r.label">{{ r.label }}</span>
          </td>
          <td class="lg-val mono">{{ r.current }}</td>
          <td v-if="legendRows.showMin" class="lg-val mono" :class="{ dim: !r.minmax }">{{ r.minmax ? r.min : '—' }}</td>
          <td v-if="legendRows.showStats" class="lg-val mono" :class="{ dim: !r.stats && !r.minmax }">{{ r.stats || r.minmax ? r.max : '—' }}</td>
          <td v-if="legendRows.showStats" class="lg-val mono" :class="{ dim: !r.stats }">{{ r.stats ? r.avg : '—' }}</td>
          <td v-if="legendRows.showStats" class="lg-val mono">{{ r.last }}</td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
/* 容器级淡入：图表面板进入时上浮淡入，与统计卡 stagger 节奏统一（不做曲线级动画，见 uPlot 性能定位） */
.uplot-wrap { animation: chartIn 0.25s cubic-bezier(0.2, 0.8, 0.2, 1) backwards; }
/* 绘制显现：canvas 从左到右擦除（纯 CSS clip-path，零重绘成本，曲线只画一次）。
   与入场 chartIn 同用 animation 属性——reveal 类挂上后覆盖入场动画（入场已完成，无影响） */
.uplot-wrap.reveal { animation: chartReveal 0.4s ease-out; }
@keyframes chartReveal {
  from { clip-path: inset(0 100% 0 0); }
  to { clip-path: inset(0 0 0 0); }
}
/* fill 模式：wrap 撑满卡片内容区，画布容器 flex:1 吃掉除图例外的全部高度 */
.uplot-wrap.fill { height: 100%; display: flex; flex-direction: column; }
.uplot-wrap.fill .uplot-container { flex: 1; min-height: 140px; }
@keyframes chartIn {
  from { opacity: 0; transform: translateY(8px); }
  to { opacity: 1; transform: none; }
}
.uplot-container { width: 100%; position: relative; }

.chart-empty {
  height: 120px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-dim);
  font-size: 13px;
  border: 1px dashed var(--border);
  border-radius: 8px;
}
.chart-error { color: var(--err); border-color: var(--err); font-size: 11px; padding: 0 12px; text-align: center; }

/* 自绘表格图例（Grafana 风格）：series | 当前 | 最大 | 平均 | 最新 同表多列 */
.chart-legend {
  margin-top: 6px;
  border-collapse: collapse;
  font-size: 12px;
}
/* 无统计列时紧凑显示（不撑满全宽，"当前"值贴近序列名） */
.chart-legend.compact { width: auto; min-width: 260px; }
.chart-legend th {
  text-align: right;
  padding: 3px 8px;
  color: var(--text-dim);
  font-size: 10.5px;
  font-weight: 600;
  text-transform: uppercase;
  letter-spacing: 0.5px;
  border-bottom: 1px solid var(--border);
}
.chart-legend th.lg-name { text-align: left; }
.chart-legend td {
  padding: 3px 8px;
  border-bottom: 1px solid var(--border);
  text-align: right;
  font-variant-numeric: tabular-nums;
}
.chart-legend tr:last-child td { border-bottom: none; }
.chart-legend td.lg-name { text-align: left; }
.chart-legend .lg-name { display: flex; align-items: center; gap: 6px; min-width: 0; }
.chart-legend .lg-dot { width: 10px; height: 10px; border-radius: 3px; flex: none; }
.chart-legend .lg-label {
  color: var(--text);
  max-width: 260px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.chart-legend td.dim { color: var(--text-dim); }

.chart-empty {
  height: 120px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-dim);
  font-size: 13px;
  border: 1px dashed var(--border);
  border-radius: 8px;
}
</style>
