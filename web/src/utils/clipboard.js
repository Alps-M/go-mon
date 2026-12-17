// clipboard.js：剪贴板工具（navigator.clipboard 优先，execCommand 兜底）。
// HTTP 非 HTTPS 环境下 clipboard API 不可用，用隐藏 textarea + execCommand 复制。
import { toast } from '../toast.js'

export function copyText(text) {
  if (navigator.clipboard?.writeText) {
    navigator.clipboard.writeText(text).then(
      () => toast.success('已复制：' + text),
      () => fallbackCopy(text),
    )
  } else {
    fallbackCopy(text)
  }
}

function fallbackCopy(text) {
  const ta = document.createElement('textarea')
  ta.value = text
  ta.style.position = 'fixed'
  ta.style.opacity = '0'
  document.body.appendChild(ta)
  ta.select()
  try {
    document.execCommand('copy')
    toast.success('已复制：' + text)
  } catch {
    toast.error('复制失败，请手动选中复制')
  }
  document.body.removeChild(ta)
}
