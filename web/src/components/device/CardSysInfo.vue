<script setup>
// CardSysInfo：系统信息卡内容（R-7 抽出）：主机设备 = Beszel 式静态系统信息；
// SNMP 设备 = 原 sys* 四字段。标题栏由父级渲染（grid-panel 骨架样式在父级 scoped）。
import { fmtDateTime } from '../../lib/cardFormat.js'

defineProps({
  device: { type: Object, default: null },
  isHost: { type: Boolean, default: false },
  systemInfo: { type: Object, default: () => ({}) },
  hostSysInfo: { type: Object, default: () => ({}) },
})
</script>

<template>
  <div v-if="isHost" class="sys-grid">
    <div><span class="hint">操作系统</span><div class="mono">{{ hostSysInfo.platformText || '-' }}</div></div>
    <div><span class="hint">内核版本</span><div class="mono">{{ hostSysInfo.kernelVersion || '-' }}</div></div>
    <div><span class="hint">架构</span><div class="mono">{{ hostSysInfo.archText || '-' }}</div></div>
    <div><span class="hint">主机名</span><div class="mono">{{ device?.host || '-' }}</div></div>
    <div><span class="hint">采集方</span><div class="mono">{{ device?.agent_name ? device.agent_name + (hostSysInfo.agentVersion ? ' · v' + hostSysInfo.agentVersion : '') : (device?.agent_id > 0 ? '已删除 Agent' : '-') }}</div></div>
    <div><span class="hint">首次纳入</span><div class="mono">{{ fmtDateTime(device?.created_at) || '-' }}</div></div>
  </div>
  <div v-else class="sys-grid">
    <div><span class="hint">名称</span><div class="mono">{{ systemInfo.sysName || '-' }}</div></div>
    <div><span class="hint">描述</span><div class="mono">{{ systemInfo.sysDescr || '-' }}</div></div>
    <div><span class="hint">位置</span><div class="mono">{{ systemInfo.sysLocation || '-' }}</div></div>
    <div><span class="hint">联系人</span><div class="mono">{{ systemInfo.sysContact || '-' }}</div></div>
  </div>
</template>

<style scoped>
/* 系统信息网格：原文件 .sys-grid 基础规则（1fr 2fr 1fr 2fr）恒被
   .grid-panel[data-type="sysinfo"] .sys-grid 覆盖规则（1fr 1fr）覆盖——
   sys-grid 只出现在 sysinfo 卡内，故此处合并为最终生效的两列布局 */
.sys-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; width: 100%; align-content: center; }
.sys-grid .hint { display: block; margin-bottom: 2px; }
.sys-grid .mono { word-break: break-all; }
@media (max-width: 768px) {
  .sys-grid { grid-template-columns: 1fr !important; gap: 8px; }
}
</style>
