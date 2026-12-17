<script setup>
// 模板列表页：查看/编辑跳转到结构化编辑页（Zabbix 风格）。内置模板 = 部署时
// 预置，同样可编辑/删除（编辑即定制，启动同步不再覆盖；删除登记墓碑防复活）。
// 支持批量管理：复选 + 批量删除。
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { load as yamlLoad } from 'js-yaml'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import Dialog from '../components/Dialog.vue'
import { useBatchDelete } from '../composables/useBatchDelete.js'

const router = useRouter()
const templates = ref([])
const error = ref('')

// displayName 从模板 YAML 提取 name 字段。
function displayName(tpl) {
  const m = tpl.yaml.match(/^name:\s*(.+)$/m)
  return m ? m[1].trim() : '—'
}

// autoMatch 从模板 YAML 提取 sysobjectid_match 前缀（列表「自动挂载」徽标与悬停提示；
// 创建设备未手动选模板时按设备 sysObjectID 命中前缀自动挂载，Zabbix LLD 式）。
function autoMatch(tpl) {
  try {
    const m = yamlLoad(tpl.yaml || '')?.sysobjectid_match
    return Array.isArray(m) ? m : []
  } catch {
    return []
  }
}

// macroMap：全局宏 name→value（「自动挂载」徽标悬停提示把 {$宏} 引用展开为真实
// OID 展示；实际匹配在后端按全局宏+模板宏合并展开，此处仅展示层）。
const macroMap = ref({})
// expandSysMatch 展开前缀中的 {$宏} 引用（未定义宏保持原样）。
function expandSysMatch(list) {
  return list.map((p) => p.replace(/\{\$([A-Za-z_][A-Za-z0-9_]*)\}/g, (_, n) => macroMap.value[n] ?? `{$${n}}`))
}

async function load() {
  try {
    templates.value = await api.listTemplates()
  } catch (e) {
    error.value = e.message
  }
  api.listGlobalMacros().then((ms) => {
    macroMap.value = Object.fromEntries(ms.map((m) => [m.name, m.value]))
  }).catch(() => { /* 宏拉取失败徽标悬停显示原始引用 */ })
}

