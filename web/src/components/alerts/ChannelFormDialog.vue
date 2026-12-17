<script setup>
// 渠道（媒介）编辑对话框：从 Alerts.vue 拆出的表单组件，承载原「渠道编辑对话框」全部逻辑。
// 契约：
// - props.open 打开对话框；props.channel 为编辑对象（null = 新建）
// - 打开时按 channel 重建表单草稿（原 openCreateChannel/openEditChannel 行为）
// - emit('close') 请求关闭（取消 / Esc / 遮罩）；emit('saved') 保存成功（主视图负责关闭并整页重载）
import { ref, watch } from 'vue'
import Dialog from '../Dialog.vue'
import DropdownSelect from '../DropdownSelect.vue'
import { api } from '../../api/index.js'
import { toast } from '../../toast.js'
import { markInvalidFields } from '../../composables/useFormErrors.js'
import { CHANNEL_TYPES, CHANNEL_MSG_FIELDS, DEFAULT_MSG_TEMPLATES, MACRO_HINTS } from './shared.js'

const props = defineProps({
  open: { type: Boolean, default: false },
  channel: { type: Object, default: null }, // 编辑对象；null = 新建
})
const emit = defineEmits(['close', 'saved'])

const draft = ref(null)
const formError = ref('')

// 把后端 config 对象（含数组字段）铺平成表单字符串
function configToForm(cfg = {}) {
  return {
    url: cfg.url || '',
    secret: cfg.secret || '',
    at: Array.isArray(cfg.at) ? cfg.at.join(',') : (cfg.at || ''),
    smtp_host: cfg.smtp_host || '',
    smtp_port: cfg.smtp_port != null ? cfg.smtp_port : '',
    username: cfg.username || '',
    password: cfg.password || '',
    from: cfg.from || '',
    to: Array.isArray(cfg.to) ? cfg.to.join(',') : (cfg.to || ''),
  }
}

function csvToList(s) {
  if (!s) return []
  return String(s).split(',').map((x) => x.trim()).filter(Boolean)
}

// 按类型收集表单字段为 config 对象（数组字段转数组）
function configFromForm(t, c) {
  const out = {}
  if (t === 'webhook') { out.url = c.url || ''; out.secret = c.secret || '' }
  else if (t === 'dingtalk') { out.url = c.url || ''; out.secret = c.secret || ''; out.at = csvToList(c.at) }
  else if (t === 'feishu') { out.url = c.url || ''; out.secret = c.secret || '' }
  else if (t === 'wechat') { out.url = c.url || '' }
  else if (t === 'email') {
    out.smtp_host = c.smtp_host || ''
    out.smtp_port = Number(c.smtp_port) || 0
    out.username = c.username || ''
    out.password = c.password || ''
    out.from = c.from || ''
    out.to = csvToList(c.to)
  }
  return out
}

// 打开时重建草稿（原 openCreateChannel / openEditChannel 合并：channel 空 = 新建）
watch(() => props.open, (v) => {
  if (!v) return
  formError.value = ''
  const ch = props.channel
  draft.value = ch
    ? {
        name: ch.name, type: ch.type, enabled: ch.enabled !== false, attach_graph: ch.attach_graph !== false,
        config: configToForm(ch.config || {}),
        ...Object.fromEntries(CHANNEL_MSG_FIELDS.map((f) => [f, ch[f] || ''])),
      }
    : {
        name: '', type: 'webhook', enabled: true, attach_graph: true,
        config: configToForm({}),
        ...Object.fromEntries(CHANNEL_MSG_FIELDS.map((f) => [f, ''])),
      }
})

// 切换类型时保留同名字段、其余清空（避免上一类型残留值串到新类型）
function onChannelTypeChange() {
  const prev = draft.value.config
  draft.value.config = { ...configToForm({}), url: prev.url || '', secret: prev.secret || '' }
}

async function saveChannel() {
  formError.value = ''
  const errors = []
  if (!(draft.value.name || '').trim()) errors.push({ selector: '#ch-name', msg: '请填写渠道名称' })
  const t = draft.value.type
  const c = draft.value.config
  if (t !== 'email' && !(c.url || '').trim()) errors.push({ selector: '#ch-url', msg: '请填写 URL' })
  if (t === 'email') {
    if (!(c.smtp_host || '').trim()) errors.push({ selector: '#ch-smtp-host', msg: '请填写 SMTP 主机' })
    if (!(c.from || '').trim()) errors.push({ selector: '#ch-from', msg: '请填写发件人' })
    if (csvToList(c.to).length === 0) errors.push({ selector: '#ch-to', msg: '请填写至少一个收件人' })
  }
  const bad = markInvalidFields(errors)
  if (bad > 0) {
    formError.value = `共 ${bad} 处校验未通过，已红框标出并定位到第一个错误，修改后可直接保存`
    return
  }
  const payload = {
    name: draft.value.name.trim(),
    type: t,
    config: configFromForm(t, c),
    enabled: draft.value.enabled,
    attach_graph: draft.value.attach_graph !== false,
    ...Object.fromEntries(CHANNEL_MSG_FIELDS.map((f) => [f, draft.value[f] || ''])),
  }
  try {
    if (props.channel) {
      await api.updateAlertChannel(props.channel.id, payload)
      toast.success('渠道已更新')
    } else {
      await api.createAlertChannel(payload)
      toast.success('渠道已创建')
    }
    emit('saved')
  } catch (e) {
    formError.value = e.message
  }
}
</script>

