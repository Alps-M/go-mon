import { computed, reactive, ref } from 'vue'

// 全局时间范围状态机（R-2 抽取）：DeviceDetail 与 CardGrid 两份同源实现合一，
// 以设备详情页为基准（预设对齐 Zabbix：5 分钟 ~ 90 天；刷新间隔参考 Zabbix：关/5s/10s/30s/1m/5m）。
// 视图通过 onApply 钩子接线各自的数据加载（如 loadCharts(true) 播放显现动画），
// 通过 storageKey 选择是否持久化预设选择（平铺页持久化，详情页不持久化）。
export const TIME_RANGES = [
  { label: '5分', sec: 300 },
  { label: '15分', sec: 900 },
  { label: '30分', sec: 1800 },
  { label: '1时', sec: 3600 },
  { label: '3时', sec: 10800 },
  { label: '6时', sec: 21600 },
  { label: '12时', sec: 43200 },
  { label: '24时', sec: 86400 },
  { label: '2天', sec: 172800 },
  { label: '7天', sec: 604800 },
  { label: '14天', sec: 1209600 },
  { label: '30天', sec: 2592000 },
  { label: '90天', sec: 7776000 },
]

export const REFRESH_OPTIONS = [
  { label: '不刷新', sec: 0 },
  { label: '5s', sec: 5 },
  { label: '10s', sec: 10 },
  { label: '30s', sec: 30 },
  { label: '1m', sec: 60 },
  { label: '5m', sec: 300 },
]

// unix 秒 → datetime-local 输入框值（本地时区 YYYY-MM-DDTHH:mm）
export function toLocalInput(ts) {
  const d = new Date(ts * 1000)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}T${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

// useTimeRange 返回响应式状态机（reactive 代理，组件可直接读字段/调方法）：
// - rangeSec          预设时间段秒数
// - useCustomRange    是否处于自定义时间段（图表拖选缩放或手动输入）
// - customFrom/To     datetime-local 输入框绑定值
// - currentRangeLabel 胶囊按钮显示文案（「自定义」或预设名）
// - activeRange()     当前生效查询窗口 {from, to}（unix 秒）：自定义优先，否则预设回看
// - setPreset(sec)    切预设（持久化 + onApply）
// - applyCustomRange() 应用自定义范围（校验通过才 onApply，返回是否成功）
// - applyZoom(range)  图表拖选缩放写入自定义范围；range=null 回退预设（onApply）
export function useTimeRange({ defaultSec = 3600, storageKey = '', onApply } = {}) {
  const rangeSec = ref(Number(storageKey ? localStorage.getItem(storageKey) : '') || defaultSec)
  const useCustomRange = ref(false)
  const customFrom = ref('')
  const customTo = ref('')
  // 自定义范围的实际生效值（unix 秒；非响应式，读取走 activeRange）
  let customRangeFrom = null
  let customRangeTo = null

  const currentRangeLabel = computed(() =>
    useCustomRange.value ? '自定义' : TIME_RANGES.find((r) => r.sec === rangeSec.value)?.label || '时间'
  )

  function persist() {
    if (storageKey) localStorage.setItem(storageKey, String(rangeSec.value))
  }

  function activeRange() {
    const to = useCustomRange.value && customRangeTo ? customRangeTo : Math.floor(Date.now() / 1000)
    const from = useCustomRange.value && customRangeFrom ? customRangeFrom : to - rangeSec.value
    return { from, to }
  }

  function setPreset(sec) {
    rangeSec.value = sec
    useCustomRange.value = false
    persist()
    onApply?.()
  }

  function applyCustomRange() {
    if (!customFrom.value) return false
    const from = new Date(customFrom.value).getTime() / 1000
    const to = customTo.value ? new Date(customTo.value).getTime() / 1000 : Math.floor(Date.now() / 1000)
    if (isNaN(from) || from >= to) return false
    useCustomRange.value = true
    customRangeFrom = from
    customRangeTo = to
    onApply?.()
    return true
  }

  function applyZoom(range) {
    if (range) {
      if (useCustomRange.value && customRangeFrom === range.from && customRangeTo === range.to) return
      useCustomRange.value = true
      customRangeFrom = range.from
      customRangeTo = range.to
      customFrom.value = toLocalInput(range.from)
      customTo.value = toLocalInput(range.to)
    } else {
      useCustomRange.value = false
      customRangeFrom = null
      customRangeTo = null
    }
    onApply?.()
  }

  return reactive({ rangeSec, useCustomRange, customFrom, customTo, currentRangeLabel, activeRange, setPreset, applyCustomRange, applyZoom })
}
