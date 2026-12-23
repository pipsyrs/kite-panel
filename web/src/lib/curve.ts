// Curves for the line charts: a monotone cubic (Fritsch-Carlson), which is smooth but never
// rises above or falls below the samples, so a chart does not show values that never happened.

export type XY = readonly [number, number]

const n1 = (v: number) => v.toFixed(1)

export function smoothPath(pts: XY[]): string {
  const n = pts.length
  if (n === 0) return ''
  let d = `M${n1(pts[0][0])},${n1(pts[0][1])}`
  if (n === 1) return d
  const slope: number[] = [] // between neighbours
  for (let i = 0; i < n - 1; i++) {
    const dx = pts[i + 1][0] - pts[i][0]
    slope.push(dx > 0 ? (pts[i + 1][1] - pts[i][1]) / dx : 0)
  }
  // Tangents: 0 at every peak and valley, else the harmonic mean of both sides.
  const tan = pts.map((_, i) => {
    if (i === 0) return slope[0]
    if (i === n - 1) return slope[n - 2]
    const a = slope[i - 1]
    const b = slope[i]
    return a * b <= 0 ? 0 : (2 * a * b) / (a + b)
  })
  for (let i = 0; i < n - 1; i++) {
    const [x0, y0] = pts[i]
    const [x1, y1] = pts[i + 1]
    const h = (x1 - x0) / 3
    d += `C${n1(x0 + h)},${n1(y0 + tan[i] * h)} ${n1(x1 - h)},${n1(y1 - tan[i + 1] * h)} ${n1(x1)},${n1(y1)}`
  }
  return d
}

/** smoothPath that breaks where neighbours are more than maxDx apart: no line over missing data. */
export function gapPath(pts: XY[], maxDx: number): string {
  let d = ''
  let from = 0
  for (let i = 1; i <= pts.length; i++) {
    if (i < pts.length && pts[i][0] - pts[i - 1][0] <= maxDx) continue
    d += smoothPath(pts.slice(from, i))
    from = i
  }
  return d
}
