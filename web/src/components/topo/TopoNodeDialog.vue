<!-- TopoNodeDialog.vue：元素属性对话框（整改 R-7 从 TopoMapView.vue 抽出，模式同 dashboard/CardConfigDialog：
     对话框组件内聚表单交互与局部数据加载，写操作 emit 父级）。编辑元素显示标签/图标/图标下方文字
     （指标宏插入下拉）+ 连线管理区（Zabbix Maps 风格：连线在元素属性中增删改，画布点线仅辅助入口）。
     宏选项 series/既有连线列表（随父级 g 联动）在本组件加载；保存/移除元素/建线/删线/打开连线配置
     emit 父级执行（graph 坐标读取与页面刷新留在拓扑页）。
     模板经本地引用 form 绑定表单字段：form 与 props.dlg 指向同一对象（父级每次打开新建对象，
     共享引用语义不变，父级 saveNode/addNodeLink 读取的仍是同一编辑中对象），规避
     vue/no-mutating-props 对 prop 属性 v-model 直写的拦截。 -->
<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../../api/index.js'
import { stripDevKey } from '../../macros.js'
import DropdownSelect from '../DropdownSelect.vue'
import Dialog from '../Dialog.vue'
import TopoIconPicker from '../TopoIconPicker.vue'
import { confirm } from '../confirm.js'
import { statusText } from './topoRender.js'

const props = defineProps({
  // 元素属性表单 { id, nodeType, deviceId, name, host, status, label, icon, subLabel, series, newLinkTo }
  // （父级每次打开新建对象，引用替换触发本组件加载宏选项）
  dlg: { type: Object, default: null },
  nodes: { type: Array, default: () => [] }, // /graph 响应的 nodes 数组
  links: { type: Array, default: () => [] }, // /graph 响应的 links 数组
})
const emit = defineEmits(['close', 'save', 'remove', 'open-link', 'add-link', 'remove-link'])

// 表单对象本地引用：与 props.dlg 指向同一对象（引用替换时同步，见文件头注释）
const form = ref(null)
watch(() => props.dlg, (dlg) => {
  form.value = dlg
  if (dlg) loadNodeSeries(dlg)
})

// 元素属性对话框的宏插入下拉选项：宏语法与连线一致 {设备名:指标键}（选项文案对齐连线宏按钮）。
// 设备节点 = 本节点设备的指标；图片节点 = 图上所有设备（按设备去重）的指标，便于图片标注引用设备数据
async function loadNodeSeries(dlg) {
  const items = [] // [{ name: 节点显示名, dev: 设备ID }]
  if (dlg.nodeType === 'image') {
    const seen = new Set()
    for (const n of props.nodes || []) {
      if (n.deviceId > 0 && !seen.has(n.deviceId)) {
        seen.add(n.deviceId)
        items.push({ name: n.label || n.name, dev: n.deviceId })
      }
    }
  } else if (dlg.deviceId > 0) {
    items.push({ name: dlg.label || dlg.name, dev: dlg.deviceId })
  }
  const opts = await Promise.all(items.map(async (it) => {
    try {
      const list = await api.listSeries(it.dev)
      return list.map((s) => ({
        value: `${it.name}:${stripDevKey(s.key)}`, // 插入宏体 = 设备名:干净指标键（insertMacro 补花括号）
        label: `{${it.name}:${[s.label || s.instance, s.name || s.symbol, s.unit].filter(Boolean).join(' · ')}}`,
      }))
    } catch { return [] } // 单设备加载失败跳过，不影响其他设备
  }))
  if (props.dlg?.id !== dlg.id) return // 对话框已关闭或已切换到其他元素
  dlg.series = opts.flat()
}

