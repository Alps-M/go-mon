<script setup>
// GlobalTransforms：全局预处理模板管理页（配置导航下的独立一级页面）。
// 发现列按名引用预处理模板，采集到原始值后按序变换再进实例宏。
// 内置模板（mac 等）不存库、免定义，只读展示；本页维护用户自定义项。
// 引用解析优先级：内置 → 模板级定义 → 全局定义（同名时前者覆盖后者）。
import { onMounted, ref } from 'vue'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import DropdownSelect from '../components/DropdownSelect.vue'
import Hint from '../components/Hint.vue'

const items = ref([])
const loading = ref(false)
const error = ref('')
const form = ref(null) // null = 列表态；对象 = 新建/编辑表单

// KINDS 预处理种类注册表：与后端 domain.ValidateTransformDef / collector.applyTransform
// 的 switch 对应；新增种类时三处同步扩展（后端 kind 分支 + 此表 + MetricGroupEditor 说明）。
// params 定义驱动表单动态渲染：key=参数名，placeholder=输入提示。
const KINDS = [
  { value: 'mac', label: 'MAC 格式化', desc: 'OctetString 二进制字节 → XX:XX:XX:XX:XX:XX；已是文本的值自动跳过', params: [] },
  { value: 'mac_text', label: 'MAC 文本归一化', desc: '十六进制文本 → 小写冒号格式（72a6f1958b34 / 72-A6-F1-95-8B-34 / 72a6.f195.8b34 均可）；非 12 位十六进制文本原样保留', params: [] },
  { value: 'trim', label: '修剪空白', desc: '去除首尾空白字符；可指定自定义字符集', params: [{ key: 'chars', placeholder: '字符集，留空 = 空白字符' }] },
  { value: 'replace', label: '正则替换', desc: '按正则查找并全部替换（RE2 语法）；replacement 留空 = 删除命中部分', params: [{ key: 'pattern', placeholder: '正则，如 \\s+\\(offline\\)$' }, { key: 'replacement', placeholder: '替换为，留空 = 删除' }] },
  { value: 'extract', label: '正则提取', desc: '提取第一个捕获组；无捕获组取整体匹配；不匹配保留原值', params: [{ key: 'pattern', placeholder: '正则，如 VLAN (\\d+)' }] },
  { value: 'lower', label: '转小写', desc: '整串转换为小写', params: [] },
  { value: 'upper', label: '转大写', desc: '整串转换为大写', params: [] },
]

const kindLabel = (k) => (KINDS.find((x) => x.value === k) || { label: k }).label
const kindDef = (k) => KINDS.find((x) => x.value === k) || { params: [] }

// paramSummary 参数摘要（列表行展示）：pattern=… replacement=…
function paramSummary(params) {
  return Object.entries(params).filter(([, v]) => v !== '').map(([k, v]) => `${k}=${v}`).join(' ')
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const list = await api.listGlobalTransforms()
    items.value = Array.isArray(list) ? list : []
  } catch (e) {
    error.value = e.message
  }
  loading.value = false
}

function startCreate() {
  form.value = { name: '', kind: 'mac', description: '', params: {} }
}

function startEdit(t) {
  form.value = { name: t.name, kind: t.kind, description: t.description, params: { ...(t.params || {}) }, orig: t.name }
}

// kindAvailableParams 当前类型需要的参数键列表（表单动态渲染）
function kindAvailableParams() {
  return form.value ? kindDef(form.value.kind).params : []
}

// onKindChange 切换类型时清空不属于新类型的参数值，避免残留脏参数入库
function onKindChange() {
  const valid = new Set(kindAvailableParams().map((p) => p.key))
  for (const k of Object.keys(form.value.params || {})) {
    if (!valid.has(k)) delete form.value.params[k]
  }
}

function cancelForm() {
  form.value = null
}

