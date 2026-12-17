<script setup>
// 发现页 SNMP Walk 面板（F-14 迁入）：OID 子树原始值浏览器，模板编制前的 OID 定位工具。
// GETBULK 遍历指定子树，按行数上限截断；已添加设备下拉选择（远程 agent 采集的设备
// 由 agent 代为执行），也支持手动输入临时设备信息与 SNMP 凭证直接遍历（仅 hub 直连、
// 不落库）。凭证字段命名与 DeviceForm 一致，后端仍会完整校验。
import { ref, computed, watch, onMounted } from 'vue'
import { api } from '../api/index.js'
import { copyText } from '../utils/clipboard.js'
import Pagination from './Pagination.vue'
import DropdownSelect from './DropdownSelect.vue'

const WALK_PAGE_SIZE = 50 // 结果表分页（整改 C-4 同款 Pagination，过滤后窗口切片）
const ADHOC = 'adhoc' // 设备下拉特殊值：手动输入临时设备

const props = defineProps({
  // 预填的 v2c Community（发现页扫描参数已填写时直接复用）
  initialCommunity: { type: String, default: 'public' },
})

const devices = ref([])
const deviceId = ref(null)
const root = ref('1.3.6.1')
const limit = ref(500)
const running = ref(false)
const searched = ref(false)
const error = ref('')
const rows = ref([])
const truncated = ref(false)
const elapsedMS = ref(0)
const filter = ref('')
const listPage = ref(1)

// 临时设备表单（字段命名与 DeviceForm/设备 API 一致）
const adhoc = ref({
  host: '',
  port: 161,
  version: '2c',
  community: props.initialCommunity || 'public',
  v3: { user: '', security_level: 'authPriv', auth_proto: 'SHA256', auth_pass: '', priv_proto: 'AES', priv_pass: '', context_name: '' },
})

const isAdhoc = computed(() => deviceId.value === ADHOC)

const deviceOptions = computed(() => [
  ...devices.value.map((d) => ({ value: d.id, label: `${d.name}（${d.host}）` })),
  { value: ADHOC, label: '＋ 手动输入临时设备' },
])

// 即时过滤（无防抖需求：内存数组，量级 ≤2000）
const filtered = computed(() => {
  const q = filter.value.trim().toLowerCase()
  if (!q) return rows.value
  return rows.value.filter((r) => r.oid.toLowerCase().includes(q) || r.value.toLowerCase().includes(q))
})
// 分页窗口：过滤后的 50 行切片
const pagedRows = computed(() => {
  const start = (listPage.value - 1) * WALK_PAGE_SIZE
  return filtered.value.slice(start, start + WALK_PAGE_SIZE)
})

// 过滤条件变化回第 1 页（C-4 惯例：筛选翻页即时，不跨页保留旧页码）
watch(filter, () => {
  listPage.value = 1
})

async function loadDevices() {
  try {
    devices.value = await api.listDevices()
    if (!deviceId.value) deviceId.value = devices.value.length ? devices.value[0].id : ADHOC
  } catch (e) {
    error.value = e.message
  }
}

// 临时设备凭证载荷（auth 字段命名与设备 API 一致）
function adhocAuth() {
  const a = { version: adhoc.value.version }
  if (adhoc.value.version === '2c') a.community = adhoc.value.community
  else a.v3 = { ...adhoc.value.v3 }
  return a
}

// 临时设备前端预校验（DeviceForm 同规则）
function adhocValidate() {
  if (!(adhoc.value.host || '').trim()) return '请填写主机地址'
  if (adhoc.value.version === '2c' && !(adhoc.value.community || '').trim()) return '请填写 Community'
  if (adhoc.value.version === '3') {
    if (!(adhoc.value.v3.user || '').trim()) return '请填写 v3 用户名'
    if (adhoc.value.v3.security_level !== 'noAuthNoPriv' && !(adhoc.value.v3.auth_pass || '').trim()) return '请填写认证口令'
    if (adhoc.value.v3.security_level === 'authPriv' && !(adhoc.value.v3.priv_pass || '').trim()) return '请填写加密口令'
  }
  return ''
}

