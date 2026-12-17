// cardLayout.test.js：卡片布局纯函数的单元测试。
// 重点回归：defaultLayoutAll/originalOrder 对异常入参（布尔/undefined）的兜底——
// 历史 bug：DeviceDetail「从未保存过布局」分支漏传 cards，布尔被当数组，
// minified 后报 e.filter is not a function，信息面板白板。
import { describe, it, expect } from 'vitest'
import { originalOrder, defaultLayoutAll, COLS } from './cardLayout.js'

const stat = { name: 'cpu', type: 'stat' }
const chart = { name: 'load', type: 'chart' }
const sysinfo = { name: 'system', type: 'sysinfo' }
const uptime = { name: 'uptime', type: 'uptime' }

describe('originalOrder 入参兜底', () => {
  it('布尔/undefined/null 不抛错，返回空数组', () => {
    expect(() => originalOrder(true)).not.toThrow()
    expect(originalOrder(undefined)).toEqual([])
    expect(originalOrder(null)).toEqual([])
  })
})

describe('defaultLayoutAll', () => {
  it('异常入参（布尔/undefined）不抛错，返回空布局（回归 e.filter is not a function）', () => {
    expect(() => defaultLayoutAll(true)).not.toThrow()
    expect(() => defaultLayoutAll(undefined, true, 3)).not.toThrow()
    expect(defaultLayoutAll(true)).toEqual([])
    expect(defaultLayoutAll(undefined)).toEqual([])
  })

  it('正常数组：统计卡一排等宽铺满 COLS 列', () => {
    const r = defaultLayoutAll([stat, { ...stat, name: 'mem' }])
    expect(r).toHaveLength(2)
    const totalW = r.reduce((s, it) => s + it.w, 0)
    expect(totalW).toBe(COLS)
    expect(r.every((it) => it.y === 0)).toBe(true)
  })

  it('sysinfo 之后紧跟插入 uptime 热图（全宽）', () => {
    const r = defaultLayoutAll([chart, sysinfo, uptime])
    const ys = r.map((it) => it.i)
    expect(ys.indexOf('system|sysinfo')).toBeLessThan(ys.indexOf('uptime|uptime'))
    const up = r.find((it) => it.i === 'uptime|uptime')
    expect(up.w).toBe(COLS)
  })
})
