// 受限 Markdown 渲染器（总览页文字卡用）：零依赖、防 XSS。
// 原则：先整体 HTML 转义，再在已转义文本上做白名单标记替换，
// 输出标签仅限 h3/h4/h5/p/strong/em/code/pre/ul/li/a；链接仅允许 http(s) 地址。

function esc(s) {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}

// 行内标记：链接/粗体/斜体/行内代码（输入已转义）
function inline(s) {
  s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>')
  s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
  s = s.replace(/\*([^*]+)\*/g, '<em>$1</em>')
  s = s.replace(/`([^`]+)`/g, '<code>$1</code>')
  return s
}

// 行内渲染：转义 + 行内标记（宏行内的文本段使用，不产生块级标签）
export function renderInline(src) {
  return inline(esc(String(src || '')))
}

export function renderMarkdown(src) {
  const lines = String(src || '').split(/\r?\n/)
  const out = []
  let inCode = false
  let listOpen = false
  let para = []
  const closeList = () => { if (listOpen) { out.push('</ul>'); listOpen = false } }
  const flushPara = () => { if (para.length) { out.push('<p>' + inline(para.join('<br>')) + '</p>'); para = [] } }
  for (const raw of lines) {
    const line = esc(raw)
    if (/^```/.test(raw.trim())) {
      flushPara(); closeList()
      if (inCode) { out.push('</pre>'); inCode = false } else { out.push('<pre>'); inCode = true }
      continue
    }
    if (inCode) { out.push(line); continue }
    if (!line.trim()) { flushPara(); closeList(); continue }
    const h = line.match(/^(#{1,4})\s+(.*)$/)
    if (h) {
      flushPara(); closeList()
      const lv = Math.min(h[1].length + 2, 5) // 卡片内标题从 h3 起，避免与卡片标题层级冲突
      out.push(`<h${lv}>${inline(h[2])}</h${lv}>`)
      continue
    }
    if (/^\s*[-*]\s+/.test(line)) {
      flushPara()
      if (!listOpen) { out.push('<ul>'); listOpen = true }
      out.push('<li>' + inline(line.replace(/^\s*[-*]\s+/, '')) + '</li>')
      continue
    }
    para.push(line)
  }
  if (inCode) out.push('</pre>')
  flushPara(); closeList()
  return out.join('\n')
}
