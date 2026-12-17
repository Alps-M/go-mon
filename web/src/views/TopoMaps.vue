<script setup>
// TopoMaps.vue：拓扑图列表页（多图管理）。
// 卡片网格（与设备卡片 .device-card 同款视觉语言）+ 新建/编辑/删除；点击卡片进入图视图 /topology/:id。
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/index.js'
import { auth } from '../store/auth.js'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'
import IconGlyph from '../components/IconGlyph.vue'
import Dialog from '../components/Dialog.vue'

const router = useRouter()
const maps = ref([])
const loading = ref(true)
const error = ref('')
const showEdit = ref(false)
const saving = ref(false)
const form = ref({ id: 0, name: '', description: '', width: 1600, height: 900 })

const canManage = computed(() => auth.hasPerm('topology:manage'))

async function load() {
  loading.value = true
  error.value = ''
  try {
    maps.value = await api.topoMaps()
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

function openCreate() {
  form.value = { id: 0, name: '', description: '', width: 1600, height: 900 }
  showEdit.value = true
}

function openEdit(m) {
  form.value = { id: m.id, name: m.name, description: m.description, width: m.width, height: m.height }
  showEdit.value = true
}

async function save() {
  if (!form.value.name.trim()) {
    toast.error('名称不能为空')
    return
  }
  saving.value = true
  try {
    if (form.value.id) {
      await api.updateTopoMap(form.value.id, form.value)
      toast.success('拓扑图已更新')
    } else {
      const created = await api.createTopoMap(form.value)
      toast.success('拓扑图已创建')
      showEdit.value = false
      router.push(`/topology/${created.id}`)
      return
    }
    showEdit.value = false
    await load()
  } catch (e) {
    toast.error(e.message)
  } finally {
    saving.value = false
  }
}

async function remove(m) {
  if (!await confirm({ title: '删除拓扑图', message: `删除「${m.name}」？图内元素与连线一并删除，设备本身不受影响。`, danger: true, confirmText: '删除' })) return
  try {
    await api.deleteTopoMap(m.id)
    toast.success('拓扑图已删除')
    await load()
  } catch (e) {
    toast.error(e.message)
  }
}

function fmtTime(t) {
  if (!t) return '-'
  return new Date(t).toLocaleString('zh-CN', { hour12: false })
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>网络拓扑</h1>
      <button v-if="canManage" class="primary" @click="openCreate">新建拓扑图</button>
    </div>
    <p v-if="error" class="error-text">{{ error }}</p>

    <div v-if="!loading && maps.length === 0" class="panel empty-panel">
      <p class="hint">
        暂无拓扑图<template v-if="canManage">——点击右上「新建拓扑图」创建第一张（Zabbix Map 风格：设备固定摆放、连线可配置实时指标）</template>。
      </p>
    </div>

    <div class="map-grid">
      <div v-for="m in maps" :key="m.id" class="map-card" @click="router.push(`/topology/${m.id}`)">
        <!-- 头部条带与设备卡片同款：muted 背景 + 悬停淡入幽灵操作钮 -->
        <div class="card-head">
          <IconGlyph name="layers" :size="14" class="map-glyph" />
          <span class="card-title">{{ m.name }}</span>
          <span class="spacer" />
          <span v-if="canManage" class="card-actions" @click.stop>
            <button class="icon-btn" title="编辑信息" @click="openEdit(m)"><IconGlyph name="edit" :size="14" /></button>
            <button class="danger icon-btn" title="删除" @click="remove(m)"><IconGlyph name="trash" :size="14" /></button>
          </span>
        </div>
        <div class="map-body">
          <p class="map-desc">{{ m.description || '（无描述）' }}</p>
          <div class="map-meta">
            <span><IconGlyph name="cpu" :size="12" /> {{ m.node_count }} 元素</span>
            <span><IconGlyph name="layers" :size="12" /> {{ m.link_count }} 连线</span>
            <span class="hint">{{ m.width }}×{{ m.height }}</span>
          </div>
          <p class="map-time hint">更新于 {{ fmtTime(m.updated_at) }}</p>
        </div>
      </div>
    </div>

    <!-- 统一 Dialog 组件（D-6）：Esc/遮罩关闭 + 焦点管理 + aria；提交按钮经 form 属性关联 -->
    <Dialog :open="showEdit" :title="form.id ? '编辑拓扑图' : '新建拓扑图'" @close="showEdit = false">
      <form id="map-edit-form" novalidate @submit.prevent="save">
        <label class="field"><span>名称</span><input v-model="form.name" required placeholder="如：核心网拓扑" /></label>
        <label class="field"><span>描述</span><input v-model="form.description" placeholder="选填" /></label>
        <div class="field-row">
          <label class="field"><span>画布宽</span><input v-model.number="form.width" type="number" min="400" max="8000" /></label>
          <label class="field"><span>画布高</span><input v-model.number="form.height" type="number" min="300" max="8000" /></label>
        </div>
        <p class="hint">尺寸仅影响导出与初始视野；元素摆放不受限制。</p>
      </form>
      <template #actions>
        <button type="button" @click="showEdit = false">取消</button>
        <button type="submit" form="map-edit-form" class="primary" style="margin-left: 8px" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </template>
    </Dialog>
  </div>
</template>

<style scoped>
.map-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 16px; }
/* 卡片容器：与设备卡片 .device-card 同构（自绘容器 padding:0，头部条带贴边靠 overflow:hidden 裁切） */
.map-card {
  display: flex;
  flex-direction: column;
  background: var(--bg-panel);
  border-radius: var(--radius);
  overflow: hidden;
  cursor: pointer;
  transition: box-shadow 0.2s;
}
.map-card:hover { box-shadow: var(--shadow-md); }
/* 头部条带：与设备卡片 .card-head 同语言（muted 背景 + 底边框，无手写圆角） */
.card-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 12px;
  background: var(--bg-muted);
  border-bottom: 1px solid var(--border);
}
.map-glyph { color: var(--text-dim); flex: none; }
.card-title { color: var(--text); font-weight: 600; font-size: 14px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.card-head .spacer { flex: 1; }
.card-head .card-actions { display: flex; gap: 2px; opacity: 0; transition: opacity 0.15s; }
.map-card:hover .card-actions { opacity: 1; }
/* 操作钮：与设备卡片同款 26px 幽灵按钮（悬停浅色晕染，危险操作悬停红） */
.card-head .card-actions .icon-btn {
  width: 26px; height: 26px; min-width: 26px; min-height: 26px;
  padding: 0; border-radius: 7px; color: var(--text-dim);
}
.card-head .card-actions .icon-btn svg { display: block; }
.card-head .card-actions .icon-btn:hover {
  color: var(--text); background: color-mix(in srgb, var(--border-strong) 45%, transparent);
  border-color: transparent; transform: none;
}
.card-head .card-actions .danger.icon-btn:hover {
  color: var(--err); background: color-mix(in srgb, var(--err) 14%, transparent);
}
/* 主体：与设备卡片 .card-body 同构（flex 撑开等高，页脚沉底） */
.map-body { padding: 10px 14px 12px; display: flex; flex-direction: column; gap: 8px; flex: 1; }
.map-desc { font-size: 12.5px; color: var(--text-dim); margin: 0; min-height: 18px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.map-meta { display: flex; align-items: center; gap: 12px; font-size: 12.5px; color: var(--text); }
.map-meta span { display: inline-flex; align-items: center; gap: 4px; }
/* 页脚：与设备卡片 .card-foot 同款（虚线分隔 + 沉底） */
.map-time { margin-top: auto; border-top: 1px dashed var(--border); padding-top: 7px; font-size: 11px; }
/* 移动端：与设备卡片一致（单列、内边距收窄、操作钮常显；gap 不覆盖，保持与设备页实际一致） */
@media (max-width: 768px) {
  .map-grid { grid-template-columns: 1fr; }
  .card-head { padding: 8px 10px; }
  .map-body { padding: 10px 12px; }
  .map-card .card-actions { opacity: 1; }
}
.field-row { display: flex; gap: 10px; }
.field-row .field { flex: 1; }
.empty-panel { padding: 24px; text-align: center; }
</style>
