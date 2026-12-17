<script setup>
// TopoIconPicker：拓扑节点图标选择器（预设 + 已导入图标库，纯选择）。
// 图标导入/删除统一在「设置 → 拓扑图标管理」（TopoIcons.vue），此处只做选用。
// 视觉沿用全局输入框规范：触发钮 = 全局输入框样式，弹层复用
// .popup-panel/.popup-item；网格展示图标。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '../api/index.js'
import { PRESET_TOPO_ICONS, resolveTopoIcon } from '../topoIcons.js'

const props = defineProps({
  modelValue: { type: String, default: '' }, // 图标名（preset:xxx 或导入图标 name）
})
const emit = defineEmits(['update:modelValue'])

const open = ref(false)
const root = ref(null)
const uploaded = ref([]) // 导入图标 [{ id, name, content_type, data }]

const currentUrl = () => resolveTopoIcon(props.modelValue, uploaded.value)

// uploadedGroups 导入图标按分类分节（未分类排最后）；全部无分类时单节「导入图标」维持原样式。
const uploadedGroups = computed(() => {
  if (!uploaded.value.some((ic) => (ic.category || '').trim())) {
    return uploaded.value.length ? [{ name: '导入图标', items: uploaded.value }] : []
  }
  const byCat = new Map()
  for (const ic of uploaded.value) {
    const cat = (ic.category || '').trim() || '未分类'
    if (!byCat.has(cat)) byCat.set(cat, [])
    byCat.get(cat).push(ic)
  }
  const cats = [...byCat.keys()].filter((c) => c !== '未分类').sort((a, b) => a.localeCompare(b, 'zh'))
  if (byCat.has('未分类')) cats.push('未分类')
  return cats.map((name) => ({ name, items: byCat.get(name) }))
})

async function loadIcons() {
  try {
    uploaded.value = await api.topoIcons()
  } catch { /* 图标列表失败不阻塞选择预设 */ }
}

function choose(name) {
  emit('update:modelValue', name)
  open.value = false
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
  loadIcons()
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div ref="root" class="icon-pick">
    <button type="button" class="ip-btn" :class="{ open }" @click="open = !open">
      <img v-if="currentUrl()" :src="currentUrl()" class="ip-cur" alt="" />
      <span class="ip-cur none" v-else>无</span>
      <span class="ip-cur-name">{{ modelValue || '默认（状态圆点）' }}</span>
      <span class="sel-dd-caret" :class="{ open }" />
    </button>
    <div v-if="open" class="popup-panel ip-menu">
      <div class="ip-section">预设图标</div>
      <div class="ip-grid">
        <button v-for="p in PRESET_TOPO_ICONS" :key="p.name" type="button"
                class="ip-cell" :class="{ on: modelValue === p.name }"
                :title="p.label" @click="choose(p.name)">
          <img :src="resolveTopoIcon(p.name)" alt="" />
          <span>{{ p.label }}</span>
        </button>
      </div>
      <template v-if="uploaded.length">
        <template v-for="g in uploadedGroups" :key="g.name">
          <div class="ip-section">{{ g.name }}</div>
          <div class="ip-grid">
            <div v-for="ic in g.items" :key="ic.id" class="ip-cell" :class="{ on: modelValue === ic.name }">
              <button type="button" class="ip-cell-main" :title="ic.name" @click="choose(ic.name)">
                <img :src="`data:${ic.content_type};base64,${ic.data}`" alt="" />
                <span>{{ ic.name }}</span>
              </button>
            </div>
          </div>
        </template>
      </template>
      <p v-else class="ip-empty">暂无导入图标 — 请到「设置 → 拓扑图标管理」导入</p>
    </div>
  </div>
</template>

<style scoped>
.icon-pick { position: relative; }
.ip-btn {
  width: 100%; display: flex; align-items: center; gap: 8px;
  height: 34px; padding: 0 11px;
  background: var(--bg-input); color: var(--text);
  border: 1px solid var(--border-strong);
  border-radius: calc(var(--radius) - 3px);
  font-size: 13px; font-family: inherit; cursor: pointer;
  transition: border-color 0.12s, box-shadow 0.12s; text-align: left;
}
.ip-btn:hover, .ip-btn.open { border-color: var(--accent); }
.ip-btn.open { box-shadow: 0 0 0 3px var(--accent-soft); }
.ip-cur { width: 20px; height: 20px; object-fit: contain; flex: none; }
.ip-cur.none { display: inline-flex; align-items: center; justify-content: center; font-size: 11px; color: var(--text-dim); }
.ip-cur-name { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sel-dd-caret {
  flex: none; width: 12px; height: 12px;
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath d='M2 4l4 4 4-4' stroke='%23888' stroke-width='1.5' fill='none' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
  background-repeat: no-repeat; background-position: center;
  transition: transform 0.12s;
}
.sel-dd-caret.open { transform: rotate(180deg); }
/* 弹层放大为 4 列 → 6 列大格（固定宽 432px，窄视口收窄），图标 36px 便于辨识点选 */
.ip-menu { position: absolute; top: calc(100% + 4px); left: 0; width: 432px; max-width: min(432px, calc(100vw - 48px)); padding: 10px; max-height: 420px; overflow-y: auto; z-index: 30; }
.ip-section { font-size: 11px; color: var(--text-dim); margin: 2px 2px 6px; }
.ip-grid { display: grid; grid-template-columns: repeat(6, 1fr); gap: 8px; margin-bottom: 8px; }
.ip-cell { position: relative; display: flex; flex-direction: column; align-items: center; gap: 2px; padding: 6px 4px 4px; border: 1px solid transparent; border-radius: calc(var(--radius) - 4px); background: none; cursor: pointer; }
.ip-cell:hover, .ip-cell.on { background: var(--bg-hover); border-color: var(--accent); }
.ip-cell.on { box-shadow: 0 0 0 2px var(--accent-soft); }
.ip-cell-main { display: flex; flex-direction: column; align-items: center; gap: 2px; background: none; border: none; cursor: pointer; padding: 0; font-family: inherit; }
.ip-cell img { width: 36px; height: 36px; object-fit: contain; }
.ip-cell span { font-size: 10.5px; color: var(--text-dim); max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ip-cell.on span { color: var(--accent); }
.ip-empty { font-size: 11.5px; color: var(--text-dim); margin: 4px 2px 2px; }
</style>
