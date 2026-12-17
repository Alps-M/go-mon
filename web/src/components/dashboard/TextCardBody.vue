<script setup>
// TextCardBody.vue：文字卡正文渲染（受限 Markdown + {设备名:组/指标[/实例]} 指标宏）。
// 从 Dashboard.vue 抽出：宏行渲染为 Grafana Stat 块（label 小灰字 + 大号数值），
// 单 stat 块且无普通 Markdown 行时 hero 模式（垂直居中 + 值字号随容器自适应）。
// 取值函数由父级注入：卡片渲染用实时快照 macroText，配置预览用懒加载 previewMacroText。
import { computed } from 'vue'
import { renderInline, renderMarkdown } from '../../markdown.js'
import { MACRO_LINE_RE, splitMacroText } from '../../macros.js'
import { LINE_COLORS } from './shared.js'

const props = defineProps({
  text: { type: String, default: '' },
  getText: { type: Function, required: true }, // (devName, macroKey) => 显示文本
  getName: { type: Function, required: true }, // (devName, macroKey) => stat 名字
  heroMode: { type: Boolean, default: false }, // 单值 hero 模式开关（卡片 true，配置预览 false）
  emptyText: { type: String, default: '' }, // text 为空时的提示文案
})

// textSegments 文字卡渲染分段：普通行合并走 Markdown 块级解析（保留列表/代码块语义）；
// 含宏的行转成 Grafana Stat 块结构 { label, macros } —— 行内非宏文字拼为 label（小灰字），
// 宏段为值序列（大号数值），与 Grafana Stat 面板的 label/value 层次一致。
function textSegments(text) {
  const lines = String(text || '').split(/\r?\n/)
  const segs = []
  const buf = []
  let inCode = false
  for (const line of lines) {
    if (/^\s*```/.test(line)) { inCode = !inCode; buf.push(line); continue }
    if (inCode || !MACRO_LINE_RE.test(line)) { buf.push(line); continue }
    if (buf.length) { segs.push({ md: buf.join('\n') }); buf.length = 0 }
    const parts = splitMacroText(line)
    const label = parts.filter((p) => p.md !== undefined).map((p) => p.md).join('').trim()
    segs.push({ label, macros: parts.filter((p) => p.dev !== undefined) })
  }
  if (buf.length) segs.push({ md: buf.join('\n') })
  return segs
}

// isTextHero 单值 hero 模式：整卡仅一个 stat 块且无普通 Markdown 行 → 垂直居中 + 大字号
// （Grafana Stat 面板单值形态，如单独一行 {alps:system/sysUptime}）。
const isHero = computed(() => {
  const segs = textSegments(props.text)
  return segs.length === 1 && segs[0].label !== undefined
})
</script>

<template>
  <div class="md-body" :class="{ 'md-hero': heroMode && isHero }">
    <template v-if="text">
      <template v-for="(seg, si) in textSegments(text)" :key="si">
        <!-- 普通行：整块走 Markdown 块级解析（保留列表/代码块语义） -->
        <div v-if="seg.md !== undefined" v-html="renderMarkdown(seg.md)"></div>
        <!-- 宏行：Grafana Stat 面板形态 —— 值大号系列色，名字小灰字在值下方；
             item 的 key 含当前值，值变 → 重建 → 动画重播 -->
        <div v-else class="w-stat">
          <span v-if="seg.macros.length > 1 && seg.label" class="w-stat-label" v-html="renderInline(seg.label)"></span>
          <div class="w-stat-items">
            <div v-for="(m, mi) in seg.macros" :key="m.raw + ':' + getText(m.dev, m.key)" class="w-stat-item">
              <span class="w-stat-value" :style="{ color: LINE_COLORS[mi % LINE_COLORS.length] }" :title="m.raw">{{ getText(m.dev, m.key) }}</span>
              <span v-if="seg.macros.length > 1 || !seg.label" class="w-stat-name">{{ getName(m.dev, m.key) }}</span>
              <span v-else class="w-stat-name" v-html="renderInline(seg.label)"></span>
            </div>
          </div>
        </div>
      </template>
    </template>
    <p v-else :class="heroMode ? 'hint empty-hint' : 'hint'">{{ emptyText }}</p>
  </div>
</template>

<style scoped>
/* ---- 文字卡片：受限 Markdown 渲染 ---- */
.md-body { overflow: auto; width: 100%; font-size: 13px; line-height: 1.6; }
.md-body :deep(h3), .md-body :deep(h4), .md-body :deep(h5) { margin: 8px 0 4px; }
.md-body :deep(h3) { font-size: 15px; }
.md-body :deep(h4) { font-size: 13.5px; }
.md-body :deep(h5) { font-size: 13px; }
.md-body :deep(p) { margin: 4px 0; }
.md-body :deep(ul) { margin: 4px 0; padding-left: 20px; }
.md-body :deep(a) { color: var(--accent); }
.md-body :deep(code) {
  font-family: var(--mono, monospace); font-size: 12px;
  background: var(--bg-muted); border-radius: 3px; padding: 1px 5px;
}
.md-body :deep(pre) {
  background: var(--bg-muted); border-radius: var(--radius);
  padding: 8px 10px; overflow: auto; font-size: 12px;
}
.md-body :deep(pre code) { background: none; padding: 0; }

/* 宏行：Grafana Stat 面板形态 —— 值大号系列色（与图表 LINE_COLORS 同源），
   名字小灰字在值下方（"Value and name"）；item 的 key 含当前值，值变 → 重建 → 轻量渐入 */
.w-stat { margin: 8px 0; min-width: 0; }
.w-stat-label { display: block; font-size: 12px; color: var(--text-dim); margin-bottom: 4px; }
.w-stat-items { display: flex; flex-wrap: wrap; align-items: flex-end; gap: 6px 24px; }
.w-stat-item { display: flex; flex-direction: column; min-width: 0; animation: macro-in 0.45s ease-out; }
.w-stat-value {
  font-size: 24px; font-weight: 500; line-height: 1.2;
  font-variant-numeric: tabular-nums; letter-spacing: -0.5px;
}
.w-stat-name { font-size: 12px; color: var(--text-dim); margin-top: 2px; }
@keyframes macro-in { from { opacity: 0; transform: translateY(3px); } }

/* 单值 hero：整卡仅一个 stat 块（无普通行）→ 水平垂直居中 + 值字号随容器自适应
   （Grafana Stat 单值形态）；margin auto 安全滚动居中，不支持容器查询单位时回退 34px */
.md-hero { display: flex; container-type: size; }
.md-hero .w-stat { margin: auto; width: 100%; }
.md-hero .w-stat-items { justify-content: center; }
.md-hero .w-stat-item { align-items: center; }
.md-hero .w-stat-value { font-size: 34px; font-size: min(30cqh, 14cqw); }
.md-hero .w-stat-name { font-size: 13px; }
.md-hero .w-stat-label { text-align: center; }

.empty-hint { padding: 18px 0; text-align: center; width: 100%; margin: 0; align-self: center; }

@media (prefers-reduced-motion: reduce) {
  .w-stat-item { animation: none !important; }
}
</style>
