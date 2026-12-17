<script setup>
// SystemCard.vue：总览大屏系统统计五件套（设备/Agent 环形图、活跃告警、严重度分布、最近告警）。
// 从 Dashboard.vue 抽出的纯展示组件：stats 由父级定时刷新，数字补间与环形图分段计算内聚于此。
// 片段根（无包裹 div），各分支根元素直接参与父级 .grid-panel-body 布局，与拆分前结构一致。
import { computed, onBeforeUnmount, ref, watch } from 'vue'

const props = defineProps({
  type: { type: String, required: true }, // device | agent | alerts | severity | recent
  stats: { type: Object, default: null },
  sevRows: { type: Array, default: () => [] }, // [{sev, n}]，critical→info 排序
})

// 严重度中文标签、徽章配色与图表配色（对齐 Zabbix 五级）。
const SEV_LABEL = { info: '提示', warning: '警告', average: '一般', high: '严重', critical: '灾难' }
const SEV_BADGE = { info: 'dim', warning: 'warn', average: 'warn', high: 'err', critical: 'err' }
const SEV_COLOR = { info: '#94a3b8', warning: '#eab308', average: '#f59e0b', high: '#ef4444', critical: '#dc2626' }
const STATE_LABEL = { pending: '待恢复', firing: '告警中' }

function sevBadge(s) { return SEV_BADGE[s] || 'dim' }
function sevLabel(s) { return SEV_LABEL[s] || '未知' }
function sevColor(s) { return SEV_COLOR[s] || '#94a3b8' }
function stateBadge(s) { return s === 'firing' ? 'err' : 'warn' }

// 数字补间：新值到达时从旧值平滑过渡（easeOutCubic 600ms），刷新时数字滚动而非跳变。
function useTweened(getNum) {
  const v = ref(getNum())
  let raf = 0
  watch(getNum, (to) => {
    cancelAnimationFrame(raf)
    const from = v.value
    if (to === from) return
    const t0 = performance.now()
    const step = (t) => {
      const p = Math.min(1, (t - t0) / 600)
      v.value = Math.round(from + (to - from) * (1 - Math.pow(1 - p, 3)))
      if (p < 1) raf = requestAnimationFrame(step)
    }
    raf = requestAnimationFrame(step)
  })
  onBeforeUnmount(() => cancelAnimationFrame(raf))
  return v
}
const deviceTotal = useTweened(() => props.stats?.device_total || 0)
const agentOnline = useTweened(() => props.stats?.agent_online || 0)
const alertPending = useTweened(() => props.stats?.alert_pending || 0)

// ---- 环形图分段（SVG stroke-dasharray；R=52，周长 2πr） ----
const R = 52
const CIRC = 2 * Math.PI * R
function donutSegs(items) {
  const total = items.reduce((a, b) => a + b.n, 0)
  let acc = 0
  return items.filter((it) => it.n > 0 && total > 0).map((it) => {
    const len = (it.n / total) * CIRC
    const seg = { key: it.key, dash: `${len} ${CIRC - len}`, offset: -acc, color: it.color }
    acc += len
    return seg
  })
}
const deviceSegs = computed(() => donutSegs([
  { key: 'ok', n: props.stats?.device_available || 0, color: 'var(--ok)' },
  { key: 'err', n: props.stats?.device_unreachable || 0, color: 'var(--err)' },
  { key: 'dim', n: props.stats?.device_unknown || 0, color: 'var(--text-dim)' },
]))
const agentSegs = computed(() => donutSegs([
  { key: 'ok', n: props.stats?.agent_online || 0, color: 'var(--ok)' },
  { key: 'err', n: props.stats ? props.stats.agent_total - props.stats.agent_online : 0, color: 'var(--err)' },
]))

// 严重度条形图：以最大值为基准归一化宽度。
const maxSev = computed(() => Math.max(...props.sevRows.map((r) => r.n), 1))
function sevPct(n) { return (n / maxSev.value) * 100 }

