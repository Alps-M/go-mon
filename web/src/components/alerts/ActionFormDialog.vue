<script setup>
// 动作编辑对话框（Zabbix「告警→动作」：条件→操作）：从 Alerts.vue 拆出的表单组件。
// 契约：
// - props.open 打开对话框；props.action 为编辑对象（null = 新建，event_source 取 props.source）
// - props.channels / devices / templates 供媒介勾选与条件值候选（触发器名称/关联模板等）
// - 打开时按 action 重建表单草稿（原 openCreateAction/openEditAction 行为）
// - emit('close') 请求关闭；emit('saved') 保存成功（主视图负责关闭并整页重载）
import { computed, ref, watch } from 'vue'
import Dialog from '../Dialog.vue'
import DropdownSelect from '../DropdownSelect.vue'
import { api } from '../../api/index.js'
import { toast } from '../../toast.js'
import { markInvalidFields } from '../../composables/useFormErrors.js'
import {
  CHANNEL_MSG_FIELDS, CONDITION_OPS, DEFAULT_MSG_TEMPLATES, DISCOVERY_COND_TYPES,
  MACRO_HINTS, TRIGGER_COND_TYPES, SEVERITIES, channelTypeLabel, discoveryMacroHint,
  effectiveConditions, effectiveOperations,
} from './shared.js'

const props = defineProps({
  open: { type: Boolean, default: false },
  action: { type: Object, default: null }, // 编辑对象；null = 新建
  source: { type: String, default: 'trigger' }, // 新建时的事件源（主视图动作子 Tab 当前值）
  channels: { type: Array, default: () => [] },
  devices: { type: Array, default: () => [] },
  templates: { type: Array, default: () => [] },
})
const emit = defineEmits(['close', 'saved'])

const draft = ref(null)
const formError = ref('')

const condTypes = computed(() => (draft.value?.event_source === 'discovery' ? DISCOVERY_COND_TYPES : TRIGGER_COND_TYPES))

// 条件值候选（severity 用下拉；其余类型给输入/下拉）
const deviceGroupsOptions = computed(() => {
  const set = new Set()
  for (const d of props.devices || []) if (d.group_name) set.add(d.group_name)
  return [...set].map((name) => ({ value: name, label: name }))
})

function condValueOptions(type) {
  if (type === 'severity') return SEVERITIES
  if (type === 'device_group') return deviceGroupsOptions.value
  if (type === 'group_name') return [{ value: '', label: '任意', blank: true }]
  if (type === 'template_name') return props.templates.map((t) => ({ value: t.name, label: t.name }))
  return null // 自由输入
}

const emptyCondition = () => ({ type: 'severity', op: 'ge', value: 'warning' })
const emptyOperation = () => ({ type: 'notify', delay: '', interval: '', channel_ids: [], msg_title: '', msg_body: '', graph_on: true, graph_window: '' })
// 图表时间窗选项（对齐后端 parseGraphWindow；'' = 默认 1h）
const GRAPH_WINDOWS = [
  { label: '默认（1 小时）', value: '' },
  { label: '30 分钟', value: '30m' },
  { label: '1 小时', value: '1h' },
  { label: '3 小时', value: '3h' },
  { label: '6 小时', value: '6h' },
  { label: '24 小时', value: '24h' },
]

