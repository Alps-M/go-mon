<script setup>
// CardNeighbors：LLDP 邻居卡内容（R-7 抽出）：LibreNMS Device → Neighbors 式
// 三列信息表；对端在本系统内显示跳转链接，系统外显示原始标识并提供纳管入口。
import { fmtDateTime } from '../../lib/cardFormat.js'

defineProps({
  neighbors: { type: Array, default: () => [] },
  neighborsAt: { type: String, default: null },
})

// 对端设备显示名：系统内匹配 → 设备名；系统外 → 对端 sysName → port_id
// （H3C Comware 怪癖：lldpRemPortId 位填对端 sysName）→ chassis_id 兜底
function peerNameLabel(n) {
  if (n.peer_device_id) return n.peer_device_name
  return n.sys_name || n.port_id || n.chassis_id || ''
}

// 未纳管对端纳管入口：跳设备页新建表单并预填管理地址/系统名
// （/devices?add=1&host=x&name=y，Devices 页 onMounted 读取 query 打开表单）
function extAddQuery(n) {
  const q = { add: '1' }
  if (n.mgmt_addr) q.host = n.mgmt_addr
  if (n.sys_name) q.name = n.sys_name
  return { path: '/devices', query: q }
}

// 对端端口显示：port_id 与对端设备同名时（H3C 怪癖行，对端真实端口名未上报）
// 不重复显示，避免「对端设备/对端端口」两列出现同一个值
function peerPortLabel(n) {
  if (!n.port_id || n.port_id === peerNameLabel(n)) return ''
  return n.port_id
}

// 对端详情悬浮文本（LibreNMS 式精简三列后，chassis/sys_desc/mgmt 等原始数据收进 tooltip）
function neighborTip(n) {
  return [
    ['系统名', n.sys_name],
    ['系统描述', n.sys_desc],
    ['Chassis ID', n.chassis_id],
    ['管理地址', n.mgmt_addr],
  ].filter(([, v]) => v).map(([k, v]) => `${k}：${v}`).join('\n') || ''
}
</script>

<template>
  <div class="panel-table-wrap">
    <table class="data neighbors-table">
      <thead>
        <tr>
          <th>本地端口</th>
          <th>对端设备</th>
          <th>对端端口</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(n, i) in neighbors" :key="i">
          <td class="mono" :title="n.local_port_desc || n.local_port">{{ n.local_port || n.local_port_desc || '-' }}</td>
          <td :title="neighborTip(n)">
            <router-link v-if="n.peer_device_id" :to="`/devices/${n.peer_device_id}`" class="peer-link">{{ peerNameLabel(n) }}</router-link>
            <template v-else>
              <span class="mono peer-external" title="对端不在本系统内">{{ peerNameLabel(n) || '-' }}</span>
              <!-- 纳管入口：预填管理地址/系统名跳设备新建表单（拓扑灰色节点的同款链路） -->
              <router-link
                v-if="n.mgmt_addr || n.sys_name"
                class="peer-add"
                title="将未纳管对端加入监控（预填主机地址与设备名）"
                :to="extAddQuery(n)"
              >添加设备</router-link>
            </template>
          </td>
          <td class="mono" :title="n.port_desc || ''">{{ peerPortLabel(n) || '-' }}</td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.panel-table-wrap { overflow: auto; }
.panel-table-wrap table { width: 100%; }
/* LLDP 邻居卡（LibreNMS 式精简三列）：对端原始数据收进对端设备格悬浮 tooltip */
.neighbors-table th { white-space: nowrap; }
.neighbors-table td { vertical-align: top; }
.neighbors-table .peer-link { color: var(--accent); font-weight: 600; }
.neighbors-table .peer-link:hover { text-decoration: underline; }
.neighbors-table .peer-external { color: var(--text-dim); }
/* 未纳管对端「添加设备」入口：与表单主按钮同调的小号链接按钮 */
.neighbors-table .peer-add {
  display: inline-block;
  margin-left: 8px;
  padding: 1px 8px;
  font-size: 12px;
  border: 1px solid var(--accent, #4b9eff);
  border-radius: 6px;
  color: var(--accent, #4b9eff);
  white-space: nowrap;
}
.neighbors-table .peer-add:hover { background: color-mix(in srgb, var(--accent, #4b9eff) 15%, transparent); }
</style>
