<script setup>
// 用户与权限管理页（RBAC，users:manage）：
//   Tab 用户            —— 用户 CRUD + 角色/数据范围/启用状态
//   Tab 角色权限         —— Zabbix 风格角色列表 + 按模块分组的权限复选框编辑
//   Tab 用户组与数据权限 —— 用户组 CRUD/成员管理 + 主体（用户/用户组）对设备组/单设备的 read/rw/deny 授权
// 页面结构对齐 Devices/Alerts：page-head + panel 表格 + dialog 编辑。
// TODO(backend): 设备组级授权接口（GET/PUT /api/users/{id}/scope）就绪后补设备组勾选区。
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api/index.js'
import { auth } from '../store/auth.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import { markInvalidFields } from '../composables/useFormErrors.js'
import StatusToggle from '../components/StatusToggle.vue'
import DropdownSelect from '../components/DropdownSelect.vue'
import Dialog from '../components/Dialog.vue'
import Pagination from '../components/Pagination.vue'

const tab = ref('users') // users | roles | data
const users = ref([])
// 用户列表分页（C-4 前端分页）
const USERS_PAGE_SIZE = 20
const listPage = ref(1)
const pagedUsers = computed(() =>
  users.value.slice((listPage.value - 1) * USERS_PAGE_SIZE, listPage.value * USERS_PAGE_SIZE))
watch(users, () => { listPage.value = 1 })
const roles = ref([])
const error = ref('')
const showForm = ref(false)
const editing = ref(null) // null = 新建；否则为被编辑的用户行
const draft = ref(null)
const saving = ref(false)
const formError = ref('')

const meId = ref(0) // 当前登录用户 id（自己那行：不能改角色/禁用/删除，后端同样 400）

const roleOptions = computed(() => roles.value.map((r) => ({ id: r.id, name: r.name, description: r.description })))

// 所属用户组下拉选项（单选；组角色与数据权限随之继承）
const userGroupDDOptions = computed(() =>
  userGroups.value.map((g) => ({
    value: g.id,
    label: `${g.name}（${g.role || 'viewer'}${g.user_count ? ` · ${g.user_count}人` : ''}）`,
  })))

// DropdownSelect 选项集（统一自定义下拉）
const roleDDOptions = computed(() => [
  ...roleOptions.value.map((r) => ({ value: r.id, label: r.name + (r.description ? ` — ${r.description}` : '') })),
])
const disabledDDOptions = [
  { value: false, label: '启用' },
  { value: true, label: '禁用' },
]
const principalTypeDDOptions = [
  { value: 'usergroup', label: '用户组' },
  { value: 'user', label: '用户' },
]
const principalDDOptions = computed(() => {
  if (dpType.value === 'user') {
    return users.value.map((u) => ({ value: u.id, label: u.username }))
  }
  return userGroups.value.map((g) => ({ value: g.id, label: g.name }))
})
const modeDDOptions = [
  { value: '', label: '无权限' },
  { value: 'read', label: 'read — 只读' },
  { value: 'rw', label: 'rw — 读写' },
  { value: 'deny', label: 'deny — 拒绝' },
]
const isSelf = computed(() => !!editing.value && editing.value.id === meId.value)
const roleName = (id) => roles.value.find((r) => r.id === id)?.name || '-'

