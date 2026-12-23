import { useT } from '../lib/i18n'
import { useMemo, useState } from 'react'
import { useApi } from '../lib/hooks'
import { useRealtime } from '../lib/realtime'
import { bytes, clock, duration, fmtPct, pct, rate } from '../lib/format'
import type { MetricPoint, Server } from '../lib/types'
import { LineChart, type Point } from './charts'
import { Alert, CapacityBar, Card, CardHeader, Segmented } from './ui'

const RANGES = ['live', '1h', '24h', '7d', '30d'] as const
type Range = (typeof RANGES)[number]
const RANGE_KEY = 'kp-chart-range'
const S1 = 'var(--kp-series-1)'
const S2 = 'var(--kp-series-2)'
const P = 'var(--kp-primary)'

/** Server load at a glance: how full each resource is, updated with every sample. */
export function MetricCards({ server }: { server: Server }) {
  const rt = useRealtime()
  const t = useT()
  const m = rt.latest ?? (rt.online === false ? undefined : server.metrics)
  if (!m) return <Alert tone="warn">{t('The server agent is offline. Live metrics resume when it reconnects; history is still available.')}</Alert>
  const mem = pct(m.mem_used, m.mem_total)
  const disk = pct(m.disk_used, m.disk_total)
  const swap = pct(m.swap_used, m.swap_total)
  // Load counts waiting programs: as many as there are cores means fully busy.
  const cards: { label: string; value: string; sub: string; fill?: number }[] = [
    { label: 'CPU', value: fmtPct(m.cpu), sub: t('{n} cores', { n: server.cpus }), fill: m.cpu },
    { label: t('Memory'), value: fmtPct(mem), sub: `${bytes(m.mem_used)} / ${bytes(m.mem_total)}`, fill: mem },
    { label: t('Disk /'), value: fmtPct(disk), sub: `${bytes(m.disk_used)} / ${bytes(m.disk_total)}`, fill: disk },
    { label: t('Load'), value: m.load[0].toFixed(2), sub: `${m.load[1].toFixed(2)} · ${m.load[2].toFixed(2)}`, fill: pct(m.load[0], server.cpus) },
    { label: t('Swap'), value: m.swap_total ? fmtPct(swap) : t('off'), sub: m.swap_total ? `${bytes(m.swap_used)} / ${bytes(m.swap_total)}` : '-', fill: m.swap_total ? swap : undefined },
    { label: t('Uptime'), value: duration(m.uptime), sub: t('{n} processes', { n: m.procs }) },
  ]
  return (
    <div className="grid grid-cols-2 gap-4 md:grid-cols-3 xl:grid-cols-6">
      {cards.map((c) => (
        <Card key={c.label} className="flex flex-col p-4">
          <div className="text-xs text-muted">{c.label}</div>
          <div className="mt-1 text-xl font-semibold tabular-nums">{c.value}</div>
          <div className="truncate text-xs text-subtle tabular-nums">{c.sub}</div>
          {c.fill !== undefined && (
            <div className="mt-3">
              <CapacityBar label={c.label} value={c.fill} />
            </div>
          )}
        </Card>
      ))}
    </div>
  )
}

/** Traffic right now and since the server started. */
function TrafficDetails() {
  const t = useT()
  const m = useRealtime().latest
  const total = (n?: number) => (n === undefined ? '–' : bytes(n))
  const items = [
    { label: t('Upstream'), value: m ? rate(m.net_tx) : '–', color: S2 },
    { label: t('Downstream'), value: m ? rate(m.net_rx) : '–', color: S1 },
    { label: t('Total sent'), value: total(m?.net_tx_total) },
    { label: t('Total received'), value: total(m?.net_rx_total) },
  ]
  return (
    <dl className="grid grid-cols-2 gap-x-4 gap-y-3 border-b border-border px-5 py-3 sm:grid-cols-4" title={t('Totals since the server started')}>
      {items.map((i) => (
        <div key={i.label} className="min-w-0">
          <dt className="flex items-center gap-1.5 text-xs text-muted">
            {i.color && <span className="size-2 shrink-0 rounded-full" style={{ background: i.color }} aria-hidden />}
            {i.label}
          </dt>
          <dd className="mt-0.5 text-sm font-semibold tabular-nums">{i.value}</dd>
        </div>
      ))}
    </dl>
  )
}

