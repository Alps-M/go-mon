<script setup>
// 模板编辑页（Zabbix 风格结构化表单）：基本信息 + metric group 列表。
// 存储层仍是 YAML，本页负责 结构化对象 ↔ YAML 的双向转换。
import { computed, nextTick, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { load as yamlLoad, dump as yamlDump } from 'js-yaml'
import { api } from '../api/index.js'
import MetricGroupEditor from '../components/MetricGroupEditor.vue'
import Hint from '../components/Hint.vue'
import CardsEditor from '../components/CardsEditor.vue'
import MacrosEditor from '../components/MacrosEditor.vue'
import { confirm } from '../components/confirm.js'
import { markInvalidFields, validateCardDefs } from '../composables/useFormErrors.js'

const route = useRoute()
const router = useRouter()
const isNewBase = route.name === 'template-new'
const asNew = ref(false)  // 另存为模式：当前编辑内容以新名称创建副本（对齐 Zabbix Clone）
const isNew = computed(() => isNewBase || asNew.value)
const sourceName = ref('') // 另存为时的原模板名（标题展示）

const name = ref('')      // 数据库记录名
const builtin = ref(false)
const userModified = ref(false) // 内置模板已被定制（编辑保存即置位，启动同步不再覆盖）
const formError = ref('')
const saving = ref(false)
const doc = ref(null)     // { template, name, metric_groups: [...] }
const retention = ref({ raw_days: 90, five_min_days: 180, one_hour_days: 365, compression_days: 7 })

// 采集组折叠状态（索引集合）：编辑模式默认全部折叠只显示摘要行，
// 新建模式展开首个空组方便直接填写；保存校验失败时自动展开含错误的组。
const openGroups = ref(new Set())

// 二级导航当前页：collect 采集配置 / transforms 预处理模板 / cards 展示卡片。
const tab = ref('collect')

const emptyGroup = () => ({
  name: '',
  interval: '60s',
  indexes: [{ labelname: 'ifIndex' }],
  discovery: [],
  filter: null,
  metrics: [],
})

async function load() {
  api.retention().then((r) => (retention.value = r)).catch(() => {})
  if (isNewBase) {
    doc.value = { template: '', name: '', kind: '', sysobjectid_match: [], macros: {}, instance_label: '', metric_groups: [emptyGroup()], cards: [], transforms: [] }
    name.value = ''
    openGroups.value = new Set([0])
    return
  }
  const templates = await api.listTemplates()
  const tpl = templates.find((t) => String(t.id) === String(route.params.id))
  if (!tpl) {
    router.push('/templates')
    return
  }
  builtin.value = tpl.builtin
  userModified.value = !!tpl.user_modified
  name.value = tpl.name
  sourceName.value = tpl.name
  const parsed = yamlLoad(tpl.yaml) || {}
  doc.value = {
    template: parsed.template || tpl.name,
    name: parsed.name || '',
    kind: parsed.kind || '', // 模板种类（host = 主机自监控）：另存为新模板时原样带回
    // sysObjectID 自动挂载前缀（Zabbix LLD 式）：创建设备未手动选模板时命中即挂载
    sysobjectid_match: Array.isArray(parsed.sysobjectid_match) ? parsed.sysobjectid_match : [],
    macros: { ...(parsed.macros || {}) },
    instance_label: parsed.instance_label || '',
    metric_groups: (parsed.metric_groups || []).map(normalizeGroup),
    cards: (parsed.cards || []).map(normalizeCard),
    // 模板级自定义预处理模板（发现列按名引用；内置模板不在此列）
    transforms: (parsed.transforms || []).map((t) => ({ name: t.name || '', kind: t.kind || 'mac' })),
    // 保留模板触发器段：本页保存重写 YAML 时原样带回，否则会抹掉触发器页保存的内容
    triggers: Array.isArray(parsed.triggers) ? parsed.triggers : [],
  }
}

// normalizeGroup 补齐字段默认值，避免编辑器里 undefined。
function normalizeGroup(g) {
  return {
    name: g.name || '',
    interval: g.interval || '60s',
    indexes: (g.indexes || []).map((i) => ({ labelname: i.labelname || i.labelname_ || '' })),
    discovery: (g.discovery || []).map(normalizeDiscovery),
    filter: g.filter
      ? {
          include: (g.filter.include || []).map((f) => ({ macro: f.macro || '', regex: f.regex || '' })),
          exclude: (g.filter.exclude || []).map((f) => ({ macro: f.macro || '', regex: f.regex || '' })),
        }
      : null,
    metrics: (g.metrics || []).map((m) => ({
      symbol: m.symbol || '',
      oid: m.oid || '',
      type: m.type || 'gauge',
      scale: m.scale,
      interval: m.interval || '',
      history_days: m.history_days ?? '',
      enum_values: m.enum_values ? { ...m.enum_values } : undefined,
      processing: (m.processing || []).map((s) => ({ ...s })),
    })),
  }
}

// normalizeDiscovery 补齐发现列字段：旧式强类型 processing.mac 自动折算为
// 新式 transforms 引用（保存后 YAML 自动迁移到预处理模板格式）。
function normalizeDiscovery(d) {
  const legacy = (d.processing || []).some((s) => s.mac != null) ? ['mac'] : []
  const refs = (d.transforms || []).filter(Boolean)
  return { macro: d.macro || '', oid: d.oid || '', transforms: [...new Set([...legacy, ...refs])] }
}

// globalTransforms 是全局预处理模板（「配置 → 预处理模板」页维护的自定义项），
// 作为发现列预处理引用的候选列表传给各采集组编辑器（内置模板由编辑器自合并）。
const globalTransforms = ref([])

async function loadGlobalTransforms() {
  try {
    const list = await api.listGlobalTransforms()
    globalTransforms.value = (Array.isArray(list) ? list : []).map((t) => ({ name: t.name, kind: t.kind }))
  } catch { /* 候选拉取失败不阻断编辑，仅内置模板可选 */ }
}

function addGroup() {
  doc.value.metric_groups.push(emptyGroup())
  // 新增组自动展开并滚动到位，避免用户找不到新表单
  const idx = doc.value.metric_groups.length - 1
  openGroups.value.add(idx)
  nextTick(() => document.querySelector(`[data-gi="${idx}"]`)?.scrollIntoView({ behavior: 'smooth', block: 'start' }))
}

function toggleGroup(idx) {
  const s = new Set(openGroups.value)
  s.has(idx) ? s.delete(idx) : s.add(idx)
  openGroups.value = s
}

// onGroupRename 组改名后即时同步展示卡片对旧组名的引用：
// table 卡 source.group、通用 series[].group、rate 卡分子/分母 group。
// 引用跟着组名走，卡片数据源下拉就不会因改名而断链变空。
function onGroupRename({ old, name }) {
  if (!old || !name || old === name) return
  for (const c of doc.value.cards || []) {
    if (c.source && c.source.group === old) c.source.group = name
    for (const s of c.series || []) {
      if (s.group === old) s.group = name
    }
    if (c.rate) {
      if (c.rate.numerator && c.rate.numerator.group === old) c.rate.numerator.group = name
      if (c.rate.denominator && c.rate.denominator.group === old) c.rate.denominator.group = name
    }
  }
}


// normalizeCard 补齐卡片字段默认值，交给 CardsEditor 编辑。
function normalizeCard(c) {
  return {
    name: c.name || '',
    type: c.type || 'stat',
    mode: c.mode || '',
    days: c.days || undefined, // uptime 卡时间窗；空值序列化时省略（后端按默认 90 处理）
    sparkline: c.sparkline || '',
    series: (c.series || []).map((s) => ({
      group: s.group || '', symbol: s.symbol || '', agg: s.agg || '',
      label: s.label || '', icon: s.icon || '', color: s.color || '',
      unit: s.unit || '', format: s.format || '',
      match: s.match ?? null,
      smooth: !!s.smooth,
      stats: !!s.stats,
      minmax: !!s.minmax,
      // rate 卡聚合前过滤（filters 数组 AND + 值条件）；未配置时序列化省略
      filters: (s.filters || []).map((f) => ({
        label: f.label || '', op: f.op || '', value: f.value == null ? '' : String(f.value),
      })),
      // 值条件 value 为字符串存储（数值条件存数字文本，文本条件存原文），不做 Number 转换
      value_cond: s.value_cond ? { op: s.value_cond.op || '', value: s.value_cond.value == null ? '' : String(s.value_cond.value) } : undefined,
    })),
    source: c.source ? { group: c.source.group } : null,
    columns: (c.columns || []).map((x) => ({ ...x })),
    // rate 卡定义（分子/分母/小数位/显示属性）：整体深拷贝保留，
    // 此前白名单重建漏掉该字段导致保存丢定义、重载后渲染读 undefined.numerator 崩溃
    rate: c.rate ? JSON.parse(JSON.stringify(c.rate)) : undefined,
  }
}

async function removeGroup(idx) {
  if (!await confirm({ title: '删除采集组', message: `删除采集组 ${doc.value.metric_groups[idx].name || '(未命名)'}？`, confirmText: '删除', danger: true })) return
  doc.value.metric_groups.splice(idx, 1)
}

// sysMatchText：sysobjectid_match 数组 ↔ 逗号分隔文本（表单输入友好）。
// 支持中英文逗号/分号/空白分隔；存回数组供 YAML 序列化。
const sysMatchText = computed({
  get: () => (doc.value.sysobjectid_match || []).join(', '),
  set: (v) => {
    doc.value.sysobjectid_match = v.split(/[，,;；\s]+/).map((s) => s.trim()).filter(Boolean)
  },
})

const validationHint = computed(() => {
  if (!doc.value.template) return '缺少模板标识（template 字段）'
  const names = doc.value.metric_groups.map((g) => g.name)
  if (names.some((n) => !n)) return '存在未命名的采集组'
  if (new Set(names).size !== names.length) return '采集组名称重复'
  return ''
})

// saveAsNew 另存为：当前编辑内容转为新建模式，填写新名称后保存为副本
// （原模板不受影响）。内置模板也可另存为副本。
function saveAsNew() {
  sourceName.value = name.value
  asNew.value = true
  name.value = ''
  formError.value = ''
}

async function save() {
  formError.value = ''
  // 本地校验（Zabbix / Element-AntD 表单标准做法）：出错字段全部红框标记，
  // 自动滚动定位到第一个错误并聚焦；汇总条常驻吸顶头部（滚动全程可见）。
  // 多处错误只滚第一个，其余靠红框 + 汇总条数量提示；全部通过才提交，后端校验兜底。
  const errors = []
  const recordName = name.value.trim()
  if (isNew.value && !recordName) errors.push({ selector: '#f-record-name', msg: '请填写模板记录名' })
  if (!doc.value.template) errors.push({ selector: '#f-template-id', msg: '缺少模板标识（template 字段）' })
  // sysObjectID 前缀格式：以 . 开头的点分十进制 OID（如 .1.3.6.1.4.1.25506）
  for (const p of doc.value.sysobjectid_match || []) {
    if (!/^(\.\d+(\.\d+)*|\{\$[A-Za-z_][A-Za-z0-9_]*\})$/.test(p)) errors.push({ selector: '#f-sys-match', msg: `sysObjectID 前缀「${p}」格式不正确：应为以 . 开头的数字 OID 或 {$宏} 引用（如 .1.3.6.1.4.1.25506、{$H3C_ENTERPRISE_OID}）` })
  }
  const gnames = doc.value.metric_groups.map((g) => g.name)
  doc.value.metric_groups.forEach((g, i) => {
    if (!g.name) errors.push({ selector: `[data-gi="${i}"] [data-mge="name"]`, msg: '采集组缺少名称' })
  })
  // 组名重复：定位到第二个同名组（首次出现的组合法）
  {
    const seen = new Set()
    let dup = -1
    gnames.forEach((n, i) => {
      if (n && seen.has(n) && dup < 0) dup = i
      seen.add(n)
    })
    if (dup >= 0) errors.push({ selector: `[data-gi="${dup}"] [data-mge="name"]`, msg: `采集组名称「${gnames[dup]}」重复` })
  }
  errors.push(...validateCardDefs(doc.value.cards))
  // 折叠组内的出错字段不可见：先展开含 data-gi 错误的组，
  // 等 v-show 的 DOM 更新完成后再标记红框定位（markInvalidFields 需要元素可见才能滚动）
  let needExpand = false
  for (const e of errors) {
    const m = /data-gi="(\d+)"/.exec(e.selector || '')
    if (m && !openGroups.value.has(Number(m[1]))) {
      openGroups.value.add(Number(m[1]))
      needExpand = true
    }
  }
  if (needExpand) await nextTick()
  // 校验错误自动切到对应二级导航（v-show 页面切换后再 markInvalidFields，
  // 目标元素可见才能红框定位）：卡片错误 selector 无 data-gi/data-mge 前缀 → 展示卡片页
  if (errors.some((e) => !/data-gi|data-mge/.test(e.selector || ''))) tab.value = 'cards'
  else if (errors.length) tab.value = 'collect'
  await nextTick()
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    formError.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`
    return
  }
  // 深拷贝后清理空值：history_days 留空时不得写入空串（后端为可选整数）。
  const payload = JSON.parse(JSON.stringify(doc.value))
  // 空数组不写入 YAML（省略 sysobjectid_match 键，保持模板定义整洁）
  if (!(payload.sysobjectid_match || []).length) delete payload.sysobjectid_match
  for (const g of payload.metric_groups || []) {
    for (const m of g.metrics || []) {
      if (m.history_days === '' || m.history_days == null) delete m.history_days
    }
  }
  const yamlText = yamlDump(payload, { lineWidth: -1, noRefs: true })
  // isNew 是 computed ref：脚本内必须取 .value（此前 if (isNew) 恒为真导致
  // 编辑保存也走创建分支，重名触发后端唯一约束报 create template failed）。
  try {
    if (isNew.value) {
      await api.createTemplate(recordName, yamlText)
    } else {
      await api.updateTemplate(route.params.id, yamlText)
    }
    router.push('/templates')
  } catch (e) {
    formError.value = e.message
  }
}

onMounted(() => {
  load()
  loadGlobalTransforms()
})
</script>

<template>
  <div class="page" v-if="doc">
    <div class="page-head">
      <h1>
        {{ isNew ? (asNew ? `另存为新模板（原：${sourceName}）` : '新建模板') : `编辑模板：${name}` }}
        <span v-if="builtin && !asNew" class="badge dim" style="margin-left: 8px">内置</span>
        <span v-if="builtin && userModified && !asNew" class="badge warn" style="margin-left: 4px" title="已定制：启动同步不再用发布物覆盖此模板">已定制</span>
        <span v-if="doc.kind === 'host'" class="badge warn" style="margin-left: 8px" title="主机自监控模板：指标由 agent hostmon 上报（OID 为内部伪值），主机触发器在触发器页配置，克隆副本挂到 host 设备">主机模板</span>
        <span v-if="asNew" class="hint" style="margin-left: 8px; font-weight: 400">副本创建后为自定义模板，可正常编辑</span>
      </h1>
      <div class="actions">
        <button @click="router.push('/templates')">返回</button>
        <button v-if="!isNew" @click="router.push(`/templates/${route.params.id}/triggers`)">触发器</button>
        <button v-if="!isNew" @click="saveAsNew">另存为</button>
        <button class="primary" :disabled="saving" @click="save">保存</button>
      </div>
      <!-- 错误汇总条：随 page-head 吸顶，滚动全程可见（对齐 Zabbix 顶部错误条） -->
      <p v-if="formError" class="error-banner">{{ formError }}</p>
    </div>
    <p v-if="validationHint" class="hint">提示：{{ validationHint }}</p>

    <!-- 二级导航（Apple segmented control，对齐 Alerts/GlobalVars 的 .tabs）：
         长表单按职责拆分；预处理模板是全局资产，在「配置 → 预处理模板」页维护 -->
    <div class="tabs">
      <button :class="{ on: tab === 'collect' }" @click="tab = 'collect'">采集配置</button>
      <button :class="{ on: tab === 'cards' }" @click="tab = 'cards'">展示卡片</button>
    </div>

    <!-- ── Tab：采集配置（基本信息 + 宏 + 采集组） ── -->
    <div v-show="tab === 'collect'">
    <div class="panel" v-if="isNew">
      <label class="field" style="max-width: 320px"><span>模板记录名</span><input id="f-record-name" v-model="name" required placeholder="my-template" /></label>
    </div>

    <div class="panel" style="max-width: 560px">
      <label class="field"><span>模板标识（template 字段，YAML 内唯一）</span><input id="f-template-id" v-model="doc.template" placeholder="generic-switch" /></label>
      <label class="field"><span>显示名（可选）</span><input v-model="doc.name" placeholder="通用交换机" /></label>
      <label class="field">
        <span>sysObjectID 自动挂载前缀（可选）<Hint>Zabbix LLD 式自动挂载：创建设备未手动选模板时读取设备 sysObjectID，命中任一前缀即自动挂载本模板（多个模板声明同一前缀时组合挂载）。多个前缀用逗号分隔；支持数字 OID 或 {$宏} 引用（匹配时展开，展开后生效），内置厂商企业号宏：{$HUAWEI_ENTERPRISE_OID}＝.1.3.6.1.4.1.2011、{$H3C_ENTERPRISE_OID}＝.1.3.6.1.4.1.25506、{$RUIJIE_ENTERPRISE_OID}＝.1.3.6.1.4.1.4881（可在「配置 → 全局宏与正则」页查看修改）。</Hint></span>
        <input id="f-sys-match" v-model="sysMatchText" class="mono" placeholder="{$H3C_ENTERPRISE_OID}, .1.3.6.1.4.1.2011" />
      </label>
      <label class="field">
        <span>实例标签（Zabbix 图例风格，占位符为发现列宏）<Hint>图表图例与实例下拉按此模板展示，如 {ifname} ({ifalias}) → "GE0/0/1 (上行-办公区核心)"。留空用默认组合。</Hint></span>
        <input v-model="doc.instance_label" class="mono" placeholder="{ifname} ({ifalias})" />
      </label>
    </div>

    <div class="panel">
      <div class="group-head">
        <h3>模板宏（覆盖全局同名宏，可被设备宏覆盖）</h3>
      </div>
      <MacrosEditor :macros="doc.macros" @change="(m) => (doc.macros = m)" />
    </div>

    <div v-for="(g, idx) in doc.metric_groups" :key="idx" class="panel group-panel">
      <div class="group-head clickable" @click="toggleGroup(idx)">
        <h3 class="group-title">
          <span class="chev" :class="{ open: openGroups.has(idx) }" aria-hidden="true">▸</span>
          <span>采集组 {{ idx + 1 }}<template v-if="g.name"> · {{ g.name }}</template></span>
          <span class="badge" :class="(g.discovery || []).length ? 'ok' : 'dim'">
            {{ (g.discovery || []).length ? 'LLD' : '标量' }}
          </span>
          <span class="badge dim">{{ (g.metrics || []).length }} 指标</span>
          <span v-if="g.interval" class="hint">{{ g.interval }}</span>
        </h3>
        <div class="actions">
          <button @click.stop="toggleGroup(idx)">{{ openGroups.has(idx) ? '收起' : '展开' }}</button>
          <button class="danger" @click.stop="removeGroup(idx)">删除组</button>
        </div>
      </div>
      <MetricGroupEditor v-show="openGroups.has(idx)" :group="g" :transforms="globalTransforms" :retention="retention" :data-gi="idx" @rename="onGroupRename" />
    </div>

    <button @click="addGroup">＋ 添加采集组</button>
    </div><!-- /tab:collect -->

    <!-- ── Tab：展示卡片 ── -->
    <div v-show="tab === 'cards'">
      <div class="panel">
        <div class="group-head">
          <h3>展示卡片（{{ doc.cards.length }}）</h3>
        </div>
        <CardsEditor :cards="doc.cards" :metric-groups="doc.metric_groups" />
      </div>
    </div><!-- /tab:cards -->
  </div>
</template>

<style scoped>
.group-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 12px; }
.group-head h3 { margin: 0; }
.group-head .actions .danger { padding: 4px 10px; font-size: 12px; }
/* 折叠组面板：头部整行可点，箭头旋转指示展开态；摘要 badge 直观展示组概况 */
.group-head.clickable { cursor: pointer; user-select: none; margin-bottom: 0; }
.group-panel .group-head.clickable { margin-bottom: 0; }
.group-panel .group-head.clickable + * { margin-top: 12px; }
.group-title { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.chev { display: inline-block; transition: transform 0.18s ease; color: var(--text-dim); font-size: 12px; }
.chev.open { transform: rotate(90deg); }
.card-editor { border: 1px dashed var(--border-strong); border-radius: 8px; padding: 12px; margin-bottom: 12px; }
.row-set { display: flex; gap: 14px; flex-wrap: wrap; align-items: flex-end; }
.row-set .field { margin-bottom: 8px; }
.inline-row { display: flex; gap: 8px; margin-bottom: 8px; align-items: center; }
.sub-block { margin: 12px 0; padding: 12px; border: 1px dashed var(--border-strong); border-radius: 8px; }
.sub-block h4 { margin: 0 0 10px; font-size: 12.5px; color: var(--text-dim); }

@media (max-width: 768px) {
  .row-set { flex-direction: column; align-items: stretch; }
  .row-set .field { max-width: 100% !important; }
  .inline-row { flex-wrap: wrap; }
  .inline-row input, .inline-row select { flex: 1 1 120px !important; min-width: 0 !important; }
}
</style>
