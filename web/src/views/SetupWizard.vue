<script setup>
// 安装向导（setup-wizard）：hub 数据库不可用时 :8090 进入安装模式，
// 引导填写数据库连接 → 测试 → 安装（迁移 + 配置落盘 data/hub.env）→ 热初始化
// 进入正式服务。对齐 Zabbix 安装向导语义；安装完成后本页呈锁定态并跳登录页。
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'

// 本页独立于登录态体系，fetch 直连（带 CSRF 头，与 api/index.js 同约定）。
async function setupFetch(path, options = {}) {
  const resp = await fetch(path, {
    headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'go-mon' },
    ...options,
  })
  const body = await resp.json().catch(() => ({}))
  return { status: resp.status, body }
}

const step = ref('welcome') // welcome | form | installing | done
const loading = ref(true)
const status = ref(null)
const lastError = ref('')

// status 响应形态校验：安装完成（handler 已切换）后本 API 可能落入 SPA fallback
// 返回 HTML 200——非 JSON 结构一律按「已完成安装」处理。
function isStatusBody(body) {
  return body && typeof body.installed === 'boolean'
}
const form = reactive({ host: '127.0.0.1', port: 5432, db: 'go-mon', user: 'go-mon', password: '', sslmode: 'disable' })
const adminPassword = ref('')
const adminPassword2 = ref('')
const testing = ref(false)
const installing = ref(false)
const testResult = ref(null) // { ok, stage, error }
const installError = ref('')
// 安装进度阶段展示（install 返回 ok 后轮询 status，404 = handler 已切换）
const progress = ref('') // migrating | config | starting
let pollTimer = null

const stageText = {
  connect: '无法连接数据库主机：请确认地址、端口与防火墙',
  auth: '认证失败：用户名或密码错误（或用户不存在）',
  extension: '缺少 timescaledb 扩展权限（需使用 timescale/timescaledb:latest-pg18 镜像或授权安装扩展）',
}

const passwordHint = computed(() => {
  const p = status.value?.prefill
  if (p?.fromEnv && p?.hasPassword) return '已从环境变量读取，留空沿用'
  return ''
})

onMounted(async () => {
  const { status: code, body } = await setupFetch('/api/setup/status')
  if (code === 404 || !isStatusBody(body)) {
    // 安装已完成（API 已随热初始化下线）：呈锁定态并跳登录页。
    step.value = 'done'
    loading.value = false
    setTimeout(() => (location.href = '/login'), 1200)
    return
  }
  if (code === 200) {
    status.value = body
    lastError.value = body.lastError || ''
    const p = body.prefill || {}
    if (p.fromEnv) {
      form.host = p.host || form.host
      form.port = p.port || form.port
      form.db = p.db || form.db
      form.user = p.user || form.user
      form.sslmode = p.sslmode || form.sslmode
    }
  }
  loading.value = false
})

onBeforeUnmount(() => clearTimeout(pollTimer))

function startForm() {
  testResult.value = null
  step.value = 'form'
}

async function runTest() {
  testing.value = true
  testResult.value = null
  const { body } = await setupFetch('/api/setup/test', { method: 'POST', body: JSON.stringify(form) })
  testing.value = false
  testResult.value = body
}

async function runInstall() {
  if (adminPassword.value.length < 8) {
    installError.value = 'admin 密码至少 8 位'
    return
  }
  if (adminPassword.value !== adminPassword2.value) {
    installError.value = '两次输入的密码不一致'
    return
  }
  installError.value = ''
  installing.value = true
  progress.value = 'migrating'
  step.value = 'installing'
  const { status: code, body } = await setupFetch('/api/setup/install', {
    method: 'POST',
    body: JSON.stringify({ ...form, adminPassword: adminPassword.value }),
  })
  if (code !== 200) {
    installing.value = false
    step.value = 'form'
    installError.value = body?.error || '安装失败'
    return
  }
  // 服务端热初始化进行中：轮询 status 直到 404（handler 已切换为正式服务）。
  progress.value = 'starting'
  pollTimer = setTimeout(pollServing, 1000)
}

