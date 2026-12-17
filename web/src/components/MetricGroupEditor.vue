<script setup>
// MetricGroupEditor：单个采集组的结构化编辑。
// 指标表（symbol/OID/类型/处理步骤）+ LLD 发现列 + 实例过滤。
// 直接修改传入的 group 对象（父组件持有其响应式引用）。
/* eslint-disable vue/no-mutating-props -- 设计约定：编辑器就地修改父组件传入的响应式对象（父组件保存时统一读取），避免逐字段 emit 样板；校验集中在父组件保存时进行 */
import { ref, computed } from 'vue'
import ProcessingSteps from './ProcessingSteps.vue'
import EnumValuesEditor from './EnumValuesEditor.vue'
import Hint from './Hint.vue'
import { confirm } from './confirm.js'
import { BUILTIN_TRANSFORMS } from '../lib/transforms.js'

const props = defineProps({
  group: { type: Object, required: true },
  disabled: { type: Boolean, default: false },
  // transforms 为可引用的预处理模板候选（全局自定义项），内置项由本组件自动合并。
  transforms: { type: Array, default: () => [] },
  // retention 为后端 /api/retention 的保留策略（天），用于展示指标有效保存时长。
  retention: { type: Object, default: () => ({ raw_days: 90, five_min_days: 180, one_hour_days: 365, compression_days: 7 }) },
})

// xfOptions 预处理模板候选：内置 + 自定义（与内置重名时内置优先），分组展示。
const xfOptions = computed(() => {
  const out = BUILTIN_TRANSFORMS.map((t) => ({ value: t.name, label: t.label, group: '内置' }))
  const seen = new Set(out.map((o) => o.value))
  props.transforms.forEach((t) => {
    if (t && t.name && !seen.has(t.name)) { seen.add(t.name); out.push({ value: t.name, label: t.name, group: '自定义' }) }
  })
  return out
})

const editingMetric = ref(null)   // 正在编辑的指标对象
const editingIdx = ref(-1)

// effectiveDays 计算指标的有效 raw 保存天数：
// history_days 未配置 → 全局默认 raw_days；显式配置即生效（Zabbix override 语义，无硬上限）。
function effectiveDays(m) {
  return Number(m.history_days) || Number(props.retention.raw_days) || 90
}

const METRIC_TYPES = [
  { value: 'gauge', label: 'gauge（瞬时值）' },
  { value: 'counter', label: 'counter（计数器）' },
  { value: 'enum', label: 'enum（枚举状态）' },
  { value: 'string', label: 'string（文本）' },
  { value: 'timeticks', label: 'timeticks（运行时长）' },
]

const isLLD = () => (props.group.discovery || []).length > 0

function addMetric() {
  props.group.metrics.push({ symbol: '', oid: '', type: 'gauge', processing: [] })
  editingMetric.value = props.group.metrics[props.group.metrics.length - 1]
  editingIdx.value = props.group.metrics.length - 1
}

function editMetric(idx) {
  if (props.disabled) return
  editingMetric.value = props.group.metrics[idx]
  editingIdx.value = idx
}

function removeMetric(idx) {
  props.group.metrics.splice(idx, 1)
}

function closeMetricEditor() {
  editingMetric.value = null
  editingIdx.value = -1
}

function saveMetric() {
  // 校验由后端保存时兜底，这里做基本提示。
  closeMetricEditor()
}

function stepsSummary(m) {
  if (!m.processing || m.processing.length === 0) return '—'
  return m.processing.map(stepsLabel).join(' → ')
}

function stepsLabel(s) {
  if (s.rate) return 'rate'
  if (s.delta) return 'delta'
  if (s.multiply != null) return `×${s.multiply}`
  if (s.divide != null) return `÷${s.divide}`
  if (s.expr) return `expr`
  return '?'
}

function addDiscoveryRow() {
  props.group.discovery.push({ macro: '', oid: '' })
}

function removeDiscoveryRow(idx) {
  props.group.discovery.splice(idx, 1)
}

// xfTitle 预处理引用的悬浮说明：内置展示语义描述，自定义展示种类。
function xfTitle(name) {
  const b = BUILTIN_TRANSFORMS.find((t) => t.name === name)
  if (b) return `${b.label}：${b.desc}`
  const c = props.transforms.find((t) => t && t.name === name)
  return c ? `${name}（${c.kind}）` : name
}

// addDiscoveryTransform 追加预处理引用（恒空下拉选中即追加，防重复引用）。
function addDiscoveryTransform(d, name) {
  if (!name) return
  if (!Array.isArray(d.transforms)) d.transforms = []
  if (!d.transforms.includes(name)) d.transforms.push(name)
}

function removeDiscoveryTransform(d, idx) {
  if (Array.isArray(d.transforms)) d.transforms.splice(idx, 1)
}