/** Charts of the server's resources, live or over a longer range. */
export function Monitoring() {
  const rt = useRealtime()
  const tr = useT()
  // The chosen range survives leaving the page and a refresh.
  const [range, setRange] = useState<Range>(() => RANGES.find((r) => r === localStorage.getItem(RANGE_KEY)) ?? 'live')
  const pick = (r: Range) => {
    localStorage.setItem(RANGE_KEY, r)
    setRange(r)
  }
  const hist = useApi<MetricPoint[]>(range === 'live' ? null : `/server/metrics?range=${range}`)
  const live = rt.history

  const charts = useMemo(() => {
    if (range === 'live') {
      return {
        cpu: live.map<Point>((x) => ({ t: x.ts, v: [x.cpu] })),
        mem: live.map<Point>((x) => ({ t: x.ts, v: [pct(x.mem_used, x.mem_total)] })),
        net: live.map<Point>((x) => ({ t: x.ts, v: [x.net_rx, x.net_tx] })),
        io: live.map<Point>((x) => ({ t: x.ts, v: [x.disk_read, x.disk_write] })),
      }
    }
    const d = hist.data ?? []
    return {
      cpu: d.map<Point>((x) => ({ t: x.ts, v: [x.cpu] })),
      mem: d.map<Point>((x) => ({ t: x.ts, v: [x.mem] })),
      net: d.map<Point>((x) => ({ t: x.ts, v: [x.net_rx, x.net_tx] })),
      io: d.map<Point>((x) => ({ t: x.ts, v: [x.disk] })),
    }
    // rt.version re-renders the live charts
  }, [range, live, hist.data, rt.version])

  const xFmt = (t: number) =>
    range === '7d' || range === '30d'
      ? new Date(t * 1000).toLocaleDateString(document.documentElement.lang, { month: 'short', day: 'numeric' })
      : range === 'live'
        ? new Date(t * 1000).toLocaleTimeString(document.documentElement.lang, { hour: '2-digit', minute: '2-digit', second: '2-digit' })
        : clock(t)

  return (
    <div className="space-y-6">
      <div className="flex justify-end">
        <Segmented
          label={tr('Time range')}
          value={range}
          onChange={pick}
          options={RANGES.map((r) => ({ value: r, label: r === 'live' ? tr('Live') : r }))}
        />
      </div>
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <Card>
          <CardHeader title={tr('CPU usage')} />
          <div className="p-4">
            <LineChart live={range === 'live'} title={tr('CPU usage')} series={[{ name: 'CPU', color: P }]} points={charts.cpu} yMax={100} yFormat={(v) => `${Math.round(v)}%`} xFormat={xFmt} height={170} />
          </div>
        </Card>
        <Card>
          <CardHeader title={tr('Memory usage')} />
          <div className="p-4">
            <LineChart live={range === 'live'} title={tr('Memory usage')} series={[{ name: tr('Memory'), color: P }]} points={charts.mem} yMax={100} yFormat={(v) => `${Math.round(v)}%`} xFormat={xFmt} height={170} />
          </div>
        </Card>
        <Card>
          <CardHeader title={tr('Network traffic')} />
          <TrafficDetails />
          <div className="p-4">
            <LineChart
              live={range === 'live'}
              title={tr('Network traffic')}
              series={[
                { name: tr('Downstream'), color: S1 },
                { name: tr('Upstream'), color: S2 },
              ]}
              points={charts.net}
              yFormat={rate}
              xFormat={xFmt}
              height={170}
            />
          </div>
        </Card>
        <Card>
          <CardHeader title={tr(range === 'live' ? 'Disk I/O' : 'Disk usage')} />
          <div className="p-4">
            {range === 'live' ? (
              <LineChart
                live
                title={tr('Disk I/O')}
                series={[
                  { name: tr('Read'), color: S1 },
                  { name: tr('Write'), color: S2 },
                ]}
                points={charts.io}
                yFormat={rate}
                xFormat={xFmt}
                height={170}
              />
            ) : (
              <LineChart title={tr('Disk usage')} series={[{ name: tr('Disk'), color: P }]} points={charts.io} yMax={100} yFormat={(v) => `${Math.round(v)}%`} xFormat={xFmt} height={170} />
            )}
          </div>
        </Card>
      </div>
    </div>
  )
}

