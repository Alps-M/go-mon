<script setup>
// Settings：数据保留设置页（参考 Zabbix Administration→Housekeeping）。
// 四项策略对应后端 TimescaleDB retention/compression job，保存即在线生效（alter_job，无需重启）。
// 注意：调小保留天数会使后台 job 下轮删除超期数据且不可恢复——保存前弹确认。
import { onMounted, ref } from 'vue'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import { markInvalidFields } from '../composables/useFormErrors.js'
import DataPickDialog from '../components/DataPickDialog.vue'
import Hint from '../components/Hint.vue'

const form = ref({ raw_days: 90, five_min_days: 180, one_hour_days: 365, compression_days: 7 })
const error = ref('')
const saving = ref(false)
const loading = ref(true)

const FIELDS = [
  {
    key: 'raw_days', label: 'raw 原始数据保留', selector: '#st-raw-days',
    hint: '采集点逐条保留的天数，超期由后台任务删除。模板指标的「保存天数」可单独覆盖全局默认（可大于此值）。',
  },
  {
    key: 'five_min_days', label: '5 分钟聚合保留', selector: '#st-5m-days',
    hint: '5 分钟粒度趋势（min/avg/max）保留天数，用于 ≤35 天的图表视图。',
  },
  {
    key: 'one_hour_days', label: '1 小时聚合保留', selector: '#st-1h-days',
    hint: '1 小时粒度趋势保留天数，用于 35 天以上的长期视图。',
  },
  {
    key: 'compression_days', label: '数据压缩起始', selector: '#st-comp-days',
    hint: 'raw 数据超过该天数后由 TimescaleDB 自动压缩存储，大幅降低磁盘占用（不影响查询）。',
  },
]

async function load() {
  loading.value = true
  try {
    const r = await api.retention()
    form.value = {
      raw_days: r.raw_days,
      five_min_days: r.five_min_days,
      one_hour_days: r.one_hour_days,
      compression_days: r.compression_days,
    }
  } catch (e) {
    error.value = e.message
  }
  loading.value = false
}

