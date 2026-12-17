<script setup>
// DataPickDialog：数据导入导出的通用条目选择弹窗（受控组件，不直接调 API）。
// 导出侧：列出系统内可导出数据勾选确认；导入侧：解析预览文件内条目后勾选导入。
// 交互：统一搜索、组头三态全选（disabled 不计入）、设备勾选自动补齐挂载模板
// （标记「被设备引用」，可手动取消）、「跳过同名条目」开关（仅导入侧）。
import { computed, ref, watch } from 'vue'
import Hint from './Hint.vue'

const props = defineProps({
  open: Boolean,
  title: String,
  hint: String,
  // [{ key, label, items: [{ name, sub?, disabled?, same?, ref?: { group, names } }] }]
  groups: { type: Array, default: () => [] },
  confirmText: { type: String, default: '确认' },
  showSkipSame: Boolean,
})
const emit = defineEmits(['confirm', 'cancel'])

const search = ref('')
const skipSame = ref(false)
const checked = ref({}) // { [groupKey]: Set(name) }

// 打开时重置状态：默认全选（disabled 条目除外）
watch(() => props.open, (v) => {
  if (!v) return
  search.value = ''
  skipSame.value = false
  const map = {}
  for (const g of props.groups) {
    const set = new Set()
    for (const it of g.items) {
      if (!it.disabled) set.add(it.name)
    }
    map[g.key] = set
  }
  checked.value = map
})

// 「跳过同名」开关：开启时取消 same 条目勾选，关闭时恢复勾选（与默认全选一致）
watch(skipSame, (on) => {
  for (const g of props.groups) {
    const set = checked.value[g.key]
    if (!set) continue
    for (const it of g.items) {
      if (it.disabled || !it.same) continue
      if (on) set.delete(it.name)
      else set.add(it.name)
    }
  }
})

function isChecked(key, name) {
  const set = checked.value[key]
  return !!set && set.has(name)
}

// 勾选设备时自动补齐其引用的其他组条目（挂载模板；disabled 除外），可手动取消
function toggleItem(g, it, on) {
  const set = checked.value[g.key]
  if (!set) return
  if (on) {
    set.add(it.name)
    if (it.ref) {
      const refSet = checked.value[it.ref.group]
      if (refSet) {
        const rg = props.groups.find((x) => x.key === it.ref.group)
        for (const n of it.ref.names) {
          const target = rg?.items.find((x) => x.name === n)
          if (target && !target.disabled) refSet.add(n)
        }
      }
    }
  } else {
    set.delete(it.name)
  }
}

// 搜索过滤：名称 + 副信息模糊匹配；全组滤空时隐藏该组
const filteredGroups = computed(() => {
  const q = search.value.trim().toLowerCase()
  if (!q) return props.groups
  return props.groups
    .map((g) => ({
      ...g,
      items: g.items.filter((it) => (it.name + ' ' + (it.sub || '')).toLowerCase().includes(q)),
    }))
    .filter((g) => g.items.length > 0)
})

function eligible(g) {
  return g.items.filter((it) => !it.disabled)
}

function groupCheckedCount(g) {
  const set = checked.value[g.key]
  return set ? eligible(g).filter((it) => set.has(it.name)).length : 0
}

function groupState(g) {
  const all = eligible(g)
  const n = groupCheckedCount(g)
  return { checked: all.length > 0 && n === all.length, indeterminate: n > 0 && n < all.length }
}

function toggleGroup(g, on) {
  const set = checked.value[g.key]
  if (!set) return
  for (const it of g.items) {
    if (it.disabled) continue
    if (on) set.add(it.name)
    else set.delete(it.name)
  }
}

// 各组被引用的名称集合（来自其他组中已勾选且带 ref 指向本组的条目），用于「被设备引用」badge
const refed = computed(() => {
  const map = {}
  for (const g of props.groups) map[g.key] = new Set()
  for (const g of props.groups) {
    const set = checked.value[g.key]
    if (!set) continue
    for (const it of g.items) {
      if (!it.ref || !set.has(it.name)) continue
      const target = map[it.ref.group]
      if (target) for (const n of it.ref.names) target.add(n)
    }
  }
  return map
})

