import { useCallback, useEffect, useRef, useState } from 'react'
import { Ban } from 'lucide-react'
import { useApi } from '../lib/hooks'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ruleColor, ruleGroups, ruleLabels } from '../lib/waf'
import { tt, useT } from '../lib/i18n'
import { Card, CardHeader, Checkbox, IconButton, cx } from './ui'
import { WorldMap, countryName, countryPoint, flag } from './worldmap'

// Live attack map: the agent streams what the WAF logs every 2 seconds ("waf.live"),
// each event is drawn as an arc from its country to the server.

interface LiveEvent {
  t: number
  ip: string
  country?: string
  site: string
  rule: string
  method: string
  path: string
  status: number
}

interface FeedItem extends LiveEvent {
  id: number
}

interface Arc {
  id: number
  from: [number, number] | null
  color: string
  delay: number // ms
}

const FEED = 60 // rows kept in the feed
const MAX_ARCS = 60 // drawn at once; the rest only count
const ARC_MS = 1800
const BATCH_MS = 2000 // the agent's send interval: arcs of a batch spread over it

// The server never bans itself, so its own requests get no block button.
const isLoopback = (ip: string) => ip.startsWith('127.') || ip === '::1'

function arcPath(a: [number, number], b: [number, number]) {
  const [x1, y1] = a
  const [x2, y2] = b
  const d = Math.hypot(x2 - x1, y2 - y1)
  // Control point lifted above the middle: longer trips arc higher.
  const cx = (x1 + x2) / 2
  const cy = Math.min(y1, y2) - Math.min(d * 0.35, 140)
  return `M${x1.toFixed(1)},${y1.toFixed(1)} Q${cx.toFixed(1)},${cy.toFixed(1)} ${x2.toFixed(1)},${y2.toFixed(1)}`
}

const time = (t: number) => new Date(t * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })

