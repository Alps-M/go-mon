<script setup>
// DeviceForm：创建 / 编辑设备共用表单（宽版布局）。
// 监控模板与卡片模板均为多选下拉框，可独立选择、可叠加、可不选。
import { computed, reactive, ref } from 'vue'
import { load as yamlLoad } from 'js-yaml'
import MacrosEditor from './MacrosEditor.vue'
import Hint from './Hint.vue'
import { api } from '../api/index.js'
import { markInvalidFields } from '../composables/useFormErrors.js'

const props = defineProps({
  device: { type: Object, default: null },
  templates: { type: Array, default: () => [] },
  cardTemplates: { type: Array, default: () => [] },
  groups: { type: Array, default: () => [] },
  agents: { type: Array, default: () => [] },
  // prefill 新建预填（拓扑/邻居页「添加设备」入口带入 host/name）
  prefill: { type: Object, default: null },
})
const emit = defineEmits(['submit', 'cancel', 'invalid'])

// 主机自监控设备（agent hostmon）：无 SNMP 采集，表单隐藏 SNMP 版本/凭据/模板区，
// 仅允许编辑名称、归属 agent 与分组。
const isHostDevice = computed(() => props.device?.kind === 'host')

// 模板 kind 与设备 kind 隔离（对齐后端编译过滤）：
// SNMP 设备的模板下拉只出现 SNMP 模板（kind 空），主机模板仅供 host 设备自动绑定。
const selectableTemplates = computed(() => props.templates.filter((t) => t.kind !== 'host'))

// autoMatchIds：声明了 sysobjectid_match 的模板集合（下拉选项标注「自动挂载」chip，
// 提示创建设备未手动选模板时按 sysObjectID 前缀自动挂载，Zabbix LLD 式）。
const autoMatchIds = computed(() => {
  const ids = new Set()
  for (const t of selectableTemplates.value) {
    try {
      const m = yamlLoad(t.yaml || '')?.sysobjectid_match
      if (Array.isArray(m) && m.length) ids.add(t.id)
    } catch { /* YAML 解析失败不标注 */ }
  }
  return ids
})

// globalMacros：全局宏 name→value（「自动挂载」chip 悬浮提示把 {$宏} 前缀展开为
// 真实 OID 展示；实际匹配在后端按全局宏+模板宏合并展开，此处仅展示层）。
const macroMap = ref({})
api.listGlobalMacros().then((ms) => {
  macroMap.value = Object.fromEntries(ms.map((m) => [m.name, m.value]))
}).catch(() => { /* 宏拉取失败 chip 提示显示原始引用 */ })

// autoMatchPrefixes：模板 id → 宏展开后的 sysobjectid_match 前缀列表（chip tooltip 用）。
const autoMatchPrefixes = computed(() => {
  const map = {}
  for (const t of selectableTemplates.value) {
    try {
      const m = yamlLoad(t.yaml || '')?.sysobjectid_match
      if (Array.isArray(m) && m.length) {
        map[t.id] = m.map((p) => p.replace(/\{\$([A-Za-z_][A-Za-z0-9_]*)\}/g, (_, n) => macroMap.value[n] ?? `{$${n}}`))
      }
    } catch { /* YAML 解析失败不标注 */ }
  }
  return map
})

