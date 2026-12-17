<script setup>
// ColorPicker：数据源颜色选择器（参考 Grafana 的紧凑色板设计）。
// 行内 = 单个色块触发钮（14~20px，不挤占查询行宽度）；点击弹出 5×2 预设色板 + 原生取色器；
// 弹层与 DropdownSelect 同视觉语言（Teleport + fixed 定位 + 同心圆角 + ring 影）。
// 值仍是 #RRGGBB 字符串；空值为虚线空槽（沿用原 native-wrap 语言）。
import { ref, computed, onMounted, onUnmounted } from 'vue'

const props = defineProps({
  modelValue: { type: String, default: '' },
  disabled: { type: Boolean, default: false },
})
const emit = defineEmits(['update:modelValue'])

// 预设色板：与图表默认 series 颜色一致（UPlotChart.SERIES_COLORS）+ 常用扩展
const PALETTE = [
  '#3b82f6', // 蓝
  '#34d399', // 绿
  '#fbbf24', // 黄
  '#f87171', // 红
  '#a78bfa', // 紫
  '#22d3ee', // 青
  '#f97316', // 橙
  '#ec4899', // 粉
  '#10b981', // 翠绿
  '#64748b', // 灰
]

const open = ref(false)
const btnRef = ref(null)
const panelRef = ref(null)
const pos = ref({ left: 0, top: 0, up: false })

const current = computed(() => props.modelValue || '')

function pick(color) {
  if (props.disabled) return
  emit('update:modelValue', color)
}

function onNativeInput(e) {
  if (props.disabled) return
  emit('update:modelValue', e.target.value)
}

function position() {
  const b = btnRef.value
  if (!b) return
  const r = b.getBoundingClientRect()
  pos.value = {
    left: Math.max(8, Math.min(r.left, window.innerWidth - 172)),
    top: r.bottom + 4,
    bottom: window.innerHeight - r.top + 4,
    up: window.innerHeight - r.bottom < 96 && r.top > 96,
  }
}

function toggle() {
  if (props.disabled) return
  if (open.value) { open.value = false; return }
  position()
  open.value = true
}

function onDocDown(e) {
  if (!open.value) return
  if (panelRef.value && panelRef.value.contains(e.target)) return
  if (btnRef.value && btnRef.value.contains(e.target)) return
  open.value = false
}

function onWinScroll() { if (open.value) position() }
function onKey(e) {
  if (e.key === 'Escape' && open.value) { e.stopPropagation(); open.value = false }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocDown, true)
  window.addEventListener('scroll', onWinScroll, true)
  window.addEventListener('resize', onWinScroll)
  document.addEventListener('keydown', onKey, true)
})
onUnmounted(() => {
  open.value = false
  document.removeEventListener('mousedown', onDocDown, true)
  window.removeEventListener('scroll', onWinScroll, true)
  window.removeEventListener('resize', onWinScroll)
  document.removeEventListener('keydown', onKey, true)
})
</script>

<template>
  <button
    ref="btnRef" type="button" class="cp-btn" :class="{ empty: !current, disabled, open }"
    :style="current ? { background: current } : undefined"
    :title="current || '选择颜色'" aria-haspopup="listbox" :aria-expanded="open"
    @click.stop="toggle" @mousedown.stop
  >
<span v-if="current" class="cp-dot" />
</button>
  <Teleport to="body">
    <div
      v-if="open && !disabled" ref="panelRef" class="cp-panel"
      :style="{
        left: pos.left + 'px',
        top: pos.up ? undefined : pos.top + 'px',
        bottom: pos.up ? pos.bottom + 'px' : undefined,
      }" role="listbox" aria-label="选择颜色" @mousedown.stop
    >
      <button
        v-for="c in PALETTE" :key="c" type="button" class="swatch"
        :class="{ on: current.toLowerCase() === c }" :style="{ background: c }"
        :title="c" @click="pick(c); open = false"
      ></button>
      <label class="native-wrap" title="自定义颜色">
        <span class="native-preview" :style="{ background: current || 'transparent' }" />
        <input type="color" :value="current || '#3b82f6'" @input="onNativeInput" />
      </label>
    </div>
  </Teleport>
</template>

<style scoped>
/* 行内触发钮：单个色块（Grafana 式紧凑），空值=虚线空槽 */
.cp-btn {
  position: relative; flex: none;
  width: 20px; height: 20px; padding: 0;
  border-radius: 6px;
  background: transparent;
  border: 1px dashed var(--border-strong);
  cursor: pointer; transition: box-shadow 0.12s;
}
.cp-btn.empty { border-style: dashed; background: repeating-linear-gradient(45deg, var(--bg-input), var(--bg-input) 3px, transparent 3px, transparent 6px); }
.cp-btn:not(.empty) { border-style: solid; border-color: rgba(0, 0, 0, 0.15); }
.cp-btn.open { box-shadow: 0 0 0 1px var(--accent), 0 0 0 4px var(--accent-soft); }
.cp-btn.disabled { cursor: not-allowed; opacity: 0.5; }
.cp-btn .cp-dot { position: absolute; inset: 2px; border-radius: 4px; background: linear-gradient(to bottom, rgba(255,255,255,0.28), rgba(0,0,0,0) 55%); }

/* 弹层：5×2 色板 + 自定义取色入口（DropdownSelect 同语言：同心圆角 + ring 影） */
.cp-panel {
  position: fixed; z-index: 130;
  width: 160px;
  background: var(--bg-panel);
  border-radius: var(--radius-in);
  box-shadow: var(--shadow-md);
  padding: 8px;
  display: grid;
  grid-template-columns: repeat(5, 20px);
  gap: 7px;
  justify-content: center;
}
.swatch {
  width: 20px; height: 20px; padding: 0;
  border-radius: 5px;
  border: 1px solid rgba(0, 0, 0, 0.15);
  cursor: pointer; flex: none;
  transition: transform 0.1s, box-shadow 0.1s;
}
.swatch:hover { transform: scale(1.15); }
.swatch.on { box-shadow: 0 0 0 2px var(--bg-panel), 0 0 0 4px var(--accent); }
.native-wrap {
  position: relative; width: 20px; height: 20px; border-radius: 5px; flex: none;
  border: 1px dashed var(--border-strong); cursor: pointer; overflow: hidden;
  display: inline-flex; box-sizing: border-box;
}
.native-wrap:hover { border-color: var(--accent); }
.native-preview { position: absolute; inset: 0; }
.native-wrap input {
  position: absolute; inset: 0; opacity: 0; cursor: pointer;
  width: 100%; height: 100%; padding: 0; border: none; margin: 0;
}
</style>