async function pollServing() {
  const { status: code, body } = await setupFetch('/api/setup/status')
  if (code === 404 || !isStatusBody(body)) {
    step.value = 'done'
    setTimeout(() => (location.href = '/login'), 1500)
    return
  }
  pollTimer = setTimeout(pollServing, 1000)
}

const progressText = { migrating: '正在创建数据库结构…', starting: '正在启动 hub 服务…' }
</script>

<template>
  <div class="setup-page">
    <div class="setup-card">
      <div class="setup-logo"><span class="logo-badge">G</span><h1>go-mon 安装向导</h1></div>

      <div v-if="loading" class="muted">加载中…</div>

      <!-- 步骤 1：欢迎与环境自检 -->
      <template v-else-if="step === 'welcome'">
        <p class="desc">
          检测到 hub 尚未连接数据库{{ lastError ? '（' + lastError + '）' : '' }}，
          请按引导完成数据库配置。安装完成后配置将保存到 <code>data/hub.env</code>，
          服务在当前进程内直接启动，无需重启。
        </p>
        <div class="check-list">
          <div class="check-item ok">hub 服务运行中</div>
          <div class="check-item" :class="status?.fromEnv ? 'ok' : ''">
            {{ status?.fromEnv ? '检测到环境变量 DSN（表单将预填，密码不回显）' : '未检测到数据库配置（需手动填写）' }}
          </div>
          <div class="check-item" :class="lastError ? 'bad' : ''">
            数据库连接{{ lastError ? '失败：' + lastError : '待配置' }}
          </div>
        </div>
        <button class="setup-btn" @click="startForm">开始配置</button>
      </template>

      <!-- 步骤 2：连接表单 + admin 密码 -->
      <template v-else-if="step === 'form'">
        <div class="form-grid">
          <label>主机</label>
          <input v-model="form.host" autocomplete="off" placeholder="127.0.0.1" />
          <label>端口</label>
          <input v-model.number="form.port" type="number" min="1" max="65535" />
          <label>数据库名</label>
          <input v-model="form.db" autocomplete="off" />
          <label>用户名</label>
          <input v-model="form.user" autocomplete="off" />
          <label>密码</label>
          <div>
            <input v-model="form.password" type="password" autocomplete="new-password"
              :placeholder="passwordHint || '数据库密码'" />
            <div v-if="passwordHint" class="hint">{{ passwordHint }}</div>
          </div>
          <label>SSL 模式</label>
          <select v-model="form.sslmode">
            <option value="disable">disable（本机/内网明文）</option>
            <option value="prefer">prefer</option>
            <option value="require">require</option>
            <option value="verify-ca">verify-ca</option>
            <option value="verify-full">verify-full</option>
          </select>
        </div>

        <div class="divider">初始管理员账号</div>
        <div class="form-grid">
          <label>admin 密码</label>
          <div>
            <input v-model="adminPassword" type="password" autocomplete="new-password" placeholder="至少 8 位" />
          </div>
          <label>确认密码</label>
          <input v-model="adminPassword2" type="password" autocomplete="new-password" />
        </div>

        <div v-if="testResult && !testResult.ok" class="alert bad">
          {{ testResult.error || stageText[testResult.stage] || '连接失败' }}
        </div>
        <div v-if="testResult?.ok" class="alert ok">连接测试通过（timescaledb 扩展可用）</div>
        <div v-if="installError" class="alert bad">{{ installError }}</div>

        <div class="btn-row">
          <button class="setup-btn ghost" :disabled="testing" @click="runTest">
            {{ testing ? '测试中…' : '测试连接' }}
          </button>
          <button class="setup-btn" :disabled="testing || !testResult?.ok || !adminPassword"
            title="需先通过连接测试并设置 admin 密码" @click="runInstall">
            执行安装
          </button>
        </div>
        <p class="hint">安装将执行数据库迁移（幂等）并把连接信息写入 data/hub.env（0600）。</p>
      </template>

      <!-- 步骤 3：安装进度 -->
      <template v-else-if="step === 'installing'">
        <div class="spinner"></div>
        <p class="desc">{{ progressText[progress] || '安装进行中…' }}</p>
      </template>

      <!-- 完成/锁定态 -->
      <template v-else-if="step === 'done'">
        <div class="alert ok">安装完成，正在进入系统…</div>
        <p class="hint">若无自动跳转，请前往 <a href="/login">登录页</a>。</p>
      </template>
    </div>
  </div>