const totalChecked = computed(() => {
  let n = 0
  for (const g of props.groups) n += groupCheckedCount(g)
  return n
})

function doConfirm() {
  const out = {}
  for (const g of props.groups) {
    const set = checked.value[g.key] || new Set()
    out[g.key] = g.items.filter((it) => !it.disabled && set.has(it.name)).map((it) => it.name)
  }
  emit('confirm', out)
}
</script>

<template>
  <transition name="dpick-fade">
    <div v-if="open" class="dpick-mask" @click.self="emit('cancel')">
      <div class="dpick-dialog">
        <div class="dpick-head">
          <h3>{{ title }}<Hint v-if="hint">{{ hint }}</Hint></h3>
        </div>
        <div class="dpick-toolbar">
          <input v-model="search" class="dpick-search" placeholder="搜索名称…" />
          <label v-if="showSkipSame" class="dpick-skip">
            <input v-model="skipSame" type="checkbox" />
            <span>跳过同名条目</span>
          </label>
        </div>
        <div class="dpick-body">
          <div v-for="g in filteredGroups" :key="g.key" class="dpick-group">
            <label class="dpick-group-head">
              <input
                type="checkbox"
                :checked="groupState(g).checked"
                :indeterminate="groupState(g).indeterminate"
                @change="toggleGroup(g, $event.target.checked)"
              />
              <span class="dpick-group-label">{{ g.label }}</span>
              <span class="dpick-group-count">{{ groupCheckedCount(g) }}/{{ eligible(g).length }}</span>
            </label>
            <label
              v-for="it in g.items"
              :key="it.name"
              class="dpick-item"
              :class="{ disabled: it.disabled }"
            >
              <input
                type="checkbox"
                :disabled="it.disabled"
                :checked="isChecked(g.key, it.name)"
                @change="toggleItem(g, it, $event.target.checked)"
              />
              <span class="dpick-item-name">{{ it.name }}</span>
              <span class="dpick-item-sub">{{ it.sub }}</span>
              <span v-if="!it.disabled && refed[g.key]?.has(it.name)" class="badge dim">被设备引用</span>
              <span v-if="it.disabled" class="badge err">内置</span>
              <span v-if="it.same && !it.disabled" class="badge warn">同名，将覆盖</span>
            </label>
          </div>
          <p v-if="filteredGroups.length === 0" class="dpick-empty">无匹配条目</p>
        </div>
        <div class="dpick-foot">
          <span class="dpick-sum">已选 <b>{{ totalChecked }}</b> 项</span>
          <div class="dpick-actions">
            <button class="dpick-cancel" @click="emit('cancel')">取消</button>
            <button class="dpick-ok" :disabled="totalChecked === 0" @click="doConfirm">{{ confirmText }}</button>
          </div>
        </div>
      </div>
    </div>
  </transition>
</template>

