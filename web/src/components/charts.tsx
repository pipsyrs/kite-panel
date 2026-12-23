import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { gapPath, smoothPath } from '../lib/curve'
import { tt, useT } from '../lib/i18n'

// Lightweight SVG charts (no chart library): one y-axis per chart, smooth 2px lines,
// hairline grid, crosshair + tooltip on hover, legend with live values for 2+ series.

export interface Series {
  name: string
  color: string // CSS colour, usually var(--kp-series-1)
}

export interface Point {
  t: number // unix seconds
  v: number[]
}

function useWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null)
  const [w, setW] = useState(0)
  useEffect(() => {
    if (!ref.current) return
    const ro = new ResizeObserver(([e]) => setW(Math.floor(e.contentRect.width)))
    ro.observe(ref.current)
    return () => ro.disconnect()
  }, [])
  return [ref, w] as const
}

function niceMax(v: number): number {
  if (v <= 0) return 1
  const exp = 10 ** Math.floor(Math.log10(v))
  const f = v / exp
  const nice = f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10
  return nice * exp
}

interface Scale {
  t0: number
  span: number
  max: number
  iw: number
  ih: number
}

const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches

/**
 * Glides a chart from its previous scale to the new one instead of jumping. The new drawing is
 * moved to where the old one was and slides home, on the compositor: no React render per frame.
 * A live chart takes as long as its samples are apart, so it scrolls without stopping.
 */
function useGlide(scale: Scale, pad: { l: number; t: number }, live: boolean, points: Point[]) {
  const lines = useRef<SVGGElement>(null)
  const dots = useRef<SVGGElement>(null)
  const prev = useRef<{ scale: Scale; points: Point[]; at: number; dots: [number, number][] } | null>(null)
  useLayoutEffect(() => {
    const g = lines.current
    const p = prev.current
    const pos = [...(dots.current?.children ?? [])].map((c): [number, number] => [Number(c.getAttribute('cx')), Number(c.getAttribute('cy'))])
    if (p && p.points === points && p.scale.iw === scale.iw && p.scale.ih === scale.ih) {
      p.dots = pos.length ? pos : p.dots // back from a hover
      return
    }
    const at = performance.now()
    prev.current = { scale, points, at, dots: pos }
    if (!g || !p || points.length < 2 || p.points.length < 2 || still()) return
    const o = p.scale
    const a = scale.span / o.span
    const d = scale.max / o.max
    const shift = (scale.t0 - o.t0) / o.span
    // Another time range or a resize is a different picture, not a movement.
    if (o.iw !== scale.iw || o.ih !== scale.ih || a < 0.5 || a > 2 || Math.abs(shift) > 0.5) {
      g.getAnimations().forEach((x) => x.cancel())
      return
    }
    const base = pad.t + scale.ih
    const from = new DOMMatrix([a, 0, 0, d, pad.l + shift * scale.iw - a * pad.l, base * (1 - d)])
    const now = new DOMMatrix(getComputedStyle(g).transform) // where a running glide is right now
    const opts: KeyframeAnimationOptions = live ? { duration: Math.max(300, Math.min(3000, at - p.at)), easing: 'linear' } : { duration: 600, easing: 'ease-out' }
    const start = now.multiply(from)
    g.getAnimations().forEach((x) => x.cancel())
    g.animate([{ transform: start.toString() }, { transform: 'none' }], opts)
    ;[...(dots.current?.children ?? [])].forEach((c, i) => {
      const was = p.dots[i]
      if (!was) return
      const cur = new DOMMatrix(getComputedStyle(c).transform)
      c.getAnimations().forEach((x) => x.cancel())
      c.animate([{ transform: `translate(${was[0] + cur.e - pos[i][0]}px, ${was[1] + cur.f - pos[i][1]}px)` }, { transform: 'none' }], opts)
    })
  })
  return { lines, dots }
}

