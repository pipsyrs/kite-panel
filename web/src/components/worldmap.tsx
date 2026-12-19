import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Minus, Plus, RotateCcw } from 'lucide-react'
import world from '../assets/world.json'
import { fullView, fit, MAX_ZOOM, zoomAt, type View } from '../lib/mapview'
import { cx, IconButton } from './ui'
import { tt, useT } from '../lib/i18n'

// Choropleth of blocked requests per country. Map: Natural Earth via world-atlas (public domain / ISC).
// One hue, light to dark (sequential); countries without blocks stay neutral.

const map = world as { w: number; h: number; countries: Record<string, string>; centroids: Record<string, number[]> }
const STEPS = [22, 40, 58, 78, 100] // % of the ramp end mixed into the empty-country colour

export const countryName = (() => {
  let dn: Intl.DisplayNames | null = null
  try {
    dn = new Intl.DisplayNames(['en'], { type: 'region' })
  } catch {
    /* very old browsers */
  }
  return (cc: string) => (cc ? (dn?.of(cc) ?? cc) : tt('Unknown'))
})()

// The map is a Natural Earth projection; these constants were fitted to its centroids.
const project = (lat: number, lon: number): [number, number] => {
  const l = (lon * Math.PI) / 180
  const p = (lat * Math.PI) / 180
  const p2 = p * p
  const p4 = p2 * p2
  const x = l * (0.8707 - 0.131979 * p2 + p4 * (-0.013791 + p4 * (0.003971 * p2 - 0.001529 * p4)))
  const y = p * (1.007226 + p2 * (0.015085 + p4 * (-0.044475 + 0.028874 * p2 - 0.005916 * p4)))
  return [480.12 + 176.05 * x, 271.12 - 176.94 * y]
}

// Places too small for the map's country shapes: [lat, lon].
const smallPlaces: Record<string, [number, number]> = {
  SG: [1.35, 103.82], HK: [22.32, 114.17], MO: [22.2, 113.55], BH: [26.07, 50.55], MT: [35.9, 14.4], MV: [3.2, 73.2], MU: [-20.3, 57.6],
  SC: [-4.68, 55.49], BB: [13.19, -59.54], LC: [13.9, -60.98], VC: [13.25, -61.2], GD: [12.12, -61.68], AG: [17.06, -61.8], KN: [17.3, -62.7],
  DM: [15.41, -61.37], AD: [42.5, 1.52], MC: [43.74, 7.42], LI: [47.16, 9.55], SM: [43.94, 12.46], VA: [41.9, 12.45], GI: [36.14, -5.35],
  JE: [49.21, -2.13], GG: [49.45, -2.58], IM: [54.24, -4.55], BM: [32.31, -64.75], KY: [19.31, -81.25], AW: [12.52, -69.97], CW: [12.17, -68.98],
  CV: [16.0, -24.0], KM: [-11.65, 43.33], ST: [0.19, 6.61], TO: [-21.18, -175.2], WS: [-13.76, -172.1], FM: [6.92, 158.16], MH: [7.1, 171.2],
  PW: [7.5, 134.6], NR: [-0.52, 166.93], TV: [-8.52, 179.2], KI: [1.87, -157.36], PR: [18.22, -66.59], GU: [13.44, 144.79], RE: [-21.11, 55.53],
  MQ: [14.64, -61.02], GP: [16.25, -61.58], BS: [25.03, -77.4], TT: [10.69, -61.22], BN: [4.54, 114.73], PS: [31.95, 35.23], QA: [25.3, 51.2],
  CY: [35.1, 33.4], LU: [49.8, 6.13], XK: [42.6, 20.9], MP: [15.2, 145.75], VI: [18.34, -64.9], VG: [18.42, -64.64], TC: [21.69, -71.8],
}

/** Where a country sits on the map, or null when it is not on it. */
export function countryPoint(cc: string): [number, number] | null {
  const c = map.centroids[cc]
  if (c) return [c[0], c[1]]
  const p = smallPlaces[cc]
  return p ? project(p[0], p[1]) : null
}

export const mapSize = { w: map.w, h: map.h }

export function flag(cc: string) {
  return /^[A-Z]{2}$/.test(cc) ? String.fromCodePoint(...[...cc].map((c) => 0x1f1a5 + c.charCodeAt(0))) : ''
}

