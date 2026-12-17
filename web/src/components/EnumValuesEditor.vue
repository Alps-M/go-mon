<script setup>
// EnumValuesEditor：枚举映射（数值 → 文本）编辑。
import { computed, ref } from 'vue'

const props = defineProps({
  values: { type: Object, required: true }, // { "1": "up", ... }
})
const emit = defineEmits(['change'])

const rows = computed(() =>
  Object.entries(props.values).map(([k, v]) => ({ num: k, text: v })))

const newNum = ref('')
const newText = ref('')

function add() {
  if (newNum.value === '') return
  const next = { ...props.values, [String(Number(newNum.value))]: newText.value }
  emit('change', next)
  newNum.value = ''
  newText.value = ''
}

function remove(num) {
  const next = { ...props.values }
  delete next[num]
  emit('change', next)
}
</script>

<template>
  <div>
    <div v-for="r in rows" :key="r.num" class="enum-row">
      <span class="badge dim">{{ r.num }}</span>
      <span>→</span>
      <span class="mono">{{ r.text }}</span>
      <button class="danger" @click="remove(r.num)">删</button>
    </div>
    <div class="enum-row">
      <input v-model="newNum" type="number" placeholder="数值" style="width: 100px" />
      <span>→</span>
      <input v-model="newText" placeholder="文本，如 up" style="width: 160px" />
      <button @click="add">＋ 添加</button>
    </div>
  </div>
</template>

<style scoped>
.enum-row { display: flex; gap: 8px; align-items: center; margin-bottom: 8px; }
.enum-row .danger { padding: 4px 10px; font-size: 12px; }
</style>
