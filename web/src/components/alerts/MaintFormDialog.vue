<script setup>
// 静默窗口新建对话框（Zabbix maintenance：窗口期内通知被抑制、事件照常记录）：
// 从 Alerts.vue 拆出的表单组件，承载原「新建静默窗口」全部逻辑。
// 契约：
// - props.open 打开对话框（打开时重置为空草稿，原 openCreateMaint 行为）
// - props.devices / props.rules 供「静默对象」候选（设备级 → 设备列表；触发器级 → 规则列表）
// - emit('close') 请求关闭（取消 / Esc / 遮罩）；emit('saved') 创建成功（主视图负责关闭并整页重载）
import { computed, ref, watch } from 'vue'
import Dialog from '../Dialog.vue'
import { api } from '../../api/index.js'
import { toast } from '../../toast.js'

const props = defineProps({
  open: { type: Boolean, default: false },
  devices: { type: Array, default: () => [] },
  rules: { type: Array, default: () => [] },
})
const emit = defineEmits(['close', 'saved'])

const maintDraft = ref(null)
const maintSaving = ref(false)

const MAINT_SCOPE_TYPES = [
  { value: 'device', label: '设备' },
  { value: 'rule', label: '触发器' },
]

// 静默对象候选（设备级 → 设备列表；触发器级 → 规则列表）
const maintScopeOptions = computed(() => {
  if (!maintDraft.value) return []
  if (maintDraft.value.scope_type === 'rule') {
    return props.rules.map((r) => ({ value: String(r.id), label: r.name }))
  }
  return props.devices.map((d) => ({ value: String(d.id), label: d.name }))
})

// 静默窗口循环模式（对齐后端 repeat_mode：按开始时钟时刻周期开窗，时长=结束-开始）
const MAINT_REPEAT_MODES = [
  { value: '', label: '不重复' },
  { value: 'daily', label: '每天' },
  { value: 'weekly', label: '每周' },
]

// 打开时重置草稿（原 openCreateMaint）
watch(() => props.open, (v) => {
  if (!v) return
  maintDraft.value = { scope_type: 'device', scope_id: '', start_at: '', end_at: '', repeat_mode: '', repeat_until: '', note: '' }
})

// 切回「不重复」时清掉循环截止时间
function onRepeatModeChange() {
  if (!maintDraft.value.repeat_mode) maintDraft.value.repeat_until = ''
}

async function saveMaint() {
  const d = maintDraft.value
  if (!d.scope_id) { toast.error('请选择静默对象'); return }
  if (!d.start_at || !d.end_at) { toast.error('请填写开始与结束时间'); return }
  const start = new Date(d.start_at)
  const end = new Date(d.end_at)
  if (end <= start) { toast.error('结束时间必须晚于开始时间'); return }
  // 循环窗口的 start/end 只是首窗模板（可为过去时刻），仅一次性窗口要求未来结束
  if (!d.repeat_mode && end <= new Date()) { toast.error('结束时间必须晚于当前时间'); return }
  maintSaving.value = true
  try {
    await api.createMaintenance({
      scope_type: d.scope_type,
      scope_id: Number(d.scope_id),
      start_at: start.toISOString(),
      end_at: end.toISOString(),
      repeat_mode: d.repeat_mode || '',
      repeat_until: d.repeat_mode && d.repeat_until ? new Date(d.repeat_until).toISOString() : null,
      note: d.note.trim(),
    })
    toast.success('静默窗口已创建')
    emit('saved')
  } catch (e) {
    toast.error(e.message)
  } finally {
    maintSaving.value = false
  }
}
</script>

<template>
  <Dialog :open="open" title="新建静默窗口" persistent @close="emit('close')">
    <p class="hint" style="margin: -4px 0 10px">静默期内命中对象的通知被抑制（告警事件照常记录），适用于维护窗口、变更停机等场景。</p>
    <div class="dlg-grid">
      <label class="field"><span>对象类型</span>
        <select v-model="maintDraft.scope_type" @change="maintDraft.scope_id = ''">
          <option v-for="t in MAINT_SCOPE_TYPES" :key="t.value" :value="t.value">{{ t.label }}</option>
        </select>
      </label>
      <label class="field"><span>静默对象</span>
        <select v-model="maintDraft.scope_id">
          <option value="" disabled>请选择{{ maintDraft.scope_type === 'rule' ? '触发器' : '设备' }}</option>
          <option v-for="o in maintScopeOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
        </select>
      </label>
      <label class="field"><span>开始时间</span>
        <input v-model="maintDraft.start_at" type="datetime-local" />
      </label>
      <label class="field"><span>结束时间</span>
        <input v-model="maintDraft.end_at" type="datetime-local" />
      </label>
      <label class="field"><span>重复</span>
        <select v-model="maintDraft.repeat_mode" @change="onRepeatModeChange">
          <option v-for="m in MAINT_REPEAT_MODES" :key="m.value" :value="m.value">{{ m.label }}</option>
        </select>
      </label>
      <label v-if="maintDraft.repeat_mode" class="field"><span>循环截止（可空）</span>
        <input v-model="maintDraft.repeat_until" type="datetime-local" />
      </label>
    </div>
    <p v-if="maintDraft.repeat_mode" class="hint" style="margin: -6px 0 10px">按开始时间的时钟时刻周期开窗，每次持续「结束 − 开始」时长（如开始 09:00、结束 11:00、每天 → 每日 09:00–11:00 静默）。</p>
    <label class="field"><span>备注（可空）</span>
      <input v-model="maintDraft.note" placeholder="例：机房网络割接维护" />
    </label>
    <template #actions>
      <button type="button" @click="emit('close')">取消</button>
      <button class="primary" style="margin-left: 8px" :disabled="maintSaving" @click="saveMaint">
        {{ maintSaving ? '保存中…' : '创建' }}
      </button>
    </template>
  </Dialog>
</template>

<style scoped>
/* 静默窗口表单沿用全局 .field 与两列网格（对话框统一分区样式，与其它告警对话框一致） */
.dlg-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 0 12px; align-items: start; }
.dlg-grid .field { margin-bottom: 10px; }
</style>
