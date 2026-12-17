<script setup>
// 模板触发器编辑页（对齐 Zabbix：触发器定义在模板上，单独页面配置）。
// 触发器存于模板 YAML 的 triggers: 段；保存模板时后端自动同步为全局告警规则
// （template_id 关联），复用现有告警引擎/事件/通知链路。
//
// 页面双视图（对齐 Zabbix 配置页的 触发器列表 + 单条触发器表单）：
//   - 列表视图（默认）：每条触发器一行（级别/名称/表达式/恢复模式/状态/操作），
//     新建与编辑点进单条表单，一次只呈现一条——多条触发器堆叠时页面不再过长；
//   - 编辑视图：单条触发器的分区表单（基本信息 / 问题表达式 / OK 事件生成 / 属性），
//     「完成」写回列表，页面右上「保存」统一把整份列表写回 YAML 并同步为告警规则。
// 表达式支持 Zabbix 历史函数 last/avg/min/max/sum/delta/count/nodata/change
// 包裹 {{group.symbol}} 指标宏（裸占位按 last 兼容），{$GLOBAL_MACRO} 全局阈值宏。
import { nextTick, onMounted, ref, computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { load as yamlLoad, dump as yamlDump } from 'js-yaml'
import { api } from '../api/index.js'
import { toast } from '../toast.js'
import { markInvalidFields } from '../composables/useFormErrors.js'
import { auth } from '../store/auth.js'
import ExprHelper from '../components/ExprHelper.vue'
import StatusToggle from '../components/StatusToggle.vue'

const route = useRoute()
const router = useRouter()

const templateName = ref('')
const templateDisplay = ref('')
const builtin = ref(false)
const error = ref('')
const formError = ref('')
const loading = ref(true)
const saving = ref(false)

// 触发器验证弹窗：选择设备 → 选择接口/实例 → 获取值并验证结果（dry-run 只读计算）。
// validateTarget 是被验证的触发器草稿（{name, expr, recovery_expr}）；vDev/vInst 双选；
// vInputs 是取值快照（refs + 各实例最新原始值），vResults 是验证结论（代入表达式 + satisfied）。
const validateOpen = ref(false)
const validateTarget = ref(null)
const vSaving = ref(false) // 验证计算中（求值步）
const vLoading = ref(false) // 取值步加载中
const vDev = ref(0) // 选中的设备 ID（0=未选）
const vInst = ref('') // 选中的实例（''=全部实例）
const vDevices = ref([]) // 绑定本模板的设备（对齐触发器求值范围）
const vRefs = ref([]) // 表达式引用的指标 [{ref, fn, group, symbol}]
const vInputs = ref([]) // 取值快照各行（设备×实例）
const vInputError = ref('')
const vResults = ref([]) // 验证结论行（TriggerDebugRow）
const vRunError = ref('')

// fmtVal 数值缩写展示（K/M/G，与后端代入表达式里的数值风格一致）
const fmtVal = (v) => {
  const a = Math.abs(v)
  if (a >= 1e9) return (v / 1e9).toFixed(1) + 'G'
  if (a >= 1e6) return (v / 1e6).toFixed(1) + 'M'
  if (a >= 1e3) return (v / 1e3).toFixed(1) + 'K'
  return String(Math.round(v * 100) / 100)
}

// 实例下拉选项：优先接口图例名（ifname (ifalias)），仅缺值时才附有值提示（避免噪音）
const instOptions = computed(() => vInputs.value.map((r) => ({
  instance: r.instance,
  label: r.label || '',
  known: r.values.filter((val) => val.known).length,
  total: r.values.length,
})))

// instText 单个实例的展示文本：接口名（无则实例段）+ 缺值提示
const instText = (o) =>
  (o.label || o.instance || '(组级)') +
  (o.known === 0 ? '（无值）' : o.known < o.total ? '（' + o.known + '/' + o.total + ' 有值）' : '')

// 取值预览行：全部实例截前 12 个防弹窗过长；选了实例则过滤
const previewRows = computed(() => {
  const rows = vInst.value ? vInputs.value.filter((r) => r.instance === vInst.value) : vInputs.value
  return rows.slice(0, 12)
})
const previewCount = computed(() => (vInst.value ? vInputs.value.filter((r) => r.instance === vInst.value) : vInputs.value).length)

// 验证结论行：与实例选择联动（选择具体实例只看该实例）
const resultRows = computed(() => {
  const rows = vResults.value
  return vInst.value ? rows.filter((r) => r.instance === vInst.value) : rows
})
const resultHit = computed(() => resultRows.value.filter((r) => r.satisfied === true).length)

// openValidate 打开弹窗：拉绑定设备列表并按首个设备取值
async function openValidate(t) {
  validateTarget.value = t
  validateOpen.value = true
  vDev.value = 0
  vInst.value = ''
  vRefs.value = []
  vInputs.value = []
  vResults.value = []
  vInputError.value = ''
  vRunError.value = ''
  try {
    const all = await api.listDevices()
    vDevices.value = (all || []).filter((d) => (d.template_ids || []).includes(Number(route.params.id)))
  } catch {
    vDevices.value = []
  }
  if (vDevices.value.length > 0) {
    vDev.value = vDevices.value[0].id
    await loadInputs()
  }
}

// loadInputs 取值步：解析表达式引用 + 所选设备的实例最新原始值
async function loadInputs() {
  const t = validateTarget.value
  if (!t) return
  vLoading.value = true
  vInputError.value = ''
  vResults.value = [] // 设备变化后旧结果失效
  try {
    const res = await api.validateTemplateTriggerInputs(route.params.id, {
      expr: t.expr || '',
      device_id: vDev.value,
    })
    vRefs.value = res.refs || []
    vInputs.value = res.instances || []
    // listDevices 失败时的兜底：取值接口返回的绑定设备可直接使用
    if (vDevices.value.length === 0 && (res.devices || []).length) {
      vDevices.value = res.devices.map((d) => ({ id: d.id, name: d.name, host: d.ip }))
      if (!vDev.value) {
        vDev.value = vDevices.value[0].id
        return await loadInputs() // 重新按所选设备取值（vDev 已非 0，不会再次递归）
      }
    }
  } catch (e) {
    vInputError.value = e.message
    vRefs.value = []
    vInputs.value = []
  } finally {
    vLoading.value = false
  }
}

function onVDevChange() {
  vInst.value = ''
  loadInputs()
}

// runValidate 求值步：对所选设备（可选实例）获取值并计算，展示代入过程与结论
async function runValidate() {
  const t = validateTarget.value
  if (!t || vSaving.value) return // 双击防抖 + 草稿空保护
  vRunError.value = ''
  vSaving.value = true
  try {
    const res = await api.validateTemplateTrigger(route.params.id, {
      expr: t.expr || '',
      recovery_expr: t.recovery_expr || '',
      device_id: vDev.value,
    })
    vResults.value = res.rows || []
  } catch (e) {
    vRunError.value = e.message
    vResults.value = []
  } finally {
    vSaving.value = false
  }
}

// triggers 是模板 YAML triggers 段的结构化编辑视图
const triggers = ref([])
// 原始 YAML 其他段（保存时原样写回）
const doc = ref(null)
// 全局宏（用于 {$MACRO} 引用提示与点击插入）
const globalMacros = ref([])
// 模板指标宏（{{group.symbol}} 引用提示与点击插入）
const metricMacros = ref([])

// ---- 视图状态：list（列表）| edit（单条表单）----
const view = ref('list')
const editIdx = ref(-1) // -1 = 新建
const draft = ref(null)
const exprTA = ref(null) // 问题表达式 textarea DOM
const recTA = ref(null) // 恢复表达式 textarea DOM

const SEVERITIES = [
  { value: 'info', label: '信息 (info)' },
  { value: 'warning', label: '警告 (warning)' },
  { value: 'average', label: '一般 (average)' },
  { value: 'high', label: '高 (high)' },
  { value: 'critical', label: '严重 (critical)' },
]
const sevShort = (s) => (SEVERITIES.find((x) => x.value === s) || SEVERITIES[1]).label.split(' ')[0]
const sevLabel = (s) => (SEVERITIES.find((x) => x.value === s) || SEVERITIES[1]).label
const sevClass = (s) => (s === 'critical' || s === 'high' ? 'err' : s === 'average' || s === 'warning' ? 'warn' : 'dim')
// 列表行级别徽标（与告警页问题表一致的三色映射）
const sevBadge = (s) => (s === 'critical' || s === 'high' ? 'err' : s === 'info' ? 'dim' : 'warn')
// 恢复模式短标签（列表行用）
const modeShort = (m) => (m === 'recovery_expression' ? '恢复表达式' : m === 'none' ? '仅手动关闭' : '条件恢复')

// OK 事件生成三模式（pill 组渲染 + 当前模式的说明文案）
// GRAPH_WINDOWS 触发器级图形时间窗（告警邮件附图的自告警时刻向前时长）：
// 空=跟随动作操作步骤配置 / 全局默认 1 小时；触发器配置后优先（离事件源最近）。
const GRAPH_WINDOWS = [
  { value: '', label: '跟随动作 / 默认（1 小时）' },
  { value: '5m', label: '5 分钟' },
  { value: '10m', label: '10 分钟' },
  { value: '15m', label: '15 分钟' },
  { value: '30m', label: '30 分钟' },
  { value: '1h', label: '1 小时' },
  { value: '3h', label: '3 小时' },
  { value: '6h', label: '6 小时' },
  { value: '12h', label: '12 小时' },
  { value: '24h', label: '24 小时' },
]

const OK_MODES = [
  { value: 'expression', label: '表达式',
    desc: '问题表达式不满足即自动恢复——最常用，直接由触发表达式翻转驱动' },
  { value: 'recovery_expression', label: '恢复表达式',
    desc: '问题表达式为 FALSE 且恢复表达式为 TRUE 才恢复——滞后区防抖动（如低阈值回落确认）' },
  { value: 'none', label: '无',
    desc: '永不自动恢复，需在「告警 → 问题」里手动关闭；允许手动关闭自动勾选' },
]

const emptyTrigger = () => ({
  key: '',
  name: '',
  expr: '',
  recovery_mode: 'expression',
  recovery_expr: '',
  manual_close: false,
  severity: 'warning',
  for_duration: 0,
  description: '',
  graph_window: '',
  depends_on: [],
  enabled: true,
})

// normalizeTrigger 从 YAML triggers 段还原编辑视图：
// recovery_mode 缺省时按旧语义推导（配了 recovery_expr → recovery_expression）。
function normalizeTrigger(t) {
  const recoveryExpr = t.recovery_expr || ''
  let mode = t.recovery_mode || ''
  if (!mode) mode = recoveryExpr ? 'recovery_expression' : 'expression'
  return {
    key: t.key || '',
    name: t.name || '',
    expr: t.expr || '',
    recovery_mode: mode,
    recovery_expr: recoveryExpr,
    manual_close: !!t.manual_close || mode === 'none',
    severity: t.severity || 'warning',
    for_duration: t.for_duration || 0,
    description: t.description || '',
    graph_window: t.graph_window || '',
    depends_on: Array.isArray(t.depends_on) ? t.depends_on : [],
    enabled: t.enabled !== false,
  }
}

// 触发器依赖候选（同模板其他触发器，排除编辑中的那条；对齐 Zabbix dependency 只能选已有触发器）
const dependsOnOptions = computed(() =>
  triggers.value
    .map((t, i) => ({ value: t.key || t.name, label: t.name || t.key, i }))
    .filter((o) => o.i !== editIdx.value && o.label))

// ---- 视图切换 ----
function openNew() {
  editIdx.value = -1
  draft.value = emptyTrigger()
  view.value = 'edit'
}

function openEdit(i) {
  editIdx.value = i
  draft.value = { ...triggers.value[i] }
  view.value = 'edit'
}

function cancelEdit() {
  view.value = 'list'
}

// commitEdit 校验单条表单并写回触发器列表（不落盘，页面右上「保存」统一写 YAML）
function commitEdit() {
  formError.value = ''
  const d = draft.value
  const errors = []
  if (!(d.name || '').trim()) errors.push({ selector: '[data-tg="name"]', msg: '请填写触发器名称' })
  if (!(d.expr || '').trim()) errors.push({ selector: '[data-tg="expr"]', msg: '请填写触发表达式' })
  if (d.recovery_mode === 'recovery_expression' && !(d.recovery_expr || '').trim()) {
    errors.push({ selector: '[data-tg="recovery"]', msg: '选择了恢复表达式模式，请填写恢复表达式' })
  }
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    formError.value = `共 ${bad} 处校验未通过，已红框标出`
    return
  }
  const item = { ...d, name: d.name.trim(), expr: d.expr.trim(), recovery_expr: (d.recovery_expr || '').trim() }
  // 依赖本地粗检：不能依赖自身（详细校验由后端 template.Validate 完成）
  const selfRef = item.key || item.name
  item.depends_on = (item.depends_on || []).filter((x) => x !== selfRef)
  if (editIdx.value >= 0) triggers.value.splice(editIdx.value, 1, item)
  else triggers.value.push(item)
  view.value = 'list'
}