/** Zoom and pan: buttons, Ctrl + wheel, pinch, double click, drag and the keyboard. */
function useMapView() {
  const svg = useRef<SVGSVGElement>(null)
  const [view, setView] = useState<View>(fullView)
  const [moving, setMoving] = useState(false) // follows the hand at once; buttons glide
  const pointers = useRef(new Map<number, { x: number; y: number }>())
  // Screen pixels to map units.
  const toMap = (clientX: number, clientY: number) => {
    const r = svg.current!.getBoundingClientRect()
    return { x: ((clientX - r.left) / r.width) * map.w, y: ((clientY - r.top) / r.height) * map.h }
  }
  const zoom = useCallback((factor: number, at = { x: map.w / 2, y: map.h / 2 }) => setView((v) => zoomAt(v, factor, at.x, at.y, map.w, map.h)), [])
  const pan = useCallback((dx: number, dy: number) => setView((v) => fit({ ...v, x: v.x + dx, y: v.y + dy }, map.w, map.h)), [])

  // React's wheel listener is passive and could not stop the browser from zooming the page.
  useEffect(() => {
    const el = svg.current
    if (!el) return
    let idle: ReturnType<typeof setTimeout>
    const onWheel = (e: WheelEvent) => {
      if (!e.ctrlKey && !e.metaKey) return // a plain wheel keeps scrolling the page
      e.preventDefault()
      setMoving(true)
      clearTimeout(idle)
      idle = setTimeout(() => setMoving(false), 150)
      const lines = e.deltaMode === 1 ? 16 : 1
      zoom(Math.exp(-Math.max(-100, Math.min(100, e.deltaY * lines)) * 0.006), toMap(e.clientX, e.clientY))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => {
      clearTimeout(idle)
      el.removeEventListener('wheel', onWheel)
    }
  }, [zoom])

  const release = (e: React.PointerEvent) => {
    pointers.current.delete(e.pointerId)
    if (!pointers.current.size) setMoving(false)
  }
  const handlers = {
    onPointerDown: (e: React.PointerEvent<SVGSVGElement>) => {
      if (e.button !== 0) return
      pointers.current.set(e.pointerId, toMap(e.clientX, e.clientY))
      if (view.z > 1 || pointers.current.size > 1) e.currentTarget.setPointerCapture(e.pointerId)
    },
    onPointerMove: (e: React.PointerEvent<SVGSVGElement>) => {
      const all = pointers.current
      const was = all.get(e.pointerId)
      if (!was) return
      const now = toMap(e.clientX, e.clientY)
      if (all.size === 1) {
        if (view.z === 1) return
        setMoving(true)
        pan(now.x - was.x, now.y - was.y)
      } else {
        const other = [...all].find(([id]) => id !== e.pointerId)![1]
        const before = Math.hypot(was.x - other.x, was.y - other.y)
        const after = Math.hypot(now.x - other.x, now.y - other.y)
        setMoving(true)
        if (before > 0) zoom(after / before, { x: (now.x + other.x) / 2, y: (now.y + other.y) / 2 })
      }
      all.set(e.pointerId, now)
    },
    onPointerUp: release,
    onPointerCancel: release,
    onDoubleClick: (e: React.MouseEvent) => zoom(2, toMap(e.clientX, e.clientY)),
    onKeyDown: (e: React.KeyboardEvent) => {
      const keys: Record<string, () => void> = {
        '+': () => zoom(1.5),
        '=': () => zoom(1.5),
        '-': () => zoom(1 / 1.5),
        '0': () => setView(fullView),
        ArrowLeft: () => pan(60, 0),
        ArrowRight: () => pan(-60, 0),
        ArrowUp: () => pan(0, 60),
        ArrowDown: () => pan(0, -60),
      }
      const act = keys[e.key]
      if (!act || e.ctrlKey || e.metaKey || e.altKey || (e.key.startsWith('Arrow') && view.z === 1)) return
      e.preventDefault()
      act()
    },
  }
  return { svg, view, moving, zoom, reset: () => setView(fullView), handlers }
}

/** One country; only redrawn when its own colour or the hover changes. */
const Country = memo(function Country({ cc, d, fill, dim, onHover }: { cc: string; d: string; fill: string; dim: boolean; onHover: (cc: string, e: React.MouseEvent<SVGPathElement>) => void }) {
  return <path d={d} fill={fill} stroke="var(--kp-surface)" strokeWidth={0.6} vectorEffect="non-scaling-stroke" className={cx('transition-opacity', dim && 'opacity-80')} onMouseMove={(e) => onHover(cc, e)} />
})

/** overlay draws on top in map units; it gets the zoom, to keep its own sizes constant. */
export function WorldMap({ counts, label = 'Blocked requests', overlay }: { counts: Record<string, number>; label?: string; overlay?: (zoom: number) => ReactNode }) {
  const t = useT()
  const { svg, view, moving, zoom, reset, handlers } = useMapView()
  const [hover, setHover] = useState<{ cc: string; x: number; y: number } | null>(null)
  const onHover = useCallback((cc: string, e: React.MouseEvent<SVGPathElement>) => {
    const r = e.currentTarget.ownerSVGElement!.getBoundingClientRect()
    setHover({ cc, x: e.clientX - r.left, y: e.clientY - r.top })
  }, [])
  const max = Math.max(0, ...Object.values(counts))
  // Log buckets: one noisy country should not wash out the rest.
  const step = useMemo(() => {
    const top = Math.log10(max + 1)
    return (n: number) => (n <= 0 || top === 0 ? -1 : Math.min(STEPS.length - 1, Math.floor((Math.log10(n + 1) / top) * STEPS.length - 1e-9)))
  }, [max])
  const fill = (cc: string) => {
    const s = step(counts[cc] ?? 0)
    return s < 0 ? 'var(--kp-surface-2)' : `color-mix(in oklab, var(--kp-map-hi, var(--kp-primary)) ${STEPS[s]}%, var(--kp-surface-2))`
  }
  const bounds = STEPS.map((_, i) => Math.round(10 ** ((Math.log10(max + 1) * (i + 1)) / STEPS.length) - 1))
  return (
    <figure className="relative m-0">
      <svg
        ref={svg}
        viewBox={`0 0 ${map.w} ${map.h}`}
        className={cx('block h-auto w-full rounded-lg select-none', view.z > 1 && (moving ? 'cursor-grabbing' : 'cursor-grab'))}
        style={{ touchAction: view.z > 1 ? 'none' : 'pan-y' }}
        role="group"
        tabIndex={0}
        aria-label={t('{label} by country', { label: t(label) })}
        onMouseLeave={() => setHover(null)}
        {...handlers}
      >
        <g style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.z})`, transition: moving ? undefined : 'transform 250ms ease-out' }}>
          {Object.entries(map.countries).map(([cc, d]) => (
            <Country key={cc} cc={cc} d={d} fill={fill(cc)} dim={!!hover && hover.cc !== cc} onHover={onHover} />
          ))}
          {overlay && <g pointerEvents="none">{overlay(view.z)}</g>}
        </g>
      </svg>
      <div className="absolute top-0 right-0 flex flex-col gap-1 rounded-lg border border-border bg-surface/90 p-1 shadow-sm" role="group" aria-label={t('Map zoom')}>
        <IconButton label={t('Zoom in')} className="size-7" disabled={view.z >= MAX_ZOOM} onClick={() => zoom(1.5)}>
          <Plus className="size-4" />
        </IconButton>
        <IconButton label={t('Zoom out')} className="size-7" disabled={view.z <= 1} onClick={() => zoom(1 / 1.5)}>
          <Minus className="size-4" />
        </IconButton>
        <IconButton label={t('Show the whole map')} className="size-7" disabled={view.z <= 1} onClick={reset}>
          <RotateCcw className="size-3.5" />
        </IconButton>
      </div>
      {hover && !moving && (
        <div
          className="pointer-events-none absolute z-10 rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs shadow-lg"
          style={{ left: Math.min(hover.x + 12, 9999), top: hover.y + 12, transform: hover.x > 600 ? 'translateX(-110%)' : undefined }}
        >
          <div className="font-medium">
            {flag(hover.cc)} {countryName(hover.cc)}
          </div>
          <div className="text-muted tabular-nums">
            {(counts[hover.cc] ?? 0).toLocaleString()} {t(label).toLowerCase()}
          </div>
        </div>
      )}
      <figcaption className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-muted">
        <span className="flex items-center gap-1.5">
          <span className="size-3 rounded-sm border border-border" style={{ background: 'var(--kp-surface-2)' }} aria-hidden /> {t('None')}
        </span>
        {max > 0 &&
          STEPS.map((p, i) => (
            <span key={p} className="flex items-center gap-1.5">
              <span className="size-3 rounded-sm" style={{ background: `color-mix(in oklab, var(--kp-map-hi, var(--kp-primary)) ${p}%, var(--kp-surface-2))` }} aria-hidden />
              {i === 0 ? 1 : bounds[i - 1] + 1}–{bounds[i]}
            </span>
          ))}
        <span className="text-subtle sm:ml-auto">{t('Ctrl + scroll or pinch to zoom, drag to move')}</span>
      </figcaption>
      <table className="sr-only">
        <caption>{t('{label} by country', { label: t(label) })}</caption>
        <tbody>
          {Object.entries(counts)
            .sort((a, b) => b[1] - a[1])
            .map(([cc, n]) => (
              <tr key={cc}>
                <th scope="row">{countryName(cc)}</th>
                <td>{n}</td>
              </tr>
            ))}
        </tbody>
      </table>
    </figure>
  )
}