</template>

<style scoped>
.setup-page {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: linear-gradient(180deg, var(--bg) 0%, var(--bg-deep) 100%);
}
.setup-card {
  width: 100%;
  max-width: 560px;
  background: var(--glass-panel);
  border: 1px solid var(--glass-border);
  border-radius: 16px;
  padding: 32px;
  backdrop-filter: blur(24px);
  box-shadow: 0 24px 60px rgba(0, 0, 0, 0.35);
}
.setup-logo { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; }
.setup-logo h1 { font-size: 20px; font-weight: 700; margin: 0; color: var(--text); }
.logo-badge {
  width: 36px; height: 36px; border-radius: 10px; display: flex; align-items: center; justify-content: center;
  background: var(--accent); color: #fff; font-weight: 800; font-size: 18px;
  box-shadow: 0 0 16px var(--accent-soft);
}
.desc { color: var(--text-dim); font-size: 13.5px; line-height: 1.7; }
code { background: var(--bg-input); padding: 1px 5px; border-radius: 4px; font-size: 12px; }
.check-list { margin: 16px 0 20px; display: flex; flex-direction: column; gap: 8px; }
.check-item {
  padding: 9px 12px; border-radius: 8px; font-size: 13px; color: var(--text-dim);
  background: var(--bg-input); border: 1px solid var(--border);
}
.check-item.ok { color: var(--ok); border-color: color-mix(in srgb, var(--ok) 35%, transparent); }
.check-item.bad { color: #ff6b6b; border-color: color-mix(in srgb, #ff6b6b 35%, transparent); }
.form-grid {
  display: grid; grid-template-columns: 96px 1fr; gap: 10px 12px; align-items: start; margin: 14px 0;
}
.form-grid label { font-size: 13px; color: var(--text-dim); padding-top: 8px; }
.form-grid input, .form-grid select {
  width: 100%; box-sizing: border-box; padding: 8px 10px; border-radius: 8px; font-size: 13.5px;
  background: var(--bg-input); border: 1px solid var(--border); color: var(--text);
}
.form-grid input:focus, .form-grid select:focus { outline: none; border-color: var(--accent); }
.divider {
  margin: 18px 0 6px; font-size: 12px; font-weight: 600; color: var(--text-dim);
  text-transform: uppercase; letter-spacing: 0.5px;
}
.hint { font-size: 12px; color: var(--text-dim); margin-top: 4px; }
.alert {
  margin: 12px 0; padding: 10px 12px; border-radius: 8px; font-size: 13px;
}
.alert.ok { color: var(--ok); background: var(--ok-soft); border: 1px solid color-mix(in srgb, var(--ok) 35%, transparent); }
.alert.bad { color: #ff6b6b; background: rgba(255, 107, 107, 0.1); border: 1px solid rgba(255, 107, 107, 0.35); }
.btn-row { display: flex; gap: 10px; margin-top: 16px; }
.setup-btn {
  flex: 1; padding: 10px 16px; border-radius: 10px; border: none; cursor: pointer;
  background: var(--accent); color: #fff; font-size: 14px; font-weight: 600;
  transition: filter 0.15s, transform 0.15s;
}
.setup-btn:hover:not(:disabled) { filter: brightness(1.1); }
.setup-btn:active:not(:disabled) { transform: scale(0.98); }
.setup-btn:disabled { opacity: 0.45; cursor: not-allowed; }
.setup-btn.ghost { background: var(--bg-input); color: var(--text); border: 1px solid var(--border-strong); }
.muted { color: var(--text-dim); font-size: 13px; }
.spinner {
  width: 28px; height: 28px; margin: 12px auto; border-radius: 50%;
  border: 3px solid var(--bg-muted); border-top-color: var(--accent);
  animation: spin 0.8s linear infinite;
}
@keyframes spin { to { transform: rotate(360deg); } }
</style>
