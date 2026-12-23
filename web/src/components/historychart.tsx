import { useEffect, useMemo, useRef, useState } from 'react'
import { Maximize2, RefreshCw, RotateCcw, Undo2 } from 'lucide-react'
import { gapPath } from '../lib/curve'
import { useT } from '../lib/i18n'
import { isoDay, type Period, type PeriodId } from '../lib/period'
import { LineChart, type Point, type Series } from './charts'
import { Card, IconButton, Input, Modal, Segmented, cx } from './ui'

export interface HistoryPlot {
  title: string
  series: Series[]
  points: Point[]
  yMax?: number
  yFormat: (v: number) => string
}

type View = [number, number]

/** The visible part of a period, with undo. It starts over when the period changes. */
function useZoom(domain: View, key: string) {
  const [state, setState] = useState<{ key: string; view: View | null; past: (View | null)[] }>({ key, view: null, past: [] })
  const s = state.key === key ? state : { key, view: null, past: [] }
  const min = 120 // seconds: always at least two points
  const clamp = ([a, b]: View): View | null => {
    const lo = Math.max(domain[0], Math.min(a, domain[1] - min))
    const hi = Math.min(domain[1], Math.max(b, lo + min))
    return lo <= domain[0] && hi >= domain[1] ? null : [lo, hi]
  }
  return {
    view: s.view ?? domain,
    zoomed: !!s.view,
    canUndo: s.past.length > 0,
    /** Changes the view; remember keeps the current one for undo. */
    set: (v: View, remember = true) => setState({ key, view: clamp(v), past: remember ? [...s.past.slice(-19), s.view] : s.past }),
    undo: () => setState({ key, view: s.past[s.past.length - 1] ?? null, past: s.past.slice(0, -1) }),
    reset: () => setState({ key, view: null, past: s.view ? [...s.past.slice(-19), s.view] : s.past }),
  }
}
type Zoom = ReturnType<typeof useZoom>

/** The whole period in small, with two handles around the visible part. */
function Brush({ points, domain, gap, zoom, format }: { points: Point[]; domain: View; gap: number; zoom: Zoom; format: (t: number) => string }) {
  const t = useT()
  const ref = useRef<HTMLDivElement>(null)
  const drag = useRef<{ part: 'a' | 'b' | 'both'; x: number; view: View } | null>(null)
  const span = Math.max(1, domain[1] - domain[0])
  const path = useMemo(() => {
    const max = Math.max(1e-9, ...points.map((p) => p.v[0]))
    return gapPath(points.map((p) => [((p.t - domain[0]) / span) * 1000, 30 - (p.v[0] / max) * 26] as const), (gap / span) * 1000)
  }, [points, domain, span, gap])
  const [a, b] = zoom.view
  const left = ((a - domain[0]) / span) * 100
  const right = ((b - domain[0]) / span) * 100

  const shift = (part: 'a' | 'b' | 'both', [va, vb]: View, by: number): View => {
    if (part === 'a') return [Math.min(va + by, vb - 120), vb]
    if (part === 'b') return [va, Math.max(vb + by, va + 120)]
    const d = Math.max(domain[0] - va, Math.min(domain[1] - vb, by))
    return [va + d, vb + d]
  }
  const start = (part: 'a' | 'b' | 'both') => (e: React.PointerEvent<HTMLElement>) => {
    if (e.button !== 0) return
    e.stopPropagation()
    e.currentTarget.setPointerCapture(e.pointerId)
    drag.current = { part, x: e.clientX, view: zoom.view }
    zoom.set(zoom.view)
  }
  const move = (e: React.PointerEvent<HTMLElement>) => {
    const d = drag.current
    if (!d || !ref.current) return
    zoom.set(shift(d.part, d.view, ((e.clientX - d.x) / ref.current.clientWidth) * span), false)
  }
  const end = () => (drag.current = null)
  const events = (part: 'a' | 'b' | 'both') => ({ onPointerDown: start(part), onPointerMove: move, onPointerUp: end, onPointerCancel: end })
  const handle = (part: 'a' | 'b', at: number, value: number, label: string) => (
    <button
      type="button"
      role="slider"
      aria-label={label}
      aria-valuemin={domain[0]}
      aria-valuemax={domain[1]}
      aria-valuenow={Math.round(value)}
      aria-valuetext={format(value)}
      {...events(part)}
      onKeyDown={(e) => {
        const by = e.key === 'ArrowLeft' ? -span / 50 : e.key === 'ArrowRight' ? span / 50 : 0
        if (!by) return
        e.preventDefault()
        zoom.set(shift(part, zoom.view, by))
      }}
      className="absolute top-1/2 h-6 w-2.5 -translate-x-1/2 -translate-y-1/2 cursor-ew-resize touch-none rounded border border-border bg-surface shadow-sm hover:border-primary"
      style={{ left: `${at}%` }}
    />
  )
  return (
    <div className="mt-2 pr-3 pl-14">
      <div ref={ref} className="relative h-8 rounded border border-border bg-surface-2">
        <svg viewBox="0 0 1000 32" preserveAspectRatio="none" className="absolute inset-0 size-full" aria-hidden>
          <path d={path} fill="none" stroke="var(--kp-subtle)" strokeWidth={1} vectorEffect="non-scaling-stroke" />
        </svg>
        <div
          {...events('both')}
          className={cx('absolute inset-y-0 touch-none bg-primary/15', zoom.zoomed && 'cursor-grab active:cursor-grabbing')}
          style={{ left: `${left}%`, width: `${right - left}%` }}
        />
        {handle('a', left, a, t('Start of the visible period'))}
        {handle('b', right, b, t('End of the visible period'))}
      </div>
    </div>
  )
}