function fmtTime(t) {
  if (!t) return ''
  const d = new Date(t)
  const today = new Date().toDateString()
  const hm = d.toTimeString().slice(0, 5)
  return d.toDateString() === today ? hm : `${d.getMonth() + 1}/${d.getDate()} ${hm}`
}
function fmtTimeFull(t) { return t ? new Date(t).toLocaleString() : '' }
function fmtVal(v) { return v == null ? '-' : v }
</script>

<template>
  <!-- 设备：环形图 + 图例 -->
  <template v-if="type === 'device'">
    <div class="donut-row">
      <div class="donut-wrap">
        <svg class="donut" viewBox="0 0 120 120" aria-hidden="true">
          <circle class="donut-track" cx="60" cy="60" r="52" />
          <circle v-for="(s, di) in deviceSegs" :key="s.key" class="donut-seg" cx="60" cy="60" r="52"
            :style="{ '--d': di * 90 + 'ms' }"
            :stroke="s.color" :stroke-dasharray="s.dash" :stroke-dashoffset="s.offset"
            transform="rotate(-90 60 60)" />
        </svg>
        <div class="donut-center">
          <b class="donut-num">{{ deviceTotal }}</b>
          <span class="donut-label">总数</span>
        </div>
      </div>
      <div class="legend-v">
        <span class="lg"><i class="dot ok" aria-hidden="true"></i>可用<b>{{ stats?.device_available ?? 0 }}</b></span>
        <span class="lg"><i class="dot err" aria-hidden="true"></i>不可达<b>{{ stats?.device_unreachable ?? 0 }}</b></span>
        <span class="lg"><i class="dot dim" aria-hidden="true"></i>未知<b>{{ stats?.device_unknown ?? 0 }}</b></span>
      </div>
    </div>
  </template>

  <!-- Agent：环形图 + 图例 -->
  <template v-else-if="type === 'agent'">
    <div class="donut-row">
      <div class="donut-wrap">
        <svg class="donut" viewBox="0 0 120 120" aria-hidden="true">
          <circle class="donut-track" cx="60" cy="60" r="52" />
          <circle v-for="(s, ai) in agentSegs" :key="s.key" class="donut-seg" cx="60" cy="60" r="52"
            :style="{ '--d': ai * 90 + 'ms' }"
            :stroke="s.color" :stroke-dasharray="s.dash" :stroke-dashoffset="s.offset"
            transform="rotate(-90 60 60)" />
        </svg>
        <div class="donut-center">
          <b class="donut-num">{{ agentOnline }}</b>
          <span class="donut-label">/ {{ stats?.agent_total ?? 0 }} 在线</span>
        </div>
      </div>
      <div class="legend-v">
        <span class="lg"><i class="dot ok" aria-hidden="true"></i>在线<b>{{ stats?.agent_online ?? 0 }}</b></span>
        <span class="lg"><i class="dot err" aria-hidden="true"></i>离线<b>{{ stats ? stats.agent_total - stats.agent_online : 0 }}</b></span>
      </div>
    </div>
  </template>

  <!-- 活跃告警：大数字 + 严重度堆叠条（居中布局，0 告警显示绿色正常态） -->
  <template v-else-if="type === 'alerts'">
    <div class="alerts-body">
      <div class="stat-num"
        :class="{ 'stat-alert': (stats?.alert_pending || 0) > 0, 'stat-zero': alertPending === 0 }">
        {{ alertPending }}<span v-if="(stats?.alert_pending || 0) > 0" class="live-dot" aria-hidden="true"></span>
      </div>
      <div class="stat-sub">pending + firing 事件</div>
      <div class="stack-bar" :class="{ ok: alertPending === 0 }">
        <template v-for="(r, si) in sevRows" :key="r.sev">
          <div v-if="r.n > 0"
            :style="{ width: (r.n / Math.max(stats?.alert_pending || 0, 1)) * 100 + '%', background: sevColor(r.sev), '--d': si * 70 + 'ms' }"
            :title="`${sevLabel(r.sev)}：${r.n}`"></div>
        </template>
      </div>
    </div>
  </template>

  <!-- 严重度分布：横向条形图 -->
  <template v-else-if="type === 'severity'">
    <div class="sev-rows">
      <div v-for="(r, si) in sevRows" :key="r.sev" class="sev-row" :style="{ '--d': si * 60 + 'ms' }">
        <span class="sev-name">{{ sevLabel(r.sev) }}</span>
        <div class="sev-track">
          <div class="sev-fill" :class="{ hot: r.n > 0 && (r.sev === 'critical' || r.sev === 'high') }"
            :style="{ width: sevPct(r.n) + '%', background: sevColor(r.sev) }"></div>
        </div>
        <b class="sev-count">{{ r.n }}</b>
      </div>
    </div>
  </template>

  <!-- 最近活跃告警：表格（内容超高时卡内滚动） -->
  <template v-else-if="type === 'recent'">
    <div class="recent-body">
      <table v-if="stats?.recent_events?.length" class="data">
        <thead>
          <tr>
            <th>时间</th><th>严重度</th><th>状态</th><th>触发器</th><th>设备</th><th>当前值</th><th>确认</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(e, ri) in stats.recent_events" :key="e.id" :style="{ '--d': ri * 35 + 'ms' }">
            <td class="mono" :title="fmtTimeFull(e.started_at)">
              <span class="sev-bar" :style="{ background: sevColor(e.severity) }" aria-hidden="true"></span>{{ fmtTime(e.started_at) }}
            </td>
            <td><span class="badge" :class="sevBadge(e.severity)">{{ sevLabel(e.severity) }}</span></td>
            <td><span class="badge" :class="stateBadge(e.state)">{{ STATE_LABEL[e.state] || e.state }}</span></td>
            <td>{{ e.rule_name || '已删除规则' }}</td>
            <td class="mono">{{ e.device_name || '已删除设备' }}</td>
            <td class="mono">{{ fmtVal(e.value) }}</td>
            <td>
              <span v-if="e.ack_by" class="badge dim" :title="`${e.ack_by}${e.ack_note ? '：' + e.ack_note : ''}`">
                {{ e.ack_by }}
              </span>
              <span v-else class="hint">—</span>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="hint empty-hint">当前没有活跃告警</p>
    </div>
  </template>
