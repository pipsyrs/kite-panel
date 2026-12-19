import { describe, expect, it } from 'vitest'
import { fit, fullView, MAX_ZOOM, zoomAt } from './mapview'

describe('map view', () => {
  it('keeps the point under the pointer in place', () => {
    const v = zoomAt(fullView, 2, 300, 200, 960, 500)
    expect(v.z).toBe(2)
    expect((300 - v.x) / v.z).toBeCloseTo(300)
    expect((200 - v.y) / v.z).toBeCloseTo(200)
  })
  it('stays between the whole map and the largest zoom', () => {
    expect(zoomAt(fullView, 0.5, 10, 10, 960, 500)).toEqual(fullView)
    expect(zoomAt(fullView, 1000, 10, 10, 960, 500).z).toBe(MAX_ZOOM)
  })
  it('never shows empty space beside the map', () => {
    expect(fit({ z: 2, x: 50, y: -900 }, 960, 500)).toEqual({ z: 2, x: 0, y: -500 })
  })
})
