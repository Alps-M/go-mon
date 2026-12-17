<script setup>
// GlobalVars：全局宏与命名正则管理页（参考 Zabbix Administration→General→Macros/Regex）。
// 宏引用形式 {$NAME}；正则引用形式 @name。
// 三层覆盖：全局 < 模板宏 < 设备宏；LLD 实例宏运行时优先。
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import { markInvalidFields } from '../composables/useFormErrors.js'
import { useBatchDelete } from '../composables/useBatchDelete.js'
import IconGlyph from '../components/IconGlyph.vue'
import AutoInput from '../components/AutoInput.vue'
import Dialog from '../components/Dialog.vue'

const tab = ref('macros') // macros | regexes
const macros = ref([])
const regexes = ref([])
const error = ref('')
const showForm = ref(false)
const editingName = ref(null) // 编辑时的原始名称（区分新建）
const formHint = ref('')      // 另存为等模式的非错误提示
const form = ref({ name: '', value: '', description: '' })
const formError = ref('')
const search = ref('')

const filteredMacros = computed(() => {
  const q = search.value.trim().toLowerCase()
  return (macros.value || []).filter((m) => {
    if (!m || typeof m.name !== 'string') return false
    if (!q) return true
    return m.name.toLowerCase().includes(q) ||
      (m.value || '').toLowerCase().includes(q) ||
      (m.description || '').toLowerCase().includes(q)
  })
})

const filteredRegexes = computed(() => {
  const q = search.value.trim().toLowerCase()
  return (regexes.value || []).filter((r) => {
    if (!r || typeof r.name !== 'string') return false
    if (!q) return true
    if (r.name.toLowerCase().includes(q)) return true
    if ((r.description || '').toLowerCase().includes(q)) return true
    return (Array.isArray(r.expressions) ? r.expressions : []).some((s) =>
      s && typeof s.expression === 'string' && s.expression.toLowerCase().includes(q))
  })
})

async function load() {
  error.value = ''
  try {
    const [ms, rs] = await Promise.all([api.listGlobalMacros(), api.listGlobalRegexes()])
    macros.value = Array.isArray(ms) ? ms : []
    regexes.value = Array.isArray(rs) ? rs : []
  } catch (e) {
    error.value = e.message
  }
}

const EMPTY_SUB = () => ({ type: 'true', expression: '', case_sensitive: false, delimiter: ',' })

function openCreate() {
  editingName.value = null
  if (tab.value === 'macros') {
    form.value = { name: '', value: '', description: '' }
  } else {
    form.value = { name: '', description: '', expressions: [EMPTY_SUB()] }
  }
  formError.value = ''
  formHint.value = ''
  showForm.value = true
}

function openEdit(item) {
  editingName.value = item.name
  formHint.value = ''
  if (tab.value === 'macros') {
    form.value = { name: item.name, value: item.value, description: item.description || '' }
  } else {
    form.value = {
      name: item.name,
      description: item.description || '',
      expressions: (item.expressions || []).map((s) => ({
        type: s.type || 'true',
        expression: s.expression || '',
        case_sensitive: !!s.case_sensitive,
        delimiter: s.delimiter || ',',
      })),
    }
  }
  formError.value = ''
  showForm.value = true
}

function addSub() {
  form.value.expressions.push(EMPTY_SUB())
}

// saveAs 另存为：保留全部内容切换为新建模式（对齐 Zabbix Clone），
// 用户改名后保存即创建副本，原正则不受影响。
function saveAs() {
  editingName.value = null
  form.value.name = ''
  formError.value = ''
  formHint.value = '已进入另存为模式：填写新的正则名后保存将创建副本，原正则不受影响'
}

function removeSub(i) {
  form.value.expressions.splice(i, 1)
}

