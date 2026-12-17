<!-- TopoLinkInfoDialog.vue：连线详情对话框（查看模式只读，整改 R-7 从 TopoMapView.vue 抽出）。
     展示连线两端设备各自配置的实时指标与利用率（utilClass 阈值着色，与连线 tooltip 同一套阈值）。 -->
<script setup>
import { utilClass } from './topoRender.js'

defineProps({
  // 连线详情 { label, a:{dir,name,util,rows:[{key,name,val}]}, b:{...} }
  info: { type: Object, default: null },
})
const emit = defineEmits(['close'])
</script>

<template>
  <div v-if="info" class="dialog-mask" @click.self="emit('close')">
    <div class="dialog dialog-wide">
      <h2>连线详情</h2>
      <p v-if="info.label" class="hint" style="margin-top: -2px">{{ info.label }}</p>
      <div v-for="s in [info.a, info.b]" :key="s.dir" class="info-side">
        <div class="info-side-head">
          <span class="arrow">{{ s.dir }}</span>
          <span class="dev">{{ s.name }}</span>
          <b v-if="s.util != null" class="util" :class="utilClass(s.util)">{{ s.util.toFixed(1) }}%</b>
        </div>
        <div v-if="s.rows.length" class="info-metrics">
          <div v-for="r in s.rows" :key="r.key" class="info-metric-row" :title="r.key">
            <i class="metric">{{ r.name }}</i>
            <b>{{ r.val }}</b>
          </div>
        </div>
        <p v-else class="hint" style="margin: 2px 0 0">（未配置指标）</p>
      </div>
      <p class="hint">方向取 A/B 侧设备各自配置的实时指标；编辑拓扑后点击连线可修改。</p>
      <div class="dialog-actions">
        <button type="button" @click="emit('close')">关闭</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.dialog-wide { min-width: 480px; max-width: 560px; }
@media (max-width: 640px) {
  .dialog-wide { min-width: 0; width: calc(100vw - 32px); }
}
.info-side { padding: 7px 10px; margin: 6px 0; background: var(--bg-muted); border-radius: calc(var(--radius) - 4px); font-size: 12.5px; }
.info-side-head { display: flex; align-items: center; gap: 8px; }
.info-side-head .arrow { color: var(--accent); font-weight: 600; }
.info-side-head .dev { font-weight: 600; color: var(--text); flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.info-side-head .util { flex: none; font-weight: 600; }
.info-side-head .util.ok { color: var(--ok, #34d399); }
.info-side-head .util.warn { color: #fbbf24; }
.info-side-head .util.bad { color: var(--err, #f87171); }
.info-metrics { margin-top: 4px; display: flex; flex-direction: column; gap: 2px; }
.info-metric-row { display: flex; align-items: center; gap: 8px; }
.info-metric-row .metric { font-style: normal; color: var(--text-dim); font-size: 11.5px; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.info-metric-row b { color: var(--text); font-weight: 600; flex: none; }
</style>
