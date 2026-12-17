<script setup>
// CardConfigDialog.vue：总览大屏组件配置弹窗（text/topo/chart/table 四合一）。
// 从 Dashboard.vue 抽出：操作 widget 的深拷贝（v-model 直写不影响原卡），
// 打开时按类型拉取依赖数据（拓扑图列表 / 设备指标 / LLD 表格卡），
// 保存时 emit('save', 表单深拷贝) 由父级写回 widget 并触发对应卡刷新。
// 文字卡预览取值函数由父级注入（previewText/previewName，复用父级宏快照缓存）。
import { computed, nextTick, onMounted, ref } from 'vue'
import { api } from '../../api/index.js'
import { formatSeriesRef } from '../../macros.js' // 图例占位符统一格式（与运行时图例同源）
import DropdownSelect from '../DropdownSelect.vue'
import SeriesPicker from '../SeriesPicker.vue' // Zabbix 风格指标选择器
import TextCardBody from './TextCardBody.vue'
import { LINE_COLORS, WIDGET_META } from './shared.js'

const props = defineProps({
  widget: { type: Object, required: true }, // 待配置 widget（父级数组内引用，内部深拷贝编辑）
  devices: { type: Array, default: () => [] },
  previewText: { type: Function, required: true }, // (devName, macroKey) => 预览取值（父级 previewMacroText）
  previewName: { type: Function, required: true }, // (devName, macroKey) => 预览名（父级 macroAutoName）
})
const emit = defineEmits(['save', 'close'])

const configForm = ref(null) // {i, type, title, text, mapId, deviceId, keys, rangeSec, unit, ...}

const deviceOptions = computed(() => props.devices.map((d) => ({ value: d.id, label: d.name || '未命名设备' })))
function deviceName(id) { return props.devices.find((d) => d.id === id)?.name || '' }

const topoMapOptions = ref([])
const configSeries = ref([]) // 当前配置设备下的 series 列表（chart 配置用，直接传给 SeriesPicker）
const RANGE_OPTIONS = [
  { value: 3600, label: '最近 1 小时' },
  { value: 21600, label: '最近 6 小时' },
  { value: 86400, label: '最近 24 小时' },
]

// Y 轴单位下拉（对齐 yFormatOf 仅识别的格式化模式）。
const UNIT_OPTIONS = [
  { value: '', label: '自动' },
  { value: '%', label: '百分比（%）' },
  { value: 'bps', label: '速率（bps）' },
]

// LLD 表格配置：拉取设备详情页 table 卡列表（复用 /devices/{id}/cards 接口）
const configCards = ref([]) // 当前配置设备下的 table 卡选项（含行数提示）

async function loadConfigSeries(deviceId) {
  configSeries.value = []
  try {
    configSeries.value = await api.listSeries(deviceId)
  } catch { /* 序列列表失败时多选框为空 */ }
}

async function loadConfigCards(deviceId) {
  configCards.value = []
  try {
    const view = await api.deviceCards(deviceId)
    configCards.value = (view.cards || [])
      .filter((c) => c.type === 'table' && (c.columns || []).length > 0)
      .map((c) => ({ value: c.name, label: `${c.name}（${(c.rows || []).length} 行）` }))
  } catch { /* 卡片列表拉取失败时下拉为空 */ }
}

onMounted(async () => {
  configForm.value = JSON.parse(JSON.stringify(props.widget))
  // chart 序列显示编辑：labels/colors 缺省补空对象（v-model 直写需要对象宿主）。
  if (configForm.value.type === 'chart') {
    if (!configForm.value.labels) configForm.value.labels = {}
    if (!configForm.value.colors) configForm.value.colors = {}
  }
  const w = configForm.value
  if (w.type === 'topo' && topoMapOptions.value.length === 0) {
    try {
      const maps = await api.topoMaps()
      topoMapOptions.value = maps.map((m) => ({ value: m.id, label: m.name || '未命名拓扑' }))
    } catch { /* 地图列表拉取失败不阻塞弹窗 */ }
  }
  if (w.type === 'chart' && w.deviceId) loadConfigSeries(w.deviceId)
  // text 卡配置：已绑定数据设备时拉取指标列表（预览宏 + 宏插入器共用）
  if (w.type === 'text' && w.deviceId) loadConfigSeries(w.deviceId)
  // LLD 表格配置：已绑定设备时拉取该设备的 table 卡列表
  if (w.type === 'table' && w.deviceId) loadConfigCards(w.deviceId)
})

// 配置弹窗里切换设备：清空已选指标与逐序列显示配置（labels/colors 仅对当前设备有意义）。
function onConfigDeviceChange() {
  configForm.value.keys = []
  configForm.value.unit = ''
  configForm.value.labels = {}
  configForm.value.colors = {}
  if (configForm.value.deviceId) loadConfigSeries(configForm.value.deviceId)
}

// 配置弹窗里切换 LLD 表格的设备：清空已选卡并重新拉取该设备表格列表。
function onTableDeviceChange() {
  configForm.value.card = ''
  if (configForm.value.deviceId) loadConfigCards(configForm.value.deviceId)
}