<style scoped>
.dpick-mask {
  position: fixed; inset: 0;
  background: rgba(0, 0, 0, 0.55);
  display: flex; align-items: center; justify-content: center;
  z-index: 200;
}
.dpick-dialog {
  background: var(--bg-panel);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  box-shadow: var(--shadow-lg);
  padding: 20px;
  width: 720px;
  max-width: calc(100vw - 32px);
  max-height: 80vh;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.dpick-head h3 { margin: 0; font-size: 16px; font-weight: 600; }
.dpick-hint { margin: 5px 0 0; font-size: 12.5px; color: var(--text-dim); line-height: 1.5; }

/* 全局 input 样式（width:100%/边框/内边距）会渗透到 checkbox，此处统一重置 */
.dpick-dialog input[type="checkbox"] {
  width: 15px; height: 15px; padding: 0; margin: 0; flex: none;
  border: none; background: none; box-shadow: none; border-radius: 4px;
  accent-color: var(--accent); cursor: pointer;
}

.dpick-toolbar { display: flex; gap: 12px; align-items: center; }
.dpick-search { flex: 1; min-width: 0; width: auto; }
.dpick-skip {
  display: flex; align-items: center; gap: 7px;
  font-size: 13px; color: var(--text-dim); cursor: pointer;
  white-space: nowrap; user-select: none;
}
.dpick-skip:hover { color: var(--text); }

.dpick-body {
  flex: 1; min-height: 0;
  overflow-y: auto;
  display: flex; flex-direction: column; gap: 10px;
  padding: 6px;
}

/* 类别卡片：组头 sticky 三态全选 + 计数徽标 */
.dpick-group {
  border: 1px solid var(--border);
  border-radius: var(--radius-in);
  background: var(--bg-panel);
}
.dpick-group-head {
  display: flex; align-items: center; gap: 9px;
  padding: 9px 12px;
  position: sticky; top: -7px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--border);
  border-radius: calc(var(--radius-in) - 1px) calc(var(--radius-in) - 1px) 0 0;
  cursor: pointer; z-index: 1;
  font-size: 13px; font-weight: 600;
  user-select: none;
}
.dpick-group-head input[type="checkbox"] { width: 16px; height: 16px; }
.dpick-group-count {
  margin-left: auto;
  font-size: 11.5px; font-weight: 600;
  color: var(--text-dim);
  background: var(--bg-muted);
  border-radius: 999px;
  padding: 2px 9px;
}

/* 条目行：checkbox + 名称 + 副信息（弹性占位，空时徽标靠右）+ 徽标 */
.dpick-item {
  display: flex; align-items: center; gap: 9px;
  padding: 7px 12px;
  cursor: pointer;
  transition: background 0.1s;
}
.dpick-item + .dpick-item { border-top: 1px solid var(--border); }
.dpick-item:hover { background: var(--bg-hover); }
.dpick-item.disabled { cursor: not-allowed; opacity: 0.55; }
.dpick-item.disabled:hover { background: none; }
.dpick-item-name { font-size: 13px; font-weight: 500; white-space: nowrap; }
.dpick-item-sub {
  flex: 1; min-width: 0;
  font-size: 12px; color: var(--text-dim);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.dpick-item .badge { flex: none; }

.dpick-empty { text-align: center; color: var(--text-dim); font-size: 13px; padding: 28px 0; margin: 0; }

.dpick-foot { display: flex; align-items: center; }
.dpick-sum { font-size: 13px; color: var(--text-dim); }
.dpick-sum b { color: var(--accent); font-size: 15px; margin: 0 2px; }
.dpick-actions { display: flex; gap: 8px; margin-left: auto; }
.dpick-cancel {
  padding: 8px 16px; font-size: 13px;
  background: var(--bg-input); border: 1px solid var(--border-strong);
  color: var(--text); border-radius: calc(var(--radius) - 3px); cursor: pointer;
  height: 36px;
}
.dpick-cancel:hover { background: var(--bg-hover); }
.dpick-ok {
  padding: 8px 16px; font-size: 13px;
  background: var(--accent); border: 1px solid var(--accent);
  color: #fff; border-radius: calc(var(--radius) - 3px); cursor: pointer;
  height: 36px;
}
.dpick-ok:hover:not(:disabled) { filter: brightness(1.1); }
.dpick-ok:disabled { opacity: 0.5; cursor: not-allowed; }

.dpick-fade-enter-active, .dpick-fade-leave-active { transition: opacity 0.15s ease; }
.dpick-fade-enter-from, .dpick-fade-leave-to { opacity: 0; }
.dpick-fade-enter-active .dpick-dialog { animation: dpick-pop 0.2s ease; }
@keyframes dpick-pop {
  from { transform: scale(0.95); opacity: 0; }
  to { transform: scale(1); opacity: 1; }
}

@media (max-width: 700px) {
  .dpick-dialog { width: calc(100vw - 24px); padding: 16px; }
}
</style>
