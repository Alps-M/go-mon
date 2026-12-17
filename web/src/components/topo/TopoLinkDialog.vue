<!-- TopoLinkDialog.vue：连线配置对话框（整改 R-7 从 TopoMapView.vue 抽出，模式同
     dashboard/CardConfigDialog：对话框内聚表单交互与局部数据加载，写操作 emit 父级）。
     线上指标两端合并多选 + 设备名宏标签（光标插入）+ 带宽利用率着色配置；
     打开时拉取两端指标选项并自动并入标签宏引用的指标（watch dlg 触发），保存/删除
     emit 父级执行（API 调用与页面刷新留在拓扑页）。
     模板经本地引用 form 绑定表单字段（与 props.dlg 同一对象，规避 vue/no-mutating-props）。 -->
<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../../api/index.js'
import { stripDevKey } from '../../macros.js'
import DropdownSelect from '../DropdownSelect.vue'
import MultiSelectDropdown from '../MultiSelectDropdown.vue'
import { confirm } from '../confirm.js'

const props = defineProps({
  // 连线配置表单 { id, label, metrics（'A:key'/'B:key' 编码归属端）, bwA/B, style,
  // nodeA/B, devA/B, devNameA/B, seriesA/B }（父级每次打开新建对象）
  dlg: { type: Object, default: null },
})
const emit = defineEmits(['close', 'save', 'remove'])

// 表单对象本地引用：与 props.dlg 指向同一对象（引用替换时同步，见文件头注释）
const form = ref(null)
watch(() => props.dlg, (dlg) => {
  form.value = dlg
  if (dlg) {
    mergeMacroMetrics(dlg) // 标签宏引用的指标自动并入对应设备侧显示指标
    loadSeries(dlg)
  }
})

// 线条样式（DB topo_links.style，与后端 linkStyles 校验集一致）：
// 前 6 项静态线型；后 5 项为 rAF 动画（refreshEdgeAnims）
const LINK_STYLE_OPTS = [
  { value: 'solid', label: '实线' },
  { value: 'thick', label: '粗实线（骨干链路）' },
  { value: 'dashed', label: '虚线' },
  { value: 'longdash', label: '长虚线' },
  { value: 'dotted', label: '点线' },
  { value: 'dashdot', label: '点划线（铁路风格）' },
  { value: 'flow', label: '流动虚线（数据流方向）' },
  { value: 'antline', label: '蚂蚁线（快速爬行）' },
  { value: 'pulse', label: '呼吸闪烁（柔和醒目）' },
  { value: 'blink', label: '急促闪烁（告警提示）' },
  { value: 'rainbow', label: '彩虹流光（炫彩强调）' },
]

// 扫描标签中的设备名宏 {设备名:指标键}，把引用的指标自动并入合并已选列表（按设备名定归属端，去重），
// 使宏无需先手动勾选即可取到实时值（后端按 metrics_a/metrics_b 查询数据）
function mergeMacroMetrics(dlg) {
  if (!dlg?.label) return
  // 图片元素端（dev=0）无指标数据：其元素名宏仅字面显示，不并入该侧指标
  const sideOf = {}
  if (dlg.devA) sideOf[dlg.devNameA] = 'A'
  if (dlg.devB) sideOf[dlg.devNameB] = 'B'
  for (const m of dlg.label.matchAll(/\{([^{}:]+):([^{}]*)\}/g)) {
    const side = sideOf[m[1]]
    const v = side + ':' + m[2]
    if (side && !dlg.metrics.includes(v)) dlg.metrics.push(v)
  }
}

async function loadSeries(dlg) {
  const fill = async (dev, key) => {
    if (!dev) { dlg[key] = []; return } // 图片元素端无设备，无可选指标
    try {
      const list = await api.listSeries(dev)
      // 选项展示：实例别名 · 卡片指标名 · 单位（缺哪段补哪段；无模板数据回退原始字段）
      // value 去设备前缀（连线 metrics 存干净键，后端 sanitizeMetrics 亦按此清洗）
      dlg[key] = list.map((s) => ({
        value: stripDevKey(s.key),
        label: [s.label || s.instance, s.name || s.symbol, s.unit].filter(Boolean).join(' · '),
      }))
    } catch {
      dlg[key] = []
    }
  }
  await Promise.all([fill(dlg.devA, 'seriesA'), fill(dlg.devB, 'seriesB')])
}

// 两端指标合并为一个多选列表（不再区分 A→B/B→A 方向）：label 前缀设备名区分归属，
// value 前缀 A:/B: 便于保存时拆回 metrics_a/metrics_b（同 key 指标两端各存一份互不冲突）
const linkSeriesMerged = computed(() => {
  const dlg = form.value
  if (!dlg) return []
  const opts = [
    ...dlg.seriesA.map((o) => ({ value: 'A:' + o.value, label: `${dlg.devNameA || 'A 侧'} · ${o.label}` })),
    ...dlg.seriesB.map((o) => ({ value: 'B:' + o.value, label: `${dlg.devNameB || 'B 侧'} · ${o.label}` })),
  ]
  // series 未加载完/加载失败时为已选项补回退 label（剥离前缀的裸 key），避免 tag 露出 A:/B: 内部编码
  for (const v of dlg.metrics || []) {
    if (!opts.some((o) => o.value === v)) opts.push({ value: v, label: v.slice(2) })
  }
  return opts
})

