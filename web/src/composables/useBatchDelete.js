// useBatchDelete：Zabbix 风格列表批量管理（表头全选 + 行复选 + 批量删除）。
// 复用各页面现有单删接口前端循环调用；内置/受保护对象复选框禁用不可选；
// 全选仅覆盖当前可见（已过滤）列表；部分失败时逐条汇报首个错误。
// 返回的均为 ref/computed，页面需解构后供模板直接使用。
import { computed, ref } from 'vue'
import { confirm } from '../components/confirm.js'
import { toast } from '../toast.js'

export function useBatchDelete({ items, keyOf, labelOf, isProtected, removeOne, reload, confirmTitle = '批量删除确认', note = '' }) {
  const selected = ref(new Set())

  // 当前可见且可删除（非内置保护）的条目
  const selectableItems = computed(() => (items.value || []).filter((it) => !isProtected(it)))

  // 计数与目标均取"当前可见列表 ∩ 已选"——外部删除/过滤导致的失效键自动失效
  const selectedCount = computed(() =>
    (items.value || []).filter((it) => !isProtected(it) && selected.value.has(keyOf(it))).length)

  const allChecked = computed(() =>
    selectableItems.value.length > 0 && selectableItems.value.every((it) => selected.value.has(keyOf(it))))
  const someChecked = computed(() =>
    selectableItems.value.some((it) => selected.value.has(keyOf(it))))

  function toggleAll() {
    selected.value = allChecked.value ? new Set() : new Set(selectableItems.value.map(keyOf))
  }

  function toggleSelect(item) {
    const k = keyOf(item)
    const next = new Set(selected.value)
    if (next.has(k)) next.delete(k)
    else next.add(k)
    selected.value = next
  }

  function clearSelection() {
    selected.value = new Set()
  }

  async function batchRemove() {
    const targets = (items.value || []).filter((it) => !isProtected(it) && selected.value.has(keyOf(it)))
    if (targets.length === 0) return
    const names = targets.slice(0, 5).map(labelOf).join('、')
    const more = targets.length > 5 ? ` 等 ${targets.length} 项` : ''
    if (!await confirm({
      title: confirmTitle,
      message: `删除 ${names}${more}？${note}`,
      confirmText: '全部删除',
      danger: true,
    })) return
    let ok = 0
    const failed = []
    for (const t of targets) {
      try {
        await removeOne(t)
        ok++
      } catch (e) {
        failed.push(`${labelOf(t)}：${e.message}`)
      }
    }
    if (failed.length === 0) toast.success(`已删除 ${ok} 项`)
    else toast.error(`删除完成：成功 ${ok} 项，失败 ${failed.length} 项（${failed[0]}${failed.length > 1 ? ' 等' : ''}）`)
    clearSelection()
    if (reload) await reload()
  }

  return { selected, selectedCount, allChecked, someChecked, toggleAll, toggleSelect, clearSelection, batchRemove }
}
