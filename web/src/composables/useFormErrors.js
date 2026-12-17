// 表单校验错误的定位与突出显示（参考 Zabbix / Element-AntD 表单标准做法）：
// 保存前本地校验收集 [{ selector, msg }] → 全部出错字段容器加 .field-error 红框 + 字段下方错误文案，
// 滚动定位到第一个错误（scrollIntoView block:center，避免字段贴顶被吸顶头部遮挡），
// 平滑滚动结束后 focus({ preventScroll: true })；多处错误只滚第一个（同类项目通行策略），
// 其余靠红框标记 + 顶部汇总条数量提示。任意输入/选择即自动清除所在字段的错误态。
let installed = false

function installInputClear() {
  if (installed || typeof document === 'undefined') return
  installed = true
  // 捕获阶段全局委托：无需各输入框单独绑定
  const clear = (e) => {
    const box = e.target?.closest?.('.field-error')
    if (box) box.classList.remove('field-error')
  }
  document.addEventListener('input', clear, true)
  document.addEventListener('change', clear, true)
}

// markInvalidFields 标记并定位校验错误。
// errors: [{ selector: string, msg: string }]，selector 在 document 范围查询（含弹窗内字段）。
// 返回标记的字段数（0 = 全部通过，调用方可据此决定是否继续提交）。
export function markInvalidFields(errors) {
  installInputClear()
  // 清除上一轮标记与文案
  document.querySelectorAll('.field-error').forEach((el) => el.classList.remove('field-error'))
  document.querySelectorAll('.field-error-msg').forEach((el) => el.remove())
  if (!errors || errors.length === 0) return 0

  let first = null
  let n = 0
  for (const err of errors) {
    const el = document.querySelector(err.selector)
    if (!el) continue
    // 标记粒度：优先字段容器（label.field），行内字段（.inline-row）退而求其次
    const box = el.closest('.field') || el.closest('.inline-row') || el
    box.classList.add('field-error')
    const tip = document.createElement('div')
    tip.className = 'field-error-msg'
    tip.textContent = err.msg
    box.appendChild(tip)
    if (!first) first = box
    n++
  }
  if (first) {
    first.scrollIntoView({ behavior: 'smooth', block: 'center' })
    // focus 会中断平滑滚动：等滚动基本到位后再聚焦（preventScroll 避免二次滚动）
    setTimeout(() => {
      const input = first.querySelector('input, select, textarea')
      input?.focus({ preventScroll: true })
    }, 350)
  }
  return n
}

// validateCardDefs 校验卡片定义（模板编辑与独立卡片模板共用），返回 [{ selector, msg }]。
// selector 基于 CardsEditor 的定位约定：卡片容器 data-card={idx}、卡名 [data-cf="name"]、
// 数据源指标 [data-cf="series-{si}-symbol"]、ratio match [data-cf="match"]、
// rate [data-cf="num-symbol"|"den-symbol"]、table 来源 [data-cf="source"]。
// 规则与后端 template.validateCards 对齐（必填项前置拦截，后端校验仍兜底）。
export function validateCardDefs(cards) {
  const errors = []
  ;(cards || []).forEach((c, i) => {
    const label = c.name || `卡片 ${i + 1}`
    const sel = (sub = '') => `[data-card="${i}"]${sub}`
    const miss = (sub, msg) => errors.push({ selector: sel(sub), msg: `${label}：${msg}` })
    if (!c.name) miss(' [data-cf="name"]', '缺少卡片名称')
    const series = c.series || []
    if (c.type === 'stat' || c.type === 'chart') {
      if (series.length === 0) miss('', '至少需要一个数据源')
      series.forEach((s, si) => {
        if (!s.symbol) miss(` [data-cf="series-${si}-symbol"]`, `数据源 ${si + 1} 缺少指标`)
      })
    } else if (c.type === 'ratio') {
      const s0 = series[0]
      if (!s0 || !s0.symbol) miss('', '缺少指标（如 ifOperStatus）')
      else if (s0.match == null) miss(' [data-cf="match"]', '缺少 match 值')
    } else if (c.type === 'rate') {
      const r = c.rate || {}
      if (!r.numerator?.symbol) miss(' [data-cf="num-symbol"]', '缺少分子指标')
      if (!r.denominator?.symbol) miss(' [data-cf="den-symbol"]', '缺少分母指标')
    } else if (c.type === 'table') {
      if (!c.source?.group) miss(' [data-cf="source"]', '缺少采集组来源')
      if (!c.columns?.length) miss('', '至少需要一列')
    }
  })
  return errors
}
