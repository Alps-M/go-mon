<script setup>
// 渠道测试对话框（Zabbix Media Type Test 风格）：从 Alerts.vue 拆出的表单组件。
// 契约：
// - props.channel 为待测试渠道对象（null = 关闭态）；打开时重置编辑态并立即拉取实时预览
// - props.devices 供「设备（合成数据）」下拉候选
// - emit('close') 请求关闭（关闭按钮 / Esc / 遮罩，主视图把 channel 置回 null）
import { ref, watch } from 'vue'
import Dialog from '../Dialog.vue'
import DropdownSelect from '../DropdownSelect.vue'
import { api } from '../../api/index.js'
import { toast } from '../../toast.js'
import { channelTypeLabel } from './shared.js'

const props = defineProps({
  channel: { type: Object, default: null }, // 待测试渠道；null = 关闭
  devices: { type: Array, default: () => [] },
})
const emit = defineEmits(['close'])

// 编辑态：{ channel, message, title_tpl, body_tpl, device_id, window }
const testDialog = ref(null)
const livePreview = ref(null) // 实时宏渲染预览（dry_run）
let previewTimer = null

// 打开时初始化（原 openTestChannel 行为）；关闭时清编辑态
watch(() => props.channel, (ch) => {
  if (!ch) { testDialog.value = null; return }
  testResult.value = null
  livePreview.value = null
  testDialog.value = { channel: ch, message: '', title_tpl: '', body_tpl: '', device_id: 0, window: '1h' }
  renderLivePreview()
})

// 编辑内容变化时防抖拉取「即将发送的内容」预览
watch(
  () => {
    const t = testDialog.value
    return t ? [t.device_id, t.window, t.message, t.title_tpl, t.body_tpl] : null
  },
  () => {
    if (!testDialog.value) return
    clearTimeout(previewTimer)
    previewTimer = setTimeout(renderLivePreview, 500)
  },
)

async function renderLivePreview() {
  const t = testDialog.value
  if (!t) return
  try {
    livePreview.value = await api.testAlertChannel(t.channel.id, {
      message: t.message,
      title_tpl: t.title_tpl,
      body_tpl: t.body_tpl,
      device_id: t.device_id || 0,
      window: t.window,
      dry_run: true,
    })
  } catch {
    livePreview.value = null
  }
}
const testResult = ref(null) // 最近一次测试结果 { ok, logs, error, rendered_title, rendered_body }

// 测试用时间窗选项（图表数据附图窗口）
const TEST_WINDOWS = [
  { label: '近 30 分钟', value: '30m' },
  { label: '近 1 小时', value: '1h' },
  { label: '近 3 小时', value: '3h' },
  { label: '近 6 小时', value: '6h' },
  { label: '近 24 小时', value: '24h' },
]

const testingChannelId = ref(null)

async function runChannelTest() {
  const t = testDialog.value
  if (!t) return
  testingChannelId.value = t.channel.id
  testResult.value = null
  try {
    const res = await api.testAlertChannel(t.channel.id, {
      message: t.message,
      title_tpl: t.title_tpl,
      body_tpl: t.body_tpl,
      device_id: t.device_id || 0,
      window: t.window,
      send: true, // 显式发送标志：后端仅对带 send:true 的请求真实发送（预览请求一律 dry_run）
    })
    testResult.value = res
    if (res.ok) {
      toast.success(`渠道 ${t.channel.name} 测试成功：${res.message || '消息已发送'}`)
    } else {
      // 兜底链：error 为空时回退显示最后一条发送步骤日志（SMTP 每步都有上下文，
      // 最后一条即失败点），避免只显示"未知错误"无从排查。
      const lastLog = res.logs && res.logs.length ? res.logs[res.logs.length - 1] : ''
      toast.error(`渠道 ${t.channel.name} 测试失败：${res.error || lastLog || '未知错误'}`)
    }
  } catch (e) {
    testResult.value = { ok: false, error: e.message, logs: [] }
    toast.error(`渠道 ${t.channel.name} 测试失败：${e.message}`)
  } finally {
    testingChannelId.value = null
  }
}
</script>