async function remove(tpl) {
  if (!await confirm({ title: '删除模板', message: `删除模板 ${tpl.name}？`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteTemplate(tpl.id)
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// 批量管理（Zabbix 风格）：全选/单选 + 批量删除，所有模板（含内置）均可选删
const {
  selected, selectedCount, allChecked, someChecked,
  toggleAll, toggleSelect, clearSelection, batchRemove,
} = useBatchDelete({
  items: templates,
  keyOf: (t) => t.id,
  labelOf: (t) => `模板「${t.name}」`,
  isProtected: () => false,
  removeOne: (t) => api.deleteTemplate(t.id),
  reload: load,
  confirmTitle: '批量删除模板',
  note: '删除后挂载该模板的设备将失去采集定义。',
})

// triggerCount 统计模板 YAML triggers 段的触发器数量（列表页展示）。
function triggerCount(tpl) {
  if (!tpl.yaml || !/^\s*triggers:/m.test(tpl.yaml)) return 0
  const m = tpl.yaml.match(/^triggers:\s*$/m)
  if (!m) return 0
  const idx = tpl.yaml.indexOf(m[0])
  const after = tpl.yaml.slice(idx + m[0].length)
  // 触发器行以 "  - " 引导，直到下一个顶格键
  let count = 0
  for (const line of after.split('\n')) {
    if (/^\S/.test(line)) break
    if (/^\s{2}-\s/.test(line)) count++
  }
  return count
}

function fmtTime(t) {
  return t ? new Date(t).toLocaleString() : '-'
}

// ---- 模板复制（后端 POST /api/templates/{id}/copy：复制 YAML 内容，去除 builtin 标记）----
// 内置模板也可复制（克隆副本可自由编辑，如复制内置 host-monitor 定制触发器）。
const copyDlg = ref(null) // 正在复制的模板行
const copyName = ref('')
const copying = ref(false)

function openCopy(tpl) {
  copyDlg.value = tpl
  copyName.value = tpl.name + '-副本'
}

async function doCopy() {
  const name = (copyName.value || '').trim()
  if (!name) return
  copying.value = true
  try {
    await api.copyTemplate(copyDlg.value.id, name)
    toast.success(`模板已复制为「${name}」`)
    copyDlg.value = null
    await load()
  } catch (e) {
    error.value = e.message
  }
  copying.value = false
}

// ---- 模板分享包（F-15）：导出（选中/全部，JSON 或 YAML 容器）与导入（同名默认跳过，可选覆盖）----
async function doExport(format = 'json') {
  error.value = ''
  try {
    // 选中则导出选中项，否则全量导出（builtin 模板包内仅含 name+yaml，不携带部署本地元数据）
    await api.exportTemplates(selectedCount > 0 ? [...selected] : undefined, format)
    toast.success(selectedCount > 0 ? `已导出 ${selectedCount} 个模板（${format.toUpperCase()}）` : `已导出全部模板（${format.toUpperCase()}）`)
  } catch (e) {
    error.value = e.message
  }
}

const importDlg = ref(false)
const importOverwrite = ref(false)
const importing = ref(false)
const importFile = ref(null) // File 对象
const importFileEl = ref(null) // 隐藏 file input
const importMsg = ref('')

function openImport() {
  importDlg.value = true
  importOverwrite.value = false
  importFile.value = null
  importMsg.value = ''
}

function pickImportFile(ev) {
  importFile.value = ev.target.files?.[0] || null
  importMsg.value = ''
}

async function doImport() {
  if (!importFile.value) return
  importing.value = true
  importMsg.value = ''
  try {
    let payload
    try {
      const text = await importFile.value.text()
      try {
        payload = JSON.parse(text)
      } catch {
        // 非合法 JSON：按 YAML 容器解析（导出端支持 YAML 分享包）
        payload = yamlLoad(text)
      }
      if (!payload || typeof payload !== 'object') throw new Error('empty')
    } catch {
      throw new Error('文件不是合法的 JSON/YAML 模板分享包')
    }
    const res = await api.importTemplates(payload, importOverwrite.value)
    const parts = [`新建 ${res.created ?? 0}`, `覆盖 ${res.updated ?? 0}`, `跳过 ${res.skipped ?? 0}`]
    importMsg.value = parts.join(' · ')
    if (res.errors?.length) {
      importMsg.value += `；${res.errors.length} 条失败：${res.errors[0]}`
    } else {
      toast.success(importMsg.value)
      importDlg.value = false
    }
    await load()
  } catch (e) {
    importMsg.value = e.message
  }
  importing.value = false
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>模板</h1>
      <span style="display: flex; gap: 8px">
        <button v-perm="'templates:read'" title="导出选中模板（未选中则导出全部），生成可分享的 JSON 包" @click="doExport('json')">导出 JSON</button>
        <button v-perm="'templates:read'" title="同导出，容器为 YAML 格式（新版支持；旧版 hub 仅识别 JSON 包）" @click="doExport('yaml')">导出 YAML</button>
        <button v-perm="'templates:manage'" @click="openImport">导入</button>
        <button class="primary" v-perm="'templates:manage'" @click="router.push('/templates/new')">新建模板</button>
      </span>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="panel">
      <div v-if="selectedCount > 0" class="batch-bar">
        <span>已选 <b>{{ selectedCount }}</b> 项</span>
        <span class="spacer" />
        <button class="danger" v-perm="'templates:manage'" @click="batchRemove">批量删除</button>
        <button @click="clearSelection">取消选择</button>
      </div>
      <table class="data">
        <thead>
          <tr>
            <th class="col-check">
              <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" title="全选/取消全选" @change="toggleAll" />
            </th>
            <th>名称</th>
            <th>显示名</th>
            <th>类型</th>
            <th>触发器</th>
            <th>更新时间</th>
            <th style="width: 220px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="t in templates" :key="t.id">
            <td class="col-check">
              <input type="checkbox" :checked="selected.has(t.id)" @change="toggleSelect(t)" />
            </td>
            <td class="mono">{{ t.name }}</td>
            <td>{{ displayName(t) }}</td>
            <td>
              <span class="badge" :class="t.builtin ? 'dim' : 'ok'">{{ t.builtin ? '内置' : '自定义' }}</span>
              <span v-if="t.user_modified" class="badge warn" title="内置模板已被定制：启动同步不再用发布物覆盖此模板">已定制</span>
              <span v-if="t.kind === 'host'" class="badge warn" title="主机自监控模板：仅供 host 设备挂载，含内置主机指标与触发器">主机</span>
              <span v-if="autoMatch(t).length" class="badge ok" :title="`sysObjectID 自动挂载：${expandSysMatch(autoMatch(t)).join('、')}（创建设备未手动选模板时按前缀自动挂载本模板）`">自动挂载</span>
            </td>
            <td>
              <span class="badge" :class="triggerCount(t) ? 'warn' : 'dim'">{{ triggerCount(t) || '—' }}</span>
            </td>
            <td class="mono">{{ fmtTime(t.updated_at) }}</td>
            <td>
              <button v-perm="'templates:manage'" @click="router.push(`/templates/${t.id}/edit`)">编辑</button>
              <button v-perm="'templates:manage'" style="margin-left: 6px" @click="router.push(`/templates/${t.id}/triggers`)">触发器</button>
              <button v-perm="'templates:manage'" style="margin-left: 6px" title="复制为新模板（副本可自由编辑）" @click="openCopy(t)">复制</button>
              <button v-perm="'templates:manage'" class="danger" style="margin-left: 6px" title="内置模板删除后重启不会复活（墓碑登记），可从 settings 清除名单恢复官方版本" @click="remove(t)">删除</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 复制模板：输入新模板名称 -->
    <Dialog :open="!!copyDlg" title="复制模板" @close="copyDlg = null">
      <p class="hint" style="margin-top: 0">
        以「{{ copyDlg?.name }}」的 YAML 内容创建新模板（YAML 内 template 字段由后端改写为新名），副本可自由编辑。
      </p>
      <label class="field"><span>新模板名称</span>
        <input v-model="copyName" placeholder="如：host-monitor-副本" @keyup.enter="doCopy" />
      </label>
      <div class="dialog-actions" style="display: flex; gap: 8px; justify-content: flex-end; margin-top: 12px">
        <button @click="copyDlg = null">取消</button>
        <button class="primary" :disabled="copying || !(copyName || '').trim()" @click="doCopy">
          {{ copying ? '复制中…' : '复制' }}
        </button>
      </div>
    </Dialog>

    <!-- 导入模板分享包：同名默认跳过，勾选后覆盖 -->
    <Dialog :open="importDlg" title="导入模板包" @close="importDlg = false">
      <p class="hint" style="margin-top: 0">
        选择「导出」生成的 JSON/YAML 分享包。同名模板默认<b>跳过</b>（不会覆盖本环境已有定制）；勾选覆盖后同名模板将被包内内容替换。
      </p>
      <label class="field"><span>分享包文件</span>
        <input ref="importFileEl" type="file" accept="application/json,.json,application/x-yaml,.yaml,.yml" @change="pickImportFile" />
      </label>
      <label class="check-item" style="margin-bottom: 13px">
        <input v-model="importOverwrite" type="checkbox" />
        <span>覆盖同名模板（overwrite）</span>
      </label>
      <p v-if="importMsg" :class="importMsg.includes('失败') ? 'error-text' : 'hint'">{{ importMsg }}</p>
      <div class="dialog-actions" style="display: flex; gap: 8px; justify-content: flex-end; margin-top: 12px">
        <button @click="importDlg = false">取消</button>
        <button class="primary" :disabled="importing || !importFile" @click="doImport">
          {{ importing ? '导入中…' : '导入' }}
        </button>
      </div>
    </Dialog>
  </div>
</template>
