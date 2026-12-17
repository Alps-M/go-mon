<script setup>
// 卡片模板管理页：独立于采集模板的展示定义，可挂载到多台设备复用。
// 关联监控模板后，数据源下拉自动展示所选模板的采集组与指标。
import { computed, onMounted, ref, watch } from 'vue'
import { load as yamlLoad } from 'js-yaml'
import { api } from '../api/index.js'
import CardsEditor from '../components/CardsEditor.vue'
import Hint from '../components/Hint.vue'
import { confirm } from '../components/confirm.js'
import { useBatchDelete } from '../composables/useBatchDelete.js'
import { markInvalidFields, validateCardDefs } from '../composables/useFormErrors.js'

const templates = ref([])
const error = ref('')
const formError = ref('')
const showEditor = ref(false)
const editing = ref(null) // null = 新建
const draft = ref(null)

const monitorTemplates = ref([])

// metricGroups：合并所选监控模板的采集组，供数据源下拉使用。
const draftMetricGroups = computed(() => {
  if (!draft.value?.template_ids?.length) return null
  const groups = []
  const seen = new Set()
  for (const tid of draft.value.template_ids) {
    const tpl = monitorTemplates.value.find((t) => t.id === tid)
    if (!tpl?.yaml) continue
    try {
      const parsed = yamlLoad(tpl.yaml)
      for (const g of parsed?.metric_groups || []) {
        if (!seen.has(g.name)) {
          seen.add(g.name)
          groups.push(g)
        }
      }
    } catch { /* 跳过无法解析的模板 */ }
  }
  return groups.length > 0 ? groups : null
})

async function load() {
  try {
    const [cts, mts] = await Promise.all([api.listCardTemplates(), api.listTemplates()])
    templates.value = cts
    monitorTemplates.value = mts
  } catch (e) {
    error.value = e.message
  }
}

function openCreate() {
  formError.value = ''
  editing.value = null
  draft.value = { name: '', template_ids: [], cards: [] }
  showEditor.value = true
}

function openEdit(tpl) {
  formError.value = ''
  editing.value = tpl
  draft.value = { name: tpl.name, template_ids: [...(tpl.template_ids || [])], cards: JSON.parse(JSON.stringify(tpl.cards || [])) }
  showEditor.value = true
}

async function save() {
  formError.value = ''
  // 本地校验（Zabbix / Element-AntD 表单标准做法）：出错字段红框 + 滚动定位第一个错误；
  // 汇总文案显示在弹窗固定头部（fs-header）下方，滚动全程可见；后端校验兜底。
  const errors = []
  if (!draft.value.name.trim()) errors.push({ selector: '#f-card-tpl-name', msg: '请填写卡片模板名称' })
  errors.push(...validateCardDefs(draft.value.cards))
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    formError.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`
    return
  }
  try {
    if (editing.value) {
      await api.updateCardTemplate(editing.value.id, draft.value.name, draft.value.template_ids, draft.value.cards)
    } else {
      await api.createCardTemplate(draft.value.name, draft.value.template_ids, draft.value.cards)
    }
    showEditor.value = false
    await load()
  } catch (e) {
    formError.value = e.message
  }
}

async function remove(tpl) {
  if (!await confirm({ title: '删除卡片模板', message: `删除卡片模板 ${tpl.name}？`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteCardTemplate(tpl.id)
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// 批量管理（Zabbix 风格）：全选/单选 + 批量删除
const {
  selected, selectedCount, allChecked, someChecked,
  toggleAll, toggleSelect, clearSelection, batchRemove,
} = useBatchDelete({
  items: templates,
  keyOf: (t) => t.id,
  labelOf: (t) => `卡片模板「${t.name}」`,
  isProtected: () => false,
  removeOne: (t) => api.deleteCardTemplate(t.id),
  reload: load,
  confirmTitle: '批量删除卡片模板',
})

function fmtTime(t) {
  return t ? new Date(t).toLocaleString() : '-'
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>卡片模板<Hint>卡片模板定义设备卡片与详情页图表的展示内容，独立于采集模板。在设备编辑中挂载后，优先于采集模板内嵌的展示卡片。</Hint></h1>
      <button class="primary" @click="openCreate">新建卡片模板</button>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="panel">
      <div v-if="selectedCount > 0" class="batch-bar">
        <span>已选 <b>{{ selectedCount }}</b> 项</span>
        <span class="spacer" />
        <button class="danger" @click="batchRemove">批量删除</button>
        <button @click="clearSelection">取消选择</button>
      </div>
      <table class="data">
        <thead>
          <tr>
            <th class="col-check">
              <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" title="全选/取消全选" @change="toggleAll" />
            </th>
            <th>名称</th>
            <th>关联监控模板</th>
            <th>卡片数</th>
            <th>更新时间</th>
            <th style="width: 150px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="t in templates" :key="t.id">
            <td class="col-check">
              <input type="checkbox" :checked="selected.has(t.id)" @change="toggleSelect(t)" />
            </td>
            <td class="mono">{{ t.name }}</td>
            <td>{{ (t.template_ids || []).length || '—' }}</td>
            <td>{{ (t.cards || []).length }}</td>
            <td class="mono">{{ fmtTime(t.updated_at) }}</td>
            <td>
              <button @click="openEdit(t)">编辑</button>
              <button class="danger" style="margin-left: 6px" @click="remove(t)">删除</button>
            </td>
          </tr>
          <tr v-if="templates.length === 0">
            <td colspan="6" class="hint">还没有卡片模板。</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="showEditor" class="dialog-mask" @click.self="showEditor = false">
      <div class="dialog fullscreen">
        <div class="fs-header">
          <h2>{{ editing ? `编辑卡片模板：${editing.name}` : '新建卡片模板' }}</h2>
          <div class="fs-actions">
            <button @click="showEditor = false">取消</button>
            <button class="primary" @click="save">保存</button>
          </div>
          <!-- 错误汇总条：位于弹窗固定头部，滚动全程可见 -->
          <p v-if="formError" class="error-banner">{{ formError }}</p>
        </div>
        <div class="fs-body">
          <label class="field" style="max-width: 320px"><span>名称</span><input id="f-card-tpl-name" v-model="draft.name" required /></label>
          <div class="field">
            <span>关联监控模板（设备挂载本卡片模板后自动启用，可与设备单独配置叠加，可多选）</span>
            <div class="check-list">
              <label v-for="t in monitorTemplates" :key="t.id" class="check-item">
                <input type="checkbox" :value="t.id" v-model="draft.template_ids" />
                <span>{{ t.name }}{{ t.builtin ? '（内置）' : '' }}</span>
              </label>
            </div>
          </div>
          <CardsEditor :cards="draft.cards" :metric-groups="draftMetricGroups" />
        </div>
      </div>
    </div>
  </div>
</template>