<template>
  <Dialog :open="!!testDialog" width="wide" @close="emit('close')">
    <!-- 标题含动态 badge，title prop 仅支持文本，保留插槽内 h2 -->
    <h2>测试媒介：{{ testDialog.channel.name }} <span class="badge dim" style="font-size: 11px; vertical-align: 2px">{{ channelTypeLabel(testDialog.channel.type) }}</span></h2>

    <!-- 分区 1：测试对象（设备 + 图表时间窗） -->
    <div class="dlg-section flush">
      <div class="dlg-grid">
        <label class="field"><span>设备（不选择 = 发送合成数据）</span>
          <DropdownSelect v-model="testDialog.device_id" :options="[
            { value: 0, label: '不选择设备（合成测试数据）' },
            ...devices.map((d) => ({ value: d.id, label: d.name + '（' + d.host + '）' })),
          ]" />
        </label>
        <label class="field"><span>图表时间窗</span>
          <DropdownSelect v-model="testDialog.window" :options="TEST_WINDOWS" />
        </label>
      </div>
      <p class="tpl-default-hint">选择设备后：消息与宏渲染使用设备名/最新指标等真实数据，邮件内嵌该设备时间段图表与数据表。</p>
    </div>

    <!-- 分区 2：自定义消息（留空用渠道默认格式） -->
    <div class="dlg-section">
      <h3 class="tpl-section-title">自定义消息 <span class="dlg-sub">留空使用渠道默认格式；支持 Zabbix 风格宏 {{ '{HOST.NAME}' }} 等</span></h3>
      <label class="field"><span>消息正文</span>
        <textarea v-model="testDialog.message" rows="2" placeholder="收到说明媒介配置正确"></textarea>
      </label>
      <label class="field"><span>标题宏模板</span>
        <input v-model="testDialog.title_tpl" placeholder="{{EVENT.STATUS}}: {{TRIGGER.NAME}}" />
      </label>
      <label class="field"><span>正文宏模板</span>
        <textarea v-model="testDialog.body_tpl" rows="3" placeholder="{{HOST.NAME}} {{ITEM.NAME}} 当前值 {{ITEM.VALUE}}"></textarea>
      </label>
    </div>

    <div v-if="livePreview" class="test-result ok dlg-section">
      <h3>
        <span>📨 即将发送的内容（实时预览）</span>
        <span v-if="livePreview.points_count" class="hint">图表数据 {{ livePreview.points_count }} 点</span>
      </h3>
      <pre class="test-logs" style="white-space: pre-wrap">{{ [livePreview.rendered_title, livePreview.rendered_body].filter(Boolean).join('\n') }}</pre>
      <div v-if="livePreview.chart">
        <p class="hint" style="margin: 8px 0 2px">邮件附图预览（PNG，与实际内嵌同源渲染）：</p>
        <img :src="livePreview.chart" alt="告警图表预览" class="chart-preview" />
      </div>
    </div>

    <div v-if="testResult" class="test-result dlg-section" :class="testResult.ok ? 'ok' : 'fail'">
      <h3>
        <span>{{ testResult.ok ? '✅ 发送成功' : '❌ 发送失败' }}</span>
        <span v-if="testResult.points_count" class="hint">图表数据 {{ testResult.points_count }} 点 · {{ testResult.series_key }}</span>
      </h3>
      <p v-if="testResult.error" class="hint" style="margin: 4px 0">{{ testResult.error }}</p>
      <div v-if="testResult.rendered_title || testResult.rendered_body" style="margin: 6px 0">
        <p class="hint" style="margin: 0 0 2px">宏渲染预览：</p>
        <pre class="test-logs" style="white-space: pre-wrap">{{ [testResult.rendered_title, testResult.rendered_body].filter(Boolean).join('\n') }}</pre>
      </div>
      <div v-if="testResult.ok && testResult.chart">
        <p class="hint" style="margin: 8px 0 2px">已随邮件内嵌的图表：</p>
        <img :src="testResult.chart" alt="告警图表" class="chart-preview" />
      </div>
      <p class="hint" style="margin: 8px 0 2px">过程日志：</p>
      <pre class="test-logs">{{ (testResult.logs || []).join('\n') || '（无）' }}</pre>
    </div>

    <template #actions>
      <button type="button" @click="emit('close')">关闭</button>
      <button class="primary" style="margin-left: 8px" :disabled="testingChannelId" @click="runChannelTest">
        {{ testingChannelId ? '发送中…' : '发送测试' }}
      </button>
    </template>
  </Dialog>
</template>

<style scoped>
/* ===== 对话框统一分区（媒介测试表单） ===== */
.dlg-section { margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--border); }
.dlg-section.flush { border-top: 0; margin-top: 4px; padding-top: 0; }
.dlg-sub { font-weight: 400; text-transform: none; letter-spacing: 0; font-size: 11.5px; }
/* div 版 field（放药丸组等非 input 控件时与 label.field 外观一致） */
div.field { display: block; margin-bottom: 13px; }
div.field > span { display: block; margin-bottom: 5px; color: var(--text-dim); font-size: 12px; }
/* 两列字段网格 */
.dlg-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 0 12px; align-items: start; }
.dlg-grid .field { margin-bottom: 10px; }

.tpl-section-title {
  margin: 0 0 10px;
  font-size: 13px;
  color: var(--text);
  font-weight: 600;
  letter-spacing: 0.2px;
}
.tpl-default-hint {
  margin: 6px 0 2px;
  font-size: 11.5px;
  color: var(--text-dim);
}

/* 渠道测试结果面板（Zabbix 媒介测试回显风格） */
.test-result { border-left: 3px solid var(--accent); }
.test-result.ok { border-left-color: var(--ok); }
.test-result.fail { border-left-color: var(--err); }
.test-result h3 { display: flex; align-items: center; gap: 8px; }
.chart-preview { max-width: 100%; margin-top: 6px; border-radius: var(--radius-in); box-shadow: 0 0 0 1px var(--border); background: #fff; }
.test-logs {
  margin: 8px 0 0;
  padding: 10px 12px;
  background: var(--bg-muted, rgba(128,128,128,0.06));
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 12px;
  line-height: 1.7;
  color: var(--text);
  max-height: 220px;
  overflow-y: auto;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
