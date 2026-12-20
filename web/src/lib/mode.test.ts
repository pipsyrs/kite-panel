import { describe, expect, it } from 'vitest'
import { flipBit, hasBit, modeOK, shortMode } from './mode'

describe('file modes', () => {
  it('accepts 3 or 4 octal digits', () => {
    for (const m of ['644', '0755', '2775']) expect(modeOK(m), m).toBe(true)
    for (const m of ['', '64', '888', '75a', '00755', ' 644']) expect(modeOK(m), m).toBe(false)
  })
  it('shortens without losing special bits', () => {
    expect(shortMode('0755')).toBe('755')
    expect(shortMode('2775')).toBe('2775')
    expect(shortMode('0000')).toBe('000')
  })
  it('reads and flips one permission', () => {
    expect(hasBit('640', 1, 4)).toBe(true)
    expect(hasBit('640', 2, 4)).toBe(false)
    expect(flipBit('640', 2, 4)).toBe('644')
    expect(flipBit('2775', 1, 2)).toBe('2755')
    expect(flipBit('', 0, 4)).toBe('400')
  })
})