// ---- 元素属性：图标下方文字的宏插入下拉（设备系列可能几十个，按钮行放不下） ----
// 选项 = 本设备指标列表（打开对话框时异步填充）；选中即插入光标处并复位，便于连续插入
const nodeSubInput = ref(null)
const nodeMacroPick = ref('')
const nodeSubBtns = computed(() => props.dlg?.series || [])
watch(nodeMacroPick, (v) => {
  if (!v) return
  insertMacro(v)
  nodeMacroPick.value = ''
})
// 在 textarea 光标处插入宏文本（无选区/未聚焦时追加到末尾）。
// dlg/el/字段名固定为本对话框（原 TopoMapView 双对话框共用函数的参数化收敛为单场景）
function insertMacro(macro) {
  const dlg = props.dlg
  const el = nodeSubInput.value
  const field = 'subLabel'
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

// ---- 元素属性中的连线管理（Zabbix Maps 风格：连线在元素属性中配置，画布点线仅辅助入口） ----
// 该设备既有连线（dlg 打开期间随父级 g 联动刷新：编辑/删除单条连线保存后列表即时更新）
const nodeLinks = computed(() => {
  const dlg = props.dlg
  if (!dlg) return []
  return (props.links || [])
    .filter((l) => l.node_a === dlg.id || l.node_b === dlg.id)
    .map((l) => {
      const mine = l.node_a === dlg.id
      const peerId = mine ? l.node_b : l.node_a
      const n = (props.nodes || []).find((x) => x.id === peerId)
      const cnt = (l.metrics_a || []).length + (l.metrics_b || []).length
      return {
        id: l.id,
        dir: mine ? '→' : '←',
        peer: n ? (n.label || n.name || '图片元素') : '已删除节点',
        summary: l.id < 0 ? 'LLDP 自动连线（虚线，随邻居快照生成）' : l.label || (cnt ? `${cnt} 项指标` : '未配置指标'),
        auto: l.id < 0, // 未纳管邻居自动虚线：不可编辑/删除（负 ID 不落库）
        raw: l,
      }
    })
})

// 可连接的对端设备：图内其他设备，排除已与当前设备有连线的（建线查重的前置收敛）
function linkableNodeOptions() {
  const dlg = props.dlg
  if (!dlg) return []
  const linked = new Set(
    (props.links || [])
      .filter((l) => l.node_a === dlg.id || l.node_b === dlg.id)
      .map((l) => (l.node_a === dlg.id ? l.node_b : l.node_a)),
  )
  return (props.nodes || [])
    .filter((n) => n.id !== dlg.id && !linked.has(n.id))
    .map((n) => ({ value: n.id, label: n.label || n.name }))
}

function onSave() { emit('save', props.dlg) }

// 移除元素：确认交互在本组件，删除 API 与页面刷新 emit 父级执行
async function onRemove() {
  const dlg = props.dlg
  if (!dlg) return
  if (!await confirm({ title: '移除元素', message: `从拓扑图移除「${dlg.name}」？（不影响设备本身与采集）`, danger: true, confirmText: '移除' })) return
  emit('remove', dlg)
}

// 添加连线：校验/建线（createLinkChecked 查重 + api.createTopoLink）在父级执行
function addNodeLink() { emit('add-link', props.dlg) }

function openLinkDlg(link) { emit('open-link', link) }

// 删除连线：确认交互在本组件，删除 API 与页面刷新 emit 父级执行
async function removeNodeLink(row) {
  if (!await confirm({ title: '删除连线', message: `删除与「${row.peer}」的连接？`, danger: true, confirmText: '删除' })) return
  emit('remove-link', row)
}
</script>

<template>
  <Dialog :open="!!form" persistent :title="form?.nodeType === 'image' ? '图片属性' : '元素属性 — ' + form?.name" @close="emit('close')">
    <form id="topo-node-form" novalidate @submit.prevent="onSave">
      <p v-if="form.nodeType === 'device'" class="hint">{{ form.host }} · {{ statusText(form.status) }}（状态由采集自动叠加，不可手工设置）</p>
      <label class="field"><span>显示标签（{{ form.nodeType === 'image' ? '图片元素名称，选填' : '空 = 设备名' }}）</span><input v-model="form.label" placeholder="如：核心出口" /></label>
      <label class="field"><span>图标下方文字（选填，支持换行）</span>
        <div v-if="nodeSubBtns.length" class="macro-row">
          <DropdownSelect v-model="nodeMacroPick" :options="nodeSubBtns" placeholder="选择指标，插入宏到光标处" />
        </div>
        <textarea ref="nodeSubInput" v-model="form.subLabel" rows="2" placeholder="如：{alps:system/sysUptime} 在线 {alps:interfaces/ifHCInOctets/7} 入流量（设备名可任意受管设备，不必在图上）"></textarea>
      </label>
      <p class="hint">{{ form.nodeType === 'image' ? '图片元素可引用任意受管设备的指标宏 {设备名:指标}（不要求设备摆在图上；下拉按图上设备生成）；纯文字直接输入即可，支持换行。' : '下拉选项即宏（格式同连线标签 {设备名:指标}），选择后插入光标处；也可手写引用任意受管设备。保存后花括号内为合法引用时显示对应设备实时值（格式化+单位，无值显示 –），其余文字原样显示。' }}</p>
      <label v-if="form.nodeType !== 'external'" class="field"><span>{{ form.nodeType === 'image' ? '图片' : '设备图标' }}</span><TopoIconPicker v-model="form.icon" /></label>

      <div class="node-links">
        <div class="node-links-head"><b>连线</b></div>
        <p v-if="!nodeLinks.length" class="hint" style="margin: 0">该元素暂无连线，选择对端元素建立第一条连接。</p>
        <div v-for="row in nodeLinks" :key="row.id" class="node-link-row">
          <span class="nl-dir">{{ row.dir }}</span>
          <span class="nl-peer" :title="row.summary">{{ row.peer }}</span>
          <span class="nl-sum">{{ row.summary }}</span>
          <button v-if="!row.auto" type="button" class="nl-btn" title="编辑连线指标配置" @click="openLinkDlg(row.raw)">编辑</button>
          <button v-if="!row.auto" type="button" class="nl-btn danger" title="删除连线" @click="removeNodeLink(row)">删除</button>
        </div>
        <div class="nl-add">
          <DropdownSelect v-model="form.newLinkTo" :options="linkableNodeOptions()" placeholder="选择对端元素添加连线" />
          <button type="button" class="primary" :disabled="!form.newLinkTo" @click="addNodeLink">添加连线</button>
        </div>
      </div>
    </form>

    <template #actions>
      <button type="button" class="danger" @click="onRemove">移除元素</button>
      <span class="spacer" />
      <button type="button" @click="emit('close')">取消</button>
      <button type="submit" form="topo-node-form" class="primary" style="margin-left: 8px">保存</button>
    </template>
  </Dialog>
</template>

<style scoped>
/* 连线配置对话框：设备名宏快捷按钮行（本对话框为「图标下方文字」的宏插入下拉行，选项见 loadNodeSeries） */
.macro-row { display: flex; flex-wrap: wrap; gap: 4px; margin-bottom: 6px; }
.spacer { flex: 1; }
/* 元素属性对话框内的连线管理区块（Zabbix Maps：连线在元素属性中管理） */
.node-links { margin-top: 4px; padding-top: 10px; border-top: 1px solid var(--border); }
.node-links-head b { font-size: 13px; }
.node-link-row {
  display: flex; align-items: center; gap: 8px;
  padding: 6px 8px; margin: 6px 0;
  background: var(--bg-muted); border-radius: calc(var(--radius) - 4px);
  font-size: 12.5px;
}
.node-link-row .nl-dir { color: var(--accent); font-weight: 600; flex: none; }
.node-link-row .nl-peer { font-weight: 600; color: var(--text); flex: none; max-width: 160px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-link-row .nl-sum { color: var(--text-dim); flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-link-row .nl-btn { flex: none; height: 22px; padding: 0 8px; font-size: 11.5px; border-radius: 4px; }
.node-link-row .nl-btn.danger { color: var(--err); }
.node-link-row .nl-btn.danger:hover { border-color: var(--err); }
.nl-add { display: flex; align-items: center; gap: 8px; margin-top: 8px; }
.nl-add > :first-child { flex: 1; }
.nl-add .primary { flex: none; height: 30px; padding: 0 12px; }
.nl-add .primary:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