</template>

<style scoped>
/* ---- 环形图（donut） ---- */
/* 整行居中（圆环 + 图例组左右均衡留白，避免图例值贴边造成中间断层） */
.donut-row { display: flex; align-items: center; justify-content: center; gap: 20px; width: 100%; }
.donut-wrap { position: relative; width: 112px; height: 112px; flex: none; }
.donut { width: 100%; height: 100%; display: block; }
.donut-track { fill: none; stroke: var(--bg-muted); stroke-width: 13; }
.donut-seg {
  fill: none; stroke-width: 13;
  transition: stroke-dasharray 0.6s ease, stroke-dashoffset 0.6s ease;
  /* 首次渲染从 0 扫出：CSS 动画覆盖 attr dasharray，结束后回归实际分段值 */
  animation: donut-sweep 0.7s ease-out backwards;
  animation-delay: var(--d, 0ms);
}
@keyframes donut-sweep { from { stroke-dasharray: 0 327; } }
.donut-center {
  position: absolute; inset: 0;
  display: flex; flex-direction: column; align-items: center; justify-content: center;
}
.donut-num { font-size: 28px; font-weight: 700; line-height: 1.1; letter-spacing: -0.5px; }
.donut-label { font-size: 11.5px; color: var(--text-dim); margin-top: 2px; }
/* 图例 chip 化：名称+值一体化胶囊（值紧随名称），按内容收紧宽度不留断层 */
.legend-v { display: flex; flex-direction: column; align-items: stretch; gap: 8px; flex: none; min-width: 0; max-width: 55%; }
.lg {
  display: inline-flex; align-items: center; gap: 7px;
  padding: 4px 10px 4px 8px;
  border-radius: 999px;
  background: var(--bg-muted);
  font-size: 12.5px; color: var(--text-dim);
  white-space: nowrap;
}
.lg b { margin-left: 2px; color: var(--text); font-size: 13px; font-variant-numeric: tabular-nums; }
.dot { width: 8px; height: 8px; border-radius: 50%; display: inline-block; flex: none; }
.dot.ok { background: var(--ok); }
.dot.err { background: var(--err); }
.dot.dim { background: var(--text-dim); }

