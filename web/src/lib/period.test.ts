import { describe, expect, it } from 'vitest'
import { gapPath, type XY } from './curve'
import { isoDay, moveItem, periodBounds } from './period'

describe('periodBounds', () => {
  const now = new Date(2026, 11, 23, 14, 30, 20)
  const at = (...a: [number, number, number, number?, number?]) => new Date(...(a as [number, number, number])).getTime() / 1000
  it('covers whole local days', () => {
    expect(periodBounds({ id: 'yesterday' }, now)).toEqual([at(2026, 11, 22), at(2026, 11, 23)])
    expect(periodBounds({ id: 'today' }, now)).toEqual([at(2026, 11, 23), now.getTime() / 1000 + 40])
    expect(periodBounds({ id: 'week' }, now)[0]).toBe(at(2026, 11, 17))
  })
  it('includes both custom days and ends now at the latest', () => {
    expect(periodBounds({ id: 'custom', from: '2026-12-01', to: '2026-12-02' }, now)).toEqual([at(2026, 11, 1), at(2026, 11, 3)])
    expect(periodBounds({ id: 'custom', from: '2026-12-01', to: '2026-12-23' }, now)[1]).toBe(now.getTime() / 1000 + 40)
  })
  it('falls back to today for an unfinished custom period', () => {
    expect(periodBounds({ id: 'custom', from: '2026-12-05', to: '2026-12-01' }, now)[0]).toBe(at(2026, 11, 23))
  })
  it('writes local days', () => expect(isoDay(new Date(2026, 0, 5))).toBe('2026-01-05'))
})

describe('moveItem', () => {
  it('moves both ways and ignores places outside the list', () => {
    expect(moveItem(['a', 'b', 'c'], 0, 2)).toEqual(['b', 'c', 'a'])
    expect(moveItem(['a', 'b', 'c'], 2, 0)).toEqual(['c', 'a', 'b'])
    expect(moveItem(['a', 'b'], 0, 2)).toEqual(['a', 'b'])
  })
})

describe('gapPath', () => {
  it('breaks the line over missing data', () => {
    const pts: XY[] = [[0, 1], [10, 1], [50, 1], [60, 1]]
    expect(gapPath(pts, 20).match(/M/g)).toHaveLength(2)
    expect(gapPath(pts, Infinity).match(/M/g)).toHaveLength(1)
    expect(gapPath([], 5)).toBe('')
  })
})