export function LiveAttackMap({ counts, block }: { counts: Record<string, number>; block: (ip: string) => void }) {
  const t = useT()
  const where = useApi<{ country: string; geo: boolean }>('/waf/live')
  const server = where.data?.country ? countryPoint(where.data.country) : null
  const [live, setLive] = useState(true)
  const [feed, setFeed] = useState<FeedItem[]>([])
  const [arcs, setArcs] = useState<Arc[]>([])
  const [extra, setExtra] = useState<Record<string, number>>({})
  const [total, setTotal] = useState(0)
  const [perMin, setPerMin] = useState(0)
  const seq = useRef(0)
  const minute = useRef<{ at: number; n: number }[]>([])

  // New stats include what was added live: start over.
  useEffect(() => setExtra({}), [counts])

  const onEvent = useCallback(
    (e: RtEvent) => {
      if (e.type !== 'waf.live' || !live) return
      const batch = e.data as { events: LiveEvent[]; dropped?: number }
      const evs = batch.events ?? []
      const n = evs.length + (batch.dropped ?? 0)
      const now = Date.now()
      minute.current = [...minute.current.filter((m) => m.at > now - 60_000), { at: now, n }]
      setPerMin(minute.current.reduce((s, m) => s + m.n, 0))
      setTotal((v) => v + n)
      setFeed((f) => [...evs.map((ev) => ({ ...ev, id: ++seq.current })).reverse(), ...f].slice(0, FEED))
      setExtra((x) => {
        const y = { ...x }
        for (const ev of evs) if (ev.country) y[ev.country] = (y[ev.country] ?? 0) + 1
        return y
      })
      if (document.hidden || !evs.length) return
      const step = BATCH_MS / evs.length
      const fresh: Arc[] = evs.map((ev, i) => ({
        id: ++seq.current,
        from: ev.country ? countryPoint(ev.country) : null,
        color: ruleColor(ev.rule),
        delay: Math.round(i * step),
      }))
      setArcs((a) => [...a, ...fresh].slice(-MAX_ARCS))
      const ids = new Set(fresh.map((a) => a.id))
      setTimeout(() => setArcs((a) => a.filter((x) => !ids.has(x.id))), BATCH_MS + ARC_MS + 100)
    },
    [live],
  )
  useRealtimeEvent(onEvent)

  const merged = { ...counts }
  for (const [cc, n] of Object.entries(extra)) merged[cc] = (merged[cc] ?? 0) + n

  // Sizes are divided by the zoom, so arcs and the marker look the same at every zoom.
  const overlay = (z: number) => (
    <>
      {arcs.map((a) => {
        const style = { '--c': a.color, '--d': `${a.delay}ms`, '--z': z } as React.CSSProperties
        const hitDelay = { ...style, '--d': `${a.delay + ARC_MS / 2}ms` } as React.CSSProperties
        return (
          <g key={a.id}>
            {a.from && <circle cx={a.from[0]} cy={a.from[1]} r={9 / z} className="kp-arc-ring" style={style} />}
            {a.from && server && <path d={arcPath(a.from, server)} pathLength={1} className="kp-arc-line" style={style} />}
            {server && <circle cx={server[0]} cy={server[1]} r={14 / z} className="kp-arc-ring" style={a.from ? hitDelay : style} />}
          </g>
        )
      })}
      {server && (
        <g>
          <circle cx={server[0]} cy={server[1]} r={12 / z} fill="none" stroke="var(--kp-fg)" strokeWidth={1 / z} className="kp-server-ping" />
          <circle cx={server[0]} cy={server[1]} r={3.5 / z} fill="var(--kp-fg)" stroke="var(--kp-surface)" strokeWidth={1.5 / z} />
          <text x={server[0]} y={server[1] - 9 / z} textAnchor="middle" fontSize={11 / z} fontWeight={600} fill="var(--kp-fg)" stroke="var(--kp-surface)" strokeWidth={3 / z} paintOrder="stroke">
            {t('Your server')}
          </text>
        </g>
      )}
    </>
  )

  return (
    <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
      <Card>
        <CardHeader
          title={t('Live attacks')}
          description={t('Each blocked request flies from its country to your server as it happens.')}
          actions={<Checkbox label={t('Live')} checked={live} onChange={(e) => setLive(e.target.checked)} />}
        />
        <div className="p-5">
          <div className="mb-4 flex flex-wrap items-center gap-x-6 gap-y-2 text-[13px]">
            <span className="flex items-center gap-2">
              <span className={cx('size-2 rounded-full', live ? 'animate-pulse bg-ok' : 'bg-subtle')} aria-hidden />
              <span className="font-medium">{live ? t('Live') : t('Paused')}</span>
            </span>
            <span className="text-muted">
              {t('Last minute')}: <span className="font-semibold text-fg tabular-nums">{perMin.toLocaleString()}</span>
            </span>
            <span className="text-muted">
              {t('Since you opened this page')}: <span className="font-semibold text-fg tabular-nums">{total.toLocaleString()}</span>
            </span>
          </div>
          <ul className="mb-3 flex flex-wrap gap-x-4 gap-y-1.5 text-xs text-muted" aria-label={t('Legend')}>
            {ruleGroups.map((g) => (
              <li key={g.key} className="flex items-center gap-1.5">
                <span className="h-0.5 w-4 rounded-full" style={{ background: g.color }} aria-hidden />
                {t(g.label)}
              </li>
            ))}
          </ul>
          <WorldMap counts={merged} overlay={overlay} />
          {where.data && !server && (
            <p className="mt-3 text-xs text-muted">
              {where.data.geo ? t("Your server's location is unknown, so attacks are shown where they come from only.") : t('Attack origins appear once the country database is ready.')}
            </p>
          )}
        </div>
      </Card>
      {/* Wide screens: as tall as the map card, scrolling inside. */}
      <div className="xl:relative">
        <Card className="flex max-h-[480px] flex-col xl:absolute xl:inset-0 xl:max-h-none">
          <CardHeader title={t('Live feed')} description={t('Newest first')} />
          {feed.length === 0 ? (
            <p className="px-5 py-10 text-center text-[13px] text-muted">{live ? t('Waiting for attacks… Blocked requests appear here as they happen.') : t('Paused: turn on Live to follow new events.')}</p>
          ) : (
            <ul className="min-h-0 flex-1 divide-y divide-border overflow-y-auto">
              {feed.map((e) => (
                <li key={e.id} className="flex items-start gap-3 px-5 py-2.5">
                  <span className="mt-1.5 size-2 shrink-0 rounded-full" style={{ background: ruleColor(e.rule) }} aria-hidden />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5 text-[13px] font-medium">
                      {tt(ruleLabels[e.rule]) ?? e.rule}
                    </div>
                    <div className="truncate font-mono text-xs text-muted" title={`${e.method} ${e.path}`}>
                      {e.method} {e.path}
                    </div>
                    <div className="mt-0.5 truncate text-xs text-subtle">
                      {e.country && <span title={countryName(e.country)}>{flag(e.country)} </span>}
                      <span className="font-mono">{e.ip}</span> → {e.site}
                    </div>
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1">
                    <span className="text-xs text-subtle tabular-nums">{time(e.t)}</span>
                    {!isLoopback(e.ip) && (
                      <IconButton label={t('Block {ip}', { ip: e.ip })} className="size-6" onClick={() => block(e.ip)}>
                        <Ban className="size-3.5" />
                      </IconButton>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>
    </div>
  )
}