async function save() {
  formError.value = ''
  // 本地校验（与全站表单统一）：出错字段红框 + 滚动定位第一个错误，
  // 汇总条常驻吸底操作栏；规则与后端校验一致（宏 [A-Z][A-Z0-9_.]*，正则 [a-z][a-z0-9_]*）。
  const errors = []
  const name = (form.value.name || '').trim()
  if (!name) {
    errors.push({ selector: '#gv-name', msg: tab.value === 'macros' ? '请填写宏名' : '请填写正则名（小写字母开头）' })
  } else if (tab.value === 'macros' && !/^[A-Z][A-Z0-9_.]*$/.test(name)) {
    errors.push({ selector: '#gv-name', msg: '宏名格式：大写字母开头，仅大写字母/数字/下划线/点，如 SNMP_COMMUNITY' })
  } else if (tab.value === 'regexes' && !/^[a-z][a-z0-9_]*$/.test(name)) {
    errors.push({ selector: '#gv-name', msg: '正则名格式：小写字母开头，仅小写字母/数字/下划线（不支持横杠与大写），如 nullif' })
  }
  if (tab.value === 'macros' && !(form.value.value || '').trim()) {
    errors.push({ selector: '#gv-value', msg: '请填写宏值' })
  }
  if (tab.value === 'regexes') {
    const subs = form.value.expressions || []
    if (subs.length === 0) {
      errors.push({ selector: '#gv-subs', msg: '至少保留一条子表达式' })
    } else {
      const emptyIdx = subs.findIndex((s) => !(s.expression || '').trim())
      if (emptyIdx >= 0) {
        errors.push({ selector: `[data-gv-sub="${emptyIdx}"]`, msg: `子表达式 ${emptyIdx + 1} 内容为空（每个子表达式都需填写内容）` })
      }
    }
  }
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    formError.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`
    return
  }
  try {
    if (tab.value === 'macros') {
      await api.upsertGlobalMacro(name, form.value.value, (form.value.description || '').trim())
    } else {
      await api.upsertGlobalRegex(
        name,
        (form.value.description || '').trim(),
        form.value.expressions.map((s) => ({
          type: s.type,
          expression: s.expression.trim(),
          case_sensitive: s.case_sensitive,
          delimiter: s.delimiter,
        })))
    }
    toast.success(editingName.value ? '已更新' : '已创建')
    showForm.value = false
    await load()
  } catch (e) {
    formError.value = e.message
  }
}

function fmtTime(t) {
  return t ? new Date(t).toLocaleString() : '-'
}

// fmtRelTime 相对时间展示（列表内省宽度），完整时间放 title 悬浮。
function fmtRelTime(t) {
  if (!t) return '-'
  const d = new Date(t)
  const min = Math.floor((Date.now() - d.getTime()) / 60000)
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  if (min < 60 * 24) return `${Math.floor(min / 60)} 小时前`
  if (min < 60 * 24 * 30) return `${Math.floor(min / 60 / 24)} 天前`
  return d.toLocaleDateString()
}

// exprSummary 生成正则的 Zabbix 式单行摘要文本（悬浮 title 用）：
// "结果为真: ^up$, 结果为假: ^down$"。
function exprSummary(r) {
  return (r.expressions || []).map((s) => `${subTypeLabel(s.type)}: ${s.expression}`).join(', ')
}

// 批量管理（Zabbix 风格）：当前 tab 列表全选/单选 + 批量删除（内置项复选框禁用），
// 切换 tab 时清空选择避免跨表误删。
const {
  selected, selectedCount, allChecked, someChecked,
  toggleAll, toggleSelect, clearSelection, batchRemove,
} = useBatchDelete({
  items: computed(() => (tab.value === 'macros' ? filteredMacros.value : filteredRegexes.value)),
  keyOf: (it) => it.name,
  labelOf: (it) => (tab.value === 'macros' ? `全局宏 {\$${it.name}}` : `全局正则 @${it.name}`),
  isProtected: (it) => !!it.builtin,
  removeOne: (it) => (tab.value === 'macros' ? api.deleteGlobalMacro(it.name) : api.deleteGlobalRegex(it.name)),
  reload: load,
  confirmTitle: '批量删除',
  note: '引用它们的设备与模板将回退到未展开状态。',
})
watch(tab, clearSelection)

// macroRef / regexRef 生成引用形式显示文本（{$NAME} / @name）；点击条目即编辑（Zabbix 风格）
function macroRef(name) {
  return '{$' + name + '}'
}

function regexRef(name) {
  return '@' + name
}


function subTypeLabel(type) {
  return SUB_TYPE_LABELS[type] || type
}

// ---- 正则测试（Zabbix 风格：逐个子表达式求值 + Combined result） ----
const testOpen = ref(false)
const testInput = ref('')
const testRegex = ref(null)
const testRows = ref([])   // [{ label, result }] 每个子表达式的求值结果
const testCombined = ref(null) // true/false/null

const SUB_TYPE_LABELS = {
  included: '字符串已包含',
  any_included: '任何字符串已包含',
  not_included: '字符串未包含',
  true: '结果为真',
  false: '结果为假',
}

function openTest(regex) {
  testOpen.value = true
  testInput.value = ''
  testRegex.value = regex
  testRows.value = buildTestRows(regex)  // Zabbix 风格：打开即列出全部子表达式，结果待测
  testCombined.value = null
}

// buildTestRows 生成子表达式结果行（result=null 为待测状态）
function buildTestRows(regex) {
  return (regex?.expressions || []).map((sub) => ({
    label: SUB_TYPE_LABELS[sub.type] || sub.type,
    expression: sub.expression,
    result: null,
  }))
}

// evalSub 在浏览器端复刻后端 domain.RegexSubExpr.Eval 的语义
function evalSub(sub, value) {
  const cs = sub.case_sensitive
  const v = cs ? value : value.toLowerCase()
  const expr = cs ? sub.expression : sub.expression.toLowerCase()
  switch (sub.type) {
    case 'included': return v.includes(expr)
    case 'any_included': {
      const d = sub.delimiter || ','
      return expr.split(d).some((p) => p !== '' && v.includes(p))
    }
    case 'not_included': return !v.includes(expr)
    case 'false': return !safeRegex(sub.expression, value)
    default: return safeRegex(sub.expression, value)
  }
}

function safeRegex(pattern, value) {
  try {
    return new RegExp(pattern).test(value)
  } catch {
    return false
  }
}

function runTest() {
  if (!testRegex.value) return
  if (!testInput.value) {
    // 输入被清空：恢复待测状态，结果列表保持常显
    testRows.value = buildTestRows(testRegex.value)
    testCombined.value = null
    return
  }
  const subs = testRegex.value.expressions || []
  let combined = subs.length > 0
  const rows = subs.map((sub) => {
    const result = evalSub(sub, testInput.value)
    if (!result) combined = false
    return { label: SUB_TYPE_LABELS[sub.type] || sub.type, expression: sub.expression, result }
  })
  testRows.value = rows
  testCombined.value = combined
}

// 输入即求值（AutoInput 内容变化自动触发）
watch(testInput, runTest)

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>全局宏与正则</h1>
      <button class="primary" @click="openCreate">＋ {{ tab === 'macros' ? '新建宏' : '新建正则' }}</button>
    </div>
    <p class="hint" style="margin-top: -8px; margin-bottom: 12px">
      全局宏以 <span class="mono">{&#123;$NAME&#125;}</span> 引用（设备 host / community / v3 字段、模板过滤器均可用）；
      命名正则以 <span class="mono">@name</span> 在模板 LLD 过滤器中引用。
      覆盖优先级：全局宏 &lt; 模板宏 &lt; 设备宏；LLD 实例宏运行时最高。
      变更后自动重载采集计划。
    </p>
    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="tabs">
      <button :class="{ on: tab === 'macros' }" @click="tab = 'macros'">全局宏（{{ macros.length }}）</button>
      <button :class="{ on: tab === 'regexes' }" @click="tab = 'regexes'">正则表达式（{{ regexes.length }}）</button>
      <div class="search-box">
        <IconGlyph name="search" :size="14" />
        <input v-model="search" placeholder="搜索名称/值…" />
      </div>
    </div>

    <!-- 宏表 -->
    <div v-if="tab === 'macros'" class="panel gv-panel">
      <div v-if="selectedCount > 0" class="batch-bar">
        <span>已选 <b>{{ selectedCount }}</b> 项</span>
        <span class="spacer" />
        <button class="danger" @click="batchRemove">批量删除</button>
        <button @click="clearSelection">取消选择</button>
      </div>
      <table class="data gv-table">
        <thead>
          <tr>
            <th class="col-check" style="width: 36px">
              <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" title="全选/取消全选" @change="toggleAll" />
            </th>
            <th style="width: 20%">引用形式（点击编辑）</th>
            <th style="width: 34%">值</th>
            <th style="width: 30%">说明</th>
            <th>更新时间</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="m in filteredMacros" :key="m.name">
            <td class="col-check">
              <input type="checkbox" :disabled="m.builtin" :title="m.builtin ? '内置项不可删除' : ''" :checked="selected.has(m.name)" @change="toggleSelect(m)" />
            </td>
            <td class="gv-ellipsis">
              <!-- 虚拟内置宏（如 {$SYS_NAME}）无数据库行，展示说明但不可编辑 -->
              <a v-if="m.name === '{$SYS_NAME}'" class="name-link mono" title="内置宏：用于设备名称模板，设备可达后自动展开命名" style="cursor: help">{{ macroRef(m.name) }}</a>
              <a v-else class="name-link mono" title="点击编辑" @click="openEdit(m)">{{ macroRef(m.name) }}</a>
              <span v-if="m.builtin" class="badge dim" style="margin-left: 4px">内置</span>
            </td>
            <td class="mono gv-ellipsis" :title="m.value">{{ m.value }}</td>
            <td class="gv-ellipsis" :title="m.description">{{ m.description || '—' }}</td>
            <td class="mono gv-ellipsis" :title="fmtTime(m.updated_at)">{{ fmtRelTime(m.updated_at) }}</td>
          </tr>
          <tr v-if="filteredMacros.length === 0">
            <td colspan="5" class="hint">暂无全局宏。示例：SNMP_COMMUNITY = public，设备 community 填 <span class="mono">&#123;{$SNMP_COMMUNITY}&#125;</span>。</td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 正则表 -->
    <div v-if="tab === 'regexes'" class="panel gv-panel">
      <div v-if="selectedCount > 0" class="batch-bar">
        <span>已选 <b>{{ selectedCount }}</b> 项</span>
        <span class="spacer" />
        <button class="danger" @click="batchRemove">批量删除</button>
        <button @click="clearSelection">取消选择</button>
      </div>
      <table class="data gv-table">
        <thead>
          <tr>
            <th class="col-check" style="width: 36px">
              <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" title="全选/取消全选" @change="toggleAll" />
            </th>
            <th style="width: 15%">名称（点击编辑）</th>
            <th style="width: 37%">表达式</th>
            <th style="width: 24%">说明</th>
            <th style="width: 13%">更新时间</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in filteredRegexes" :key="r.name">
            <td class="col-check">
              <input type="checkbox" :disabled="r.builtin" :title="r.builtin ? '内置项不可删除' : ''" :checked="selected.has(r.name)" @change="toggleSelect(r)" />
            </td>
            <td class="gv-ellipsis">
              <a class="name-link mono" title="点击编辑" @click="openEdit(r)">@{{ r.name }}</a>
              <span v-if="r.builtin" class="badge dim" style="margin-left: 4px">内置</span>
            </td>
            <!-- Zabbix 式单行摘要：类型前缀 + 表达式逗号连接，超宽省略，悬浮 title 看全文 -->
            <td class="gv-ellipsis" :title="exprSummary(r)">
              <template v-for="(s, i) in r.expressions || []" :key="i">
                <span v-if="i > 0" class="expr-sep">, </span>
                <span class="expr-type">{{ subTypeLabel(s.type) }}</span><span class="mono">{{ s.expression }}</span>
              </template>
            </td>
            <td class="gv-ellipsis" :title="r.description">{{ r.description || '—' }}</td>
            <td class="mono gv-ellipsis" :title="fmtTime(r.updated_at)">{{ fmtRelTime(r.updated_at) }}</td>
            <td>
              <span class="row-actions">
                <button class="small-btn" @click="openTest(r)" title="测试匹配">测试</button>
              </span>
            </td>
          </tr>
          <tr v-if="filteredRegexes.length === 0">
            <td colspan="6" class="hint">暂无全局正则。示例：nullif = (?i)^(null|lo)[0-9]*$，模板过滤器 regex 填 @nullif。</td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 新建/编辑对话框 -->
    <Dialog :open="showForm" width="wide" persistent :title="`${editingName ? '编辑' : '新建'}${tab === 'macros' ? '全局宏' : '全局正则'}`" @close="showForm = false">
      <label class="field">
        <span>{{ tab === 'macros' ? '宏名（大写字母开头，可用大写/数字/下划线/点）' : '正则名（小写字母开头，可用小写字母/数字/下划线，不支持横杠）' }}</span>
        <input id="gv-name" v-model="form.name" :disabled="!!editingName" required class="mono" :placeholder="tab === 'macros' ? 'SNMP_COMMUNITY' : 'nullif'" />
      </label>
      <label v-if="tab === 'macros'" class="field">
        <span>值</span>
        <input id="gv-value" v-model="form.value" required class="mono" placeholder="public" />
      </label>
      <template v-if="tab === 'regexes'">
        <div class="field" id="gv-subs">
          <span>子表达式（组合结果 = 全部子表达式求值的 AND，对齐 Zabbix）</span>
          <div v-for="(s, i) in form.expressions" :key="i" class="sub-expr-row" :data-gv-sub="i">
            <DropdownSelect v-model="s.type" class="sub-type" title="表达式类型" :options="[
              { value: 'included', label: '字符串已包含' },
              { value: 'any_included', label: '任何字符串已包含' },
              { value: 'not_included', label: '字符串未包含' },
              { value: 'true', label: '结果为真（正则）' },
              { value: 'false', label: '结果为假（正则）' },
            ]" />
            <input v-model="s.expression" required class="mono sub-expr" :placeholder="s.type === 'included' || s.type === 'not_included' ? '子串，如 NULL0' : s.type === 'any_included' ? '子串列表，如 lo,NULL0,Vlanif' : '正则，如 ^up$'" />
            <input v-if="s.type === 'any_included'" v-model="s.delimiter" class="mono sub-delim" title="分隔符（逗号/点/斜杠）" placeholder="," />
            <label class="sub-case" title="是否区分大小写">
              <input type="checkbox" v-model="s.case_sensitive" />
              <span>区分大小写</span>
            </label>
            <button type="button" class="small-btn danger" @click="removeSub(i)" :disabled="form.expressions.length <= 1">删</button>
          </div>
          <button type="button" class="small-btn" style="margin-top: 6px" @click="addSub">＋ 添加子表达式</button>
        </div>
      </template>
      <label class="field"><span>说明（可选）</span><input v-model="form.description" /></label>
      <p v-if="formHint" class="hint">{{ formHint }}</p>
      <template #actions>
        <!-- 汇总条在吸底操作栏内（换行占整行），保存失败时滚动全程可见 -->
        <p v-if="formError" class="error-banner">{{ formError }}</p>
        <button v-if="editingName && tab === 'regexes'" @click="saveAs">另存为</button>
        <button @click="showForm = false">取消</button>
        <button class="primary" style="margin-left: 8px" @click="save">保存</button>
      </template>
    </Dialog>

    <!-- 正则测试对话框（Zabbix 风格：逐子表达式求值 + Combined result） -->
    <Dialog :open="testOpen" width="wide" :title="`测试正则 @${testRegex?.name || ''}`" @close="testOpen = false">
      <label class="field">
        <span>测试字符串（输入即时求值，内容过长自动增高）</span>
        <AutoInput v-model="testInput" placeholder="GigabitEthernet0/0/1" />
      </label>
      <div class="test-list">
        <div class="test-head">
          <span>表达式</span>
          <span>结果</span>
        </div>
        <div v-for="(row, i) in testRows" :key="i" class="test-row">
          <span class="test-expr-cell">
            <span class="badge dim">{{ row.label }}</span>
            <span class="mono">{{ row.expression }}</span>
          </span>
          <span v-if="row.result === null" class="badge dim">待输入</span>
          <span v-else class="badge" :class="row.result ? 'ok' : 'err'">{{ row.result ? 'TRUE' : 'FALSE' }}</span>
        </div>
        <div class="test-combined">
          <span>组合结果（Combined result）</span>
          <span v-if="testCombined === null" class="badge dim">待输入</span>
          <span v-else class="badge" :class="testCombined ? 'ok' : 'err'">{{ testCombined ? 'TRUE' : 'FALSE' }}</span>
        </div>
        <p class="hint" style="margin-top: 6px">
          <template v-if="testCombined === null">
            输入测试值后各子表达式与组合结果即时求值：LLD 过滤 exclude 规则命中将丢弃实例，include 规则相反。
          </template>
          <template v-else>
            LLD 过滤条件 "{{ testRegex?.name ? '@' + testRegex.name : '' }}" 对该值的组合结果为
            {{ testCombined ? '真' : '假' }}：exclude 规则中{{ testCombined ? '命中将丢弃实例' : '未命中则保留实例' }}，include 规则相反。
          </template>
        </p>
      </div>
      <template #actions>
        <button @click="testOpen = false">关闭</button>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
.tabs { display: flex; gap: 4px; align-items: center; margin-bottom: 12px; }
.tabs button { border-radius: 0; }
.tabs button:first-of-type { border-radius: 8px 0 0 8px; }
.tabs button:nth-of-type(2) { border-radius: 0 8px 8px 0; }
.tabs button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
/* 引用形式/名称：Zabbix 风格链接，点击条目即进编辑 */
.name-link { color: var(--accent); cursor: pointer; }
.name-link:hover { text-decoration: underline; }
/* 操作列：紧凑按钮不换行不出行 */
.row-actions { display: inline-flex; gap: 4px; white-space: nowrap; flex-wrap: wrap; }
.small-btn { height: 26px; padding: 0 8px; font-size: 12px; }
.small-btn.danger { color: var(--err); border-color: var(--border-strong); background: none; }
.small-btn.danger:hover { border-color: var(--err); background: var(--err-soft); }
/* 固定列宽布局（table-layout: fixed）：列宽按表头百分比分配，行间纵向对齐；
   长内容单行省略 + title 悬浮全文（Zabbix 列表风格），窄屏整表横向滚动不挤压操作列 */
.gv-table { width: 100%; table-layout: fixed; min-width: 720px; }
.gv-panel { overflow-x: auto; }
.gv-ellipsis { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
/* 表达式摘要：类型前缀小字灰色 + 表达式 mono，逗号分隔 */
.expr-type { font-size: 11px; color: var(--text-dim); margin-right: 3px; }
.expr-sep { color: var(--text-dim); }
/* 工具栏搜索框：放大镜图标 + 与按钮一致的圆角 */
.search-box { position: relative; margin-left: auto; }
.search-box svg { position: absolute; left: 10px; top: 50%; transform: translateY(-50%); color: var(--text-dim); pointer-events: none; }
.search-box input { width: 220px; padding-left: 30px; border-radius: calc(var(--radius) - 3px); }
/* 正则测试：宽弹窗内行距舒展，表达式可换行完整展示，结果列固定宽对齐 */
.test-list { border: 1px solid var(--border); border-radius: 8px; overflow: hidden; max-height: 46vh; overflow-y: auto; }
.test-head, .test-row {
  display: flex; justify-content: space-between; align-items: center; gap: 16px;
  padding: 9px 14px; border-bottom: 1px solid var(--border);
}
.test-head { background: var(--bg-muted); font-size: 11px; font-weight: 600; color: var(--text-dim); text-transform: uppercase; }
.test-row:last-of-type { border-bottom: none; }
.test-expr-cell { display: flex; align-items: center; gap: 10px; min-width: 0; flex: 1; }
.test-expr-cell .mono { white-space: normal; word-break: break-all; line-height: 1.55; }
.test-row > .badge, .test-combined > .badge { flex: 0 0 66px; display: inline-flex; justify-content: center; }
.test-combined {
  display: flex; justify-content: space-between; align-items: center;
  padding: 10px 14px; background: var(--bg-muted); font-weight: 600; font-size: 13px;
}
/* 子表达式编辑行 */
.sub-expr-row {
  display: flex; gap: 10px; align-items: center;
  margin-bottom: 10px; padding: 9px 12px;
  border: 1px solid var(--border); border-radius: 8px;
  background: var(--bg-muted); flex-wrap: wrap;
}
.sub-expr-row > * { flex-shrink: 0; }
.sub-expr-row .sub-expr { flex: 1 1 200px; min-width: 160px; flex-shrink: 1; }
.sub-type { flex: 0 1 150px; min-width: 120px; }
.sub-expr { flex: 1 1 160px; min-width: 120px; }
.sub-delim { flex: 0 1 56px; min-width: 40px; }
.sub-case { display: inline-flex; align-items: center; gap: 4px; font-size: 12px; white-space: nowrap; cursor: pointer; }
.sub-case input { width: auto; height: auto; margin: 0; accent-color: var(--accent); }
</style>
