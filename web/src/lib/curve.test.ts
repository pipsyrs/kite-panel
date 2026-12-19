import { describe, expect, it } from 'vitest'
import { smoothPath, type XY } from './curve'

const nums = (d: string) => [...d.matchAll(/-?\d+(?:\.\d+)?/g)].map((m) => Number(m[0]))

describe('smoothPath', () => {
  it('handles empty and single-point series', () => {
    expect(smoothPath([])).toBe('')
    expect(smoothPath([[5, 6]])).toBe('M5.0,6.0')
  })
  it('goes through every sample', () => {
    const pts: XY[] = [[0, 10], [10, 0], [20, 30], [30, 30]]
    const d = smoothPath(pts)
    for (const [x, y] of pts) expect(d).toContain(`${x.toFixed(1)},${y.toFixed(1)}`)
  })
  it('never leaves the range of the samples', () => {
    const pts: XY[] = [[0, 100], [10, 100], [20, 0], [30, 2], [40, 100], [50, 100]]
    const ys = nums(smoothPath(pts)).filter((_, i) => i % 2 === 1)
    expect(Math.min(...ys)).toBeGreaterThanOrEqual(0)
    expect(Math.max(...ys)).toBeLessThanOrEqual(100)
  })
  it('survives two samples in the same second', () => {
    expect(smoothPath([[0, 1], [0, 2], [10, 3]])).not.toContain('NaN')
  })
})
