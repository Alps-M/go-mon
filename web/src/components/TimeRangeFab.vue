<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { REFRESH_OPTIONS, TIME_RANGES } from '../lib/useTimeRange.js'

// 全局时间悬浮控件（R-2 抽取）：DeviceDetail/CardGrid 共用同一份 FAB UI 与
// 外点/Esc 关闭逻辑。时间范围状态机由 useTimeRange 承载（tr prop 只读消费 +
// 直接调用其方法），组件仅转发语义事件——数据加载、刷新定时器、持久化
// 均由各视图自行接线。
const props = defineProps({
  // useTimeRange() 返回的响应式状态机
  tr: { type: Object, required: true },
  refreshSec: { type: Number, default: 0 },
  refreshing: { type: Boolean, default: false },
})
const emit = defineEmits(['custom-from', 'custom-to', 'reset-zoom', 'set-refresh', 'refresh-now'])

// 面板开关 + 外点空白/Esc 收起（原两视图重复的文档级监听收归此处）
const timePanelOpen = ref(false)
const timeFabRef = ref(null)
function onDocClick(e) {
  if (timePanelOpen.value && timeFabRef.value && !timeFabRef.value.contains(e.target)) {
    timePanelOpen.value = false
  }
}
function onDocKey(e) {
  if (e.key === 'Escape' && timePanelOpen.value) timePanelOpen.value = false
}
onMounted(() => {
  document.addEventListener('click', onDocClick)
  document.addEventListener('keydown', onDocKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onDocKey)
})

// 切预设：先收面板再走状态机（持久化/onApply 在状态机内完成）
function pickPreset(sec) {
  timePanelOpen.value = false
  props.tr.setPreset(sec)
}

// 自定义时间输入：值先经 emit 同步回 tr（父组件写入），再调用状态机应用——
// 校验通过才收起面板（与原行为一致：非法输入面板保持展开）
function onCustomChange(e, which) {
  emit(which, e.target.value)
  if (props.tr.applyCustomRange()) timePanelOpen.value = false
}
</script>

<template>
  <div ref="timeFabRef" class="time-fab">
    <button class="time-fab-btn" @click="timePanelOpen = !timePanelOpen" title="选择时间范围与刷新间隔">
      <span class="time-fab-clock">◷</span>{{ tr.currentRangeLabel }}
    </button>
    <div v-if="timePanelOpen" class="time-fab-panel">
      <div class="time-fab-section">
        <span class="time-fab-label">时间范围</span>
        <div class="range-group">
          <button
            v-for="rg in TIME_RANGES" :key="rg.sec"
            :class="{ on: !tr.useCustomRange && tr.rangeSec === rg.sec }" @click="pickPreset(rg.sec)"
          >
            {{ rg.label }}
          </button>
        </div>
      </div>
      <div class="time-fab-section">
        <span class="time-fab-label">自定义</span>
        <div class="custom-range">
          <input type="datetime-local" :value="tr.customFrom" @change="onCustomChange($event, 'custom-from')" title="起始时间" />
          <span class="range-sep">~</span>
          <input type="datetime-local" :value="tr.customTo" @change="onCustomChange($event, 'custom-to')" title="结束时间（留空=至今）" />
          <button v-if="tr.useCustomRange" class="refresh-now" title="重置为预设时间段（也可双击图表）" @click="timePanelOpen = false; emit('reset-zoom')">⟲</button>
        </div>
      </div>
      <div class="time-fab-section">
        <span class="time-fab-label">刷新</span>
        <div class="refresh-group">
          <button
            v-for="ro in REFRESH_OPTIONS" :key="ro.sec"
            :class="{ on: refreshSec === ro.sec }" @click="emit('set-refresh', ro.sec)"
          >
            {{ ro.label }}
          </button>
          <button class="refresh-now" :class="{ spinning: refreshing }" title="立即刷新" @click="emit('refresh-now')">⟳</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style>
/* 时间悬浮控件样式（R-2 抽取自 DeviceDetail/CardGrid 重复定义；类名带 time-fab/refresh 前缀） */
.time-fab { position: fixed; bottom: 80px; right: 24px; z-index: 60; display: flex; flex-direction: column-reverse; align-items: flex-end; }
.time-fab-btn {
  display: inline-flex; align-items: center; gap: 6px;
  height: 34px; padding: 0 16px; font-size: 12px;
  background: var(--bg-panel); color: var(--text);
  border-radius: 17px;
  box-shadow: 0 0 0 1px var(--border-strong), 0 2px 10px rgba(0, 0, 0, 0.16);
}
.time-fab-btn:hover { box-shadow: 0 0 0 1px var(--accent), 0 2px 10px rgba(0, 0, 0, 0.16); }
.time-fab-clock { font-size: 14px; color: var(--accent); }
.time-fab-panel {
  margin-bottom: 6px; width: 320px; padding: 12px;
  background: var(--bg-panel); border-radius: var(--radius);
  box-shadow: var(--shadow-md);
  display: flex; flex-direction: column; gap: 10px;
}
.time-fab-section { display: flex; flex-direction: column; gap: 6px; }
.time-fab-label { font-size: 11px; color: var(--text-dim); }
.time-fab-panel .range-group { display: flex; flex-wrap: wrap; gap: 2px; }
.time-fab-panel .range-group button { padding: 0 9px; font-size: 12px; height: 26px; border-radius: calc(var(--radius) - 3px); }
.time-fab-panel .range-group button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.time-fab-panel .custom-range { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; }
.time-fab-panel .custom-range input[type="datetime-local"] {
  width: 128px; height: 26px; font-size: 11px; padding: 0 6px;
  border: 1px solid var(--border-strong); border-radius: calc(var(--radius) - 3px);
  background: var(--bg-input); color: var(--text);
}
.range-sep { color: var(--text-dim); font-size: 12px; }
.refresh-now { padding: 0 8px; font-size: 14px; height: 26px; border-radius: calc(var(--radius) - 3px); }
/* 立即刷新反馈：请求期间图标持续旋转 */
.refresh-now.spinning { color: var(--accent); pointer-events: none; animation: refresh-spin 0.8s linear infinite; }
@keyframes refresh-spin { to { transform: rotate(360deg); } }
.time-fab-panel .refresh-group { display: inline-flex; gap: 2px; align-items: center; flex-wrap: wrap; }
.time-fab-panel .refresh-group button { padding: 0 8px; font-size: 12px; height: 26px; border-radius: calc(var(--radius) - 3px); }
.time-fab-panel .refresh-group button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
</style>
