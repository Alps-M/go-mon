<script setup>
// TopoIcons.vue：拓扑图标管理（系统设置 → 拓扑图标管理）。
// 预设图标只读展示；导入图标支持上传（png/jpeg/webp/gif/svg/ico ≤512KB，同名覆盖）、
// 编辑（名称/分类，改名后使用该图标的节点由后端级联同步）与删除，
// 删除后使用该图标的拓扑节点回退为状态圆点。导入图标按分类分组展示（未分类排最后）。
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/index.js'
import { auth } from '../store/auth.js'
import { PRESET_TOPO_ICONS, resolveTopoIcon, iconFileToBase64 } from '../topoIcons.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import Dialog from '../components/Dialog.vue'
import Hint from '../components/Hint.vue'

const canManage = computed(() => auth.hasPerm('topology:manage'))
const icons = ref([]) // 导入图标 [{ id, name, category, content_type, data }]
const loading = ref(true)
const error = ref('')
const uploading = ref(false)
const fileInput = ref(null)
const editDlg = ref(null) // { id, name, category } 非空 = 编辑对话框打开
const saving = ref(false)

async function load() {
  loading.value = true
  error.value = ''
  try {
    icons.value = await api.topoIcons()
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

// groupedIcons 导入图标按分类分组（未分类排最后）；仅一组时模板里不渲染分类标题。
const groupedIcons = computed(() => {
  const byCat = new Map()
  for (const ic of icons.value) {
    const cat = (ic.category || '').trim() || '未分类'
    if (!byCat.has(cat)) byCat.set(cat, [])
    byCat.get(cat).push(ic)
  }
  const cats = [...byCat.keys()].filter((c) => c !== '未分类').sort((a, b) => a.localeCompare(b, 'zh'))
  if (byCat.has('未分类')) cats.push('未分类')
  return cats.map((name) => ({ name, items: byCat.get(name) }))
})

// 分类输入建议：常用分类 ∪ 已有分类（去重）
const categorySuggestions = computed(() => {
  const base = ['交换机', '路由器', '服务器', '防火墙', '无线', '其他']
  const existing = icons.value.map((ic) => (ic.category || '').trim()).filter(Boolean)
  return [...new Set([...base, ...existing])]
})

async function onFile(e) {
  const file = e.target.files?.[0]
  e.target.value = '' // 允许重复选择同一文件
  if (!file) return
  uploading.value = true
  try {
    const payload = await iconFileToBase64(file)
    await api.createTopoIcon(payload) // 同名直接覆盖（后端 UPSERT）
    toast.success(`图标「${payload.name}」已导入`)
    await load()
  } catch (err) {
    toast.error(err.message)
  } finally {
    uploading.value = false
  }
}

function openEdit(ic) {
  editDlg.value = { id: ic.id, name: ic.name, category: ic.category || '' }
}

async function saveEdit() {
  const dlg = editDlg.value
  if (!dlg) return
  const name = dlg.name.trim()
  if (!name) {
    toast.error('图标名称必填')
    return
  }
  saving.value = true
  try {
    await api.updateTopoIcon(dlg.id, { name, category: dlg.category.trim() })
    toast.success('图标已更新')
    editDlg.value = null
    await load()
  } catch (e) {
    toast.error(e.message)
  } finally {
    saving.value = false
  }
}

async function remove(ic) {
  if (!await confirm({ title: '删除图标', message: `删除导入图标「${ic.name}」？使用它的拓扑节点将回退为状态圆点。`, danger: true, confirmText: '删除' })) return
  try {
    await api.deleteTopoIcon(ic.id)
    toast.success('图标已删除')
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

onMounted(() => {
  if (canManage.value) load()
  else loading.value = false
})
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>拓扑图标管理</h1>
      <button v-if="canManage" :disabled="uploading" @click="fileInput?.click()">{{ uploading ? '导入中…' : '导入图标' }}</button>
      <input ref="fileInput" type="file" accept=".png,.jpg,.jpeg,.webp,.gif,.svg,.ico,image/*" hidden @change="onFile" />
    </div>
    <p v-if="!canManage" class="error-text">当前账号没有拓扑管理权限（topology:manage）</p>
    <p v-else-if="error" class="error-text">{{ error }}</p>

    <template v-if="canManage">
      <!-- 预设图标：只读展示（系统内置，免管理） -->
      <div class="panel icon-section">
        <h2>预设图标<Hint>系统内置的 lucide 线性风格图标，编辑拓扑时在「元素属性 → 设备图标」中直接选用，无需维护。</Hint></h2>
        <div class="icon-grid">
          <div v-for="p in PRESET_TOPO_ICONS" :key="p.name" class="icon-cell preset">
            <img :src="resolveTopoIcon(p.name)" :alt="p.label" />
            <span class="icon-name" :title="p.name">{{ p.label }}</span>
          </div>
        </div>
      </div>

      <!-- 导入图标：按分类分组 + 编辑/删除 -->
      <div class="panel icon-section">
        <h2>导入图标<Hint>png / jpeg / webp / gif / svg / ico，单个 ≤512KB；同名自动覆盖。删除后使用该图标的节点将回退为状态圆点。</Hint></h2>
        <div v-if="loading" class="hint" style="padding: 8px 0">加载中…</div>
        <template v-else-if="icons.length">
          <div v-for="g in groupedIcons" :key="g.name" class="cat-block">
            <div v-if="groupedIcons.length > 1" class="cat-head">
              <span class="cat-name">{{ g.name }}</span>
              <span class="cat-count">{{ g.items.length }}</span>
            </div>
            <div class="icon-grid">
              <div v-for="ic in g.items" :key="ic.id" class="icon-cell">
                <img :src="`data:${ic.content_type};base64,${ic.data}`" :alt="ic.name" />
                <span class="icon-name" :title="ic.name">{{ ic.name }}</span>
                <button v-if="canManage" class="icon-edit" title="编辑名称/分类" @click="openEdit(ic)">✎</button>
                <button class="icon-del" title="删除图标" @click="remove(ic)">×</button>
              </div>
            </div>
          </div>
        </template>
        <p v-else class="hint empty-hint">暂无导入图标——点击右上「导入图标」上传，导入后在拓扑元素属性中选用。</p>
      </div>
    </template>

    <!-- 编辑对话框（统一 Dialog 组件，D-6）：名称 + 分类（datalist 提供建议）；提交按钮经 form 属性关联 -->
    <Dialog :open="!!editDlg" title="编辑图标" @close="editDlg = null">
      <form id="icon-edit-form" novalidate @submit.prevent="saveEdit">
        <label class="field"><span>名称<Hint>修改名称后，使用该图标的拓扑节点会自动同步为新名称。</Hint></span><input v-model="editDlg.name" required maxlength="100" placeholder="图标名称" /></label>
        <label class="field"><span>分类</span><input v-model="editDlg.category" list="topo-icon-cat" maxlength="50" placeholder="选填，如：交换机" /></label>
        <datalist id="topo-icon-cat">
          <option v-for="c in categorySuggestions" :key="c" :value="c" />
        </datalist>
      </form>
      <template #actions>
        <button type="button" @click="editDlg = null">取消</button>
        <button type="submit" form="icon-edit-form" class="primary" style="margin-left: 8px" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
.icon-section { padding: 14px 16px 16px; margin-bottom: 14px; }
.icon-section h2 { margin: 0 0 4px; font-size: 14px; }
.icon-section .hint { margin: 0 0 12px; }
.icon-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(110px, 1fr)); gap: 10px; }
.icon-cell {
  position: relative;
  display: flex; flex-direction: column; align-items: center; gap: 6px;
  padding: 14px 8px 10px;
  border: 1px solid var(--border); border-radius: calc(var(--radius) - 4px);
  background: var(--bg-input);
  transition: border-color 0.12s;
}
.icon-cell:hover { border-color: var(--accent); }
.icon-cell img { width: 38px; height: 38px; object-fit: contain; }
.icon-name { max-width: 100%; font-size: 11.5px; color: var(--text-dim); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.icon-del {
  position: absolute; top: 5px; right: 5px;
  width: 20px; height: 20px; padding: 0; line-height: 18px;
  border-radius: 50%; border: none;
  background: var(--bg-muted); color: var(--err);
  font-size: 14px; cursor: pointer; opacity: 0; transition: opacity 0.12s;
}
.icon-edit {
  position: absolute; top: 5px; right: 27px;
  width: 20px; height: 20px; padding: 0; line-height: 16px;
  border-radius: 50%; border: none;
  background: var(--bg-muted); color: var(--text-dim);
  font-size: 11px; cursor: pointer; opacity: 0; transition: opacity 0.12s;
}
.icon-cell:hover .icon-del, .icon-cell:hover .icon-edit { opacity: 1; }
.icon-del:hover { background: color-mix(in srgb, var(--err) 14%, transparent); }
.icon-edit:hover { background: color-mix(in srgb, var(--accent) 14%, transparent); color: var(--text); }
/* 分类分组标题行 */
.cat-block { margin-bottom: 14px; }
.cat-block:last-child { margin-bottom: 0; }
.cat-head { display: flex; align-items: baseline; gap: 6px; margin: 0 0 8px; }
.cat-name { font-size: 12.5px; font-weight: 600; color: var(--text-dim); }
.cat-count { font-size: 11px; color: var(--text-dim); opacity: 0.7; }
.empty-hint { padding: 12px 0 4px; }
</style>