// 设备名宏快捷按钮：{设备名}（替代原 {NA}/{NB}）+ {设备名:指标键}（按两侧已选指标动态生成），
// 按钮文案用指标选项 label（比 seriesKey 可读），插入完整宏；点击在 textarea 光标处插入（无选区/未聚焦时追加到末尾）
const labelInput = ref(null)
const slotBtns = computed(() => {
  const dlg = form.value
  if (!dlg) return []
  const devBtn = (devName) => (devName ? [{ macro: devName, text: devName }] : [])
  const seriesOf = { A: dlg.seriesA, B: dlg.seriesB }
  const nameOf = { A: dlg.devNameA, B: dlg.devNameB }
  const mk = (side) => {
    const devName = nameOf[side]
    if (!devName) return []
    return (dlg.metrics || []).filter((s) => s.startsWith(side + ':')).map((s) => {
      const k = s.slice(2)
      const o = (seriesOf[side] || []).find((x) => x.value === k)
      return { macro: `${devName}:${k}`, text: `${devName}:${o?.label || k}` }
    })
  }
  return [
    ...devBtn(dlg.devNameA),
    ...mk('A'),
    ...devBtn(dlg.devNameB),
    ...mk('B'),
  ]
})
// 在 textarea 光标处插入宏文本（无选区/未聚焦时追加到末尾）。
// dlg/el/字段名固定为本对话框（原 TopoMapView 双对话框共用函数的参数化收敛为单场景）
function insertMacro(macro) {
  const dlg = form.value
  const el = labelInput.value
  const field = 'label'
  if (!dlg) return
  const text = `{${macro}}`
  const cur = dlg[field] || ''
  if (!el) { dlg[field] = cur + text; return }
  const s = el.selectionStart ?? cur.length
  const e = el.selectionEnd ?? s
  dlg[field] = cur.slice(0, s) + text + cur.slice(e)
  nextTick(() => {
    el.focus()
    el.selectionStart = el.selectionEnd = s + text.length
  })
}
// 模板插值里不能安全书写 "}}"（会被当插值结束符），按钮文本经此 helper 输出
const macroText = (b) => `{${b.text}}`

// 保存：标签宏引用的指标并入对应侧指标后 emit 父级（API 调用与刷新在拓扑页）
function onSave() {
  const dlg = form.value
  if (!dlg) return
  mergeMacroMetrics(dlg) // 标签宏引用的指标自动并入对应设备侧显示指标
  emit('save', dlg)
}

// 删除连线：确认交互在本组件，删除 API 与页面刷新 emit 父级执行
async function onRemove() {
  const dlg = form.value
  if (!dlg) return
  if (!await confirm({ title: '删除连线', message: '删除该连接？', danger: true, confirmText: '删除' })) return
  emit('remove', dlg)
}
</script>

<template>
  <div v-if="form" class="dialog-mask" @click.self="emit('close')">
    <form novalidate class="dialog dialog-wide" @submit.prevent="onSave">
      <h2>连线配置</h2>
      <label class="field"><span>连线两端显示指标（{{ form.devNameA || 'A 侧' }} ⇄ {{ form.devNameB || 'B 侧' }}，可多选）</span>
        <MultiSelectDropdown v-model="form.metrics" :options="linkSeriesMerged" placeholder="选择两端设备的指标（可多选）" />
      </label>
      <label class="field"><span>线条样式（flow/pulse 为动态动画效果）</span>
        <DropdownSelect v-model="form.style" :options="LINK_STYLE_OPTS" />
      </label>
      <label class="field"><span>连线标签（支持设备名宏，点击插入到光标处；空 = 默认每指标一行）</span>
        <div class="macro-row">
          <button v-for="b in slotBtns" :key="b.macro" type="button" class="macro-btn" :title="'插入宏 {' + b.macro + '}'" @click="insertMacro(b.macro)">{{ macroText(b) }}</button>
        </div>
        <textarea ref="labelInput" v-model="form.label" rows="2" placeholder="如：{alps} ⇄ {r2}  负载 {alps:ifaces/ifHCInOctets}"></textarea>
      </label>
      <div class="field-row">
        <label class="field"><span>A 侧带宽上限 bps（选填）</span><input v-model.number="form.bwA" type="number" min="0" placeholder="如 10000000000 = 10Gbps" /></label>
        <label class="field"><span>B 侧带宽上限 bps（选填）</span><input v-model.number="form.bwB" type="number" min="0" placeholder="如 10000000000 = 10Gbps" /></label>
      </div>
      <p class="hint">标签含宏（{设备名} 或 {设备名:指标键}，设备名为连线两端设备名）时按模板整行渲染，保存时宏引用的指标会自动并入对应设备侧的显示指标，无值显示 –；不含宏则在标签下方追加默认指标行。配置带宽上限后连线按利用率着色：绿 &lt;60% · 黄 60~85% · 红 ≥85%。</p>
      <div class="dialog-actions">
        <button type="button" class="danger" @click="onRemove">删除连线</button>
        <span class="spacer" />
        <button type="button" @click="emit('close')">取消</button>
        <button type="submit" class="primary" style="margin-left: 8px">保存</button>
      </div>
    </form>
  </div>
</template>

<style scoped>
.dialog-wide { min-width: 480px; max-width: 560px; }
@media (max-width: 640px) {
  .dialog-wide { min-width: 0; width: calc(100vw - 32px); }
}
/* 连线配置对话框：设备名宏快捷按钮行 */
.macro-row { display: flex; flex-wrap: wrap; gap: 4px; margin-bottom: 6px; }
.macro-btn {
  height: 22px; padding: 0 7px;
  font-size: 11px; font-family: ui-monospace, monospace;
  border-radius: 4px;
  color: var(--accent); background: var(--accent-soft);
  border: 1px solid transparent;
  cursor: pointer;
  max-width: 220px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.macro-btn:hover { border-color: var(--accent); }
.spacer { flex: 1; }
</style>