export function PeriodPicker({ value, onChange }: { value: Period; onChange: (p: Period) => void }) {
  const t = useT()
  const today = isoDay(new Date())
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Segmented<PeriodId>
        label={t('Time range')}
        value={value.id}
        onChange={(id) => onChange(id === 'custom' ? { id, from: value.from ?? today, to: value.to ?? today } : { ...value, id })}
        options={[
          { value: 'yesterday', label: t('Yesterday') },
          { value: 'today', label: t('Today') },
          { value: 'week', label: t('Last 7 days') },
          { value: 'custom', label: t('Custom') },
        ]}
      />
      {value.id === 'custom' && (
        <div className="flex items-center gap-1.5">
          <Input type="date" aria-label={t('From')} className="h-8 w-36" max={value.to ?? today} value={value.from ?? ''} onChange={(e) => onChange({ ...value, from: e.target.value })} />
          <span className="text-subtle">–</span>
          <Input type="date" aria-label={t('To')} className="h-8 w-36" min={value.from} max={today} value={value.to ?? ''} onChange={(e) => onChange({ ...value, to: e.target.value })} />
        </div>
      )}
    </div>
  )
}

/**
 * One Monitoring card: charts over the same period that zoom together. Drag over a chart or move
 * the handles below to zoom.
 */