const form = reactive({
  name: props.device?.name_template || props.device?.name || props.prefill?.name || '',
  host: props.device?.host || props.prefill?.host || '',
  port: props.device?.port || 161,
  snmpVersion: props.device?.auth_version || '2c',
  community: props.device?.auth_community || '',
  v3: reactive({
    user: props.device?.v3_user || '',
    security_level: props.device?.v3_security_level || 'authPriv',
    auth_proto: props.device?.v3_auth_proto || 'SHA256',
    auth_pass: props.device?.v3_auth_pass || '',
    priv_proto: props.device?.v3_priv_proto || 'AES',
    priv_pass: props.device?.v3_priv_pass || '',
    context_name: props.device?.v3_context_name || '',
  }),
  groupId: props.device?.group_id || null,
  agentId: props.device?.agent_id || null,
  templateIds: [...(props.device?.template_ids || [])],
  cardTemplateIds: [...(props.device?.card_template_ids || (props.device?.card_template_id ? [props.device.card_template_id] : []))],
  macros: { ...(props.device?.macros || {}) },
  // 卡片自动尺寸（详情页表格卡按内容行数自适应；手动布局保存后以手动为准）。
  // 新建设备默认开启（0033 起全站默认打开），编辑跟随设备存储值。
  cardAutoSize: props.device ? !!props.device.card_auto_size : true,
  // 设备级 LLDP 邻居采集开关（与全局开关两级联动：生效 = 全局开 && 设备开）。
  // 新建默认开启；host 设备无 SNMP 采集，开关不渲染但保持 true 不影响提交。
  lldpEnabled: props.device ? props.device.lldp_enabled !== false : true,
})
const isEdit = !!props.device
// 凭据明文显示开关（默认明文，可切换隐藏）
const showSecrets = ref(true)

function toggleSecrets() {
  showSecrets.value = !showSecrets.value
}

// 多选下拉框状态
const tplDropdown = ref(false)
const ctDropdown = ref(false)

const selectedTemplateNames = computed(() =>
  form.templateIds.map(id => props.templates.find(t => t.id === id)?.name || '已删除模板'))
const selectedCardTemplateNames = computed(() =>
  form.cardTemplateIds.map(id => props.cardTemplates.find(c => c.id === id)?.name || '已删除卡片模板'))

const cardTemplateExtraIDs = computed(() => {
  const ids = []
  for (const cid of form.cardTemplateIds) {
    const ct = props.cardTemplates.find(c => c.id === Number(cid))
    if (ct?.template_ids) ids.push(...ct.template_ids)
  }
  return ids
})

const effectiveTemplateIDs = computed(() => {
  const set = new Set(form.templateIds.map(Number))
  for (const id of cardTemplateExtraIDs.value) set.add(Number(id))
  return [...set]
})

function toggleTemplate(id) {
  id = Number(id)
  const idx = form.templateIds.indexOf(id)
  if (idx >= 0) form.templateIds.splice(idx, 1)
  else form.templateIds.push(id)
}
function toggleCardTemplate(id) {
  id = Number(id)
  const idx = form.cardTemplateIds.indexOf(id)
  if (idx >= 0) form.cardTemplateIds.splice(idx, 1)
  else form.cardTemplateIds.push(id)
}
function removeTemplate(id) { form.templateIds = form.templateIds.filter(t => t !== id) }
function removeCardTemplate(id) { form.cardTemplateIds = form.cardTemplateIds.filter(t => t !== id) }

function closeDropdowns() {
  tplDropdown.value = false
  ctDropdown.value = false
}

// probeName：按当前主机/凭据探测 sysName 回填名称框（仅新建；编辑无此按钮）。
const probing = ref(false)

async function probeName() {
  if (!(form.host || '').trim()) {
    emit('invalid', '请先填写主机地址')
    markInvalidFields([{ selector: '#df-host', msg: '请填写主机地址' }])
    return
  }
  probing.value = true
  try {
    const auth = { version: form.snmpVersion, community: form.community, v3: { ...form.v3 } }
    if (form.snmpVersion === '2c') delete auth.v3
    const resp = await api.probeDevice({ name: '', host: form.host, port: Number(form.port) || 161, auth })
    if (resp?.ok && resp.sys_name) {
      form.name = resp.sys_name
    } else if (resp?.ok) {
      emit('invalid', '探测成功但设备未上报 sysName，请手动填写名称')
    } else {
      emit('invalid', `探测失败：${resp?.error || 'SNMP 不可达'}`)
    }
  } catch (e) {
    emit('invalid', `探测失败：${e.message}`)
  } finally {
    probing.value = false
  }
}

