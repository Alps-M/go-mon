<script setup>
// MultiSelectDropdown：多选下拉组件（单选场景请用 DropdownSelect）。
// 触发钮内以 tag 形式展示已选项（× 可删），弹层顶部带搜索框过滤选项；
// 点击选项切换选中，modelValue 数组顺序 = 用户选择顺序（连线默认指标行顺序依赖此顺序）。
// 复用全局 .popup-panel/.popup-item，与其他下拉组件同一视觉语言。
// props.options 元素：{ value: string, label: string }。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

const props = defineProps({
  modelValue: { type: Array, default: () => [] }, // 已选 value 数组（顺序=选择顺序）
  options: { type: Array, default: () => [] }, // [{ value, label }]
  placeholder: { type: String, default: '请选择（可多选）' },
  disabled: { type: Boolean, default: false },
  searchPlaceholder: { type: String, default: '搜索指标…' },
})
const emit = defineEmits(['update:modelValue'])

const open = ref(false)
const root = ref(null)
const kw = ref('')

const labelOf = (v) => props.options.find((o) => o.value === v)?.label ?? v
const filtered = computed(() => {
  const k = kw.value.trim().toLowerCase()
  if (!k) return props.options
  return props.options.filter(
    (o) => o.label.toLowerCase().includes(k) || String(o.value).toLowerCase().includes(k)
  )
})

function toggle(opt) {
  const next = props.modelValue.includes(opt.value)
    ? props.modelValue.filter((v) => v !== opt.value)
    : [...props.modelValue, opt.value]
  emit('update:modelValue', next)
}
function removeTag(v) {
  emit('update:modelValue', props.modelValue.filter((x) => x !== v))
}

function onDocClick(e) {
  if (root.value && !root.value.contains(e.target)) open.value = false
}
function onKey(e) {
  if (e.key === 'Escape') open.value = false
}
onMounted(() => {
  document.addEventListener('click', onDocClick)
  document.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div ref="root" class="ms-dd">
    <button
      type="button"
      class="ms-dd-btn"
      :class="{ open, placeholder: modelValue.length === 0 }"
      :disabled="disabled"
      @click="open = !open"
    >
      <span v-if="modelValue.length === 0" class="ms-dd-ph">{{ placeholder }}</span>
      <span v-else class="ms-dd-tags">
        <span v-for="v in modelValue" :key="v" class="ms-dd-tag">
          <span class="ms-dd-tag-label">{{ labelOf(v) }}</span>
          <span
            class="ms-dd-tag-x"
            role="button"
            title="移除"
            @click.stop="removeTag(v)"
          >×</span>
        </span>
      </span>
      <span class="ms-dd-caret" :class="{ open }" />
    </button>
    <div v-if="open" class="popup-panel ms-dd-menu">
      <div class="ms-dd-search">
        <input v-model="kw" type="text" :placeholder="searchPlaceholder" />
      </div>
      <div class="ms-dd-list">
        <button
          v-for="opt in filtered"
          :key="String(opt.value)"
          type="button"
          class="popup-item ms-dd-item"
          :class="{ on: modelValue.includes(opt.value) }"
          @click="toggle(opt)"
        >
          <span class="ms-dd-item-label">{{ opt.label }}</span>
          <span v-if="modelValue.includes(opt.value)" class="ms-dd-check">✓</span>
        </button>
        <div v-if="filtered.length === 0" class="ms-dd-empty">无匹配选项</div>
      </div>
      <div v-if="modelValue.length > 0" class="ms-dd-count">已选 {{ modelValue.length }} 项（顺序=选择顺序）</div>
    </div>
  </div>
</template>

<style scoped>
.ms-dd { position: relative; }
.ms-dd-btn {
  width: 100%;
  display: flex; align-items: flex-start; justify-content: space-between; gap: 8px;
  height: auto; /* 覆盖全局 button 的固定 height:34px，让多行 tag 撑高按钮而非溢出 */
  min-height: 34px; padding: 4px 11px;
  background: var(--bg-input); color: var(--text);
  border: 1px solid var(--border-strong);
  border-radius: calc(var(--radius) - 3px);
  font-size: 13px; font-family: inherit;
  cursor: pointer;
  transition: border-color 0.12s, box-shadow 0.12s;
  text-align: left;
}
.ms-dd-btn:hover:not(:disabled), .ms-dd-btn.open { border-color: var(--accent); }
.ms-dd-btn.open { box-shadow: 0 0 0 3px var(--accent-soft); }
.ms-dd-btn:disabled { opacity: 0.45; cursor: not-allowed; }
.ms-dd-btn.placeholder { align-items: center; padding: 0 11px; }
.ms-dd-ph { color: var(--text-dim); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ms-dd-tags {
  display: flex; flex-wrap: wrap; gap: 4px;
  max-height: 58px; overflow-y: auto;
  flex: 1;
}
.ms-dd-tag {
  display: inline-flex; align-items: center; gap: 3px;
  max-width: 100%;
  padding: 1px 4px 1px 8px;
  background: var(--accent-soft); color: var(--accent);
  border-radius: 4px;
  font-size: 12px; line-height: 20px;
}
.ms-dd-tag-label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ms-dd-tag-x {
  flex: none; width: 14px; height: 14px; line-height: 13px; text-align: center;
  border-radius: 50%;
  color: var(--text-dim); font-size: 13px;
  cursor: pointer;
  transition: background 0.12s, color 0.12s;
}
.ms-dd-tag-x:hover { background: var(--accent); color: var(--bg-input); }
.ms-dd-caret {
  flex: none; width: 12px; height: 12px; margin-top: 5px;
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath d='M2 4l4 4 4-4' stroke='%23888' stroke-width='1.5' fill='none' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
  background-repeat: no-repeat; background-position: center;
  transition: transform 0.12s;
}
.ms-dd-caret.open { transform: rotate(180deg); }
.ms-dd-menu {
  position: absolute; top: calc(100% + 4px); left: 0; right: 0;
  padding: 0; z-index: 30;
}
.ms-dd-search { padding: 8px; border-bottom: 1px solid var(--border); }
.ms-dd-search input {
  width: 100%; height: 28px; padding: 0 8px;
  background: var(--bg-input); color: var(--text);
  border: 1px solid var(--border-strong);
  border-radius: 4px;
  font-size: 12.5px; font-family: inherit;
  outline: none;
}
.ms-dd-search input:focus { border-color: var(--accent); }
.ms-dd-list { max-height: 220px; overflow-y: auto; padding: 4px 0; }
.ms-dd-item {
  width: 100%;
  display: flex; align-items: center; justify-content: space-between; gap: 8px;
  text-align: left;
}
.ms-dd-item-label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ms-dd-item.on { color: var(--accent); background: var(--accent-soft); font-weight: 600; }
.ms-dd-check { flex: none; font-size: 12px; }
.ms-dd-empty { padding: 10px 14px; font-size: 12.5px; color: var(--text-dim); }
.ms-dd-count {
  padding: 6px 12px;
  border-top: 1px solid var(--border);
  font-size: 11.5px; color: var(--text-dim);
}
</style>