// setSeriesColor 序列配色：写入自定义色；点击已选中的色 = 清除自定义恢复按序号自动配色。
function setSeriesColor(k, c) {
  const f = configForm.value
  const next = { ...(f.colors || {}) }
  if (!c || next[k] === c) delete next[k]
  else next[k] = c
  f.colors = next
}

// ---- 文字卡宏插入器：搜索指标列表，点击把 ${指标/实例} 宏插入到光标处 ----
const textTa = ref(null) // 内容 textarea 引用（光标插入用）
const macroKw = ref('') // 宏搜索关键字

// macroChoices 指标候选：按 symbol/instance/label 过滤，上限 60 条避免列表过长。
const macroChoices = computed(() => {
  const kw = macroKw.value.trim().toLowerCase()
  return configSeries.value
    .filter((s) => !kw
      || (s.symbol || '').toLowerCase().includes(kw)
      || (s.instance || '').toLowerCase().includes(kw)
      || (s.label || '').toLowerCase().includes(kw))
    .slice(0, 60)
})

// onTextDeviceChange text 卡切换数据设备：重置搜索并拉取该设备指标列表。
function onTextDeviceChange() {
  macroKw.value = ''
  if (configForm.value.deviceId) loadConfigSeries(configForm.value.deviceId)
}

// insertMacro 把 {设备名:组/指标[/实例]} 宏插入 textarea 光标处（无 ref 时追加到末尾），插入后恢复光标。
function insertMacro(s) {
  const name = deviceName(configForm.value.deviceId) || ''
  const key = [s.group, s.symbol, s.instance].filter(Boolean).join('/')
  const macro = name ? `{${name}:${key}}` : `{设备名:${key}}`
  const el = textTa.value
  const cur = configForm.value.text || ''
  if (!el) { configForm.value.text = cur + macro; return }
  const st = el.selectionStart ?? cur.length
  const en = el.selectionEnd ?? cur.length
  configForm.value.text = cur.slice(0, st) + macro + cur.slice(en)
  nextTick(() => {
    el.focus()
    el.setSelectionRange(st + macro.length, st + macro.length)
  })
}

// 保存：emit 深拷贝表单给父级写回 widget（本组件随 v-if 卸载，无需自行清理）。
function saveConfig() {
  emit('save', JSON.parse(JSON.stringify(configForm.value)))
}
</script>