/* ---- 活跃告警卡：呼吸灯 + 严重度堆叠条（居中布局，数字为视觉锚点） ---- */
.alerts-body {
  display: flex; flex-direction: column; justify-content: center; align-items: center;
  width: 100%;
}
.stat-num { font-size: 44px; font-weight: 700; line-height: 1.1; letter-spacing: -1px; }
.stat-alert { color: var(--err); }
.stat-zero { color: var(--ok); } /* 0 告警 = 正常态（监控惯例绿色） */
.live-dot {
  width: 8px; height: 8px; border-radius: 50%; background: var(--err);
  display: inline-block; margin-left: 8px;
  animation: breathe 1.8s ease-out infinite;
}
@keyframes breathe {
  0% { box-shadow: 0 0 0 0 rgba(239, 68, 68, 0.45); }
  70%, 100% { box-shadow: 0 0 0 7px rgba(239, 68, 68, 0); }
}
.stat-sub { margin-top: 6px; color: var(--text-dim); font-size: 12.5px; }
.stack-bar {
  display: flex; height: 8px; border-radius: 4px; overflow: hidden;
  background: var(--bg-muted); margin-top: 14px; width: 100%;
}
.stack-bar.ok { opacity: 0.4; } /* 无告警时轨道降噪，不与数字抢视觉 */
.stack-bar > div {
  transition: width 0.6s ease;
  animation: grow-x 0.6s cubic-bezier(0.22, 1, 0.36, 1) backwards;
  animation-delay: var(--d, 0ms);
}
@keyframes grow-x { from { width: 0; } }

/* ---- 严重度分布：横向条形图（行高均分铺满卡身，避免上下空旷） ---- */
.sev-rows {
  display: flex; flex-direction: column; justify-content: space-evenly;
  gap: 4px; width: 100%;
}
.sev-row { display: grid; grid-template-columns: 34px 1fr auto; align-items: center; gap: 10px; }
.sev-name { font-size: 12px; color: var(--text-dim); }
.sev-track { height: 9px; border-radius: 5px; background: var(--bg-muted); overflow: hidden; }
.sev-fill {
  position: relative; height: 100%; border-radius: 5px; overflow: hidden;
  transition: width 0.6s ease;
  animation: grow-x 0.6s cubic-bezier(0.22, 1, 0.36, 1) backwards;
  animation-delay: var(--d, 0ms);
}
/* 灾难/严重有告警时条上流动斜纹（活跃警示） */
.sev-fill.hot::after {
  content: '';
  position: absolute; top: 0; bottom: 0; left: 0; right: -14.14px;
  background: repeating-linear-gradient(45deg, rgba(255, 255, 255, 0.16) 0 5px, transparent 5px 10px);
  animation: stripe 1s linear infinite;
}
@keyframes stripe { to { transform: translateX(-14.14px); } }
.sev-count { font-size: 13px; min-width: 24px; text-align: right; font-variant-numeric: tabular-nums; }

/* ---- 最近活跃告警：内容区可滚动，新告警行从左闪现 ---- */
.recent-body { overflow: auto; }
.recent-body table { width: 100%; }
.recent-body tbody tr {
  animation: row-in 0.35s ease backwards;
  animation-delay: var(--d, 0ms);
}
@keyframes row-in { from { opacity: 0; transform: translateX(-6px); } }
.sev-bar {
  display: inline-block; width: 4px; height: 15px; border-radius: 2px;
  margin-right: 8px; vertical-align: -2px;
}
.empty-hint { padding: 18px 0; text-align: center; width: 100%; margin: 0; align-self: center; }

/* 无障碍：用户偏好减少动效时关闭本组件装饰动画 */
@media (prefers-reduced-motion: reduce) {
  .donut-seg, .sev-fill, .stack-bar > div { transition: none; }
  .donut-seg, .sev-fill, .stack-bar > div,
  .recent-body tbody tr, .live-dot, .sev-fill.hot::after { animation: none !important; }
}
</style>