async function save() {
  error.value = ''
  // 本地校验（与全站表单统一）：整数 1~3650 天，红框定位 + 吸底汇总条
  const errors = []
  for (const f of FIELDS) {
    const v = Number(form.value[f.key])
    if (!Number.isInteger(v) || v < 1 || v > 3650) {
      errors.push({ selector: f.selector, msg: `${f.label}：需为 1~3650 的整数（天）` })
    }
  }
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    error.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误`
    return
  }
  const ok = await confirm({
    title: '保存数据保留策略',
    message: '保存后立即生效。若调小了保留天数，后台任务将在下一轮删除超期数据，删除后不可恢复。确认保存？',
    confirmText: '保存',
    danger: true,
  })
  if (!ok) return
  saving.value = true
  try {
    form.value = await api.updateRetention({
      raw_days: Number(form.value.raw_days),
      five_min_days: Number(form.value.five_min_days),
      one_hour_days: Number(form.value.one_hour_days),
      compression_days: Number(form.value.compression_days),
    })
    toast.success('数据保留策略已保存并生效')
  } catch (e) {
    error.value = e.message
  }
  saving.value = false
}

onMounted(() => {
  load()
})

// ---- 数据导入导出（DataPickDialog 选择集弹窗） ----
// 导出：先拉系统条目清单构建勾选组（内置模板/宏/正则 disabled——程序自带，导出无意义），
// 勾选设备自动补齐挂载模板；确认后按名单调 /api/export（后端空名单 = 全选，勾选产出显式名单等价）。
// 导入：解析文件后以文件条目构建勾选组（与系统同名标「将覆盖」，可一键跳过同名），
// 确认后按勾选裁剪 payload 再调 /api/import。
const importing = ref(false)
const fileInput = ref(null)
const importResult = ref(null)
const pickOpen = ref(false)
const pickTitle = ref('')
const pickHint = ref('')
const pickConfirmText = ref('')
const pickShowSkipSame = ref(false)
const pickGroups = ref([])
let pendingImportPayload = null // 导入流程暂存的完整 payload（确认后按勾选裁剪）

// 各组 key 与后端 exportSelection / payload 字段一一对应
async function loadInventory() {
  const [devices, templates, macros, regexes, transforms] = await Promise.all([
    api.listDevices(),
    api.listTemplates(),
    api.listGlobalMacros(),
    api.listGlobalRegexes(),
    api.listGlobalTransforms(),
  ])
  return { devices, templates, macros, regexes, transforms }
}

// 设备挂载模板名（导出侧 ref：勾设备自动补齐挂载模板的勾选）
function mountedTplNames(d, inv) {
  const ids = d.template_ids || []
  return inv.templates.filter((t) => ids.includes(t.id)).map((t) => t.name)
}

async function openExportPick() {
  error.value = ''
  let inv
  try {
    inv = await loadInventory()
  } catch (e) {
    error.value = e.message
    return
  }
  pickGroups.value = [
    {
      key: 'devices',
      label: '设备清单（含 SNMP 凭据）',
      items: inv.devices.map((d) => ({
        name: d.name,
        sub: `${d.host}:${d.port}`,
        ref: { group: 'templates', names: mountedTplNames(d, inv) },
      })),
    },
    { key: 'templates', label: '监控模板', items: inv.templates.map((t) => ({ name: t.name, sub: t.builtin ? '内置' : '自定义', disabled: !!t.builtin })) },
    { key: 'macros', label: '全局宏', items: inv.macros.map((m) => ({ name: m.name, sub: m.builtin ? '内置' : m.value, disabled: !!m.builtin })) },
    { key: 'regexes', label: '命名正则', items: inv.regexes.map((r) => ({ name: r.name, sub: r.builtin ? '内置' : r.description, disabled: !!r.builtin })) },
    { key: 'transforms', label: '预处理模板', items: inv.transforms.map((t) => ({ name: t.name, sub: t.kind })) },
  ]
  pendingImportPayload = null
  pickTitle.value = '选择要导出的数据'
  pickHint.value = '默认全选；内置项由程序自带不在导出范围。勾选设备会自动补齐其挂载模板。'
  pickConfirmText.value = '导出'
  pickShowSkipSame.value = false
  pickOpen.value = true
}

async function onImportFile(ev) {
  const f = ev.target.files?.[0]
  ev.target.value = '' // 允许重复选择同一文件
  if (!f) return
  error.value = ''
  let payload
  try {
    payload = JSON.parse(await f.text())
  } catch {
    error.value = '所选文件不是合法的 JSON 导出文件'
    return
  }
  let inv
  try {
    inv = await loadInventory()
  } catch (e) {
    error.value = e.message
    return
  }
  // 与系统同名条目标记 same（弹窗展示「同名，将覆盖」徽标，支持一键跳过同名）
  const cur = {
    devices: new Set(inv.devices.map((d) => d.name)),
    templates: new Set(inv.templates.map((t) => t.name)),
    macros: new Set(inv.macros.filter((m) => !m.builtin).map((m) => m.name)),
    regexes: new Set(inv.regexes.filter((r) => !r.builtin).map((r) => r.name)),
    transforms: new Set(inv.transforms.map((t) => t.name)),
  }
  const fileTplNames = new Set((payload.templates || []).map((t) => t.name))
  pickGroups.value = [
    {
      key: 'devices',
      label: '设备清单（含 SNMP 凭据）',
      items: (payload.devices || []).map((d) => ({
        name: d.name,
        sub: `${d.host}:${d.port}`,
        same: cur.devices.has(d.name),
        ref: { group: 'templates', names: (d.template_names || []).filter((n) => fileTplNames.has(n)) },
      })),
    },
    { key: 'templates', label: '监控模板', items: (payload.templates || []).map((t) => ({ name: t.name, same: cur.templates.has(t.name) })) },
    { key: 'macros', label: '全局宏', items: (payload.macros || []).map((m) => ({ name: m.name, sub: m.value, same: cur.macros.has(m.name) })) },
    { key: 'regexes', label: '命名正则', items: (payload.regexes || []).map((r) => ({ name: r.name, sub: r.description, same: cur.regexes.has(r.name) })) },
    { key: 'transforms', label: '预处理模板', items: (payload.transforms || []).map((t) => ({ name: t.name, sub: t.kind, same: cur.transforms.has(t.name) })) },
  ]
  pendingImportPayload = payload
  pickTitle.value = '选择要导入的数据'
  pickHint.value = '同名条目将覆盖现有数据（设备的主机/端口/凭据/宏/模板挂载均以文件为准）；可勾选「跳过同名条目」只导入新增。'
  pickConfirmText.value = '导入'
  pickShowSkipSame.value = true
  pickOpen.value = true
}

// 弹窗确认：sel = { [groupKey]: [已勾选名称] }（与后端字段同名）
async function onPickConfirm(sel) {
  pickOpen.value = false
  if (pendingImportPayload) {
    // 导入：按勾选裁剪 payload 各类条目后提交
    const p = pendingImportPayload
    const pruned = {
      ...p,
      devices: (p.devices || []).filter((d) => sel.devices?.includes(d.name)),
      templates: (p.templates || []).filter((t) => sel.templates?.includes(t.name)),
      macros: (p.macros || []).filter((m) => sel.macros?.includes(m.name)),
      regexes: (p.regexes || []).filter((r) => sel.regexes?.includes(r.name)),
      transforms: (p.transforms || []).filter((t) => sel.transforms?.includes(t.name)),
    }
    pendingImportPayload = null
    importing.value = true
    try {
      importResult.value = await api.importData(pruned)
      toast.success('数据导入完成')
    } catch (e) {
      error.value = e.message
    }
    importing.value = false
    return
  }
  // 导出：选择集即请求体（空数组语义 = 全选，与勾选结果等价）
  try {
    await api.exportData(sel)
  } catch (e) {
    error.value = e.message
  }
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>数据保留<Hint>管理监控数据的存储生命周期（参考 Zabbix Housekeeping）。各层级到期后由后台任务自动清理；调整立即在线生效，无需重启服务。调小保留天数会触发超期数据删除且不可恢复。</Hint></h1>
      <button class="primary" :disabled="saving || loading" @click="save">保存</button>
    </div>
    <p v-if="error" class="error-banner">{{ error }}</p>

    <div class="panel" style="max-width: 640px">
      <label v-for="f in FIELDS" :key="f.key" class="field" style="margin-bottom: 16px">
        <span>{{ f.label }}（天）<Hint>{{ f.hint }}</Hint></span>
        <input :id="f.selector.slice(1)" v-model="form[f.key]" type="number" min="1" max="3650" style="max-width: 160px" />
      </label>
    </div>

        <!-- 数据导入导出：设备清单（含凭据）、模板、全局宏、命名正则 -->
    <div class="page-head" style="margin-top: 28px">
      <h1 style="font-size: 20px">数据导入导出<Hint>导出内容：设备清单（含 SNMP 凭据明文，请妥善保管导出文件）、模板、全局宏、命名正则。导入按名称合并：同名覆盖、不存在创建；设备挂载的模板按名称还原；agent 归属与卡片模板布局不在导入范围内。</Hint></h1>
    </div>
    <div class="panel" style="max-width: 640px">
      <div style="display: flex; gap: 10px; align-items: center; flex-wrap: wrap">
        <button class="primary" @click="openExportPick">导出 JSON…</button>
        <button class="btn" :disabled="importing" @click="fileInput?.click()">{{ importing ? '导入中…' : '选择文件并导入…' }}</button>
        <input ref="fileInput" type="file" accept=".json,application/json" style="display: none" @change="onImportFile" />
      </div>
      <div v-if="importResult" class="panel" style="max-width: none; margin-top: 12px">
        <p class="hint" style="margin: 0 0 6px">
          导入完成：模板 新建 {{ importResult.templates_created }} / 更新 {{ importResult.templates_updated }}；
          设备 新建 {{ importResult.devices_created }} / 更新 {{ importResult.devices_updated }}；
          宏 {{ importResult.macros_upserted }}；正则 {{ importResult.regexes_upserted }}。
        </p>
        <p v-for="(e, i) in importResult.errors || []" :key="i" class="hint" style="margin: 0; color: var(--danger)">{{ e }}</p>
      </div>
    </div>

    <!-- 导入导出条目选择弹窗（导出侧选系统数据 / 导入侧选文件条目） -->
    <DataPickDialog
      :open="pickOpen"
      :title="pickTitle"
      :hint="pickHint"
      :groups="pickGroups"
      :confirm-text="pickConfirmText"
      :show-skip-same="pickShowSkipSame"
      @confirm="onPickConfirm"
      @cancel="pickOpen = false"
    />
  </div>
</template>