async function run() {
  if (isAdhoc.value) {
    const msg = adhocValidate()
    if (msg) {
      error.value = msg
      return
    }
  }
  running.value = true
  error.value = ''
  try {
    const rootOID = root.value.trim() || '1.3.6.1'
    const resp = isAdhoc.value
      ? await api.discoverWalk({
          host: adhoc.value.host.trim(),
          port: Number(adhoc.value.port) || 161,
          auth: adhocAuth(),
          root: rootOID,
          limit: limit.value,
        })
      : await api.deviceWalk(deviceId.value, rootOID, limit.value)
    searched.value = true
    rows.value = resp.rows || []
    listPage.value = 1
    truncated.value = !!resp.truncated
    elapsedMS.value = resp.latency_ms || 0
    if (!resp.ok) error.value = resp.error || 'walk 失败'
  } catch (e) {
    error.value = e.message
    rows.value = []
  } finally {
    running.value = false
  }
}

function copyOID(oid) {
  copyText(oid)
}

onMounted(loadDevices)
</script>

<template>
  <div class="discover-walk">
    <div class="result-head">
      <h3>SNMP Walk</h3>
      <span class="hint">OID 子树原始值浏览器（GETBULK 遍历）：编制监控模板前先在此定位目标 OID。遍历受行数上限保护，可缩小起始 OID 或提高上限。</span>
    </div>

    <!-- 遍历参数：设备下拉（含手动输入临时设备）+ root + limit -->
    <div class="panel">
      <div class="walk-row">
        <label class="field walk-field-dev">
          <span>设备</span>
          <DropdownSelect v-model="deviceId" :options="deviceOptions" :disabled="running" />
        </label>
        <label class="field walk-field-oid">
          <span>起始 OID</span>
          <input v-model="root" placeholder="1.3.6.1" spellcheck="false" :disabled="running" />
        </label>
        <label class="field walk-field-xs">
          <span>行数上限</span>
          <input v-model.number="limit" type="number" min="1" max="2000" title="1..2000，默认 500" :disabled="running" />
        </label>
        <button class="primary" :disabled="deviceId == null || running" @click="run">
          {{ running ? '遍历中…' : '开始遍历' }}
        </button>
      </div>

      <!-- 临时设备凭证（选择「手动输入临时设备」时展开） -->
      <template v-if="isAdhoc">
        <div class="walk-row adhoc-row">
          <label class="field walk-field-host">
            <span>主机地址</span>
            <input v-model="adhoc.host" placeholder="192.168.1.10" spellcheck="false" class="mono" :disabled="running" />
          </label>
          <label class="field walk-field-xs">
            <span>端口</span>
            <input v-model="adhoc.port" type="number" :disabled="running" />
          </label>
          <label class="field walk-field-ver">
            <span>SNMP 版本</span>
            <DropdownSelect v-model="adhoc.version" :options="[
              { value: '2c', label: 'v2c' },
              { value: '3', label: 'v3（USM）' },
            ]" :disabled="running" />
          </label>
          <label v-if="adhoc.version === '2c'" class="field walk-field-cred">
            <span>Community</span>
            <input v-model="adhoc.community" placeholder="public" spellcheck="false" class="mono" :disabled="running" />
          </label>
        </div>
        <div v-if="adhoc.version === '3'" class="walk-row adhoc-row">
          <label class="field walk-field-cred"><span>用户名</span><input v-model="adhoc.v3.user" class="mono" :disabled="running" /></label>
          <label class="field walk-field-ver">
            <span>安全级别</span>
            <DropdownSelect v-model="adhoc.v3.security_level" :options="[
              { value: 'authPriv', label: 'authPriv' },
              { value: 'authNoPriv', label: 'authNoPriv' },
              { value: 'noAuthNoPriv', label: 'noAuthNoPriv' },
            ]" :disabled="running" />
          </label>
          <label class="field walk-field-ver">
            <span>认证协议</span>
            <DropdownSelect v-model="adhoc.v3.auth_proto" :options="[
              { value: 'SHA256', label: 'SHA256' },
              { value: 'SHA', label: 'SHA' },
              { value: 'SHA512', label: 'SHA512' },
              { value: 'MD5', label: 'MD5' },
            ]" :disabled="running" />
          </label>
          <label class="field walk-field-ver">
            <span>加密协议</span>
            <DropdownSelect v-model="adhoc.v3.priv_proto" :disabled="adhoc.v3.security_level === 'noAuthNoPriv' || running" :options="[
              { value: 'AES', label: 'AES' },
              { value: 'AES192', label: 'AES192' },
              { value: 'AES256', label: 'AES256' },
              { value: 'DES', label: 'DES' },
            ]" />
          </label>
          <label class="field walk-field-cred">
            <span>认证口令</span>
            <input v-model="adhoc.v3.auth_pass" type="password" :disabled="adhoc.v3.security_level === 'noAuthNoPriv' || running" autocomplete="new-password" class="mono" />
          </label>
          <label class="field walk-field-cred">
            <span>加密口令</span>
            <input v-model="adhoc.v3.priv_pass" type="password" :disabled="adhoc.v3.security_level !== 'authPriv' || running" autocomplete="new-password" class="mono" />
          </label>
        </div>
        <p class="hint adhoc-hint">临时设备不写入设备列表，仅本次遍历使用（由 hub 直连执行）。</p>
      </template>
      <p v-if="error" class="error-text">{{ error }}</p>
    </div>

    <!-- 结果表 -->
    <div v-if="rows.length" class="panel">
      <div class="result-head">
        <span class="walk-meta">
          共 {{ rows.length }} 行 · 耗时 {{ elapsedMS }} ms
          <span v-if="truncated" class="badge warn">已达行数上限，子树可能未遍历完</span>
          <span class="hint">点击 OID 复制</span>
        </span>
        <label class="field walk-field-filter"><span>过滤</span><input v-model="filter" placeholder="按 OID / 值过滤…" spellcheck="false" /></label>
      </div>
      <table class="data walk-table">
        <thead>
          <tr><th class="th-oid">OID</th><th class="th-type">类型</th><th>值</th></tr>
        </thead>
        <tbody>
          <tr v-for="row in pagedRows" :key="row.oid">
            <td class="td-oid"><code class="oid-code" :title="row.oid" @click="copyOID(row.oid)">{{ row.oid }}</code></td>
            <td class="td-type hint">{{ row.type }}</td>
            <td class="td-value" :title="row.value">{{ row.value || '—' }}</td>
          </tr>
          <tr v-if="!filtered.length"><td colspan="3" class="hint">无匹配过滤条件的行</td></tr>
        </tbody>
      </table>
      <Pagination v-model:page="listPage" :total="filtered.length" :page-size="WALK_PAGE_SIZE" />
    </div>
    <div v-else-if="searched && !running && !error" class="panel"><p class="hint">该子树未返回任何行</p></div>
  </div>