export function HistoryCard({
  title,
  extra,
  plots,
  domain,
  gap,
  period,
  onPeriod,
  onReload,
  loading,
  error,
  className,
}: {
  title: string
  /** Next to the title, e.g. a choice of network interface. */
  extra?: React.ReactNode
  plots: HistoryPlot[]
  domain: View
  gap: number
  period: Period
  onPeriod: (p: Period) => void
  onReload: () => void
  loading: boolean
  error: string | null
  className?: string
}) {
  const t = useT()
  const [full, setFull] = useState(false)
  const zoom = useZoom(domain, JSON.stringify(period))
  const [a, b] = zoom.view
  const long = b - a > 86400
  const format = (s: number) =>
    new Date(s * 1000).toLocaleString(document.documentElement.lang, long ? { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' } : { hour: '2-digit', minute: '2-digit' })
  const visible = useMemo(() => plots.map((p) => ({ ...p, points: p.points.filter((x) => x.t >= a && x.t <= b) })), [plots, a, b])

  const body = (height: number) => (
    <>
      <div className="flex justify-end gap-1 px-4 pt-2">
        <IconButton label={t('Refresh')} className="size-7" onClick={onReload}>
          <RefreshCw className={cx('size-3.5', loading && 'animate-spin')} />
        </IconButton>
        <IconButton label={t('Undo zoom')} className="size-7" disabled={!zoom.canUndo} onClick={zoom.undo}>
          <Undo2 className="size-3.5" />
        </IconButton>
        <IconButton label={t('Show the whole period')} className="size-7" disabled={!zoom.zoomed} onClick={zoom.reset}>
          <RotateCcw className="size-3.5" />
        </IconButton>
      </div>
      <div className="px-4 pb-4">
        <div className={cx('grid grid-cols-1 gap-6', plots.length > 1 && 'lg:grid-cols-2')}>
          {visible.map((p) => (
            <div key={p.title} className="min-w-0">
              {plots.length > 1 && <h3 className="mb-2 text-[13px] text-muted">{p.title}</h3>}
              <LineChart title={p.title} series={p.series} points={p.points} yMax={p.yMax} yFormat={p.yFormat} xFormat={format} height={height} gap={gap} range={zoom.view} onSelect={(from, to) => zoom.set([from, to])} />
            </div>
          ))}
        </div>
        {plots[0].points.length > 1 && <Brush points={plots[0].points} domain={domain} gap={gap} zoom={zoom} format={format} />}
        {error && <p className="mt-2 text-[13px] text-danger-text">{error}</p>}
      </div>
    </>
  )
  const picker = <PeriodPicker value={period} onChange={onPeriod} />
  return (
    <Card className={cx('min-w-0', className)}>
      <div className="flex min-h-14 flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-border px-5 py-2.5">
        <div className="flex items-center gap-2">
          <h2 className="text-[15px] font-semibold">{title}</h2>
          {extra}
          <IconButton label={t('Full screen: {title}', { title })} className="size-7" onClick={() => setFull(true)}>
            <Maximize2 className="size-3.5" />
          </IconButton>
        </div>
        {picker}
      </div>
      {body(200)}
      <Modal open={full} onClose={() => setFull(false)} title={title} size="xl">
        <div className="flex justify-end">{picker}</div>
        {body(320)}
      </Modal>
    </Card>
  )
}

const FRESH = 20_000
const cache = new Map<string, { at: number; data: Promise<unknown> }>()

/** Shares one request between the cards that show the same period. */
export function useShared<T>(key: string, load: () => Promise<T>, onError: (e: unknown) => string) {
  const [state, setState] = useState<{ key: string; data: T | null; error: string | null; loading: boolean }>({ key, data: null, error: null, loading: true })
  const fn = useRef(load)
  fn.current = load
  const current = useRef(key)
  current.current = key
  const run = async (force: boolean) => {
    const k = key
    const hit = cache.get(k)
    let p = !force && hit && Date.now() - hit.at < FRESH ? (hit.data as Promise<T>) : null
    if (!p) {
      p = fn.current()
      for (const [old, v] of cache) if (Date.now() - v.at > FRESH) cache.delete(old)
      cache.set(k, { at: Date.now(), data: p })
      p.catch(() => cache.delete(k))
    }
    setState((s) => ({ ...s, loading: true }))
    try {
      const data = await p
      if (current.current === k) setState({ key: k, data, error: null, loading: false })
      return true
    } catch (e) {
      if (current.current === k) setState((s) => ({ key: k, data: s.key === k ? s.data : null, error: onError(e), loading: false }))
      return false
    }
  }
  useEffect(() => {
    void run(false)
  }, [key])
  return { ...state, data: state.key === key ? state.data : null, reload: () => run(true), refresh: () => run(false) }
}