<template>
  <div v-if="configForm" class="dialog-mask" @click.self="emit('close')">
    <div class="dialog" style="max-width: 720px; width: 92%">
      <h2>配置「{{ WIDGET_META[configForm.type].label }}」</h2>

      <!-- 文字卡片：标题 + Markdown 正文 + 指标宏 + 实时预览 -->
      <template v-if="configForm.type === 'text'">
        <label class="field"><span>标题（留空显示默认标题）</span>
          <input v-model="configForm.title" placeholder="文字卡片" />
        </label>
        <label class="field"><span>内容（支持 Markdown：**粗体** *斜体* `代码` [链接](https://…)；支持指标宏 {设备名:组/指标}）</span>
          <textarea ref="textTa" v-model="configForm.text" rows="6"
            placeholder="支持标题、列表、代码块等有限 Markdown 语法；指标宏如 {alps:system/sysUptime}、{alps:ifHCInOctets/3}（可在下方选设备点击插入）"></textarea>
        </label>
        <div class="field-block">
<span>宏设备（供下方「插入指标宏」选择，宏值由宏内设备名决定）</span>
          <DropdownSelect v-model="configForm.deviceId" :options="deviceOptions" placeholder="选择设备（可选）"
            @update:model-value="onTextDeviceChange" />
        </div>
        <div v-if="configForm.deviceId" class="field-block">
<span>插入指标宏（点击追加到光标处）</span>
          <div class="macro-insert">
            <input v-model="macroKw" placeholder="搜索指标…" />
            <div class="macro-list">
              <button v-for="s in macroChoices" :key="s.key" type="button"
                :title="s.label || s.instance || s.symbol" @click="insertMacro(s)">
                <span class="mono">{{ s.instance ? s.symbol + '/' + s.instance : s.symbol }}</span>
                <span class="hint">{{ s.label || s.instance || '' }}</span>
              </button>
              <p v-if="!macroChoices.length" class="hint">无匹配指标</p>
            </div>
          </div>
        </div>
        <div class="field-block">
<span>预览</span>
          <TextCardBody class="md-preview" :text="configForm.text || ''" :get-text="previewText"
            :get-name="previewName" empty-text="暂无内容" />
        </div>
      </template>

      <!-- 拓扑图：标题 + 地图选择 -->
      <template v-else-if="configForm.type === 'topo'">
        <label class="field"><span>标题（留空显示默认标题）</span>
          <input v-model="configForm.title" placeholder="拓扑图" />
        </label>
        <div class="field-block">
<span>拓扑图</span>
          <DropdownSelect v-model="configForm.mapId" :options="topoMapOptions" placeholder="选择拓扑图" />
        </div>
      </template>

      <!-- 指标图表：标题 + 设备 + 指标多选 + 时间窗 -->
      <template v-else-if="configForm.type === 'chart'">
        <label class="field"><span>标题（留空显示设备名）</span>
          <input v-model="configForm.title" placeholder="指标图表" />
        </label>
        <div class="field-block">
<span>设备</span>
          <DropdownSelect v-model="configForm.deviceId" :options="deviceOptions" placeholder="选择设备"
            @update:model-value="onConfigDeviceChange" />
        </div>
        <div class="field-block">
<span>指标（可多选，按选择顺序配色）</span>
          <SeriesPicker v-model="configForm.keys" :series="configSeries" />
        </div>
        <!-- 序列显示：逐序列图例与线条颜色（对齐模板卡片编辑的数据源行），留空图例按统一宏格式 -->
        <div v-if="configForm.keys.length" class="field-block">
          <span>序列显示（图例留空按统一格式 {主机名:采集组/指标/实例} 显示；点击选中色恢复自动配色）</span>
          <div v-for="(k, ki) in configForm.keys" :key="k" class="cs-row">
            <div class="swatch-row" role="radiogroup" aria-label="线条颜色">
              <button v-for="pc in LINE_COLORS" :key="pc" type="button" class="swatch-dot"
                :class="{ on: (configForm.colors[k] || LINE_COLORS[ki % LINE_COLORS.length]) === pc }"
                :style="{ background: pc }" :title="pc" @click="setSeriesColor(k, pc)"></button>
            </div>
            <input v-model="configForm.labels[k]" :placeholder="formatSeriesRef(deviceName(configForm.deviceId), k)" />
          </div>
        </div>
        <div class="field-block">
<span>时间范围</span>
          <DropdownSelect v-model="configForm.rangeSec" :options="RANGE_OPTIONS" />
        </div>
        <div class="field-block">
<span>Y 轴单位（影响刻度与数值格式）</span>
          <DropdownSelect v-model="configForm.unit" :options="UNIT_OPTIONS" placeholder="自动" />
        </div>
      </template>

      <!-- LLD 表格：标题 + 设备 + 该设备的表格卡选择 -->
      <template v-else-if="configForm.type === 'table'">
        <label class="field"><span>标题（留空显示「设备名 · 卡名」）</span>
          <input v-model="configForm.title" placeholder="LLD 表格" />
        </label>
        <div class="field-block">
<span>设备</span>
          <DropdownSelect v-model="configForm.deviceId" :options="deviceOptions" placeholder="选择设备"
            @update:model-value="onTableDeviceChange" />
        </div>
        <div class="field-block">
<span>表格卡（来自设备挂载的卡片模板，展示 LLD 实例行）</span>
          <DropdownSelect v-model="configForm.card" :options="configCards" placeholder="选择表格卡" />
        </div>
      </template>

      <div class="dialog-actions">
        <button @click="emit('close')">取消</button>
        <button class="primary" @click="saveConfig">保存</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 图表配置·序列显示编辑行：色板 + 图例输入（对齐模板卡片编辑的数据源行） */
.cs-row { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.cs-row input {
  flex: 1; min-width: 0; height: 30px; padding: 0 9px;
  background: var(--bg-input); color: var(--text);
  border: 1px solid var(--border-strong); border-radius: 4px;
  font-size: 12.5px; font-family: inherit; outline: none;
}
.cs-row input:focus { border-color: var(--accent); }
.swatch-row { display: flex; gap: 5px; flex: none; }
.swatch-dot { width: 14px; height: 14px; border-radius: 50%; border: none; padding: 0; cursor: pointer; opacity: 0.85; }
.swatch-dot.on { box-shadow: 0 0 0 2px var(--bg-panel), 0 0 0 3.5px var(--accent); opacity: 1; }

/* 配置弹窗宏插入器：搜索框 + 紧凑候选列表（卡片内滚动） */
.macro-insert { display: flex; flex-direction: column; gap: 6px; }
.macro-list {
  display: flex; flex-direction: column;
  max-height: 180px; overflow: auto;
  border: 1px solid var(--border); border-radius: calc(var(--radius) - 2px);
  background: var(--bg-muted);
}
.macro-list button {
  display: flex; align-items: center; justify-content: space-between; gap: 10px;
  width: 100%; padding: 5px 10px; border: none; border-radius: 0;
  background: none; text-align: left; font-size: 12.5px; cursor: pointer;
}
.macro-list button:hover { background: var(--accent-soft); }
.macro-list button .hint { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 弹窗内非 input 字段块（下拉/预览）：模拟 label.field 的布局节奏 */
.field-block { display: block; margin-bottom: 13px; }
.field-block > span { display: block; margin-bottom: 5px; color: var(--text-dim); font-size: 12px; }

/* 预览区底色（正文渲染样式在 TextCardBody 组件内） */
.md-preview {
  background: var(--bg-muted); border-radius: calc(var(--radius) - 2px);
  padding: 10px 12px; min-height: 48px; max-height: 160px;
}
</style>