<template>
  <Dialog :open="open" width="wide" persistent :title="channel ? '编辑媒介' : '新建媒介'" @close="emit('close')">
    <!-- 分区 1：基本信息（名称 / 类型 / 状态） -->
    <div class="dlg-section flush">
      <div class="dlg-grid" style="grid-template-columns: minmax(0, 1fr) 160px 150px; align-items: end">
        <label class="field"><span>渠道名称</span><input id="ch-name" v-model="draft.name" required placeholder="运维钉钉群" /></label>
        <label class="field"><span>类型</span>
          <DropdownSelect id="ch-type" v-model="draft.type" @change="onChannelTypeChange" :options="CHANNEL_TYPES" />
        </label>
        <div class="field">
<span>状态</span>
          <div class="pill-group">
            <label class="pill ok" :class="{ on: draft.enabled }"><input type="radio" :value="true" v-model="draft.enabled" />启用</label>
            <label class="pill paused" :class="{ on: !draft.enabled }"><input type="radio" :value="false" v-model="draft.enabled" />暂停</label>
          </div>
        </div>
      </div>
    </div>

    <!-- 分区 2：连接配置 -->
    <div class="dlg-section">
      <h3 class="tpl-section-title">连接配置</h3>

      <!-- webhook / dingtalk / feishu / wechat 共用 URL -->
      <template v-if="draft.type !== 'email'">
        <label class="field"><span>URL</span>
          <input id="ch-url" v-model="draft.config.url" :placeholder="draft.type === 'wechat' ? 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx' : 'https://hooks.example.com/...'" />
        </label>
        <div class="dlg-grid">
          <label v-if="draft.type !== 'wechat'" class="field"><span>Secret（签名/校验，可选）</span>
            <input v-model="draft.config.secret" placeholder="SEC..." />
          </label>
          <label v-if="draft.type === 'dingtalk'" class="field"><span>@ 手机号（逗号分隔，可选）</span>
            <input v-model="draft.config.at" placeholder="13800000001,13800000002" />
          </label>
        </div>
      </template>

      <!-- email 配置（两列网格） -->
      <template v-else>
        <div class="dlg-grid">
          <label class="field"><span>SMTP 主机</span><input id="ch-smtp-host" v-model="draft.config.smtp_host" placeholder="smtp.example.com" /></label>
          <label class="field"><span>SMTP 端口</span><input v-model.number="draft.config.smtp_port" type="number" placeholder="465" /></label>
          <label class="field"><span>用户名</span><input v-model="draft.config.username" placeholder="user@example.com" /></label>
          <label class="field"><span>密码</span><input v-model="draft.config.password" type="password" placeholder="授权码" /></label>
          <label class="field"><span>发件人</span><input id="ch-from" v-model="draft.config.from" placeholder="alert@example.com" /></label>
          <label class="field"><span>收件人（逗号分隔）</span><input id="ch-to" v-model="draft.config.to" placeholder="ops@example.com,dev@example.com" /></label>
        </div>
      </template>
    </div>

    <!-- 消息模板（参考 Zabbix Media Type Message Templates）：留空用内置默认 -->
    <div class="tpl-section">
      <h3 class="tpl-section-title">消息模板（Zabbix 宏风格，留空用内置默认）</h3>
      <label class="check-item" style="margin-bottom: 10px">
        <input type="checkbox" v-model="draft.attach_graph" />
        <span>随消息发送告警图（邮件内嵌 PNG 曲线，时间窗按触发器/动作配置）</span>
      </label>

      <div class="tpl-block">
        <h4 class="tpl-block-title">问题 (Problem)</h4>
        <label class="field">
          <span>标题模板</span>
          <input v-model="draft.msg_problem_title" :placeholder="DEFAULT_MSG_TEMPLATES.problem_title" />
        </label>
        <label class="field">
          <span>正文模板</span>
          <textarea v-model="draft.msg_problem_body" rows="3" :placeholder="DEFAULT_MSG_TEMPLATES.problem_body"></textarea>
        </label>
        <details class="tpl-default">
          <summary>默认模板</summary>
          <pre class="tpl-preview">{{ DEFAULT_MSG_TEMPLATES.problem_title + '\n' + DEFAULT_MSG_TEMPLATES.problem_body }}</pre>
        </details>
      </div>

      <div class="tpl-block">
        <h4 class="tpl-block-title">恢复 (Recovery)</h4>
        <label class="field">
          <span>标题模板</span>
          <input v-model="draft.msg_recovery_title" :placeholder="DEFAULT_MSG_TEMPLATES.recovery_title" />
        </label>
        <label class="field">
          <span>正文模板</span>
          <textarea v-model="draft.msg_recovery_body" rows="3" :placeholder="DEFAULT_MSG_TEMPLATES.recovery_body"></textarea>
        </label>
        <details class="tpl-default">
          <summary>默认模板</summary>
          <pre class="tpl-preview">{{ DEFAULT_MSG_TEMPLATES.recovery_title + '\n' + DEFAULT_MSG_TEMPLATES.recovery_body }}</pre>
        </details>
      </div>

      <div class="tpl-block">
        <h4 class="tpl-block-title">更新 (Update)</h4>
        <label class="field">
          <span>标题模板</span>
          <input v-model="draft.msg_update_title" :placeholder="DEFAULT_MSG_TEMPLATES.update_title" />
        </label>
        <label class="field">
          <span>正文模板</span>
          <textarea v-model="draft.msg_update_body" rows="3" :placeholder="DEFAULT_MSG_TEMPLATES.update_body"></textarea>
        </label>
        <details class="tpl-default">
          <summary>默认模板</summary>
          <pre class="tpl-preview">{{ DEFAULT_MSG_TEMPLATES.update_title + '\n' + DEFAULT_MSG_TEMPLATES.update_body }}</pre>
        </details>
      </div>

      <div class="tpl-block">
        <h4 class="tpl-block-title">自动发现 (Discovery)</h4>
        <p class="hint" style="margin: 0">内置默认，暂不支持自定义</p>
      </div>

      <p class="hint" style="margin: 6px 0 0">可用宏：{{ MACRO_HINTS }}</p>
    </div>

    <template #actions>
      <p v-if="formError" class="error-banner">{{ formError }}</p>
      <button type="button" @click="emit('close')">取消</button>
      <button class="primary" style="margin-left: 8px" @click="saveChannel">保存</button>
    </template>
  </Dialog>