function removeTrigger(i) {
  triggers.value.splice(i, 1)
}

// 编辑视图级联状态（无需外发）
async function load() {
  loading.value = true
  try {
    const [tpl, macros] = await Promise.all([
      api.getTemplate(route.params.id),
      api.listGlobalMacros().catch(() => []),
    ])
    if (!tpl) {
      router.push('/templates')
      return
    }
    templateName.value = tpl.name
    builtin.value = !!tpl.builtin
    globalMacros.value = Array.isArray(macros) ? macros : []
    try {
      const parsed = yamlLoad(tpl.yaml) || {}
      doc.value = parsed
      templateDisplay.value = parsed.name || tpl.name
      // 触发器引用的指标宏：解析该模板的采集组/指标（仅展示提示，
      // 校验由后端 template.Validate 完成：要求语法正确，不校验引用存在性）
      metricMacros.value = []
      for (const g of parsed.metric_groups || []) {
        for (const m of g.metrics || []) {
          if (g.name && m.symbol) metricMacros.value.push({ group: g.name, symbol: m.symbol })
        }
      }
      triggers.value = (parsed.triggers || []).map(normalizeTrigger)
      view.value = 'list'
    } catch (e) {
      error.value = '模板 YAML 解析失败：' + e.message
    }
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

async function save(customToastMsg) {
  formError.value = ''
  // 编辑视图一键保存：自动把编辑中的草稿写回列表（校验失败红框提示并中止），
  // 避免「新建触发器未点完成就点保存」时草稿被静默丢弃——历史上新增触发器
  // 保存无报错但重开页面消失，正是这一步遗漏导致。
  if (view.value === 'edit' && draft.value) {
    commitEdit()
    if (formError.value) return false
  }
  // 列表级本地粗检（详细校验由后端 template.Validate 完成）：banner 提示第一条问题
  const problems = []
  triggers.value.forEach((t, i) => {
    if (!(t.name || '').trim()) problems.push(`第 ${i + 1} 条触发器缺少名称`)
    else if (!(t.expr || '').trim()) problems.push(`「${t.name}」缺少触发表达式`)
    else if (t.recovery_mode === 'recovery_expression' && !(t.recovery_expr || '').trim()) {
      problems.push(`「${t.name}」选择了恢复表达式模式，请填写恢复表达式`)
    }
  })
  if (problems.length > 0) {
    formError.value = problems[0] + (problems.length > 1 ? `（共 ${problems.length} 处待修正）` : '') + '；请点对应行的「编辑」修正'
    return false
  }
  // 组装 YAML：写入 triggers 段（空触发器列表删除该段）
  const payload = JSON.parse(JSON.stringify(doc.value))
  const list = triggers.value
    .map((t) => {
      const out = {}
      if (t.key && t.key !== t.name) out.key = t.key.trim()
      out.name = t.name.trim()
      out.expr = t.expr.trim()
      const mode = t.recovery_mode || 'expression'
      if (mode === 'recovery_expression') {
        out.recovery_mode = 'recovery_expression'
        if ((t.recovery_expr || '').trim()) out.recovery_expr = t.recovery_expr.trim()
      } else if (mode === 'none') {
        out.recovery_mode = 'none'
      } // expression 为默认值，YAML 省略
      if (t.manual_close) out.manual_close = true
      if (t.severity && t.severity !== 'warning') out.severity = t.severity
      if (t.for_duration > 0) out.for_duration = t.for_duration
      if (t.description && t.description.trim()) out.description = t.description.trim()
      if (t.graph_window) out.graph_window = t.graph_window
      if (t.depends_on && t.depends_on.length) out.depends_on = t.depends_on
      if (!t.enabled) out.enabled = false
      return out
    })
    .filter((t) => t.name && t.expr)
  if (list.length > 0) payload.triggers = list
  else delete payload.triggers
  saving.value = true
  try {
    const yamlText = yamlDump(payload, { lineWidth: -1, noRefs: true })
    await api.updateTemplate(route.params.id, yamlText)
    toast.success(customToastMsg || '模板触发器已保存并同步到告警规则')
    await load()
    return true
  } catch (e) {
    formError.value = e.message
  } finally {
    saving.value = false
  }
  return false
}

// 状态列点击切换（参考 Zabbix 列表原地 En/Disable）：
// 已保存过的触发器以服务器当前 YAML 为基础仅翻转该条 enabled——不连带保存页面
// 其它尚未「保存」的草稿改动；尚未保存过的新触发器（不在服务器 YAML 中）退化为
// 整份草稿保存。均成功后 toast 提示，失败回滚草稿状态并在 banner 报错。
async function toggleEnabled(i) {
  if (builtin.value) {
    toast.info('内置模板只读，请先复制另存为自定义模板')
    return
  }
  if (saving.value || loading.value) return
  const t = triggers.value[i]
  if (!t) return
  const next = !t.enabled
  const msg = next ? `已启用「${t.name || '未命名'}」` : `已禁用「${t.name || '未命名'}」`
  t.enabled = next // 乐观更新，失败回滚
  // 定位服务器 YAML 中该触发器：双视图行序一致优先按位置，不一致按名称
  const srv = Array.isArray((doc.value || {}).triggers) ? doc.value.triggers : []
  let idx = srv.length === triggers.value.length ? i : srv.findIndex((s) => s.name === t.name)
  if (idx < 0) {
    // 尚未保存过的新触发器：走整份草稿保存（新触发器无法只改状态）
    const ok = await save(msg)
    if (!ok) t.enabled = !next
    return
  }
  saving.value = true
  formError.value = ''
  try {
    const payload = JSON.parse(JSON.stringify(doc.value))
    if (next) delete payload.triggers[idx].enabled
    else payload.triggers[idx].enabled = false
    await api.updateTemplate(route.params.id, yamlDump(payload, { lineWidth: -1, noRefs: true }))
    toast.success(msg + '；已同步到告警规则')
    await load()
  } catch (e) {
    t.enabled = !next
    formError.value = e.message
  } finally {
    saving.value = false
  }
}

// insertAt 在指定 textarea 光标处插入文本；
// back > 0 时光标落在插入文本末尾之前 N 个字符处（fn() 落点在括号内），nextTick 聚焦定位。
function insertAt(el, text, model, field, back = 0) {
  if (!el) {
    model[field] = (model[field] || '') + text
    return
  }
  const start = el.selectionStart ?? el.value.length
  const end = el.selectionEnd ?? start
  model[field] = el.value.slice(0, start) + text + el.value.slice(end)
  const pos = start + text.length - back
  nextTick(() => {
    el.focus()
    el.setSelectionRange(pos, pos)
  })
}

// ExprHelper 组件的插入事件分流：target 'expr' | 'recovery'
function onInsert(target, p) {
  const field = target === 'recovery' ? 'recovery_expr' : 'expr'
  const ta = target === 'recovery' ? recTA.value : exprTA.value
  insertAt(ta, p.text, draft.value, field, p.back || 0)
}

// 保存提示：本地语法粗检（含编辑中的草稿）
const validationHint = computed(() => {
  const list = view.value === 'edit' ? [...triggers.value, draft.value] : triggers.value
  const bad = list.some((t) => t.expr.includes('{{') && !t.expr.includes('}}'))
  return bad ? '存在未闭合的 {{ }} 占位' : ''
})

onMounted(() => {
  // 触发器编辑属模板管理写操作：无 templates:manage 时直接拦截回模板列表
  if (!auth.hasPerm('templates:manage')) {
    toast.error('当前账号没有模板管理权限（templates:manage）')
    router.push('/templates')
    return
  }
  load()
})
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>
        模板触发器：{{ templateDisplay || templateName }}
        <span class="hint" style="margin-left: 8px; font-weight: 400">保存后自动同步为告警规则（对齐 Zabbix：触发器定义在模板上）</span>
      </h1>
      <div class="actions">
        <button @click="router.push(`/templates/${route.params.id}/edit`)">返回模板编辑</button>
        <button class="primary" v-perm="'templates:manage'" :disabled="saving || loading || builtin" :title="builtin ? '内置模板只读，请先复制另存为自定义模板' : '保存并同步为告警规则'" @click="save()">保存</button>
      </div>
      <p v-if="formError" class="error-banner">{{ formError }}</p>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>
    <p v-if="builtin" class="hint">内置模板只读：触发器不可修改（查看）；可先在模板列表「复制另存」为自定义模板后编辑。内置触发器仍然生效。</p>
    <p v-if="validationHint" class="hint">提示：{{ validationHint }}</p>

    <div v-if="!loading" class="panel">
      <!-- ============ 列表视图（对齐 Zabbix 触发器列表：一行一条，紧凑） ============ -->
      <template v-if="view === 'list'">
        <div class="tg-toolbar">
          <h3>触发器（{{ triggers.length }}）</h3>
          <button class="primary" v-perm="'templates:manage'" @click="openNew">＋ 添加触发器</button>
        </div>
        <p class="hint" style="margin-top: -4px">挂载该模板的设备自动应用以下触发器；点击「编辑」进入单条表单逐条修改（多条触发器不再堆叠整页表单）。</p>

        <!-- 语法速查：折叠面板（默认收起，不占版面） -->
        <details class="syntax-help">
          <summary>表达式语法速查（Zabbix trigger expression）</summary>
          <div class="sh-grid">
            <table class="sh-table">
              <thead><tr><th>函数</th><th>说明</th><th>示例</th></tr></thead>
              <tbody>
                <tr><td class="mono">last()</td><td>当前值（裸占位 <code>&#123;&#123;g.s&#125;&#125;</code> 等价）</td><td class="mono">last(&#123;&#123;cpu.load&#125;&#125;) &gt; 5</td></tr>
                <tr><td class="mono">last(,#N)</td><td>最近第 N 个采样点</td><td class="mono">last(&#123;&#123;k&#125;&#125;,#2) &lt;&gt; last(&#123;&#123;k&#125;&#125;,#1)</td></tr>
                <tr><td class="mono">avg/min/max/sum(,窗)</td><td>时间窗统计（≤ 48h）</td><td class="mono">avg(&#123;&#123;k&#125;&#125;,5m) &gt; 80</td></tr>
                <tr><td class="mono">delta(,窗)</td><td>窗口内 max−min</td><td class="mono">delta(&#123;&#123;k&#125;&#125;,5m) &gt; 10</td></tr>
                <tr><td class="mono">count(,窗)</td><td>窗口有效样本数</td><td class="mono">count(&#123;&#123;k&#125;&#125;,30m) &gt; 5</td></tr>
                <tr><td class="mono">nodata(,窗)</td><td>窗口无样本 = 1（心跳）</td><td class="mono">nodata(&#123;&#123;k&#125;&#125;,3m) = 1</td></tr>
                <tr><td class="mono">change()</td><td>最新两采样之差</td><td class="mono">change(&#123;&#123;k&#125;&#125;) &lt;&gt; 0</td></tr>
              </tbody>
            </table>
            <div class="sh-side">
              <div class="sh-block">
                <h5>窗口参数</h5>
                <p><code>5m</code> 时间段 · <code>300</code> 秒 · <code>#5</code> 最近 5 点 · <code>5m:now-1d</code> 时间位移（1 天前的 5 分钟窗）</p>
              </div>
              <div class="sh-block">
                <h5>常量后缀</h5>
                <p>内存 <code>10G</code> = 10×2³⁰（K/M/G/T/P/E，1024 进制）；时间 <code>5m</code> = 300 秒（s/m/h/d/w）</p>
              </div>
              <div class="sh-block">
                <h5>运算符</h5>
                <p><code>&gt; &gt;= &lt; &lt;= = &lt;&gt; and or not</code>（支持多指标混合运算，如流量×8÷带宽）</p>
              </div>
            </div>
          </div>
        </details>

        <table class="data">
          <thead>
            <tr><th>级别</th><th>名称</th><th>触发表达式</th><th>恢复（OK 事件生成）</th><th>持续</th><th>状态</th><th style="width: 140px">操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="(t, i) in triggers" :key="i" :data-tg="i" class="tg-row">
              <td><span class="badge" :class="sevBadge(t.severity)">{{ sevShort(t.severity) }}</span></td>
              <td>
                <div class="tg-name">{{ t.name || '（未命名）' }}</div>
                <div v-if="t.key" class="hint mono" style="font-size: 11px">{{ t.key }}</div>
              </td>
              <td class="mono"><div class="expr-cell" :title="t.expr">{{ t.expr }}</div></td>
              <td>
                <span class="badge dim" style="font-size: 11px">{{ modeShort(t.recovery_mode) }}</span>
                <div v-if="t.recovery_mode === 'recovery_expression' && t.recovery_expr" class="expr-cell rec-sub mono" :title="t.recovery_expr">↳ {{ t.recovery_expr }}</div>
                <div v-if="t.manual_close" class="hint" style="font-size: 11px">✋ 可手动关闭</div>
              </td>
              <td>{{ t.for_duration > 0 ? t.for_duration + ' 秒' : '—' }}</td>
              <td>
                <StatusToggle
                  v-perm="'templates:manage'"
                  :on="t.enabled"
                  :name="t.name || '未命名'"
                  :disabled="builtin || saving || loading"
                  disabled-tip="内置模板只读"
                  @toggle="toggleEnabled(i)"
                />
                <div v-if="t.depends_on && t.depends_on.length" class="hint" style="font-size: 11px" :title="'依赖上游：' + t.depends_on.join('、')">
                  ⤵ 依赖 {{ t.depends_on.length }} 项
                </div>
              </td>
              <td style="white-space: nowrap">
                <button v-perm="'templates:manage'" style="padding: 3px 10px" @click="openEdit(i)">编辑</button>
                <button style="padding: 3px 10px; margin-left: 4px" title="选择设备与接口后按实时数据 dry-run 试算" @click="openValidate(t)">验证</button>
                <button v-perm="'templates:manage'" class="danger" style="padding: 3px 10px; margin-left: 4px" @click="removeTrigger(i)">删除</button>
              </td>
            </tr>
            <tr v-if="triggers.length === 0">
              <td colspan="7" class="hint">还没有触发器；点击右上「＋ 添加触发器」新建，或参考内置模板 if-table 的带宽利用率触发器。</td>
            </tr>
          </tbody>
        </table>
      </template>

      <!-- ============ 单条编辑视图（项目惯例：panel 分节 + label.field + hint，与模板编辑页同风格） ============ -->
      <template v-else-if="draft">
        <div class="edit-head">
          <button @click="cancelEdit">← 返回列表</button>
          <span class="badge" :class="sevBadge(draft.severity)" :title="sevLabel(draft.severity)">{{ sevShort(draft.severity) }}</span>
          <h3>{{ editIdx >= 0 ? `编辑触发器 #${editIdx + 1}` : '新建触发器' }}</h3>
          <span class="hint" style="margin-left: auto">「完成」写回本页列表；页面右上「保存」才同步为告警规则</span>
        </div>

        <!-- 1 基本信息 -->
        <div class="panel">
          <h3>基本信息</h3>
          <div class="form-row">
            <label class="field" style="flex: 2 1 320px; max-width: 480px"><span>触发器名称 <b class="req">*</b></span>
              <input data-tg="name" v-model="draft.name" placeholder="如：接口带宽利用率过高" />
            </label>
            <div class="field" style="flex: 1 1 260px">
<span>严重级别</span>
              <div class="sev-pills">
                <label v-for="s in SEVERITIES" :key="s.value" class="sev-pill"
                       :class="[s.value, { on: draft.severity === s.value }]">
                  <input type="radio" :value="s.value" v-model="draft.severity" />{{ sevShort(s.value) }}
                </label>
              </div>
            </div>
            <div class="field" style="flex: 0 0 auto">
<span>状态</span>
              <div class="pill-group">
                <label class="pill ok" :class="{ on: draft.enabled }"><input type="radio" :value="true" v-model="draft.enabled" />启用</label>
                <label class="pill paused" :class="{ on: !draft.enabled }"><input type="radio" :value="false" v-model="draft.enabled" />禁用</label>
              </div>
            </div>
          </div>
        </div>

        <!-- 2 问题表达式 -->
        <div class="panel">
          <div class="group-head">
            <h3 style="margin: 0">问题表达式 <span class="hint" style="font-weight: 400">评估为 TRUE 进入问题</span></h3>
            <div class="actions">
              <button :disabled="!(draft.expr || '').trim()" title="dry-run：选择设备与接口后按实时数据试算，只读不影响告警状态"
                      @click="openValidate(draft)">
▶ dry-run 验证
</button>
            </div>
          </div>
          <label class="field"><span>触发表达式 <b class="req">*</b></span>
            <textarea ref="exprTA" data-tg="expr" v-model="draft.expr" rows="3" class="code expr-input"
                      :placeholder="'last({{interfaces.ifInUtilPct}}) > {$IF_UTIL_WARN}'"></textarea>
          </label>
          <p class="hint" style="margin: 0 0 8px">函数包裹 <code>&#123;&#123;组.指标&#125;&#125;</code> 指标宏；阈值用 <code>{$全局宏}</code>；点击下方候选即插入光标处</p>
          <div class="expr-helper-box">
            <ExprHelper :metrics="metricMacros" :macros="globalMacros" @insert="onInsert('expr', $event)" />
          </div>
        </div>

        <!-- 3 OK 事件生成 -->
        <div class="panel">
          <h3>OK 事件生成 <span class="hint" style="font-weight: 400; margin-left: 6px">问题如何恢复</span></h3>
          <div class="field" style="max-width: 380px">
<span>恢复模式</span>
            <div class="pill-group">
              <label v-for="m in OK_MODES" :key="m.value" class="pill" :class="{ on: draft.recovery_mode === m.value }">
                <input type="radio" :value="m.value" v-model="draft.recovery_mode" />{{ m.label }}
              </label>
            </div>
          </div>
          <p class="hint" style="margin: 0 0 12px">{{ OK_MODES.find((mode) => mode.value === draft.recovery_mode)?.desc }}</p>
          <div v-if="draft.recovery_mode === 'recovery_expression'">
            <label class="field" style="max-width: 720px"><span>恢复表达式</span>
              <textarea ref="recTA" data-tg="recovery" v-model="draft.recovery_expr" rows="3" class="code expr-input"
                        placeholder="avg({{interfaces.ifInUtilPct}},5m) < {$IF_UTIL_WARN} - 5"></textarea>
            </label>
            <div class="expr-helper-box">
              <ExprHelper :metrics="metricMacros" :macros="globalMacros" @insert="onInsert('recovery', $event)" />
            </div>
          </div>
          <p v-if="draft.recovery_mode === 'none'" class="hint mode-warn" style="margin: 0 0 10px">⚠ none 模式：条件恢复后问题保持开启，需在「告警 → 问题」手动关闭；关闭前重复通知照常。</p>
          <label class="check-item">
            <input type="checkbox" v-model="draft.manual_close" :disabled="draft.recovery_mode === 'none'" />
            <span>允许手动关闭（对齐 Zabbix Allow manual close<template v-if="draft.recovery_mode === 'none'">；none 模式强制开启</template>）</span>
          </label>
        </div>

        <!-- 4 属性 -->
        <div class="panel">
          <h3>属性</h3>
          <div class="form-row">
            <label class="field" style="flex: 1 1 150px"><span>持续时间（秒）</span>
              <input v-model.number="draft.for_duration" type="number" min="0" placeholder="0" title="条件持续满足该时长才触发（0=默认 3 个评估周期）" />
            </label>
            <div class="field" style="flex: 1 1 200px">
<span>图形时间窗</span>
              <DropdownSelect v-model="draft.graph_window" title="告警邮件附图的时间范围（自告警时刻往前取该时长）；触发器配置后优先于动作步骤与默认" placeholder="跟随动作 / 默认（1 小时）" :options="GRAPH_WINDOWS" />
            </div>
            <label class="field" style="flex: 1 1 170px"><span>稳定标识 key（同步幂等，可选）</span>
              <input class="mono" v-model="draft.key" placeholder="留空=按名称同步" />
            </label>
            <label class="field" style="flex: 2 1 240px"><span>描述（管理备注，可选）</span>
              <input v-model="draft.description" placeholder="仅管理备注" />
            </label>
          </div>
          <div class="form-row">
            <label class="field" style="flex: 1 1 100%"><span>依赖的触发器（可选，对齐 Zabbix trigger dependency）</span>
              <select v-model="draft.depends_on" multiple size="3" data-tg="depends_on"
                title="按住 Ctrl/Shift 多选；上游触发器处于问题状态时，本触发器命中不再发送通知（事件照常记录）">
                <option v-for="o in dependsOnOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
              </select>
            </label>
          </div>
          <p class="hint" style="margin: 0">持续时间 0 = 默认 3 个评估周期后才触发（对齐 Zabbix 的 for 参数）；图形时间窗作用于告警通知附图，为空时跟随动作配置（默认 1 小时）。依赖触发器需同模板已有触发器（上游故障时抑制下游通知，防告警风暴）。</p>
        </div>

        <div class="edit-foot">
          <p class="hint">「完成」仅写回本页触发器列表；点页面右上「保存」才会把整份列表写回 YAML 并同步为告警规则</p>
          <button @click="cancelEdit">取消</button>
          <button class="primary" @click="commitEdit">完成</button>
        </div>
      </template>
    </div>
  
    <!-- 触发器验证弹窗：选择设备 → 选择接口/实例 → 获取值并验证结果 -->
    <div v-if="validateOpen" class="dialog-mask" @click.self="validateOpen = false">
      <div class="dialog" style="width: 780px; max-width: 92vw">
        <h2>验证：{{ validateTarget?.name || '未命名触发器' }}</h2>
        <p class="hint" style="margin: 0 0 14px">流程：选择设备 → 选择接口/实例 → 获取值并验证；dry-run 只读计算，不影响告警状态。</p>

        <div class="form-row">
          <div class="field" style="flex: 0 1 240px; margin-bottom: 0">
<span>设备（绑定本模板）</span>
            <DropdownSelect v-model="vDev" :disabled="vLoading" @change="onVDevChange" :options="[
              ...(vDevices.length === 0 ? [{ value: 0, label: '（本模板未绑定设备）' }] : []),
              ...vDevices.map((d) => ({ value: d.id, label: d.name + '（' + d.host + '）' })),
            ]" />
          </div>
          <div class="field" style="flex: 1 1 320px; margin-bottom: 0">
<span>接口 / 实例</span>
            <DropdownSelect v-model="vInst" :disabled="vLoading || vInputs.length === 0" :placeholder="vInputs.length ? '全部实例（' + vInputs.length + ' 个）' : '全部实例'" :options="[
              { value: '', label: vInputs.length ? '全部实例（' + vInputs.length + ' 个）' : '全部实例' },
              ...instOptions.map((o) => ({ value: o.instance, label: instText(o) })),
            ]" />
          </div>
        </div>

        <div class="field" style="margin: 12px 0 8px">
<span>表达式引用的指标</span>
          <div class="v-chips">
            <span v-for="(r, i) in vRefs" :key="i" class="mono v-chip">{{ r.ref }}</span>
            <span v-if="!vRefs.length && !vLoading && !vInputError" class="hint" style="margin: 0">（解析后显示）</span>
          </div>
        </div>

        <p v-if="vInputError" class="error-text" style="margin: 8px 0">取值失败：{{ vInputError }}</p>
        <p v-else-if="vLoading" class="hint" style="margin: 8px 0">正在获取设备与指标实时值…</p>
        <template v-else-if="previewRows.length">
          <table class="data">
            <thead><tr><th style="width: 220px">接口 / 实例</th><th v-for="(r, i) in vRefs" :key="'h' + i" class="mono">{{ r.ref }}</th></tr></thead>
            <tbody>
              <tr v-for="r in previewRows" :key="r.device_id + '/' + r.instance">
                <td class="mono" style="word-break: break-all" :title="r.instance ? '实例：' + r.instance : ''">{{ r.label || r.instance || '(组级)' }}</td>
                <td v-for="(val, j) in r.values" :key="j" class="mono" :class="{ 'error-text': !val.known }">{{ val.known ? fmtVal(val.value) : '无数据' }}</td>
              </tr>
            </tbody>
          </table>
          <p v-if="previewCount > 12" class="hint" style="margin: 4px 0 8px">仅显示前 12 / {{ previewCount }} 个实例（可在上面切换「接口 / 实例」缩小范围）</p>
        </template>
        <p v-else class="hint" style="margin: 8px 0">所选设备暂无被引用指标的实时值。</p>

        <div class="edit-foot">
          <p class="hint">「获取值并验证」对所选设备的每个实例代入实时值试算表达式。</p>
          <button @click="validateOpen = false">关闭</button>
          <button class="primary" :disabled="!vDev || vSaving || vLoading" @click="runValidate()">
            {{ vSaving ? '计算中…' : '▶ 获取值并验证' }}
          </button>
        </div>
        <p v-if="vRunError" class="error-text" style="margin: 0 0 8px">验证失败：{{ vRunError }}</p>

        <!-- 验证结论（代入过程与逐实例判定，仅所选设备/实例） -->
        <div v-if="resultRows.length" style="margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--border)">
          <p class="hint" style="margin: 0 0 10px">命中 {{ resultHit }} / {{ resultRows.length }} 个实例；任一实例条件成立即产生问题事件。</p>
          <div v-for="(row, i) in resultRows" :key="i" class="panel" style="padding: 10px 12px; margin-bottom: 10px">
            <div style="display: flex; justify-content: space-between; align-items: center">
              <b>{{ row.device_name || '已删除设备' }} · {{ row.label || row.instance || '(组级)' }}</b>
              <span v-if="row.error" class="badge err">错误</span>
              <span v-else-if="row.satisfied === true" class="badge err">条件成立</span>
              <span v-else-if="row.satisfied === false" class="badge ok">条件不成立</span>
              <span v-else class="badge dim">unknown（引用无数据）</span>
            </div>
            <table class="data" style="margin-top: 6px">
              <thead><tr><th>引用</th><th>取值</th></tr></thead>
              <tbody>
                <tr v-for="(rf, j) in row.refs || []" :key="j">
                  <td class="mono" style="word-break: break-all">{{ rf.ref }}</td>
                  <td class="mono" :class="{ 'error-text': !rf.known }">{{ rf.known ? fmtVal(rf.value) : '无数据 (NaN)' }}</td>
                </tr>
              </tbody>
            </table>
            <p v-if="row.rewritten" class="hint mono" style="margin: 6px 0 0; word-break: break-all">代入：{{ row.rewritten }}</p>
            <p v-if="row.error" class="error-text" style="margin: 4px 0 0">求值错误：{{ row.error }}</p>
          </div>
        </div>
      </div>
    </div>
</div>
</template>

<style scoped>
/* ===== 列表视图 ===== */
.tg-toolbar { display: flex; align-items: center; gap: 10px; margin-bottom: 10px; }
.tg-toolbar h3 { margin: 0; font-size: 14px; }
.tg-toolbar button { margin-left: auto; }

.tg-row:hover { background: var(--bg-muted); }
.tg-name { font-weight: 600; }
.expr-cell { max-width: 340px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rec-sub { font-size: 11.5px; color: var(--text-dim); margin-top: 2px; }

/* ===== 编辑视图（与模板编辑页同一套侄件：panel 分节 + label.field + hint） ===== */
/* 本页表单卡紧凑节奏：12px 内距、10px 标题距、字段 8px 间距、行尾零距 */
.panel { padding: 12px 16px; margin-bottom: 12px; }
.panel > h3 { margin: 0 0 10px; }
.panel > .form-row, .panel > .field { margin-bottom: 8px; }
.panel > .form-row:last-child, .panel > .field:last-child, .panel > .hint:last-child { margin-bottom: 0; }
.panel .field { margin-bottom: 8px; }
.panel .field > *:last-child { margin-bottom: 0; }
.edit-head { display: flex; align-items: center; gap: 10px; margin: 2px 0 2px; flex-wrap: wrap; }
.edit-head h3 { margin: 0; font-size: 16px; }
.edit-head button { padding: 3px 10px; }
.req { color: var(--err); font-style: normal; }

/* form-row：项目标准（DeviceForm 同款）——单行内并列字段，窄屏纵向堆叠 */
.form-row { display: flex; gap: 12px; flex-wrap: wrap; align-items: flex-start; margin-bottom: 6px; }
.form-row .field { flex: 1 1 140px; min-width: 0; margin-bottom: 6px; }
@media (max-width: 768px) {
  .form-row { flex-direction: column; align-items: stretch; }
  .form-row .field { flex: none !important; max-width: 100% !important; }
}

/* div.field：label.field 的非交互变体（内嵌 pills 组），观感与全局 label.field 一致 */
div.field { display: block; margin-bottom: 13px; }
div.field > span { display: block; margin-bottom: 5px; color: var(--text-dim); font-size: 12px; }
.field .req { font-style: normal; }

/* ExprHelper 外包一层：完整边框圆角（组件自身 border-top:0 贴 textarea 用，此处独立呈现） */
.expr-helper-box { border: 1px solid var(--border); border-radius: 8px; overflow: hidden; }
.expr-helper-box .expr-helper { border: 0; border-radius: 0; }

/* 组头（右侧操作，与模板编辑页 group-head 同款） */
.group-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 12px; }
.group-head .actions { margin: 0; }
.group-head .actions button { padding: 3px 10px; }

/* 严重级别药丸（颜色随级别，与 pill 组同形态） */
.sev-pills { display: inline-flex; gap: 4px; flex-wrap: wrap; }
.sev-pill {
  position: relative; display: inline-flex; align-items: center; height: 24px; padding: 0 10px;
  border: 1px solid var(--border); border-radius: 12px; font-size: 12px; color: var(--text-dim);
  cursor: pointer; user-select: none;
}
.sev-pill input { position: absolute; opacity: 0; pointer-events: none; }
.sev-pill.on { color: var(--text); border-color: var(--border-strong); background: var(--bg-muted); }
.sev-pill.info.on { color: var(--text-dim); }
.sev-pill.warning.on, .sev-pill.average.on { color: var(--warn); border-color: var(--warn); background: var(--warn-soft); }
.sev-pill.high.on, .sev-pill.critical.on { color: var(--err); border-color: var(--err); background: var(--err-soft); }

/* 状态启/停药丸（对齐 Alerts 页 pill 组） */
.pill-group { display: inline-flex; gap: 4px; flex-wrap: wrap; align-items: center; }
.pill {
  position: relative; display: inline-flex; align-items: center; height: 24px; padding: 0 10px;
  border: 1px solid var(--border); border-radius: 12px; font-size: 12px; color: var(--text-dim);
  cursor: pointer; user-select: none;
}
.pill input { position: absolute; opacity: 0; pointer-events: none; }
.pill.on { color: var(--text); border-color: var(--border-strong); background: var(--bg-muted); }
.pill.ok.on { color: var(--ok); border-color: var(--ok); background: var(--ok-soft); }
.pill.paused.on { color: var(--text-dim); }

/* 表达式输入 */
.expr-input { width: 100%; min-height: 68px; }
.mode-warn { color: var(--warn); }

/* 编辑底栏（非吸底，与项目表单页动作行一致） */
.edit-foot { display: flex; align-items: center; gap: 10px; margin: 10px 0 4px; }
.edit-foot p { margin: 0 auto 0 0; }

/* 验证弹窗：表达式引用指标 chips */
.v-chips { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
.v-chip { font-size: 12.5px; padding: 2px 8px; border: 1px solid var(--border); border-radius: 999px; background: var(--bg-muted); word-break: break-all; }

/* ===== 表达式语法速查（details 折叠面板） ===== */
.syntax-help {
  border: 1px solid var(--border); border-radius: var(--radius);
  padding: 8px 12px; margin: 10px 0 12px; background: var(--bg-muted);
}
.syntax-help summary { cursor: pointer; color: var(--text-dim); font-size: 12px; user-select: none; }
.sh-grid { display: grid; grid-template-columns: minmax(0, 1.6fr) minmax(0, 1fr); gap: 16px; margin-top: 10px; }
.sh-table { width: 100%; font-size: 11.5px; border-collapse: collapse; }
.sh-table th, .sh-table td { text-align: left; padding: 4px 8px; border-bottom: 1px solid var(--border); vertical-align: top; }
.sh-table th { color: var(--text-dim); font-weight: 600; }
.sh-side { display: flex; flex-direction: column; gap: 10px; }
.sh-block h5 { margin: 0 0 4px; font-size: 12px; }
.sh-block p { margin: 0; font-size: 11.5px; color: var(--text-dim); line-height: 1.7; }

/* ===== 验证结果弹窗修正：吸底操作区不遮挡最后一条实例面板 ===== */
.dialog { padding-bottom: 58px; }
.dialog-actions { background: var(--bg-panel); }
</style>
