<script setup>
// ProcessingSteps：处理步骤链编辑（rate/delta/multiply/divide/expr），
// 自上而下依次执行，与 Zabbix preprocessing 步骤链同构。
/* eslint-disable vue/no-mutating-props -- 设计约定：编辑器就地修改父组件传入的响应式数组（同 MetricGroupEditor） */
import { ref } from 'vue'

const props = defineProps({
  steps: { type: Array, required: true },
})
const emit = defineEmits(['update:steps'])

const STEP_TYPES = [
  { value: 'rate', label: 'rate（每秒速率，含回绕处理）' },
  { value: 'delta', label: 'delta（每周期增量）' },
  { value: 'multiply', label: 'multiply（乘常数）' },
  { value: 'divide', label: 'divide（除常数）' },
  { value: 'expr', label: 'expr（表达式，可引用宏 {macro}）' },
]

const newType = ref('multiply')
const newOperand = ref('')

function stepType(s) {
  if (s.rate) return 'rate'
  if (s.delta) return 'delta'
  if (s.multiply != null) return 'multiply'
  if (s.divide != null) return 'divide'
  if (s.expr) return 'expr'
  return ''
}

function stepParam(s) {
  if (s.multiply != null) return String(s.multiply)
  if (s.divide != null) return String(s.divide)
  if (s.expr) return s.expr
  return ''
}

function setStepParam(s, value) {
  if (s.multiply != null) s.multiply = Number(value) || 0
  else if (s.divide != null) s.divide = Number(value) || 0
  else if (s.expr) s.expr = value
}

function addStep() {
  const list = props.steps
  if (newType.value === 'multiply') list.push({ multiply: Number(newOperand.value) || 1 })
  else if (newType.value === 'divide') list.push({ divide: Number(newOperand.value) || 1 })
  else if (newType.value === 'expr') list.push({ expr: newOperand.value || 'value' })
  else list.push({ [newType.value]: {} })
  newOperand.value = ''
  emit('update:steps', list)
}

function removeStep(idx) {
  props.steps.splice(idx, 1)
  emit('update:steps', props.steps)
}

function moveStep(idx, dir) {
  const j = idx + dir
  if (j < 0 || j >= props.steps.length) return
  const list = props.steps
  ;[list[idx], list[j]] = [list[j], list[idx]]
  emit('update:steps', list)
}
</script>

<template>
  <div>
    <div v-for="(s, i) in steps" :key="i" class="step-row">
      <span class="step-no">{{ i + 1 }}</span>
      <span class="badge dim">{{ stepType(s) }}</span>
      <input
        v-if="['multiply', 'divide', 'expr'].includes(stepType(s))"
        :value="stepParam(s)"
        @input="setStepParam(s, $event.target.value)"
        :class="{ mono: stepType(s) === 'expr' }"
        :placeholder="stepType(s) === 'expr' ? 'value * 8 / (m_ifhighspeed * 1000000) * 100' : '8'"
      />
      <span v-else class="hint">—</span>
      <button class="icon-btn" :disabled="i === 0" @click="moveStep(i, -1)">↑</button>
      <button class="icon-btn" :disabled="i === steps.length - 1" @click="moveStep(i, 1)">↓</button>
      <button class="danger" @click="removeStep(i)">删</button>
    </div>
    <div class="step-row add-row">
      <DropdownSelect v-model="newType" style="width: 260px" :options="STEP_TYPES" />
      <input
        v-if="['multiply', 'divide', 'expr'].includes(newType)"
        v-model="newOperand"
        :class="{ mono: newType === 'expr' }"
        :placeholder="newType === 'expr' ? '表达式' : '常数'"
      />
      <button @click="addStep">＋ 添加步骤</button>
    </div>
  </div>
</template>

<style scoped>
.step-row { display: flex; gap: 8px; align-items: center; margin-bottom: 8px; }
.step-row input { flex: 1; }
.step-row .icon-btn { padding: 4px 8px; }
.step-row .danger { padding: 4px 10px; font-size: 12px; }
.step-no { width: 20px; color: var(--text-dim); text-align: right; }
.add-row { padding-top: 8px; border-top: 1px dashed var(--border-strong); }

@media (max-width: 768px) {
  .step-row { flex-wrap: wrap; }
  .step-row input { flex: 1 1 100px; min-width: 0; }
}
</style>
