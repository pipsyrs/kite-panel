import { describe, expect, it } from 'vitest'
import { addSamples } from './realtime'
import type { Metrics } from './types'

const at = (...ts: number[]) => ts.map((t) => ({ ts: t }) as Metrics)
const times = (m: Metrics[]) => m.map((x) => x.ts)

describe('addSamples', () => {
  it('fills an empty chart with the history the panel sends', () => {
    expect(times(addSamples([], at(100, 102, 104)))).toEqual([100, 102, 104])
  })
  it('does not repeat a sample that is in the history as well', () => {
    expect(times(addSamples(at(100, 102), at(102)))).toEqual([100, 102])
    expect(times(addSamples(at(100, 102, 104), at(102, 104, 106)))).toEqual([100, 102, 104, 106])
  })
  it('keeps its own samples when the panel restarted and has fewer', () => {
    expect(times(addSamples(at(100, 102, 104), at(110)))).toEqual([100, 102, 104, 110])
  })
  it('keeps 90 samples and drops the ones from before a long gap', () => {
    const many = at(...Array.from({ length: 90 }, (_, i) => 1000 + i * 2))
    const next = addSamples(many, at(1180))
    expect(next).toHaveLength(90)
    expect(next[0].ts).toBe(1002)
    expect(times(addSamples(many, at(9000)))).toEqual([9000])
  })
})
