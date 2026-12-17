// topoIcons.js：拓扑图设备图标资源。
// 预设图标 = 内联 SVG（lucide 线性风格，与 IconGlyph 同语言）转 data URL；
// 导入图标 = topo_icons 表（base64），按 name 解析；name 以 preset: 开头的是预设。
// 约定：节点 icon 为空 → 前端回退为状态色圆点（G6 circle）。

const STROKE = '#94a3b8' // slate-400：深色大屏画布上稳定可读

function svgUrl(paths, color = STROKE) {
  const s = `<svg xmlns="http://www.w3.org/2000/svg" width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="${color}" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">${paths}</svg>`
  return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(s)
}

// 预设图标集（name 以 preset: 前缀，与导入图标命名空间隔离）
export const PRESET_TOPO_ICONS = [
  { name: 'preset:router', label: '路由器', svg: '<rect width="20" height="8" x="2" y="14" rx="2"/><path d="M6.01 18H6"/><path d="M10.01 18H10"/><path d="M15 18h.01"/><path d="M2 14h20"/><path d="M8.5 10.5 6 8l2.5-2.5"/><path d="M15.5 5.5 18 8l-2.5 2.5"/>' },
  { name: 'preset:switch', label: '交换机', svg: '<rect width="20" height="10" x="2" y="7" rx="2"/><path d="M6 10.5 8.5 12 6 13.5"/><path d="M18 10.5 15.5 12l2.5 1.5"/><path d="M11.5 10v4"/><path d="M6 20v-3"/><path d="M18 20v-3"/>' },
  { name: 'preset:server', label: '服务器', svg: '<rect width="20" height="8" x="2" y="2" rx="2"/><rect width="20" height="8" x="2" y="14" rx="2"/><line x1="6" x2="6.01" y1="6" y2="6"/><line x1="6" x2="6.01" y1="18" y2="18"/>' },
  { name: 'preset:firewall', label: '防火墙', svg: '<rect width="18" height="14" x="3" y="5" rx="1"/><path d="M3 10h18"/><path d="M3 14.5h18"/><path d="M8 5v5"/><path d="M13 5v5"/><path d="M18 5v5"/><path d="M5.5 10v4.5"/><path d="M10.5 10v4.5"/><path d="M15.5 10v4.5"/>' },
  { name: 'preset:cloud', label: '云 / 广域网', svg: '<path d="M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9Z"/>' },
  { name: 'preset:wifi', label: '无线 AP/AC', svg: '<path d="M5 12.55a11 11 0 0 1 14.08 0"/><path d="M1.42 9a16 16 0 0 1 21.16 0"/><path d="M8.53 16.11a6 6 0 0 1 6.95 0"/><line x1="12" y1="20" x2="12.01" y2="20"/>' },
  { name: 'preset:pc', label: '主机 / PC', svg: '<rect width="20" height="14" x="2" y="3" rx="2"/><line x1="8" x2="16" y1="21" y2="21"/><line x1="12" x2="12" y1="17" y2="21"/>' },
  { name: 'preset:globe', label: 'Internet', svg: '<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>' },
]

// 预设图标 → data URL 缓存
const presetUrls = {}
for (const p of PRESET_TOPO_ICONS) presetUrls[p.name] = svgUrl(p.svg)

// EMPTY_IMAGE_URL 图片元素占位图（lucide image 线框）：图片节点引用的图标被删除后兜底显示
export const EMPTY_IMAGE_URL = svgUrl('<rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/>', '#64748b')

// resolveTopoIcon 图标名 → 图片 URL（预设优先；导入图标由调用方传 base64 列表）。
// 返回 '' 表示无图标（节点回退状态色圆点）。
export function resolveTopoIcon(name, uploaded = []) {
  if (!name) return ''
  if (presetUrls[name]) return presetUrls[name]
  const hit = uploaded.find((i) => i.name === name)
  if (hit) return `data:${hit.content_type};base64,${hit.data}`
  return ''
}

// iconFileToBase64 读取导入文件（校验类型/大小），resolve { name, content_type, data }。
export function iconFileToBase64(file, maxBytes = 512 * 1024) {
  return new Promise((resolve, reject) => {
    const okTypes = ['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml', 'image/x-icon']
    if (!okTypes.includes(file.type)) {
      reject(new Error('仅支持 png/jpeg/webp/gif/svg/ico 格式'))
      return
    }
    if (file.size > maxBytes) {
      reject(new Error('图标超过 512KB 限制'))
      return
    }
    const reader = new FileReader()
    reader.onload = () => {
      const m = String(reader.result).match(/^data:[^;]+;base64,(.*)$/s)
      if (!m) { reject(new Error('文件读取失败')); return }
      resolve({ name: file.name, content_type: file.type, data: m[1] })
    }
    reader.onerror = () => reject(new Error('文件读取失败'))
    reader.readAsDataURL(file)
  })
}