// 打开时重建草稿（原 openCreateAction / openEditAction 合并：action 空 = 新建）
watch(() => props.open, (v) => {
  if (!v) return
  formError.value = ''
  const a = props.action
  if (!a) {
    draft.value = {
      name: '',
      event_source: props.source,
      calc_type: 'all',
      conditions: [],
      operations: [emptyOperation()],
      enabled: true,
      msg_problem_title: '',
      msg_problem_body: '',
      msg_recovery_title: '',
      msg_recovery_body: '',
      msg_update_title: '',
      msg_update_body: '',
    }
    return
  }
  const d = {
    name: a.name,
    event_source: a.event_source || 'trigger',
    calc_type: a.calc_type === 'any' ? 'any' : 'all',
    conditions: effectiveConditions(a).map((c) => ({ ...c })),
    operations: effectiveOperations(a).map((op) => ({
      type: 'notify',
      delay: op.delay || '',
      interval: op.interval || '',
      channel_ids: Array.isArray(op.channel_ids) ? [...op.channel_ids] : [],
      msg_title: op.msg_title || '',
      msg_body: op.msg_body || '',
      // 附图开关：graph_mode 'off' 才关闭（'' / 'on' / 旧数据均视为附带）
      graph_on: (op.graph_mode || '') !== 'off',
      graph_window: op.graph_window || '',
    })),
    enabled: a.enabled !== false,
    msg_problem_title: a.msg_problem_title || '',
    msg_problem_body: a.msg_problem_body || '',
    msg_recovery_title: a.msg_recovery_title || '',
    msg_recovery_body: a.msg_recovery_body || '',
    msg_update_title: a.msg_update_title || '',
    msg_update_body: a.msg_update_body || '',
  }
  if (d.conditions.length === 0) d.conditions = [emptyCondition()]
  if (d.operations.length === 0) d.operations = [emptyOperation()]
  draft.value = d
})

function addCondition() {
  draft.value.conditions.push(emptyCondition())
}

function removeCondition(i) {
  draft.value.conditions.splice(i, 1)
}

function addOperation() {
  draft.value.operations.push(emptyOperation())
}

function removeOperation(i) {
  draft.value.operations.splice(i, 1)
}

// 条件类型切换：切到 severity 默认 ge+warning；其余默认 eq
function onCondTypeChange(c) {
  if (c.type === 'severity') { c.op = 'ge'; c.value = 'warning' }
  else { c.op = 'eq'; c.value = '' }
}

function toggleIdIn(arr, id) {
  if (!Array.isArray(arr)) return
  const i = arr.indexOf(id)
  if (i >= 0) arr.splice(i, 1)
  else arr.push(id)
}