</template>

<style scoped>
/* ===== 对话框统一分区（媒介编辑表单，对齐模板触发器页 tg-section 设计语言） ===== */
.dlg-section { margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--border); }
.dlg-section.flush { border-top: 0; margin-top: 4px; padding-top: 0; }
/* div 版 field（放药丸组等非 input 控件时与 label.field 外观一致） */
div.field { display: block; margin-bottom: 13px; }
div.field > span { display: block; margin-bottom: 5px; color: var(--text-dim); font-size: 12px; }
/* 两列字段网格 */
.dlg-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 0 12px; align-items: start; }
.dlg-grid .field { margin-bottom: 10px; }

/* 迷你药丸组（状态 启用/暂停） */
.pill-group { display: inline-flex; gap: 4px; flex-wrap: wrap; align-items: center; }
.pill { position: relative; display: inline-flex; align-items: center; height: 24px; padding: 0 10px; border: 1px solid var(--border); border-radius: 12px; font-size: 12px; color: var(--text-dim); cursor: pointer; user-select: none; }
.pill input { position: absolute; opacity: 0; pointer-events: none; }
.pill:hover { border-color: var(--accent); color: var(--accent); }
.pill.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); font-weight: 600; }
.pill.ok.on { border-color: var(--ok); color: var(--ok); background: var(--ok-soft); }
.pill.paused.on { border-color: var(--warn); color: var(--warn); background: var(--warn-soft); }

/* 场景模板分组（媒介编辑对话框内） */
.tpl-section {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--border);
}
/* 分区标题：常规大小写 + 600 字重（Apple 分组头风格） */
.tpl-section-title {
  margin: 0 0 10px;
  font-size: 13px;
  color: var(--text);
  font-weight: 600;
  letter-spacing: 0.2px;
}
/* 场景模板分组块：轻背景 + 更大圆角，与分区标题形成卡片层次 */
.tpl-block {
  padding: 12px 14px;
  margin-bottom: 10px;
  background: var(--bg-muted, color-mix(in srgb, var(--text) 4%, transparent));
  border: 1px solid var(--border);
  border-radius: 8px;
}
.tpl-block-title {
  margin: 0 0 8px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.tpl-block .field { margin-bottom: 8px; }
.tpl-block .field:last-child { margin-bottom: 0; }
.tpl-preview {
  margin: 0;
  padding: 8px 10px;
  background: var(--bg-input, var(--bg-panel));
  border: 1px solid var(--border);
  border-radius: 4px;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-dim);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 160px;
  overflow-y: auto;
}

/* 渠道编辑：默认模板折叠预览 */
.tpl-default { margin-top: 6px; }
.tpl-default summary {
  cursor: pointer;
  font-size: 11.5px;
  color: var(--text-dim);
  user-select: none;
}
.tpl-default .tpl-preview { margin-top: 4px; }
</style>
