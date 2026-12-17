// macros.test.js：全局指标宏（单一事实来源）的单元测试（整改 D-3 vitest 首批覆盖）。
// 覆盖：宏切分、设备提取、序列键去前缀、formatSeriesRef（图例默认名）、
// uptime 时长格式化、数值 SI 缩放。
import { describe, it, expect } from 'vitest'
import {
  MACRO_LINE_RE,
  stripDevKey,
  splitMacroText,
  extractMacroDevices,
  formatSeriesRef,
  fmtUptime,
  fmtMetric,
  isUptimeKey,
} from './macros.js'

describe('stripDevKey', () => {
  it('去掉 d{id}/ 设备前缀', () => {
    expect(stripDevKey('d9/interfaces/ifHCInOctets/3')).toBe('interfaces/ifHCInOctets/3')
  })
  it('无前缀键原样返回；空值安全', () => {
    expect(stripDevKey('system/sysUpTime')).toBe('system/sysUpTime')
    expect(stripDevKey('')).toBe('')
    expect(stripDevKey(null)).toBe('')
  })
})

describe('splitMacroText', () => {
  it('文本与宏混合切分', () => {
    const parts = splitMacroText('负载 {alps:cpu/load/1} %')
    expect(parts).toEqual([
      { md: '负载 ' },
      { dev: 'alps', key: 'cpu/load/1', raw: '{alps:cpu/load/1}' },
      { md: ' %' },
    ])
  })
  it('多个宏连续出现', () => {
    const parts = splitMacroText('{a:x/1}{b:y}')
    expect(parts.filter((p) => p.dev).map((p) => p.dev)).toEqual(['a', 'b'])
  })
  it('纯文本与空串', () => {
    expect(splitMacroText('没有任何宏')).toEqual([{ md: '没有任何宏' }])
    expect(splitMacroText('')).toEqual([])
  })
})

describe('extractMacroDevices', () => {
  it('按出现顺序去重', () => {
    expect(extractMacroDevices('{alps:cpu/1} 与 {sw1:if/2} 与 {alps:mem/1}'))
      .toEqual(['alps', 'sw1'])
  })
  it('无宏返回空数组', () => {
    expect(extractMacroDevices('plain {just-braces}')).toEqual([])
  })
})

describe('MACRO_LINE_RE', () => {
  it('检测单行宏存在性', () => {
    expect(MACRO_LINE_RE.test('在线率 {alps:icmp/loss}')).toBe(true)
    expect(MACRO_LINE_RE.test('没有宏 {abc}')).toBe(false)
  })
})

describe('formatSeriesRef（图表图例默认名，全局唯一实现）', () => {
  it('设备名 + 带实例键 → 统一宏格式', () => {
    expect(formatSeriesRef('alps', 'd9/interfaces/ifHCInOctets/3'))
      .toBe('{alps:interfaces/ifHCInOctets/3}')
  })
  it('无实例键不带实例段', () => {
    expect(formatSeriesRef('alps', 'd9/system/sysUpTime'))
      .toBe('{alps:system/sysUpTime}')
  })
  it('设备名缺失回退键首段（d{id} 原样）', () => {
    expect(formatSeriesRef('', 'd9/system/sysUpTime'))
      .toBe('{d9:system/sysUpTime}')
  })
})

describe('fmtUptime', () => {
  it('天/小时/分/秒逐级展示', () => {
    expect(fmtUptime(90061)).toBe('1天1小时')
    expect(fmtUptime(3660)).toBe('1小时1分')
    expect(fmtUptime(125)).toBe('2分5秒')
    expect(fmtUptime(45)).toBe('45秒')
  })
  it('负数与非法值钳到 0', () => {
    expect(fmtUptime(-5)).toBe('0秒')
    expect(fmtUptime(undefined)).toBe('0秒')
  })
})

describe('fmtMetric', () => {
  it('SI 缩放（K/M/G）与单位拼接', () => {
    expect(fmtMetric(1500, 'bps')).toBe('1.5 Kbps')
    expect(fmtMetric(2_500_000, '')).toBe('2.5 M')
    expect(fmtMetric(1_500_000_000, '')).toBe('1.5 G')
  })
  it('百分比单位紧贴数值', () => {
    expect(fmtMetric(23.4, '%')).toBe('23%')
  })
  it('uptime 类指标转时长格式', () => {
    expect(fmtMetric(90061, '', 'system/sysUpTime')).toBe('1天1小时')
    expect(isUptimeKey('sysUpTime')).toBe(true)
  })
  it('空值显示 -', () => {
    expect(fmtMetric(null, '')).toBe('-')
  })
})
