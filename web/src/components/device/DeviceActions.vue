<script setup>
// DeviceActions：设备操作按钮组（R-7 抽出）：置顶条与设备信息卡两处共用的
// 状态徽标 + 编辑/编辑布局/存为默认/重置按钮，写操作 emit 父级处理。
import StatusBadge from '../StatusBadge.vue'

defineProps({
  device: { type: Object, default: null },
  editable: { type: Boolean, default: false },
})
defineEmits(['edit', 'toggle-edit', 'save-default', 'reset'])
</script>

<template>
  <div class="device-actions">
    <StatusBadge v-if="device" :status="device.status" />
    <button @click="$emit('edit')">编辑</button>
    <button :class="{ on: editable }" @click="$emit('toggle-edit')" :title="editable ? '退出编辑并保存布局' : '进入布局编辑（拖拽标题栏移动卡片）'">
      {{ editable ? '完成布局' : '编辑布局' }}
    </button>
    <button v-if="editable" @click="$emit('save-default')" title="把当前布局保存为默认（重置时恢复此版式）">存为默认</button>
    <button v-if="editable" @click="$emit('reset')" title="重置布局：优先恢复默认版式，未设置时回退出厂默认">重置</button>
  </div>
</template>

<style scoped>
.device-actions { display: flex; align-items: center; gap: 8px; flex: none; }
.device-actions button { height: 28px; font-size: 12px; padding: 0 12px; border-radius: calc(var(--radius) - 3px); }
.device-actions button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
</style>
