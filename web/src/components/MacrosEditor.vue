<script setup>
// MacrosEditor：宏 key-value 行编辑器（模板宏/设备宏共用）。
// 直接修改传入的 macros 对象（父组件持有响应式引用）。
import { computed, ref } from 'vue'
import Hint from './Hint.vue'

const props = defineProps({
  macros: { type: Object, required: true }, // { NAME: value }
})
const emit = defineEmits(['change'])

const newName = ref('')
const newValue = ref('')

const rows = computed(() => Object.entries(props.macros || {}))

function add() {
  const name = newName.value.trim()
  if (!name) return
  const next = { ...props.macros, [name]: newValue.value }
  emit('change', next)
  newName.value = ''
  newValue.value = ''
}

function remove(name) {
  const next = { ...props.macros }
  delete next[name]
  emit('change', next)
}

function update(name, value) {
  const next = { ...props.macros, [name]: value }
  emit('change', next)
}
</script>

<template>
  <div>
    <div v-for="r in rows" :key="r[0]" class="macro-row">
      <span class="badge ref">{&#123;$'{{ r[0] }}'&#125;}</span>
      <input :value="r[1]" class="mono grow" @input="update(r[0], $event.target.value)" />
      <button class="danger" @click="remove(r[0])">删</button>
    </div>
    <div class="macro-row">
      <input v-model="newName" class="mono" placeholder="宏名，如 SNMP_PORT" style="width: 200px" @keyup.enter="add" />
      <input v-model="newValue" class="mono grow" placeholder="值" @keyup.enter="add" />
      <button @click="add">＋ 添加</button>
    </div>
    <p v-if="rows.length === 0" class="hint" style="margin-top: 6px">无宏。<Hint>宏可在 host/community/v3 字段与过滤器中以 <span class="mono">&#123;{$NAME}&#125;</span> 引用（设备宏覆盖模板宏与全局宏同名项）。</Hint></p>
  </div>
</template>

<style scoped>
.macro-row { display: flex; gap: 8px; align-items: center; margin-bottom: 8px; }
.badge.ref { background: var(--accent-soft); color: var(--accent); font-family: ui-monospace, Menlo, Consolas, monospace; white-space: nowrap; }
.grow { flex: 1; min-width: 0; }
.macro-row .danger { padding: 4px 10px; font-size: 12px; }
</style>