function submit() {
  // 本地校验（与全站表单统一）：必填项红框 + 滚动定位第一个错误，
  // 汇总条由父组件显示在弹窗固定头部（@invalid 事件）。
  // 编辑模式下密钥留空 = 保持不变（后端语义），故仅新建时强制要求。
  const errors = []
  // 名称允许留空：创建时后端以 host 占位，首轮采集自动以 sysName 改名
  if (!(form.host || '').trim()) errors.push({ selector: '#df-host', msg: '请填写主机地址' })
  if (form.snmpVersion === '2c' && !isEdit && !(form.community || '').trim()) {
    errors.push({ selector: '#df-community', msg: '请填写 SNMP 团体字' })
  }
  if (form.snmpVersion === 'v3') {
    if (!(form.v3.user || '').trim()) errors.push({ selector: '#df-v3-user', msg: '请填写 v3 用户名' })
    if (!isEdit && form.v3.security_level !== 'noAuthNoPriv' && !(form.v3.auth_pass || '').trim()) {
      errors.push({ selector: '#df-v3-authpass', msg: '请填写认证密码' })
    }
    if (!isEdit && form.v3.security_level === 'authPriv' && !(form.v3.priv_pass || '').trim()) {
      errors.push({ selector: '#df-v3-privpass', msg: '请填写加密密码' })
    }
  }
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    emit('invalid', `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`)
    return
  }
  const auth = { version: form.snmpVersion, community: form.community, v3: { ...form.v3 } }
  if (form.snmpVersion === '2c') delete auth.v3
  emit('submit', {
    name: (form.name || '').trim(),
    host: form.host,
    port: Number(form.port) || 161,
    group_id: form.groupId ? Number(form.groupId) : null,
    // 卡片模板：取第一个（后端目前单选），或 null
    card_template_id: form.cardTemplateIds.length > 0 ? Number(form.cardTemplateIds[0]) : null,
    template_ids: effectiveTemplateIDs.value,
    agent_id: form.agentId ? Number(form.agentId) : null,
    macros: form.macros,
    card_auto_size: form.cardAutoSize,
    lldp_enabled: form.lldpEnabled,
    auth,
  })
}
</script>