</template>

<style scoped>
/* 参数工具条：与发现页 scan-row 同构 */
.walk-row {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: flex-end;
}
/* field 全局自带 margin-bottom: 13px，底部对齐时会把输入框抬高——同 scan-row 置零 */
.walk-row .field {
  margin-bottom: 0;
}
.adhoc-row {
  margin-top: 12px;
}
.walk-field-dev {
  width: 280px;
}
.walk-field-oid {
  flex: 1;
  min-width: 220px;
}
.walk-field-host {
  flex: 2 1 200px;
}
.walk-field-ver {
  width: 150px;
}
.walk-field-cred {
  flex: 1 1 160px;
}
.walk-field-xs {
  width: 110px;
}
.adhoc-hint {
  margin: 10px 0 0;
}
.error-text {
  margin: 10px 0 0;
}
/* 结果区 */
.result-head {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 14px;
}
.result-head h3 {
  margin: 0;
}
.walk-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  font-size: 13px;
}
.walk-field-filter {
  width: 220px;
}
.walk-table .td-oid {
  width: 42%;
}
.oid-code {
  cursor: pointer;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  color: var(--text-dim);
}
.oid-code:hover {
  color: var(--accent, var(--text));
}
.td-type {
  width: 110px;
  white-space: nowrap;
}
.td-value {
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  max-width: 0;
  width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 移动端：参数行纵向堆叠 */
@media (max-width: 768px) {
  .walk-field-dev,
  .walk-field-oid,
  .walk-field-host,
  .walk-field-ver,
  .walk-field-cred,
  .walk-field-xs,
  .walk-field-filter {
    width: 100%;
  }
}
</style>