async function saveAction() {
  formError.value = ''
  const errors = []
  if (!(draft.value.name || '').trim()) errors.push({ selector: '#ac-name', msg: '请填写动作名称' })
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    formError.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`
    return
  }
  // 条件与操作合法性（与后端 validateAlertAction 对齐）
  for (const c of draft.value.conditions) {
    if (!c.type) return void (formError.value = '存在条件未选择类型')
    if (c.op === 'eq' && c.type === 'severity' && !c.value) return void (formError.value = '存在条件未填写值')
    if (c.op !== 'like' && !c.value) return void (formError.value = '存在条件未填写值')
  }
  const payload = {
    name: draft.value.name.trim(),
    event_source: draft.value.event_source,
    calc_type: draft.value.calc_type,
    conditions: draft.value.conditions.map((c) => ({ type: c.type, op: c.op, value: String(c.value ?? '') })),
    operations: draft.value.operations.map((op) => ({
      type: 'notify',
      delay: op.delay || '',
      interval: op.interval || '',
      channel_ids: [...(op.channel_ids || [])],
      msg_title: op.msg_title || '',
      msg_body: op.msg_body || '',
      graph_mode: op.graph_on === false ? 'off' : 'on',
      graph_window: op.graph_on === false ? '' : (op.graph_window || ''),
    })),
    enabled: draft.value.enabled,
    msg_problem_title: draft.value.msg_problem_title || '',
    msg_problem_body: draft.value.msg_problem_body || '',
    msg_recovery_title: draft.value.msg_recovery_title || '',
    msg_recovery_body: draft.value.msg_recovery_body || '',
    msg_update_title: draft.value.msg_update_title || '',
    msg_update_body: draft.value.msg_update_body || '',
  }
  try {
    if (props.action) {
      await api.updateAlertAction(props.action.id, payload)
      toast.success('动作已更新')
    } else {
      await api.createAlertAction(payload)
      toast.success('动作已创建')
    }
    emit('saved')
  } catch (e) {
    formError.value = e.message
  }
}
</script>

<template>
  <Dialog :open="open" width="wide" persistent @close="emit('close')">
    <!-- 标题含动态 badge，title prop 仅支持文本，保留插槽内 h2 -->
    <h2>
{{ action ? '编辑动作' : '新建动作' }}
      <span class="badge dim" style="font-size: 11px; vertical-align: 2px">{{ draft.event_source === 'discovery' ? '自动发现动作' : '触发器动作' }}</span>
    </h2>

    <!-- 分区 1：基本信息（名称 / 事件源 / 状态） -->
    <div class="dlg-section flush">
      <div class="dlg-grid" style="grid-template-columns: minmax(0, 1fr) 150px 150px; align-items: end">
        <label class="field"><span>动作名称</span><input id="ac-name" v-model="draft.name" required placeholder="高严重级别通知" /></label>
        <label class="field"><span>事件源</span>
          <DropdownSelect id="ac-source" v-model="draft.event_source" :options="[
            { value: 'trigger', label: '触发器动作' },
            { value: 'discovery', label: '自动发现动作' },
          ]" />
        </label>
        <div class="field">
<span>状态</span>
          <div class="pill-group">
            <label class="pill ok" :class="{ on: draft.enabled }"><input type="radio" :value="true" v-model="draft.enabled" />启用</label>
            <label class="pill paused" :class="{ on: !draft.enabled }"><input type="radio" :value="false" v-model="draft.enabled" />暂停</label>
          </div>
        </div>
      </div>
    </div>

    <!-- 分区 2：触发条件（对齐 Zabbix action conditions：字母编号行 + AND/OR 计算） -->
    <div class="dlg-section">
      <div class="cond-head">
        <h3 class="tpl-section-title" style="margin: 0">触发条件 <span class="dlg-sub">不添加条件时匹配全部事件</span></h3>
        <div class="pill-group">
          <label class="pill" :class="{ on: draft.calc_type === 'all' }"><input type="radio" value="all" v-model="draft.calc_type" />全部满足 (AND)</label>
          <label class="pill" :class="{ on: draft.calc_type === 'any' }"><input type="radio" value="any" v-model="draft.calc_type" />任一满足 (OR)</label>
        </div>
      </div>
      <div v-for="(c, i) in draft.conditions" :key="i" class="cond-row">
        <span class="cond-letter">{{ String.fromCharCode(65 + i) }}</span>
        <span v-if="i > 0" class="cond-conn">{{ draft.calc_type === 'all' ? '且' : '或' }}</span>
        <DropdownSelect v-model="c.type" @change="onCondTypeChange(c)" :options="condTypes" />
        <DropdownSelect v-model="c.op" style="max-width: 130px" :options="CONDITION_OPS" />
        <DropdownSelect v-if="condValueOptions(c.type)" v-model="c.value" placeholder="请选择" :options="[
          { value: '', label: '请选择', dim: true },
          ...condValueOptions(c.type),
        ]" />
        <input v-else v-model="c.value" placeholder="条件值" />
        <button class="danger" title="删除该条件" @click="removeCondition(i)">✕</button>
      </div>
      <button class="add-row" @click="addCondition">＋ 添加条件</button>
      <p v-if="draft.event_source === 'discovery'" class="hint" style="margin: 6px 0 0">
        自动发现事件：网段扫描发现新设备 / Agent 自注册时产生。条件可按发现目标、执行 Agent 过滤。
      </p>
    </div>

    <!-- 分区 3：操作步骤（对齐 Zabbix action operations：延迟执行 + 周期重复 + 渠道 + 消息覆盖） -->
    <div class="dlg-section">
      <h3 class="tpl-section-title">操作步骤 <span class="dlg-sub">立即步骤（延迟 0）事件发生即发送；配置延迟的步骤在告警持续到该时长后执行，可按间隔重复（升级通知）</span></h3>
      <div v-for="(op, i) in draft.operations" :key="i" class="op-card">
        <div class="op-head">
          <span class="op-no">{{ i + 1 }}</span>
          <label class="field" style="max-width: 130px"><span>延迟执行</span>
            <input v-model="op.delay" placeholder="0s/30m/1h" title="事件发生后延迟多久执行；空或 0 为立即" />
          </label>
          <label class="field" style="max-width: 130px"><span>重复间隔</span>
            <input v-model="op.interval" placeholder="如 30m" title="问题持续期间每间隔重复发送；空=只执行一次" />
          </label>
          <button class="danger" title="删除该步骤" style="margin-left: auto" @click="removeOperation(i)">✕</button>
        </div>
        <label class="field"><span>发送媒介（勾选多个并发发送）</span>
          <div class="check-list">
            <label v-for="c in channels" :key="c.id" class="check-item">
              <input type="checkbox" :checked="op.channel_ids.includes(c.id)" @change="toggleIdIn(op.channel_ids, c.id)" />
              <span>{{ c.name }} <span class="hint">（{{ channelTypeLabel(c.type) }}）</span></span>
            </label>
            <p v-if="channels.length === 0" class="hint" style="margin: 0">暂无媒介，请先在「媒介」Tab 创建。</p>
          </div>
        </label>
        <!-- 附图配置（Zabbix/Grafana 通知附图语义）：PNG 内嵌，时间窗可调 -->
        <div class="op-graph">
          <label class="check-item" style="display: inline-flex; align-items: center; gap: 6px; font-size: 12.5px">
            <input type="checkbox" v-model="op.graph_on" />
            <span>邮件附带告警图表</span>
            <span class="hint">（PNG 内嵌，对齐 Zabbix 问题邮件附图）</span>
          </label>
          <label class="field" style="max-width: 150px; margin: 0"><span>图表时间窗</span>
            <DropdownSelect v-model="op.graph_window" :disabled="!op.graph_on" placeholder="默认（1 小时）" :options="GRAPH_WINDOWS" />
          </label>
        </div>
        <details class="op-msg">
          <summary>自定义消息模板 <span v-if="op.msg_title || op.msg_body" class="badge dim" style="font-size: 10px; padding: 1px 6px">已设置，覆盖动作级默认</span></summary>
          <div style="padding-top: 8px">
            <label class="field"><span>标题覆盖（留空用动作级/内置默认）</span>
              <input v-model="op.msg_title" :placeholder="DEFAULT_MSG_TEMPLATES.problem_title" />
            </label>
            <label class="field"><span>正文覆盖</span>
              <textarea v-model="op.msg_body" rows="2" :placeholder="DEFAULT_MSG_TEMPLATES.problem_body"></textarea>
            </label>
          </div>
        </details>
      </div>
      <button class="add-row" @click="addOperation">＋ 添加操作步骤</button>
    </div>

    <!-- 分区 4：消息模板（按场景，动作级默认；预览折叠） -->
    <div class="tpl-section">
      <h3 class="tpl-section-title">消息模板 <span class="dlg-sub">按场景的动作级默认模板，留空使用内置默认</span></h3>

      <div class="tpl-block">
        <h4 class="tpl-block-title">问题 (Problem)</h4>
        <label class="field">
          <span>标题模板</span>
          <input v-model="draft.msg_problem_title" :placeholder="DEFAULT_MSG_TEMPLATES.problem_title" />
        </label>
        <label class="field">
          <span>正文模板</span>
          <textarea v-model="draft.msg_problem_body" rows="4" :placeholder="DEFAULT_MSG_TEMPLATES.problem_body"></textarea>
        </label>
        <details class="tpl-default">
          <summary>默认模板预览</summary>
          <pre class="tpl-preview">{{ DEFAULT_MSG_TEMPLATES.problem_title + '\n' + DEFAULT_MSG_TEMPLATES.problem_body }}</pre>
        </details>
      </div>

      <div class="tpl-block">
        <h4 class="tpl-block-title">恢复 (Recovery)</h4>
        <label class="field">
          <span>标题模板</span>
          <input v-model="draft.msg_recovery_title" :placeholder="DEFAULT_MSG_TEMPLATES.recovery_title" />
        </label>
        <label class="field">
          <span>正文模板</span>
          <textarea v-model="draft.msg_recovery_body" rows="4" :placeholder="DEFAULT_MSG_TEMPLATES.recovery_body"></textarea>
        </label>
        <details class="tpl-default">
          <summary>默认模板预览</summary>
          <pre class="tpl-preview">{{ DEFAULT_MSG_TEMPLATES.recovery_title + '\n' + DEFAULT_MSG_TEMPLATES.recovery_body }}</pre>
        </details>
      </div>

      <div class="tpl-block">
        <h4 class="tpl-block-title">更新 (Update)</h4>
        <label class="field">
          <span>标题模板</span>
          <input v-model="draft.msg_update_title" :placeholder="DEFAULT_MSG_TEMPLATES.update_title" />
        </label>
        <label class="field">
          <span>正文模板</span>
          <textarea v-model="draft.msg_update_body" rows="4" :placeholder="DEFAULT_MSG_TEMPLATES.update_body"></textarea>
        </label>
        <details class="tpl-default">
          <summary>默认模板预览</summary>
          <pre class="tpl-preview">{{ DEFAULT_MSG_TEMPLATES.update_title + '\n' + DEFAULT_MSG_TEMPLATES.update_body }}</pre>
        </details>
      </div>

      <div v-if="draft.event_source === 'discovery'" class="tpl-block">
        <h4 class="tpl-block-title">自动发现 (Discovery)</h4>
        <p class="hint" style="margin: 0">内置默认模板，暂不支持自定义</p>
      </div>
      <p class="hint" style="margin: 6px 0 0">可用宏：{{ MACRO_HINTS }}{{ draft.event_source === 'discovery' ? ' ' + discoveryMacroHint : '' }}</p>
    </div>

    <template #actions>
      <p v-if="formError" class="error-banner">{{ formError }}</p>
      <button type="button" @click="emit('close')">取消</button>
      <button class="primary" style="margin-left: 8px" @click="saveAction">保存</button>
    </template>
  </Dialog>
</template>

<style scoped>
/* ===== 对话框统一分区（动作编辑表单，对齐模板触发器页 tg-section 设计语言） ===== */
.dlg-section { margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--border); }
.dlg-section.flush { border-top: 0; margin-top: 4px; padding-top: 0; }
.dlg-sub { font-weight: 400; text-transform: none; letter-spacing: 0; font-size: 11.5px; }
/* div 版 field（放药丸组等非 input 控件时与 label.field 外观一致） */
div.field { display: block; margin-bottom: 13px; }
div.field > span { display: block; margin-bottom: 5px; color: var(--text-dim); font-size: 12px; }
/* 两列字段网格 */
.dlg-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 0 12px; align-items: start; }
.dlg-grid .field { margin-bottom: 10px; }

/* 迷你药丸组（状态 启用/暂停、条件计算 AND/OR） */
.pill-group { display: inline-flex; gap: 4px; flex-wrap: wrap; align-items: center; }
.pill { position: relative; display: inline-flex; align-items: center; height: 24px; padding: 0 10px; border: 1px solid var(--border); border-radius: 12px; font-size: 12px; color: var(--text-dim); cursor: pointer; user-select: none; }
.pill input { position: absolute; opacity: 0; pointer-events: none; }
.pill:hover { border-color: var(--accent); color: var(--accent); }
.pill.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); font-weight: 600; }
.pill.ok.on { border-color: var(--ok); color: var(--ok); background: var(--ok-soft); }
.pill.paused.on { border-color: var(--warn); color: var(--warn); background: var(--warn-soft); }

/* 条件行：字母编号 chip（对齐 Zabbix 条件列表 A/B/C）+ 行间连接词 */
.cond-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
.cond-row { display: flex; gap: 8px; align-items: center; margin-bottom: 8px; flex-wrap: nowrap; }
.cond-row select, .cond-row input { min-width: 150px; }
.cond-row .danger { padding: 5px 8px; font-size: 12px; }
/* 手机上条件行恢复折行/堆叠，条件项不受 150px 下限挤出屏幕 */
@media (max-width: 768px) {
  .cond-row { flex-wrap: wrap; }
  .cond-row select, .cond-row input { min-width: 0; flex: 1 1 140px; }
}
.cond-letter { width: 24px; height: 24px; border-radius: 6px; background: var(--accent-soft); color: var(--accent); font-weight: 700; font-size: 12px; display: inline-flex; align-items: center; justify-content: center; flex: none; }
.cond-conn { flex: none; font-size: 11px; font-weight: 700; color: var(--text-dim); border: 1px solid var(--border); border-radius: 10px; padding: 2px 9px; }

/* 整行虚线添加按钮（条件 / 操作步骤） */
.add-row { display: block; width: 100%; margin-top: 2px; padding: 7px; border: 1px dashed var(--border-strong); border-radius: 6px; background: none; color: var(--text-dim); font-size: 12.5px; cursor: pointer; }
.add-row:hover { color: var(--accent); border-color: var(--accent); }

/* 操作步骤卡：编号圆点 + 时长字段行 + 媒介勾选 + 消息覆盖折叠 */
.op-card { border-radius: var(--radius-in); box-shadow: 0 0 0 1px var(--border); padding: 10px 12px; margin-bottom: 10px; background: var(--bg-panel, transparent); }
.op-graph { display: flex; align-items: end; gap: 14px; flex-wrap: wrap; margin-top: 8px; padding: 8px 10px; border: 1px dashed var(--border); border-radius: 8px; background: color-mix(in srgb, var(--accent, #3b82f6) 4%, transparent); }
.op-head { display: flex; gap: 10px; align-items: flex-end; flex-wrap: wrap; margin-bottom: 8px; }
.op-head .field { margin-bottom: 0; }
.op-no { width: 24px; height: 24px; border-radius: 50%; background: var(--accent-soft); color: var(--accent); font-weight: 700; font-size: 12.5px; display: inline-flex; align-items: center; justify-content: center; flex: none; margin-bottom: 4px; }
.op-msg summary { cursor: pointer; user-select: none; font-size: 12px; color: var(--text-dim); display: flex; align-items: center; gap: 6px; }
.op-msg summary:hover, .op-msg[open] summary { color: var(--accent); }

/* 场景模板分组（动作编辑对话框内） */
.tpl-section {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--border);
}
/* 分区标题：常规大小写 + 600 字重（Apple 分组头风格） */
.tpl-section-title {
  margin: 0 0 10px;
  font-size: 13px;
  color: var(--text);
  font-weight: 600;
  letter-spacing: 0.2px;
}
/* 场景模板分组块：轻背景 + 更大圆角，与分区标题形成卡片层次 */
.tpl-block {
  padding: 12px 14px;
  margin-bottom: 10px;
  background: var(--bg-muted, color-mix(in srgb, var(--text) 4%, transparent));
  border: 1px solid var(--border);
  border-radius: 8px;
}
.tpl-block-title {
  margin: 0 0 8px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.tpl-block .field { margin-bottom: 8px; }
.tpl-block .field:last-child { margin-bottom: 0; }
.tpl-preview {
  margin: 0;
  padding: 8px 10px;
  background: var(--bg-input, var(--bg-panel));
  border: 1px solid var(--border);
  border-radius: 4px;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-dim);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 160px;
  overflow-y: auto;
}

/* 默认模板折叠预览 */
.tpl-default { margin-top: 6px; }
.tpl-default summary {
  cursor: pointer;
  font-size: 11.5px;
  color: var(--text-dim);
  user-select: none;
}
.tpl-default .tpl-preview { margin-top: 4px; }
</style>
