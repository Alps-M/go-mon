// 自然排序比较器用例：接口类实例名按物理序展示（数字段按数值比较）
import { describe, it, expect } from 'vitest'
import { natCompare, naturalSort } from './lib/natsort.js'

describe('natCompare', () => {
  it('同前缀数字段按数值比较（1/0/2 < 1/0/10）', () => {
    expect(natCompare('GigabitEthernet1/0/2', 'GigabitEthernet1/0/10')).toBeLessThan(0)
    expect(natCompare('GigabitEthernet1/0/10', 'GigabitEthernet1/0/2')).toBeGreaterThan(0)
  })

  it('字母段仍按字典序（GigabitEthernet 在 Ten-GigabitEthernet 前）', () => {
    expect(natCompare('GigabitEthernet1/0/24', 'Ten-GigabitEthernet1/0/25')).toBeLessThan(0)
  })

  it('前导零忽略（007 == 7）', () => {
    expect(natCompare('if003', 'if7')).toBeLessThan(0)
    expect(natCompare('if007', 'if7')).toBe(0)
  })

  it('纯数字串按数值排序', () => {
    expect(natCompare('99', '100')).toBeLessThan(0)
  })

  it('前缀短者在前（相等部分后剩余长度比较）', () => {
    expect(natCompare('abc', 'abcd')).toBeLessThan(0)
  })

  it('完整接口序列按物理序排列', () => {
    const names = [
      'Ten-GigabitEthernet1/0/28', 'GigabitEthernet1/0/1', 'GigabitEthernet1/0/10',
      'GigabitEthernet1/0/2', 'Ten-GigabitEthernet1/0/25', 'GigabitEthernet1/0/24',
    ]
    const sorted = naturalSort([...names])
    // 序列：1/0/1 → 1/0/2 → 1/0/10 → 1/0/24 → Ten 1/0/25 → Ten 1/0/28
    expect(sorted[0]).toBe('GigabitEthernet1/0/1')
    expect(sorted[1]).toBe('GigabitEthernet1/0/2')
    expect(sorted[2]).toBe('GigabitEthernet1/0/10')
    expect(sorted[3]).toBe('GigabitEthernet1/0/24')
    expect(sorted[4]).toBe('Ten-GigabitEthernet1/0/25')
    expect(sorted[5]).toBe('Ten-GigabitEthernet1/0/28')
  })
})
