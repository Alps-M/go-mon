// 自然排序（natural sort）：数字段按数值比较而非字典序，使接口类实例名
// （GigabitEthernet1/0/1 → 1/0/2 → … → 1/0/24 → Ten-GigabitEthernet1/0/25）
// 按人类直觉顺序排列；字母段按字典序，前导零忽略（007 == 7）。
// 用于最新数据行序、图表选择器实例列表（SeriesPicker）等展示排序。
function tokenize(s) {
  return String(s).match(/\d+|\D+/g) || []
}

export function natCompare(a, b) {
  const ta = tokenize(a)
  const tb = tokenize(b)
  const n = Math.min(ta.length, tb.length)
  for (let i = 0; i < n; i++) {
    const xa = ta[i]
    const xb = tb[i]
    if (/^\d/.test(xa) && /^\d/.test(xb)) {
      const d = BigInt(xa) - BigInt(xb) // BigInt 兼容超长数字段并自动忽略前导零
      if (d !== 0n) return d < 0n ? -1 : 1
    } else if (xa !== xb) {
      return xa < xb ? -1 : 1
    }
  }
  return ta.length - tb.length
}

// 就地排序便捷封装：naturalSort(list)，或按字段 naturalSort(list, (x) => x.key)
export function naturalSort(list, keyFn) {
  if (!keyFn) return list.sort(natCompare)
  return list.sort((a, b) => natCompare(keyFn(a), keyFn(b)))
}