async function saveForm() {
  if (!form.value) return
  error.value = ''
  try {
    await api.upsertGlobalTransform(form.value.name, form.value.kind, form.value.description, form.value.params)
    form.value = null
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function remove(t) {
  if (!await confirm({ title: '删除预处理模板', message: `删除预处理模板「${t.name}」？仍被模板发现列引用时，对应设备的采集计划将编译失败（不影响其他设备）。`, confirmText: '删除', danger: true })) return
  error.value = ''
  try {
    await api.deleteGlobalTransform(t.name)
  } catch (e) {
    // 已被并发删除（404）视为成功，静默刷新；其余错误展示
    if (!/not found/i.test(e.message || '')) {
      error.value = e.message
      return
    }
  }
  await load()
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>预处理模板<Hint>发现列采集到原始值后按引用的预处理模板变换（如 MAC 地址二进制转冒号格式），再写入实例宏与标签。在「配置 → 监控模板」的采集组发现列中按名引用。内置模板开箱即用；自定义模板全局可用。</Hint></h1>
      <div class="actions">
        <button class="primary" @click="startCreate">＋ 添加预处理模板</button>
      </div>
      <!-- 错误汇总条：随 page-head 吸顶 -->
      <p v-if="error" class="error-banner">{{ error }}</p>
    </div>

    <!-- 添加 / 编辑表单 -->
    <div v-if="form" class="panel">
      <div class="group-head"><h3>{{ form.orig ? '编辑预处理模板' : '添加预处理模板' }}</h3></div>
      <div class="row-set">
        <label class="field" style="max-width: 220px">
          <span>引用名（小写字母开头）</span>
          <input v-model="form.name" class="mono" :disabled="!!form.orig" placeholder="strip_unit" />
        </label>
        <label class="field" style="max-width: 200px">
          <span>类型<Hint>{{ kindDef(form.kind).desc }}</Hint></span>
          <!-- 与全站下拉同一组件：圆角弹层列表（原生 select 弹层样式不可控） -->
          <DropdownSelect v-model="form.kind" :options="KINDS" @change="onKindChange" />
        </label>
        <label class="field" v-for="p in kindAvailableParams()" :key="p.key" style="max-width: 240px">
          <span class="mono">{{ p.key }}</span>
          <input v-model="form.params[p.key]" class="mono" :placeholder="p.placeholder" spellcheck="false" />
        </label>
        <label class="field" style="flex: 1; min-width: 240px">
          <span>描述（可选）</span>
          <input v-model="form.description" placeholder="用途说明" />
        </label>
      </div>
      <div class="form-actions">
        <button class="primary" @click="saveForm">保存</button>
        <button @click="cancelForm">取消</button>
      </div>
    </div>

    <!-- 内置模板（只读展示，不存库） -->
    <div class="panel">
      <div class="group-head"><h3>内置模板</h3></div>
      <div class="xf-list">
        <div class="xf-row builtin">
          <b class="xf-name">MAC 格式化</b>
          <span class="badge dim">内置</span>
          <span class="xf-desc">引用名 mac · OctetString 二进制字节（MAC 地址、物理地址列）→ XX:XX:XX:XX:XX:XX；已是文本的值自动跳过</span>
        </div>
        <div class="xf-row builtin">
          <b class="xf-name">MAC 文本归一化</b>
          <span class="badge dim">内置</span>
          <span class="xf-desc">引用名 mac_text · 十六进制文本 → 小写冒号格式（72a6f1958b34 / 72-A6-F1-95-8B-34 / 72a6.f195.8b34 均可）；非 12 位十六进制文本原样保留</span>
        </div>
      </div>
    </div>

    <!-- 自定义模板列表 -->
    <div class="panel">
      <div class="group-head"><h3>自定义模板（{{ items.length }}）</h3></div>
      <p v-if="loading" class="hint">加载中…</p>
      <p v-else-if="items.length === 0" class="hint">暂无自定义预处理模板。内置 mac 已覆盖常见场景，需要其他变换时点击右上角「添加预处理模板」。</p>
      <div v-else class="xf-list">
        <div v-for="t in items" :key="t.name" class="xf-row">
          <b class="xf-name mono">{{ t.name }}</b>
          <span class="badge">{{ kindLabel(t.kind) }}</span>
          <span class="xf-desc">
            {{ t.description || kindDef(t.kind).desc }}
            <template v-if="t.params && Object.keys(t.params).length">
              <code class="mono xf-params">{{ paramSummary(t.params) }}</code>
            </template>
          </span>
          <span class="row-actions">
            <button @click="startEdit(t)">编辑</button>
            <button class="danger" @click="remove(t)">删</button>
          </span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 跟随全局设计系统：hairline ring 面板 / 同心圆角 / 双主题变量 */
.group-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 12px; }
.group-head h3 { margin: 0; }
.row-set { display: flex; gap: 14px; flex-wrap: wrap; align-items: flex-end; }
.form-actions { display: flex; gap: 8px; margin-top: 10px; }
.xf-list { display: flex; flex-direction: column; gap: 8px; margin-bottom: 12px; }
.xf-row {
  display: grid;
  grid-template-columns: 160px 130px 1fr auto;
  gap: 10px;
  align-items: center;
  padding: 10px 14px;
  background: var(--bg-input);
  border: 1px solid var(--border);
  border-radius: var(--radius-in);
}
.xf-row.builtin { background: var(--bg-muted); border-color: transparent; }
.xf-row .xf-name { color: var(--text); font-size: 13px; }
.xf-row .xf-desc { color: var(--text-dim); font-size: 12px; line-height: 1.5; }
.xf-params { display: inline-block; margin-left: 8px; padding: 1px 8px; background: var(--bg-muted); border-radius: 6px; font-size: 11px; color: var(--text); }
.field span { display: block; font-size: 12px; color: var(--text-dim); margin-bottom: 4px; }
.row-actions { display: flex; gap: 6px; }
@media (max-width: 760px) {
  .xf-row { grid-template-columns: 1fr 1fr; }
}
</style>