<template>
  <!-- novalidate：关闭浏览器原生校验气泡，统一走本地校验（红框 + 滚动定位 + 固定头部汇总条） -->
  <form novalidate @submit.prevent="submit" @click="closeDropdowns">
    <!-- 基本信息：名称 + 主机/端口 + 版本 + 采集方 + 分组 -->
    <div class="form-row">
      <label class="field" style="flex: 1.5 1 160px">
        <span class="field-head">
          名称（留空自动获取）
          <button v-if="!isEdit" type="button" class="mini-link" :disabled="probing" @click="probeName">{{ probing ? '获取中…' : '获取' }}</button>
        </span>
        <input id="df-name" v-model="form.name" placeholder="sysName 自动命名" />
      </label>
      <label class="field" style="flex: 2 1 180px"><span>主机地址</span><input id="df-host" v-model="form.host" required placeholder="192.168.1.13" class="mono" /></label>
      <label class="field" style="max-width: 90px"><span>端口</span><input v-model="form.port" type="number" class="mono" /></label>
      <label v-if="!isHostDevice" class="field" style="max-width: 110px">
        <span>SNMP 版本</span>
        <DropdownSelect v-model="form.snmpVersion" :options="[
          { value: '2c', label: 'v2c' },
          { value: '3', label: 'v3（USM）' },
        ]" />
      </label>
    </div>
    <div class="form-row">
      <label class="field" style="max-width: 180px">
        <span>采集方</span>
        <DropdownSelect v-model="form.agentId" :options="[
          { value: null, label: 'Hub 内置' },
          ...agents.filter((x) => x.kind !== 'builtin').map((a) => ({ value: a.id, label: a.name + (a.region ? '（' + a.region + '）' : '') })),
        ]" />
      </label>
      <label class="field" style="max-width: 140px">
        <span>分组</span>
        <DropdownSelect v-model="form.groupId" :options="[
          { value: null, label: '未分组' },
          ...groups.map((g) => ({ value: g.id, label: g.name })),
        ]" />
      </label>
    </div>

    <!-- SNMP 凭据区：主机自监控设备不是 SNMP 采集目标，整体隐藏 -->
    <template v-if="!isHostDevice">
    <!-- SNMP v2c：Community 明文显示（可切换隐藏） -->
    <div v-if="form.snmpVersion === '2c'" class="form-row">
      <label class="field" style="flex: 2 1 200px">
        <span>Community</span>
        <input id="df-community" v-model="form.community" :required="!isEdit" :type="showSecrets ? 'text' : 'password'" placeholder="public" class="mono" />
      </label>
      <button type="button" class="secret-toggle" :title="showSecrets ? '隐藏凭据' : '显示凭据'" @click="toggleSecrets">
        {{ showSecrets ? '隐藏' : '显示' }}
      </button>
    </div>
    <!-- SNMP v3：分两行紧凑排列 -->
    <template v-else>
      <div class="form-row">
        <label class="field" style="flex: 1.5 1 140px"><span>用户名</span><input id="df-v3-user" v-model="form.v3.user" required class="mono" /></label>
        <label class="field" style="max-width: 140px">
          <span>安全级别</span>
          <DropdownSelect v-model="form.v3.security_level" :options="[
            { value: 'authPriv', label: 'authPriv' },
            { value: 'authNoPriv', label: 'authNoPriv' },
            { value: 'noAuthNoPriv', label: 'noAuthNoPriv' },
          ]" />
        </label>
        <label class="field" style="max-width: 120px">
          <span>认证协议</span>
          <DropdownSelect v-model="form.v3.auth_proto" :options="[
            { value: 'SHA256', label: 'SHA256' },
            { value: 'SHA', label: 'SHA' },
            { value: 'SHA512', label: 'SHA512' },
            { value: 'MD5', label: 'MD5' },
          ]" />
        </label>
        <label class="field" style="max-width: 120px">
          <span>加密协议</span>
          <DropdownSelect v-model="form.v3.priv_proto" :disabled="form.v3.security_level === 'noAuthNoPriv'" :options="[
            { value: 'AES', label: 'AES' },
            { value: 'AES192', label: 'AES192' },
            { value: 'AES256', label: 'AES256' },
            { value: 'DES', label: 'DES' },
          ]" />
        </label>
      </div>
      <div class="form-row">
        <label class="field" style="flex: 1 1 160px">
          <span>认证口令{{ isEdit ? '（清空=保持不变）' : '' }}</span>
          <input id="df-v3-authpass" v-model="form.v3.auth_pass" :type="showSecrets ? 'text' : 'password'" :required="!isEdit" autocomplete="new-password" class="mono" />
        </label>
        <label class="field" style="flex: 1 1 160px">
          <span>加密口令{{ isEdit ? '（清空=保持不变）' : '' }}</span>
          <input id="df-v3-privpass" v-model="form.v3.priv_pass" :type="showSecrets ? 'text' : 'password'" :disabled="form.v3.security_level === 'noAuthNoPriv'" :required="!isEdit && form.v3.security_level === 'authPriv'" autocomplete="new-password" class="mono" />
        </label>
        <label class="field" style="flex: 1 1 140px"><span>Context（可选）</span><input v-model="form.v3.context_name" class="mono" /></label>
        <button type="button" class="secret-toggle" :title="showSecrets ? '隐藏凭据' : '显示凭据'" @click="toggleSecrets">
          {{ showSecrets ? '隐藏' : '显示' }}
        </button>
      </div>
    </template>