// ---- 删除角色（后端 DELETE /api/roles/{id}：内置角色 409、被用户组引用时报错）----
async function removeRole() {
  const r = selectedRole.value
  if (!r || r.builtin) return
  const ok = await confirm({
    title: '删除角色',
    message: `确认删除角色「${r.name}」？引用此角色的用户组会保留但角色关联将失效；删除后不可恢复。`,
    confirmText: '删除',
    danger: true,
  })
  if (!ok) return
  try {
    await api.deleteRole(r.id)
    toast.success(`角色「${r.name}」已删除`)
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function load() {
  error.value = ''
  try {
    const [us, rs, ugs] = await Promise.all([
      api.listUsers(), api.listRoles(), api.listUserGroups().catch(() => []),
    ])
    users.value = us || []
    roles.value = rs || []
    userGroups.value = ugs || []
    // 保持选中角色行与刷新后的数据对齐
    if (selectedRole.value) {
      const again = roles.value.find((r) => r.id === selectedRole.value.id)
      if (again) openRole(again)
    }
  } catch (e) {
    error.value = e.message
  }
}

onMounted(async () => {
  // 无 users:manage 权限时直接提示（导航已隐藏入口，此处兜底直连 URL 的场景）
  if (!auth.hasPerm('users:manage')) {
    error.value = '当前账号没有用户管理权限（users:manage）'
    return
  }
  try {
    meId.value = (await api.me()).user_id || 0
  } catch { meId.value = 0 }
  load()
})

// ---- 用户 CRUD ----

const emptyDraft = () => ({
  username: '',
  password: '',
  role_id: roles.value[0]?.id ?? 0,
  disabled: false,
  group_ids: [], // 所属用户组（Zabbix：用户经组承载数据权限）
})

function openCreate() {
  editing.value = null
  draft.value = emptyDraft()
  formError.value = ''
  showForm.value = true
}

function openEdit(u) {
  editing.value = u
  draft.value = {
    username: u.username,
    password: '',
    role_id: u.role_id,
    disabled: !!u.disabled,
    group_id: (u.groups || [])[0]?.id || 0,
  }
  formError.value = ''
  showForm.value = true
}

async function save() {
  formError.value = ''
  const errors = []
  if (!(draft.value.username || '').trim()) errors.push({ selector: '#u-username', msg: '请填写用户名' })
  if (!editing.value && (draft.value.password || '').length < 8) {
    errors.push({ selector: '#u-password', msg: '密码至少 8 位' })
  }
  if (editing.value && (draft.value.password || '') !== '' && draft.value.password.length < 8) {
    errors.push({ selector: '#u-password', msg: '新密码至少 8 位' })
  }
  if (!draft.value.group_id) {
    errors.push({ selector: '.group-dd', msg: '请选择所属用户组（角色与数据权限由所属组决定）' })
  }
  if (!draft.value.group_id) {
    errors.push({ selector: '.group-dd', msg: '请选择所属用户组（角色与数据权限由所属组决定）' })
  }
  if (errors.length > 0) {
    formError.value = errors[0].msg + (errors.length > 1 ? `（共 ${errors.length} 处待修正）` : '')
    markInvalidFields(errors)
    return
  }
  saving.value = true
  try {
    if (editing.value) {
      const payload = {
        disabled: draft.value.disabled,
        group_ids: [draft.value.group_id],
      }
      if ((draft.value.password || '') !== '') payload.password = draft.value.password
      await api.updateUser(editing.value.id, payload)
      toast.success('用户已更新')
    } else {
      const created = await api.createUser({
        username: draft.value.username.trim(),
        password: draft.value.password,
        role_id: draft.value.role_id,
        group_ids: [draft.value.group_id],
      })
      toast.success('用户已创建')
    }
    showForm.value = false
    await load()
  } catch (e) {
    formError.value = e.message
    markInvalidFields(errors)
  } finally {
    saving.value = false
  }
}

async function toggleDisabled(u) {
  const next = !u.disabled
  try {
    await api.updateUser(u.id, { disabled: next })
    u.disabled = next
    toast.success(next ? `已禁用「${u.username}」` : `已启用「${u.username}」`)
  } catch (e) {
    u.disabled = !next
    toast.error(e.message)
  }
}

async function remove(u) {
  if (!await confirm({ title: '删除用户', message: `删除用户 ${u.username}？`, confirmText: '删除', danger: true })) return
  try {
    await api.deleteUser(u.id)
    toast.success('用户已删除')
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

// ---- 角色权限（Zabbix 风格：角色列表选中 + 按模块分组的复选框编辑）----
// 权限点分组与后端 authz 注册表同步（新增功能时在此追加分组项）
const PERM_GROUPS = [
  { module: '设备', items: [
    { key: 'devices:read', desc: '查看设备与监控数据' },
    { key: 'devices:manage', desc: '设备的增删改、连通性测试、导入导出' },
  ] },
  { module: '拓扑', items: [
    { key: 'topology:read', desc: '查看网络拓扑' },
    { key: 'topology:manage', desc: '拓扑连接的编辑' },
  ] },
  { module: '模板', items: [
    { key: 'templates:read', desc: '查看采集模板与触发器' },
    { key: 'templates:manage', desc: '采集模板与触发器的增删改' },
  ] },
  { module: '告警', items: [
    { key: 'alerts:read', desc: '查看告警规则、事件、渠道与动作' },
    { key: 'alerts:manage', desc: '告警规则/渠道/动作的增删改、测试发送、事件关闭' },
  ] },
  { module: '报表', items: [
    { key: 'reports:send', desc: '报表预览与发送' },
  ] },
  { module: 'Agent', items: [
    { key: 'agents:read', desc: '查看 Agent 列表与状态' },
    { key: 'agents:manage', desc: 'Agent 注册/删除/令牌轮换/主机监控开关' },
  ] },
  { module: '分组', items: [
    { key: 'groups:read', desc: '查看设备分组' },
    { key: 'groups:manage', desc: '设备分组的增删改' },
  ] },
  { module: '宏', items: [
    { key: 'macros:read', desc: '查看全局宏与正则' },
    { key: 'macros:manage', desc: '全局宏与正则的增删改' },
  ] },
  { module: '发现', items: [
    { key: 'discovery:manage', desc: '网段发现与发现设备导入' },
  ] },
  { module: '系统', items: [
    { key: 'settings:manage', desc: '系统设置（保留策略等）' },
    { key: 'users:manage', desc: '用户与角色管理' },
    { key: 'logs:read', desc: '查看操作/Agent/通知日志' },
  ] },
]

const roleTab = ref(0)      // 当前选中角色行（roles 下标）
const roleDraft = ref(null) // { name?, description, permissions: [] }
const roleSaving = ref(false)
const creatingRole = ref(false) // 新建角色模式

const selectedRole = computed(() => roles.value[roleTab.value] || null)

function openRole(r) {
  creatingRole.value = false
  roleTab.value = roles.value.indexOf(r)
  roleDraft.value = {
    description: r.description || '',
    permissions: [...(r.permissions || [])],
  }
}

// 新建角色：进入创建态（名称可填，权限从空白或当前角色复制）
function openCreateRole() {
  creatingRole.value = true
  roleTab.value = -1
  roleDraft.value = {
    name: '',
    description: '',
    permissions: ['devices:read', 'alerts:read', 'groups:read'],
  }
}

async function saveRole() {
  if (roleSaving.value) return
  roleSaving.value = true
  try {
    if (creatingRole.value) {
      if (!(roleDraft.value.name || '').trim()) {
        toast.error('请填写角色名称')
        return
      }
      const res = await api.createRole({
        name: roleDraft.value.name.trim(),
        description: roleDraft.value.description,
        permissions: roleDraft.value.permissions,
      })
      toast.success(`角色「${roleDraft.value.name.trim()}」已创建`)
      await load()
      // 选中新建的角色
      const created = roles.value.find((r) => r.id === res.id)
      if (created) openRole(created)
    } else {
      await api.updateRole(selectedRole.value.id, {
        description: roleDraft.value.description,
        permissions: roleDraft.value.permissions,
      })
      toast.success(`角色「${selectedRole.value.name}」权限已更新`)
      await load()
    }
  } catch (e) {
    toast.error(`保存失败：${e.message}`)
  } finally {
    roleSaving.value = false
  }
}

function togglePerm(key) {
  const list = roleDraft.value.permissions
  const i = list.indexOf(key)
  if (i >= 0) list.splice(i, 1)
  else list.push(key)
}

// 模块级全选/取消
function groupChecked(g) {
  return g.items.every((it) => roleDraft.value.permissions.includes(it.key))
}
function toggleGroup(g) {
  const all = groupChecked(g)
  for (const it of g.items) {
    const i = roleDraft.value.permissions.indexOf(it.key)
    if (all) {
      if (i >= 0) roleDraft.value.permissions.splice(i, 1)
    } else if (i < 0) {
      roleDraft.value.permissions.push(it.key)
    }
  }
}

// ---- 用户组与数据权限（tab data）----
// 左栏：用户组 CRUD + 成员管理；右栏：主体（用户/用户组）对设备组/单设备的 read/rw/deny 授权。
// 授权语义：deny 优先于 read/rw；用户继承所属用户组授权，自身授权作为例外覆盖；
//           admin 角色与 scope=all（全部设备）的用户不受数据面授权限制。
const userGroups = ref([])
const deviceGroups = ref([]) // GET /api/groups → [{ id, name }]
const devices = ref([])      // GET /api/devices → [{ id, name, group_id }]

const selectedGroupId = ref(null)   // 左栏选中高亮
const showGroupForm = ref(false)
const editingGroup = ref(null)      // null = 新建；否则为被编辑的用户组行
const groupDraft = ref({ name: '', description: '' })
const groupMemberDraft = ref([])    // 编辑态：勾选的用户 id 列表（= 组成员）
const memberLoading = ref(false)
const groupSaving = ref(false)
const groupFormError = ref('')

// 数据面授权编辑
const dpType = ref('usergroup') // user | usergroup
const dpId = ref(0)
const dpGroupModes = ref({})    // group_id  → '' | read | rw | deny（'' = 不授权，不提交）
const dpDeviceModes = ref({})   // device_id → 同上
const dpSaving = ref(false)
const dpError = ref('')
let permsSeq = 0 // 主体切换竞态保护：仅采纳最后一次请求的结果

const principalOptions = computed(() =>
  dpType.value === 'user'
    ? users.value.map((u) => ({ id: u.id, name: u.username }))
    : userGroups.value,
)

async function loadDataTab() {
  try {
    const [ugs, dgs, ds] = await Promise.all([api.listUserGroups(), api.listGroups(), api.listDevices()])
    userGroups.value = ugs || []
    deviceGroups.value = dgs || []
    devices.value = ds || []
    // 已选主体时按刷新后的设备组/设备重载授权（覆盖期间新增行的空值场景）
    loadPerms()
  } catch (e) {
    toast.error(e.message)
  }
}

watch(tab, (t) => { if (t === 'data') loadDataTab() })

// ---- 用户组 CRUD ----

function openGroupCreate() {
  selectedGroupId.value = null
  editingGroup.value = { id: 0, name: '', description: '', role_id: 0, user_count: 0 } // 新建态（右侧表单）
  groupDraft.value = { name: '', description: '', roleId: roles.value[0]?.id ?? 0 }
  groupMemberDraft.value = []
  groupFormError.value = ''
  dpError.value = ''
  dpGroupModes.value = {}
  dpDeviceModes.value = {}
}

async function openGroupEdit(g) {
  selectedGroupId.value = g.id
  editingGroup.value = g
  groupDraft.value = { name: g.name, description: g.description || '', roleId: g.role_id || 0 }
  groupFormError.value = ''
  dpError.value = ''
  // 以该组为主体加载数据权限明细（右侧权限网格）
  dpType.value = 'usergroup'
  dpId.value = g.id
  await loadPerms()
  memberLoading.value = true
  groupMemberDraft.value = []
  try {
    const res = await api.getUserGroupMembers(g.id)
    groupMemberDraft.value = [...(res?.user_ids || [])]
  } catch (e) {
    groupFormError.value = `成员加载失败：${e.message}`
  } finally {
    memberLoading.value = false
  }
}


async function removeGroup(g) {
  if (!await confirm({
    title: '删除用户组',
    message: `删除用户组「${g.name}」？组内成员保留，该组的数据授权明细将被删除。`,
    confirmText: '删除',
    danger: true,
  })) return
  try {
    await api.deleteUserGroup(g.id)
    toast.success(`用户组「${g.name}」已删除`)
    if (selectedGroupId.value === g.id) selectedGroupId.value = null
    await loadDataTab()
  } catch (e) {
    toast.error(e.message)
  }
}

// saveGroupInfoAndPerms：右侧表单一体保存（新建=建组+成员+权限；编辑=改组+成员+权限）。
async function saveGroupInfoAndPerms() {
  if (dpSaving.value || groupSaving.value) return
  if (!(groupDraft.value.name || '').trim()) {
    dpError.value = '请填写组名称'
    return
  }
  if (!groupDraft.value.roleId) {
    dpError.value = '请选择组角色'
    return
  }
  dpSaving.value = true
  dpError.value = ''
  try {
    const isNew = !editingGroup.value || editingGroup.value.id === 0
    let gid
    if (isNew) {
      const res = await api.createUserGroup({
        name: groupDraft.value.name.trim(),
        description: groupDraft.value.description || '',
        role_id: groupDraft.value.roleId,
      })
      gid = res.id
    } else {
      gid = editingGroup.value.id
      await api.updateUserGroup(gid, {
        name: groupDraft.value.name.trim(),
        description: groupDraft.value.description || '',
        role_id: groupDraft.value.roleId,
      })
    }
    await api.setUserGroupMembers(gid, [...groupMemberDraft.value])
    const perms = []
    for (const g of deviceGroups.value) {
      const mode = dpGroupModes.value[g.id]
      if (mode) perms.push({ resource_type: 'device_group', resource_id: g.id, mode })
    }
    for (const d of devices.value) {
      const mode = dpDeviceModes.value[d.id]
      if (mode) perms.push({ resource_type: 'device', resource_id: d.id, mode })
    }
    await api.setDataPerms({ principal_type: 'usergroup', principal_id: gid, perms })
    toast.success(`用户组「${groupDraft.value.name.trim()}」已保存`)
    await loadDataTab()
    await load()
    // 选中刚保存的组
    const saved = userGroups.value.find((g) => g.id === gid)
    if (saved) await openGroupEdit(saved)
  } catch (e) {
    dpError.value = e.message
  } finally {
    dpSaving.value = false
  }
}

// ---- 数据面授权 ----

watch(dpType, () => { dpId.value = 0 }) // 切主体类型：重置主体，由下方 watch 统一重新加载
watch([dpType, dpId], () => loadPerms())

function applyPerms(list) {
  const gm = {}
  const dm = {}
  for (const p of list || []) {
    if (p.resource_type === 'device_group') gm[p.resource_id] = p.mode
    else if (p.resource_type === 'device') dm[p.resource_id] = p.mode
  }
  // 未授权的行统一补空串（下拉显示"无权限"，保存时不提交）
  for (const g of deviceGroups.value) if (!(g.id in gm)) gm[g.id] = ''
  for (const d of devices.value) if (!(d.id in dm)) dm[d.id] = ''
  dpGroupModes.value = gm
  dpDeviceModes.value = dm
}

async function loadPerms() {
  if (!dpId.value) {
    dpGroupModes.value = {}
    dpDeviceModes.value = {}
    return
  }
  const seq = ++permsSeq
  try {
    const list = await api.listDataPerms(dpType.value, dpId.value)
    if (seq === permsSeq) applyPerms(list)
  } catch (e) {
    if (seq === permsSeq) toast.error(`授权加载失败：${e.message}`)
  }
}

async function savePerms() {
  if (!dpId.value || dpSaving.value) return
  // 只提交 mode 非空的行；PUT 整体覆盖该主体的授权明细
  const perms = []
  for (const g of deviceGroups.value) {
    const mode = dpGroupModes.value[g.id]
    if (mode) perms.push({ resource_type: 'device_group', resource_id: g.id, mode })
  }
  for (const d of devices.value) {
    const mode = dpDeviceModes.value[d.id]
    if (mode) perms.push({ resource_type: 'device', resource_id: d.id, mode })
  }
  dpSaving.value = true
  try {
    await api.setDataPerms({ principal_type: dpType.value, principal_id: dpId.value, perms })
    toast.success('数据授权已保存')
  } catch (e) {
    toast.error(e.message)
  } finally {
    dpSaving.value = false
  }
}

</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>用户与权限</h1>
      <button v-if="tab === 'users'" class="primary" @click="openCreate">新建用户</button>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>

    <div class="tab-group">
      <button :class="{ on: tab === 'users' }" @click="tab = 'users'">用户</button>
      <button :class="{ on: tab === 'roles' }" @click="tab = 'roles'">角色权限</button>
      <button :class="{ on: tab === 'data' }" @click="tab = 'data'">用户组与数据权限</button>
    </div>

    <!-- 角色权限（Zabbix 风格：左角色列表，右按模块分组的权限复选框） -->
    <div v-if="tab === 'roles'" class="role-layout">
      <div class="panel role-list">
        <div class="role-list-head">
          <h3>角色</h3>
          <button class="primary" @click="openCreateRole">＋ 新建</button>
        </div>
        <div
          v-for="(r, i) in roles"
          :key="r.id"
          class="role-item role-item--slim"
          :class="{ on: !creatingRole && i === roleTab }"
          @click="openRole(r)"
        >
          <span class="role-name">{{ r.name }}</span>
          <span v-if="r.builtin" class="badge dim">内置</span>
          <span class="role-count">{{ (r.permissions || []).includes('*') ? '全部权限' : (r.permissions || []).length + ' 项' }}</span>
        </div>
      </div>

      <!-- 新建角色 -->
      <div v-if="creatingRole && roleDraft" class="panel role-edit">
        <div class="role-head">
          <div class="role-title">
            <b>新建角色</b>
            <span class="hint">共 {{ roleDraft.permissions.length }} 项权限</span>
          </div>
          <button class="primary" :disabled="roleSaving" @click="saveRole">
            {{ roleSaving ? '创建中…' : '创建角色' }}
          </button>
        </div>
        <label class="field"><span>角色名称</span>
          <input v-model="roleDraft.name" placeholder="如：网络组运维" />
        </label>
        <label class="field"><span>描述</span>
          <input v-model="roleDraft.description" placeholder="角色说明（如：仅设备与告警）" />
        </label>
        <div class="perm-grid">
          <div v-for="g in PERM_GROUPS" :key="g.module" class="perm-card">
            <div class="perm-card-head">
              <label class="check-inline perm-module">
                <input type="checkbox" :checked="groupChecked(g)" @change="toggleGroup(g)" />
                <b>{{ g.module }}</b>
              </label>
              <span class="hint">{{ g.items.filter((it) => roleDraft.permissions.includes(it.key)).length }}/{{ g.items.length }}</span>
            </div>
            <div v-for="it in g.items" :key="it.key" class="perm-row">
              <label class="check-inline">
                <input type="checkbox" :checked="roleDraft.permissions.includes(it.key)" @change="togglePerm(it.key)" />
                <span class="perm-desc">{{ it.desc }}</span>
              </label>
            </div>
          </div>
        </div>
      </div>

      <!-- 编辑已有角色 -->
      <div v-if="!creatingRole && selectedRole && roleDraft" class="panel role-edit">
        <div class="role-head">
          <div class="role-title">
            <b class="mono">{{ selectedRole.name }}</b>
            <span v-if="selectedRole.builtin" class="badge dim">内置角色</span>
            <span class="hint">共 {{ roleDraft.permissions.length }} 项权限</span>
          </div>
          <div style="display: flex; gap: 8px">
            <button v-if="!selectedRole.builtin" class="danger" :disabled="roleSaving" @click="removeRole">删除角色</button>
            <button class="primary" :disabled="roleSaving" @click="saveRole">
              {{ roleSaving ? '保存中…' : '保存权限' }}
            </button>
          </div>
        </div>
        <label class="field"><span>描述</span>
          <input v-model="roleDraft.description" placeholder="角色说明（如：网络组运维，仅设备与告警）" />
        </label>
        <p class="hint" style="margin-top: -6px">
          权限按模块分组勾选；内置角色可调权限集但名称不可改。权限点由后端注册表统一定义，新增功能自动出现。
        </p>
        <div class="perm-grid">
          <div v-for="g in PERM_GROUPS" :key="g.module" class="perm-card">
            <div class="perm-card-head">
              <label class="check-inline perm-module">
                <input type="checkbox" :checked="groupChecked(g)" @change="toggleGroup(g)" />
                <b>{{ g.module }}</b>
              </label>
              <span class="hint">{{ g.items.filter((it) => roleDraft.permissions.includes(it.key)).length }}/{{ g.items.length }}</span>
            </div>
            <div v-for="it in g.items" :key="it.key" class="perm-row">
              <label class="check-inline">
                <input type="checkbox" :checked="roleDraft.permissions.includes(it.key)" @change="togglePerm(it.key)" />
                <span class="perm-desc">{{ it.desc }}</span>
              </label>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 用户组与数据权限（Zabbix User groups + Host group permissions 风格）：左用户组列表，右主体数据面授权 -->
    <div v-if="tab === 'data'" class="role-layout">
      <!-- 左：用户组列表（选中即编辑该组的数据权限） -->
      <div class="panel role-list">
        <div class="role-list-head">
          <h3>用户组</h3>
          <button class="primary" @click="openGroupCreate">＋ 新建</button>
        </div>
        <div
          v-for="g in userGroups"
          :key="g.id"
          class="role-item"
          :class="{ on: selectedGroupId === g.id }"
          @click="openGroupEdit(g)"
        >
          <div class="role-line">
            <span class="role-name">{{ g.name }}</span>
            <span class="role-count">{{ g.user_count || 0 }}人</span>
          </div>
          <div class="role-line2">
            <span class="badge dim">{{ g.role || 'viewer' }}</span>
          </div>
        </div>
        <p v-if="(userGroups || []).length === 0" class="hint">尚无用户组，点击右上角创建。</p>
      </div>

      <!-- 右：选中用户组的编辑面板（信息/成员/设备组权限网格） -->
      <div v-if="editingGroup && groupDraft" class="panel role-edit">
        <div class="role-head">
          <div class="role-title">
            <b>{{ editingGroup.name }}</b>
            <span class="hint">{{ editingGroup.user_count }} 成员</span>
          </div>
          <span class="hint">{{ editingGroup.id === 0 ? '新建模式：填写后点击底部保存' : (editingGroup.user_count || 0) + ' 成员' }}</span>
        </div>
        <label class="field"><span>组名称</span>
          <input v-model="groupDraft.name" placeholder="如：网络组运维" />
        </label>
        <label class="field"><span>组角色（成员的功能权限）</span>
          <DropdownSelect
            v-model="groupDraft.roleId"
            :options="roleDDOptions"
            placeholder="选择角色"
          />
        </label>
        <label class="field"><span>描述</span>
          <input v-model="groupDraft.description" placeholder="组说明" />
        </label>

        <h4 class="dp-sub">组成员（勾选 = 加入本组，继承组的数据权限）</h4>
        <div class="member-grid">
          <label v-for="u in users" :key="u.id" class="check-inline">
            <input type="checkbox" :value="u.id" v-model="groupMemberDraft" />
            <span class="mono">{{ u.username }}</span>
          </label>
        </div>

        <h4 class="dp-sub">设备组权限（对组内成员生效）</h4>
        <table class="data">
          <thead>
            <tr><th>设备组</th><th style="width: 170px">模式</th></tr>
          </thead>
          <tbody>
            <tr v-for="g in deviceGroups" :key="'g' + g.id">
              <td class="mono">{{ g.name }}</td>
              <td>
                <DropdownSelect v-model="dpGroupModes[g.id]" :options="modeDDOptions" placeholder="请选择" style="width: 150px" />
              </td>
            </tr>
            <tr v-if="deviceGroups.length === 0"><td colspan="2" class="hint">尚无设备组（在「配置 → 数据保留」侧无法创建；设备分组由设备表单选择）。</td></tr>
          </tbody>
        </table>

        <h4 class="dp-sub">单设备例外（覆盖所在设备组的权限）</h4>
        <table class="data">
          <thead>
            <tr><th>设备</th><th style="width: 170px">模式</th></tr>
          </thead>
          <tbody>
            <tr v-for="d in devices" :key="'d' + d.id">
              <td class="mono">{{ d.name }}</td>
              <td>
                <DropdownSelect v-model="dpDeviceModes[d.id]" :options="modeDDOptions" placeholder="请选择" style="width: 150px" />
              </td>
            </tr>
          </tbody>
        </table>

        <p class="hint" style="margin-top: 8px">
          deny 优先于 read/rw；组内成员继承以上全部授权。用户个人例外（如某成员额外可见其它设备）在
          「用户」tab 编辑该用户时通过所属组+个人明细组合实现（个人明细主体=user 的 API 已就绪，UI 后续开放）。
        </p>
        <div class="role-actions">
          <p v-if="dpError || groupFormError" class="error-banner">{{ dpError || groupFormError }}</p>
          <button class="primary" :disabled="dpSaving || groupSaving" @click="saveGroupInfoAndPerms">
            {{ dpSaving || groupSaving ? '保存中…' : '保存组信息、成员与数据权限' }}
          </button>
        </div>
      </div>
      <div v-else class="panel" style="flex: 1">
        <p class="hint" style="padding: 12px">左侧选择一个用户组，编辑其成员与设备组权限。</p>
      </div>
    </div>

    <!-- 用户列表 -->
    <div v-if="tab === 'users'" class="panel">
      <h3>用户（{{ users.length }}）</h3>
      <table class="data">
        <thead>
          <tr>
            <th>用户名</th><th>角色</th><th>所属用户组</th><th>状态</th><th style="width: 150px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="u in pagedUsers" :key="u.id">
            <td class="mono">{{ u.username }}<span v-if="u.id === meId" class="hint">（我）</span></td>
            <td>{{ roleName(u.role_id) }}</td>
            <td class="wrap">
              <span v-if="(u.groups || []).length === 0" class="hint">—</span>
              <span v-for="g in u.groups || []" :key="g.id" class="badge dim" style="margin-right: 4px">{{ g.name }}</span>
            </td>
            <td>
              <StatusToggle :on="!u.disabled" :name="u.username" size="sm"
                :disabled="u.id === meId" disabled-tip="不能修改自己的启用状态"
                @toggle="toggleDisabled(u)" />
            </td>
            <td>
              <button @click="openEdit(u)">编辑</button>
              <!-- 自己不可删（后端 400），隐藏入口 -->
              <button v-if="u.id !== meId" class="danger" style="margin-left: 6px" @click="remove(u)">删除</button>
            </td>
          </tr>
          <tr v-if="users.length === 0">
            <td colspan="5" class="hint">还没有用户，点击右上角新建。</td>
          </tr>
        </tbody>
      </table>
      <Pagination v-model:page="listPage" :total="users.length" :page-size="USERS_PAGE_SIZE" />
    </div>

    <!-- 新建/编辑用户对话框 -->
    <Dialog :open="showForm" :title="editing ? '编辑用户' : '新建用户'" persistent @close="showForm = false">
      <!-- novalidate：关闭原生校验气泡，统一走本地校验（红框 + 定位 + 汇总条） -->
      <form id="user-form" novalidate @submit.prevent="save">
        <label class="field"><span>用户名</span>
          <input id="u-username" v-model="draft.username" :readonly="!!editing" autocomplete="off" placeholder="登录名" />
        </label>
        <label class="field"><span>{{ editing ? '重置密码（可选）' : '密码（至少 8 位）' }}</span>
          <input id="u-password" v-model="draft.password" type="password" autocomplete="new-password" :placeholder="editing ? '留空 = 不修改' : '至少 8 位'" />
        </label>
        <label class="field"><span>所属用户组（必选）</span>
          <div class="group-dd">
            <DropdownSelect
              v-model="draft.group_id"
              :options="userGroupDDOptions"
              placeholder="选择用户组"
            />
          </div>
          <p class="hint">角色与数据权限均由所属用户组决定（组在「用户组与数据权限」tab 配置）。</p>
        </label>
        <div v-if="!isSelf" class="field">
<span>状态</span>
          <DropdownSelect v-model="draft.disabled" :options="disabledDDOptions" />
        </div>
      </form>
      <template #actions>
        <p v-if="formError" class="error-banner">{{ formError }}</p>
        <button type="button" @click="showForm = false">取消</button>
        <button type="submit" form="user-form" class="primary" style="margin-left: 8px" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </template>
    </Dialog>

    <!-- 新建/编辑用户组对话框（编辑态含成员管理：全部用户勾选 = 加入组） -->
  </div>
</template>

<style scoped>
.tab-group { display: inline-flex; gap: 2px; margin-bottom: 12px; }
.tab-group button { padding: 6px 18px; border-radius: 0; font-size: 13px; }
.tab-group button:first-of-type { border-radius: 8px 0 0 8px; }
.tab-group button:last-of-type { border-radius: 0 8px 8px 0; }
.tab-group button.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); font-weight: 600; }

/* 角色权限（Zabbix 风格）：左角色列表 + 右模块权限卡片 */
.role-layout { display: flex; gap: 12px; align-items: flex-start; }
.role-list { width: 270px; flex: none; padding: 10px; }
.role-list-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 8px; }
.role-list-head h3 { margin: 0; }
.role-list-head button { padding: 4px 12px; font-size: 12px; }
.role-item {
  position: relative;
  padding: 8px 10px 8px 13px;
  border-radius: 8px;
  cursor: pointer;
  margin-bottom: 3px;
  border: 1px solid transparent;
  transition: background 0.12s, border-color 0.12s;
}
.role-item::before {
  content: '';
  position: absolute; left: 0; top: 8px; bottom: 8px;
  width: 3px; border-radius: 2px;
  background: transparent;
  transition: background 0.12s;
}
.role-item:hover { background: var(--bg-hover); }
.role-item.on { background: var(--accent-soft); border-color: color-mix(in srgb, var(--accent) 35%, transparent); }
.role-item.on::before { background: var(--accent); }
.role-line { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
/* 单行紧凑列表项（角色列表）：一行 flex，名称+徽章+计数 */
.role-item--slim { display: flex; align-items: center; gap: 8px; padding: 9px 12px 9px 15px; }
.role-item--slim .role-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.role-item--slim .badge { flex: none; }
.role-item--slim .role-count { flex: none; }
.role-name { font-weight: 600; font-size: 13px; }
.role-count { font-size: 11px; color: var(--text-dim); flex: none; }
.role-line2 { margin-top: 3px; }
.role-line2 .badge { font-size: 10.5px; padding: 1px 7px; }
.role-desc { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.role-edit { flex: 1; min-width: 0; }
.role-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 10px; }
.role-title { display: flex; align-items: center; gap: 8px; }
.role-title .mono { font-size: 15px; }

/* 权限模块双列卡片网格（紧凑，参考 Grafana 角色编辑） */
.perm-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 10px; }
.perm-card { border: 1px solid var(--border-strong); border-radius: 8px; padding: 10px 12px; background: var(--bg-input); }
.perm-row { display: flex; align-items: center; gap: 8px; }
.perm-row .check-inline { display: inline-flex; align-items: center; gap: 8px; margin: 0; }
.perm-card-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 6px; padding-bottom: 6px; border-bottom: 1px solid var(--border); }
.perm-module { display: inline-flex; align-items: center; gap: 8px; margin: 0; }
.perm-card-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 6px; padding-bottom: 6px; border-bottom: 1px solid var(--border); }
.perm-module { font-size: 13px; }
.perm-row { padding: 2px 0 2px 20px; }
.perm-row .perm-desc { font-size: 12.5px; }

