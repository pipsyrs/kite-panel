import { describe, expect, it } from 'vitest'
import { laterStep, parseStep, stepTitle } from './jobstep'

describe('parseStep', () => {
  it('counts finished steps and the part of the current one', () => {
    expect(parseStep('[1/4] Server configs')).toEqual({ n: 1, total: 4, title: 'Server configs', pct: 0 })
    expect(parseStep('[3/4] Website example.com · 50%')).toEqual({ n: 3, total: 4, title: 'Website example.com', pct: 62.5 })
  })
  it('ignores other lines', () => {
    for (const s of [undefined, '', 'tar: x', '[1/0] x']) expect(parseStep(s)).toBeNull()
  })
})

describe('laterStep', () => {
  it('never goes back', () => {
    const a = parseStep('[2/4] A · 40%')
    const b = parseStep('[2/4] A · 10%')
    expect(laterStep(a, b)).toBe(a)
    expect(laterStep(b, a)).toBe(a)
    expect(laterStep(null, b)).toBe(b)
  })
})

describe('stepTitle', () => {
  const t = (s: string) => `<${s}>`
  it('hides the commands of an app install', () => {
    expect(stepTitle('apt_install nginx nginx-common', t)).toBe('<Installing packages>')
    expect(stepTitle('download https://example.com/x.tar.gz', t)).toBe('<Downloading>')
  })
  it('translates the step and keeps its target', () => {
    expect(stepTitle('Website example.com', t)).toBe('<Website> example.com')
    expect(stepTitle('Download WordPress', t)).toBe('<Download WordPress>')
  })
})
