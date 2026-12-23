import { expect, test } from 'vitest'
import { scoreLabel, trend } from './security'

test('a day stays the same day in every time zone', () => {
  const [p] = trend([{ day: '2026-12-23', score: 70, high: 1, medium: 0, low: 0 }])
  expect(new Date(p.t * 1000).toISOString().slice(0, 10)).toBe('2026-12-23')
  expect(p.v).toEqual([70])
})

test('score words', () => {
  expect([100, 85, 84, 60, 59, 0].map(scoreLabel)).toEqual(['Good', 'Good', 'Needs attention', 'Needs attention', 'At risk', 'At risk'])
})
