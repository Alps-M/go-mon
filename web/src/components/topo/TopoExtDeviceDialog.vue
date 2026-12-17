<!-- TopoExtDeviceDialog.vue：未纳管设备面板（整改 R-7 从 TopoMapView.vue 抽出）。
     图上未纳管邻居元素（「LLDP 连线」添加的灰色元素，虚线随邻居快照动态生成）
     点击卡片弹出；提供一键纳管入口（添加设备 emit 父级执行）。 -->
<script setup>
defineProps({
  // 未纳管设备 { name, host }
  ext: { type: Object, default: null },
})
const emit = defineEmits(['close', 'add'])
</script>

<template>
  <div v-if="ext" class="dialog-mask" @click.self="emit('close')">
    <div class="dialog" style="max-width: 420px">
      <h2>未纳管设备</h2>
      <p class="hint" style="margin-top: -2px">
        该设备是 LLDP 邻居自动发现的网络节点，尚未加入本系统监控（灰色节点 + 虚线连线）。
      </p>
      <div class="field" style="margin-bottom: 12px">
        <span>系统名</span>
        <b>{{ ext.name || '（未知）' }}</b>
      </div>
      <div class="field" style="margin-bottom: 12px">
        <span>管理地址</span>
        <b>{{ ext.host || '（未采集到）' }}</b>
      </div>
      <p class="hint">纳管后即可纳入采集与告警，并参与拓扑连线与邻居呈现。</p>
      <div class="dialog-actions">
        <button type="button" @click="emit('close')">关闭</button>
        <button type="button" class="primary" @click="emit('add')">添加设备</button>
      </div>
    </div>
  </div>
</template>
