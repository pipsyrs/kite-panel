// Zoom and pan of a map drawn in a fixed w × h box: a point m is shown at m * z + (x, y).

export interface View {
  z: number
  x: number
  y: number
}

export const MAX_ZOOM = 12
export const fullView: View = { z: 1, x: 0, y: 0 }

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v))

/** Keeps the zoom in range and the map covering its box: no empty space at an edge. */
export function fit(v: View, w: number, h: number): View {
  const z = clamp(v.z, 1, MAX_ZOOM)
  return { z, x: clamp(v.x, w * (1 - z), 0), y: clamp(v.y, h * (1 - z), 0) }
}

/** Zooms by factor with the point shown at (px, py) staying where it is. */
export function zoomAt(v: View, factor: number, px: number, py: number, w: number, h: number): View {
  const z = clamp(v.z * factor, 1, MAX_ZOOM)
  const k = z / v.z
  return fit({ z, x: px - (px - v.x) * k, y: py - (py - v.y) * k }, w, h)
}