function toggleLLD() {
  if (props.group.discovery.length > 0) {
    props.group.discovery = []
    props.group.filter = null
    if (!props.group.indexes || props.group.indexes.length === 0) props.group.indexes = []
  } else {
    props.group.discovery = [{ macro: 'ifname', oid: '' }]
    if (!props.group.indexes || props.group.indexes.length === 0) {
      props.group.indexes = [{ labelname: 'ifIndex' }]
    }
    props.group.filter = { include: [], exclude: [{ macro: '', regex: '' }] }
  }
}

function addFilterRow(kind) {
  props.group.filter[kind].push({ macro: '', regex: '' })
}

function removeFilterRow(kind, idx) {
  props.group.filter[kind].splice(idx, 1)
}

function updateEnum(m, pairs) {
  m.enum_values = pairs
}
</script>

<template>
  <div>
    <div class="row-set">
      <label class="field" style="max-width: 220px">
        <span>组名称</span>
        <input v-model="group.name" data-mge="name" :disabled="disabled" placeholder="interfaces" />
      </label>
      <label class="field" style="max-width: 160px">
        <span>采集间隔</span>
        <input v-model="group.interval" :disabled="disabled" placeholder="60s" />
      </label>
      <label class="field lld-toggle">
        <span>LLD 实例发现</span>
        <label class="check">
          <input type="checkbox" :checked="isLLD()" :disabled="disabled" @change="toggleLLD" />
          walk 子树按实例展开（接口、盘位、传感器…）
        </label>
      </label>
    </div>

    <!-- LLD 发现列 -->
    <div v-if="isLLD()" class="sub-block">
      <h4>发现列（walk 后每个实例获得一个宏）<Hint>预处理：对发现的原始值按序执行预处理模板（如 MAC 归一化），自定义项在「配置 → 预处理模板」维护</Hint></h4>
      <div v-for="(d, i) in group.discovery" :key="`d${i}`" class="inline-row">
        <input v-model="d.macro" :disabled="disabled" placeholder="宏名，如 ifname" class="w-macro" />
        <input v-model="d.oid" :disabled="disabled" placeholder="OID，如 .1.3.6.1.2.1.31.1.1.1.1" class="mono" />
        <span v-for="(name, j) in d.transforms || []" :key="`t${j}`" class="xf-chip" :title="xfTitle(name)">
          <span class="xf-n">{{ name }}</span>
          <button v-if="!disabled" class="xf-x" :aria-label="`移除预处理 ${name}`" @click="removeDiscoveryTransform(d, j)">×</button>
        </span>
        <DropdownSelect v-if="!disabled" style="flex: 0 0 128px" placeholder="＋ 预处理" :model-value="''" :options="xfOptions" @change="(v) => addDiscoveryTransform(d, v)" />
        <button v-if="!disabled" class="danger" @click="removeDiscoveryRow(i)">删</button>
      </div>
      <button v-if="!disabled" @click="addDiscoveryRow">＋ 添加发现列</button>
    </div>

    <!-- 实例过滤 -->
    <div v-if="isLLD() && group.filter" class="sub-block">
      <h4>实例过滤<Hint>正则匹配实例行；exclude 命中即丢弃，include 全命中才保留。支持 <span class="mono">@全局正则名</span> 与 <span class="mono">&#123;{$宏}&#125;</span> 引用</Hint></h4>
      <div v-for="(f, i) in group.filter.exclude" :key="`e${i}`" class="inline-row">
        <span class="badge dim">exclude</span>
        <input v-model="f.macro" :disabled="disabled" placeholder="宏名" class="w-macro" />
        <input v-model="f.regex" :disabled="disabled" placeholder="正则，如 (?i)^(null|lo)[0-9]*$" class="mono" />
        <button v-if="!disabled" class="danger" @click="removeFilterRow('exclude', i)">删</button>
      </div>
      <div v-for="(f, i) in group.filter.include" :key="`i${i}`" class="inline-row">
        <span class="badge ok">include</span>
        <input v-model="f.macro" :disabled="disabled" placeholder="宏名" class="w-macro" />
        <input v-model="f.regex" :disabled="disabled" placeholder="正则" class="mono" />
        <button v-if="!disabled" class="danger" @click="removeFilterRow('include', i)">删</button>
      </div>
      <div v-if="!disabled" style="display: flex; gap: 8px">
        <button @click="addFilterRow('exclude')">＋ 排除规则</button>
        <button @click="addFilterRow('include')">＋ 保留规则</button>
      </div>
    </div>

    <!-- 指标列表 -->
    <div class="sub-block">
      <h4>指标（{{ group.metrics.length }}）</h4>
      <table class="data">
        <thead>
          <tr>
            <th>Symbol</th>
            <th>OID</th>
            <th>类型</th>
            <th>处理步骤</th>
            <th style="width: 84px">保存</th>
            <th style="width: 130px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(m, i) in group.metrics" :key="i">
            <td class="mono">{{ m.symbol }}</td>
            <td class="mono">{{ m.oid }}</td>
            <td>{{ m.type }}</td>
            <td class="mono">{{ stepsSummary(m) }}</td>
            <td>
              <span class="badge" :class="{ dim: !m.history_days }">
                {{ m.history_days ? `${effectiveDays(m)} 天` : `默认 ${effectiveDays(m)} 天` }}
              </span>
            </td>
            <td>
              <button :disabled="disabled" @click="editMetric(i)">编辑</button>
              <button v-if="!disabled" class="danger" style="margin-left: 6px" @click="removeMetric(i)">删</button>
            </td>
          </tr>
        </tbody>
      </table>
      <button v-if="!disabled" style="margin-top: 10px" @click="addMetric">＋ 添加指标</button>
    </div>

    <!-- 指标编辑对话框（全屏表单：内容可滚动） -->
    <div v-if="editingMetric" class="dialog-mask" @click.self="closeMetricEditor">
      <div class="dialog fullscreen">
        <div class="fs-header">
          <h2>编辑指标</h2>
          <div class="fs-actions">
            <button @click="closeMetricEditor">取消</button>
            <button class="primary" :disabled="!editingMetric.symbol || !editingMetric.oid" @click="saveMetric">确定</button>
          </div>
        </div>
        <div class="fs-body">
          <div class="row-set">
            <!-- 主字段（Symbol/OID）弹性占宽突出重点，辅助字段定宽 -->
            <label class="field" style="flex: 1 1 220px; max-width: 320px"><span>Symbol（series 名称）</span><input v-model="editingMetric.symbol" placeholder="ifHCInOctets" /></label>
            <label class="field" style="flex: 1.6 1 280px"><span>OID（列前缀）</span><input v-model="editingMetric.oid" class="mono" placeholder=".1.3.6.1.2.1.31.1.1.1.6" /></label>
            <label class="field" style="max-width: 200px"><span>类型</span>
              <DropdownSelect v-model="editingMetric.type" :options="METRIC_TYPES" />
            </label>
            <label class="field" style="max-width: 140px"><span>采集间隔（覆盖组）</span><input v-model="editingMetric.interval" class="mono" placeholder="留空=组默认" /></label>
            <label class="field" style="max-width: 140px"><span>保存天数</span><input v-model="editingMetric.history_days" type="number" min="1" :placeholder="`留空=全局默认 ${Number(retention.raw_days) || 90} 天`" /></label>
          </div>

          <div v-if="editingMetric.type === 'enum'" class="sub-block">
            <h4>枚举映射（数值 → 文本）</h4>
            <EnumValuesEditor :values="editingMetric.enum_values || {}" @change="(v) => updateEnum(editingMetric, v)" />
          </div>

          <div class="sub-block">
            <h4>处理步骤（自上而下依次执行）</h4>
            <ProcessingSteps :steps="editingMetric.processing || []" @update:steps="(s) => (editingMetric.processing = s)" />
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.row-set { display: flex; gap: 14px; flex-wrap: wrap; align-items: flex-end; }
.row-set .field { margin-bottom: 8px; }
.lld-toggle .check { display: flex; align-items: center; gap: 6px; font-size: 13px; }
.lld-toggle .check input { width: auto; }
.sub-block { margin: 14px 0; padding: 12px; border: 1px dashed var(--border-strong); border-radius: 8px; }
.sub-block h4 { margin: 0 0 10px; font-size: 12.5px; color: var(--text-dim); }
.inline-row { display: flex; gap: 8px; margin-bottom: 8px; align-items: center; }
.inline-row input { flex: 1; }
/* 宏名列统一宽度（发现列与实例过滤行共用），OID/正则吃剩余宽度 */
.w-macro { flex: 0 0 170px !important; }
/* 预处理引用 chip：badge 同语言（软底胶囊 + 可移除 ×） */
.xf-chip {
  display: inline-flex; align-items: center; gap: 3px;
  flex: 0 0 auto; min-width: 0; max-width: 170px;
  padding: 3px 5px 3px 9px;
  border-radius: 999px;
  background: var(--accent-soft); color: var(--accent);
  font-size: 11.5px; font-weight: 600; line-height: 1.4;
}
.xf-chip .xf-n { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.xf-chip .xf-x { flex: none; border: none; background: none; padding: 0 3px; font: inherit; font-size: 13px; line-height: 1; color: inherit; opacity: 0.6; cursor: pointer; }
.xf-chip .xf-x:hover { opacity: 1; color: var(--err); }

@media (max-width: 768px) {
  .row-set { flex-direction: column; align-items: stretch; }
  .inline-row { flex-wrap: wrap; }
  .inline-row input, .inline-row select { flex: 1 1 110px !important; min-width: 0 !important; }
}
</style>