</template>

    <!-- 监控模板 + 卡片模板（host 设备由 hostmon 自动关联，不开放手挂） -->
    <div v-if="!isHostDevice" class="form-row">
      <!-- 监控模板多选 -->
      <div class="field multiselect-field" style="flex: 1">
        <span>监控模板</span>
        <div class="multiselect" @click.stop="tplDropdown = !tplDropdown; ctDropdown = false">
          <div class="multiselect-tags">
            <span v-for="(name, i) in selectedTemplateNames" :key="i" class="ms-tag">
              {{ name }}
              <button type="button" class="ms-tag-remove" @click.stop="removeTemplate(form.templateIds[i])">×</button>
            </span>
            <span v-if="form.templateIds.length === 0" class="ms-placeholder">点击选择监控模板（留空将按 sysObjectID 自动匹配）</span>
          </div>
          <span class="ms-caret">▾</span>
        </div>
        <transition name="dropdown">
          <div v-if="tplDropdown" class="multiselect-options popup-panel" @click.stop>
            <label v-for="t in selectableTemplates" :key="t.id" class="ms-option popup-item" :class="{ checked: form.templateIds.includes(t.id) }">
              <input type="checkbox" :checked="form.templateIds.includes(t.id)" @change="toggleTemplate(t.id)" />
              <span>{{ t.name }}</span>
              <span v-if="autoMatchIds.has(t.id)" class="chip-tag" :title="`创建设备未手动选模板时，按设备 sysObjectID 前缀自动挂载本模板：${(autoMatchPrefixes[t.id] || []).join('、')}`">自动挂载</span>
              <span v-if="t.builtin" class="chip-tag">内置</span>
            </label>
            <div v-if="selectableTemplates.length === 0" class="ms-empty">暂无模板</div>
          </div>
        </transition>
      </div>

      <!-- 卡片模板多选 -->
      <div class="field multiselect-field" style="flex: 1">
        <span>卡片模板</span>
        <div class="multiselect" @click.stop="ctDropdown = !ctDropdown; tplDropdown = false">
          <div class="multiselect-tags">
            <span v-for="(name, i) in selectedCardTemplateNames" :key="i" class="ms-tag">
              {{ name }}
              <button type="button" class="ms-tag-remove" @click.stop="removeCardTemplate(form.cardTemplateIds[i])">×</button>
            </span>
            <span v-if="form.cardTemplateIds.length === 0" class="ms-placeholder">点击选择卡片模板（可选）</span>
          </div>
          <span class="ms-caret">▾</span>
        </div>
        <transition name="dropdown">
          <div v-if="ctDropdown" class="multiselect-options popup-panel" @click.stop>
            <label v-for="ct in cardTemplates" :key="ct.id" class="ms-option popup-item" :class="{ checked: form.cardTemplateIds.includes(ct.id) }">
              <input type="checkbox" :checked="form.cardTemplateIds.includes(ct.id)" @change="toggleCardTemplate(ct.id)" />
              <span>{{ ct.name }}</span>
              <span class="chip-tag">{{ (ct.cards || []).length }} 卡片</span>
            </label>
            <div v-if="cardTemplates.length === 0" class="ms-empty">暂无卡片模板</div>
          </div>
        </transition>
      </div>
    </div>

    <p v-if="!isHostDevice && cardTemplateExtraIDs.length > 0" class="hint">
      卡片模板已自动关联监控模板：{{ cardTemplateExtraIDs.map(id => templates.find(t => t.id === id)?.name || id).join('、') }}
    </p>

    <!-- 卡片自动尺寸：详情页未手动保存布局时，表格卡按内容行数自适应高度
         （check-item 是全站统一的选中项形态，同 Alerts「随消息发送告警图」） -->
    <label class="check-item autosize-check">
      <input id="df-autosize" v-model="form.cardAutoSize" type="checkbox" />
      <span>卡片自动尺寸（表格卡高度随内容行数自适应；手动保存布局后以手动为准）</span>
    </label>

    <!-- 设备级 LLDP 邻居采集开关：host 设备无 SNMP 采集，不渲染 -->
    <label v-if="!isHostDevice" class="check-item autosize-check">
      <input id="df-lldp" v-model="form.lldpEnabled" type="checkbox" />
      <span>LLDP 邻居采集（关闭后本设备不再探测邻居，拓扑自动连线/未纳管邻居呈现随之失效）</span>
    </label>

    <!-- 设备宏：覆盖全局/模板同名宏，host/community/v3 字段与过滤器可引用 {$NAME} -->
    <div class="macro-block">
      <div class="macro-head">
        <span>设备宏（覆盖全局/模板同名宏）<Hint>在主机地址、Community、v3 用户名等字段中以 <span class="mono">&#123;{$NAME}&#125;</span> 引用</Hint></span>
      </div>
      <MacrosEditor :macros="form.macros" @change="(m) => (form.macros = m)" />
    </div>

    <div class="dialog-actions">
      <button type="button" @click="emit('cancel')">取消</button>
      <button class="primary" style="margin-left: 8px">{{ isEdit ? '保存' : '创建' }}</button>
    </div>
  </form>