/* 用户组与数据权限：复用 role-item/role-list 布局，仅补列表行内小按钮与授权编辑样式 */
.ug-actions { display: inline-flex; gap: 4px; flex: none; margin-left: auto; }
.ug-actions button { height: 22px; padding: 0 8px; font-size: 11.5px; }

/* 成员管理（编辑组对话框内 sub-block）：全部用户勾选网格 */
.sub-block { margin: 4px 0 6px; padding: 12px; border: 1px dashed var(--border-strong); border-radius: 8px; }
.member-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: 6px 10px; }
.check-inline { display: inline-flex; align-items: center; gap: 8px; margin: 0; cursor: pointer; white-space: nowrap; }
/* checkbox 尺寸修复（对齐全局 input[type=checkbox] 兜底，scoped 内显式声明） */
.member-grid input[type="checkbox"] { width: 15px; height: 15px; margin: 0; accent-color: var(--accent); flex: none; }
.member-name { font-size: 12.5px; }

/* 数据面授权：主体选择器 + 设备组/单设备模式下拉 */
.dp-principal { display: flex; gap: 8px; }
.dp-principal .dp-type { width: 150px; flex: none; }
.dp-sub { margin: 14px 0 8px; font-size: 12.5px; color: var(--text-dim); }
/* 下拉显式统一为项目圆角样式（与 .field 内输入框同款：同高度/同圆角/同箭头），
   scoped 特异性确保覆盖任何残留；宽度仅按版面约束 */
.dp-mode { width: 170px; flex: none; }
.dp-principal select, .dp-mode,
.dialog select {
  height: 34px;
  min-height: 34px;
  border-radius: calc(var(--radius) - 3px);
  background: var(--bg-input);
  border: 1px solid var(--border-strong);
  padding: 0 30px 0 11px;
  font-size: 13px;
  color: var(--text);
  cursor: pointer;
  appearance: none;
  -webkit-appearance: none;
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath d='M2 4l4 4 4-4' stroke='%23888' stroke-width='1.5' fill='none' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
  background-repeat: no-repeat;
  background-position: right 10px center;
}
.dp-principal select:focus, .dp-mode:focus, .dialog select:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}
</style>
