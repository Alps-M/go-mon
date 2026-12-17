<script setup>
// GlobalConfig：全局配置页（设置导航）。承载影响全部设备采集行为的全局级开关
// （参考 Zabbix Administration → General 的配置页定位），后续新增全局配置项收敛于此。
import { onMounted, ref } from 'vue'
import { api } from '../api/index.js'
import { confirm } from '../components/confirm.js'
import Hint from '../components/Hint.vue'
import { toast } from '../toast.js'

const error = ref('')

// ---- 采集设置：全局 LLDP 邻居采集开关 ----
// 与设备级 devices.lldp_enabled 两级联动：生效 = 全局开 && 设备开。
// 关闭后内置 agent 整轮跳过 LLDP 探测，远程 agent 的邻居上报在 ingest 侧丢弃；
// 拓扑自动连线/未纳管邻居呈现停止更新（已生成的连线保留静态结构）。
const lldpEnabled = ref(true)
const lldpSaving = ref(false)

async function load() {
  try {
    lldpEnabled.value = (await api.lldpSetting()).enabled
  } catch (e) {
    error.value = e.message
  }
}

async function toggleLLDP() {
  const next = !lldpEnabled.value
  const ok = await confirm({
    title: next ? '开启全局 LLDP 邻居采集' : '关闭全局 LLDP 邻居采集',
    message: next
      ? '开启后所有「设备级开关」打开的设备将周期探测 LLDP 邻居并上报。确认开启？'
      : '关闭后全部设备停止 LLDP 邻居探测与上报（设备级开关不再生效），拓扑邻居数据停止更新。确认关闭？',
    confirmText: next ? '开启' : '关闭',
    danger: !next,
  })
  if (!ok) return
  lldpSaving.value = true
  try {
    await api.updateLLDPSetting(next)
    lldpEnabled.value = next
    toast.success(next ? '全局 LLDP 邻居采集已开启' : '全局 LLDP 邻居采集已关闭')
  } catch (e) {
    error.value = e.message
  }
  lldpSaving.value = false
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>全局配置<Hint>影响全部设备的系统级配置收敛于此，保存即在线生效。</Hint></h1>
    </div>
    <p v-if="error" class="error-banner">{{ error }}</p>

    <!-- 采集设置：全局 LLDP 邻居采集开关（与设备级 devices.lldp_enabled 两级联动） -->
    <div class="page-head" style="margin-top: 8px">
      <h1 style="font-size: 20px">采集设置</h1>
    </div>
    <div class="panel" style="max-width: 640px">
      <label class="check-item">
        <input :checked="lldpEnabled" type="checkbox" :disabled="lldpSaving" @change="toggleLLDP" />
        <span>全局 LLDP 邻居采集<Hint>两级联动：生效 = 全局开 && 设备开；关闭后停止邻居探测上报，拓扑自动连线与「未纳管邻居」停止更新（已生成的连线保留静态结构）。单台设备可在设备表单中单独关闭 LLDP 邻居采集。</Hint></span>
      </label>
    </div>
  </div>
</template>