</template>

<style scoped>
.form-row { display: flex; gap: 12px; flex-wrap: wrap; align-items: flex-start; margin-bottom: 6px; }
.form-row .field { flex: 1 1 140px; min-width: 0; margin-bottom: 6px; }

/* 卡片自动尺寸：沿用全局 check-item（原生 checkbox + accent-color），
   仅补与上下区块的间距 */
.autosize-check { margin: 6px 0 10px; }

/* 凭据明文显示切换按钮 */
.secret-toggle { flex: none; height: 38px; font-size: 12px; align-self: flex-start; margin-top: 22px; }
.secret-toggle:hover { border-color: var(--accent); color: var(--accent); }

/* 设备宏区块 */.macro-block {
  border: 1px dashed var(--border-strong); border-radius: 8px;
  padding: 12px; margin: 10px 0;
}
.macro-head { display: flex; gap: 12px; align-items: baseline; margin-bottom: 8px; flex-wrap: wrap; }
.macro-head > span:first-child { font-size: 13px; font-weight: 600; }

/* 多选下拉框 */
.multiselect-field { position: relative; will-change: contents; }
.multiselect {
  display: flex; align-items: center; min-height: 34px;
  border: 1px solid var(--border-strong); border-radius: calc(var(--radius) - 3px);
  background: var(--bg-input); cursor: pointer; padding: 4px 8px;
  transition: border-color 0.12s, box-shadow 0.12s;
}
.multiselect:hover, .multiselect:focus-within { border-color: var(--accent); }
.multiselect-tags { flex: 1; display: flex; flex-wrap: wrap; gap: 4px; }
.ms-tag {
  display: inline-flex; align-items: center; gap: 4px;
  background: var(--accent-soft); color: var(--accent);
  border-radius: 999px; padding: 2px 10px; font-size: 12px; line-height: 1.5;
}
.ms-tag-remove {
  background: none; border: none; color: inherit; cursor: pointer;
  padding: 0; font-size: 14px; line-height: 1; height: auto; width: auto;
  display: inline-flex; align-items: center;
}
.ms-tag-remove:hover { opacity: 0.7; }
.ms-placeholder { color: var(--text-dim); font-size: 13px; }
.ms-caret { color: var(--text-dim); font-size: 10px; flex: none; }

.multiselect-options {
  position: absolute; left: 0; right: 0; top: calc(100% + 4px);
  max-height: 200px; overflow-y: auto;
  z-index: 130; padding: 4px 0;
}
.ms-option {
  display: flex; align-items: center; gap: 8px;
  padding: 7px 12px; cursor: pointer; font-size: 13px;
  transition: background 0.1s;
}
.ms-option:hover { background: var(--bg-hover); }
.ms-option.checked { color: var(--accent); }
.ms-option input { width: auto; height: auto; margin: 0; accent-color: var(--accent); }
.ms-empty { padding: 12px; text-align: center; color: var(--text-dim); font-size: 12px; }
.chip-tag { font-size: 10px; padding: 1px 6px; border-radius: 4px; background: var(--bg-muted); color: var(--text-dim); }

.dropdown-enter-active, .dropdown-leave-active { transition: all 0.15s ease; }
.dropdown-enter-from, .dropdown-leave-to { opacity: 0; transform: translateY(-4px); }

@media (max-width: 768px) {
  .form-row { flex-direction: column; align-items: stretch; }
  .form-row .field { flex: none !important; max-width: 100% !important; }
}
</style>