export function LineChart({
  title,
  series,
  points,
  yMax,
  yFormat,
  xFormat,
  height = 200,
  area = true,
  live = false,
  gap = Infinity,
  range,
  onSelect,
}: {
  title: string
  series: Series[]
  points: Point[]
  yMax?: number
  yFormat: (v: number) => string
  xFormat: (t: number) => string
  height?: number
  area?: boolean
  live?: boolean // points arrive one by one: scroll steadily
  gap?: number // seconds without a point after which the line breaks
  /** Time axis (unix seconds); default: first to last point. */
  range?: [number, number]
  /** Dragging over the chart selects a period. */
  onSelect?: (from: number, to: number) => void
}) {
  const tr = useT()
  const [ref, width] = useWidth<HTMLDivElement>()
  const [hover, setHover] = useState<number | null>(null)
  const [drag, setDrag] = useState<[number, number] | null>(null) // px inside the plot
  const pad = { l: 56, r: 12, t: 10, b: 24 }
  const iw = Math.max(0, width - pad.l - pad.r)
  const ih = height - pad.t - pad.b

  const clip = useId()
  const { max, x, y, scale } = useMemo(() => {
    const dataMax = Math.max(0, ...points.flatMap((p) => p.v))
    const max = yMax ?? niceMax(dataMax * 1.1)
    const t0 = range?.[0] ?? points[0]?.t ?? 0
    const t1 = range?.[1] ?? points[points.length - 1]?.t ?? 1
    const span = Math.max(1, t1 - t0)
    return {
      max,
      scale: { t0, span, max, iw, ih },
      x: (t: number) => pad.l + ((t - t0) / span) * iw,
      y: (v: number) => pad.t + ih - (Math.min(v, max) / max) * ih,
    }
  }, [points, yMax, iw, ih, pad.l, pad.t, range?.[0], range?.[1]])

  const ticks = [0, 0.25, 0.5, 0.75, 1].map((f) => f * max)
  const xTicks = useMemo(() => {
    if (points.length < 2) return []
    const n = Math.max(2, Math.min(6, Math.floor(iw / 90)))
    if (range) return Array.from({ length: n }, (_, i) => range[0] + (i / (n - 1)) * (range[1] - range[0]))
    const idx = new Set(Array.from({ length: Math.min(n, points.length) }, (_, i) => Math.round((i / (Math.min(n, points.length) - 1)) * (points.length - 1))))
    return [...idx].map((i) => points[i].t)
  }, [points, iw, range?.[0], range?.[1]])

  const glide = useGlide(scale, pad, live, points)
  const paths = useMemo(() => series.map((_, si) => gapPath(points.map((p) => [x(p.t), y(p.v[si] ?? 0)] as const), (gap / scale.span) * iw)), [points, series.length, x, y, gap, scale.span, iw])
  const last = points[points.length - 1]
  const active = hover !== null ? points[hover] : null

  const onMove = (e: React.PointerEvent<SVGRectElement>) => {
    if (points.length === 0) return
    const rect = e.currentTarget.getBoundingClientRect()
    const px = e.clientX - rect.left + pad.l
    if (drag) setDrag([drag[0], Math.max(0, Math.min(iw, px - pad.l))])
    let best = 0
    let dist = Infinity
    points.forEach((p, i) => {
      const d = Math.abs(x(p.t) - px)
      if (d < dist) {
        dist = d
        best = i
      }
    })
    setHover(best)
  }

  const endDrag = () => {
    if (drag && Math.abs(drag[1] - drag[0]) > 8 && onSelect) {
      const at = (px: number) => scale.t0 + (px / iw) * scale.span
      onSelect(at(Math.min(...drag)), at(Math.max(...drag)))
      setHover(null)
    }
    setDrag(null)
  }

  return (
    <figure className="relative m-0">
      {series.length > 1 && (
        <figcaption className="mb-2 flex flex-wrap gap-x-4 gap-y-1 text-xs">
          {series.map((s, i) => (
            <span key={s.name} className="inline-flex items-center gap-1.5 text-muted">
              <span className="h-0.5 w-3 rounded-full" style={{ background: s.color }} aria-hidden />
              {tt(s.name)}
              <span className="font-medium text-fg tabular-nums">{last ? yFormat(last.v[i] ?? 0) : '-'}</span>
            </span>
          ))}
        </figcaption>
      )}
      <div ref={ref} className="relative" style={{ height }}>
        {width > 0 && (
          <svg width={width} height={height} role="img" aria-label={tr('{title} chart', { title })} className="block overflow-visible">
            {ticks.map((t) => (
              <g key={t}>
                <line x1={pad.l} x2={width - pad.r} y1={y(t)} y2={y(t)} stroke="var(--kp-grid)" strokeWidth={1} />
                <text x={pad.l - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-subtle text-[11px] tabular-nums">
                  {yFormat(t)}
                </text>
              </g>
            ))}
            {xTicks.map((t, i) => (
              <text
                key={i}
                x={x(t)}
                y={height - 6}
                textAnchor={i === 0 ? 'start' : i === xTicks.length - 1 ? 'end' : 'middle'}
                className="fill-subtle text-[11px] tabular-nums"
              >
                {xFormat(t)}
              </text>
            ))}
            <clipPath id={clip}>
              <rect x={pad.l} y={0} width={iw} height={height - pad.b + 2} />
            </clipPath>
            <g clipPath={`url(#${clip})`}>
              <g ref={glide.lines}>
                {area && series.length === 1 && points.length > 1 && gap === Infinity && (
                  <path d={`${paths[0]}L${x(last.t).toFixed(1)},${y(0)}L${x(points[0].t).toFixed(1)},${y(0)}Z`} fill={series[0].color} opacity={0.1} />
                )}
                {series.map((s, i) => (
                  <path key={s.name} d={paths[i]} fill="none" stroke={s.color} strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
                ))}
              </g>
            </g>
            <g ref={glide.dots}>
              {last &&
                hover === null &&
                series.map((s, i) => <circle key={s.name} cx={x(last.t)} cy={y(last.v[i] ?? 0)} r={4} fill={s.color} stroke="var(--kp-surface)" strokeWidth={2} />)}
            </g>
            {active && (
              <g pointerEvents="none">
                <line x1={x(active.t)} x2={x(active.t)} y1={pad.t} y2={pad.t + ih} stroke="var(--kp-subtle)" strokeWidth={1} />
                {series.map((s, i) => (
                  <circle key={s.name} cx={x(active.t)} cy={y(active.v[i] ?? 0)} r={4} fill={s.color} stroke="var(--kp-surface)" strokeWidth={2} />
                ))}
              </g>
            )}
            {drag && <rect x={pad.l + Math.min(...drag)} y={pad.t} width={Math.abs(drag[1] - drag[0])} height={ih} fill="var(--kp-primary)" opacity={0.15} pointerEvents="none" />}
            <rect
              x={pad.l}
              y={pad.t}
              width={iw}
              height={ih}
              fill="transparent"
              className={onSelect && 'cursor-crosshair touch-pan-y select-none'}
              onPointerDown={(e) => {
                if (!onSelect || e.button !== 0) return
                e.currentTarget.setPointerCapture(e.pointerId)
                const px = e.clientX - e.currentTarget.getBoundingClientRect().left
                setDrag([px, px])
              }}
              onPointerUp={endDrag}
              onPointerCancel={() => setDrag(null)}
              onPointerMove={onMove}
              onPointerLeave={() => setHover(null)}
            />
          </svg>
        )}
        {active && (
          <div
            className="pointer-events-none absolute top-1 z-10 min-w-36 rounded-lg border border-border bg-surface px-3 py-2 text-xs shadow-lg"
            style={x(active.t) > width / 2 ? { right: width - x(active.t) + 12 } : { left: x(active.t) + 12 }}
          >
            <div className="mb-1 text-subtle tabular-nums">{xFormat(active.t)}</div>
            {series.map((s, i) => (
              <div key={s.name} className="flex items-center justify-between gap-4">
                <span className="inline-flex items-center gap-1.5 text-muted">
                  <span className="h-0.5 w-3 rounded-full" style={{ background: s.color }} aria-hidden />
                  {tt(s.name)}
                </span>
                <span className="font-medium text-fg tabular-nums">{yFormat(active.v[i] ?? 0)}</span>
              </div>
            ))}
          </div>
        )}
        {points.length === 0 && <div className="absolute inset-0 flex items-center justify-center text-[13px] text-subtle">{tr('Waiting for data…')}</div>}
      </div>
      {/* Table view for screen readers */}
      <table className="sr-only">
        <caption>{title}{tr(', latest samples')}</caption>
        <thead>
          <tr>
            <th>{tr('Time')}</th>
            {series.map((s) => (
              <th key={s.name}>{tt(s.name)}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {points.slice(-10).map((p) => (
            <tr key={p.t}>
              <td>{xFormat(p.t)}</td>
              {p.v.map((v, i) => (
                <td key={i}>{yFormat(v)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </figure>
  )
}

/** Tiny trend line for cards; no axes, decorative next to a printed value. */
export function Sparkline({ values, max = 100, height = 32 }: { values: number[]; max?: number; height?: number }) {
  const [ref, width] = useWidth<HTMLDivElement>()
  const d = useMemo(() => {
    if (values.length < 2 || width === 0) return ''
    const step = width / (values.length - 1)
    return smoothPath(values.map((v, i) => [i * step, height - 2 - (Math.min(v, max) / max) * (height - 4)] as const))
  }, [values, width, height, max])
  return (
    <div ref={ref} style={{ height }} aria-hidden>
      {d && (
        <svg width={width} height={height} className="block">
          <path d={`${d}L${width},${height}L0,${height}Z`} fill="var(--kp-primary)" opacity={0.1} />
          <path d={d} fill="none" stroke="var(--kp-primary)" strokeWidth={1.5} strokeLinejoin="round" />
        </svg>
      )}
    </div>
  )
}
