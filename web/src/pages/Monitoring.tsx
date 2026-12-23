import { useMemo, useState } from 'react'
import { Navigate, useSearchParams } from 'react-router'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { bytes, pct, rate } from '../lib/format'
import { useApi, useDocumentTitle, useSavedForm } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useLive } from '../lib/live'
import { periodBounds, type Period } from '../lib/period'
import type { MetricPoint, MetricsInfo, Server } from '../lib/types'
import type { Point } from '../components/charts'
import { HistoryCard, useShared, type HistoryPlot } from '../components/historychart'
import { Alert, Button, Card, Input, PageHeader, Segmented, Select, Switch, useConfirm, useToast } from '../components/ui'

const S1 = 'var(--kp-series-1)'
const S2 = 'var(--kp-series-2)'
const S3 = 'var(--kp-series-3)'
const P = 'var(--kp-primary)'
const percent = (v: number) => `${Math.round(v)}%`
const number = (v: number) => (v >= 100 ? Math.round(v).toLocaleString() : v.toFixed(v < 10 ? 2 : 1))

type Net = Pick<MetricPoint, 'ts' | 'net_rx' | 'net_tx'>

/** Points that have every value: older minutes lack some of them. */
function pick<T extends { ts: number }>(rows: T[] | null, ...get: ((r: T) => number | null)[]): Point[] {
  return (rows ?? []).flatMap((r) => {
    const v = get.map((g) => g(r))
    return v.every((x) => x !== null) ? [{ t: r.ts, v: v as number[] }] : []
  })
}

/** The history of one card's own period. */
function useHistory<T>(iface = '') {
  const [period, setPeriod] = useState<Period>({ id: 'today' })
  const [bounds, setBounds] = useState(() => periodBounds(period))
  const choose = (p: Period) => {
    setPeriod(p)
    setBounds(periodBounds(p))
  }
  const [from, to] = bounds
  const res = useShared<T[]>(`${iface}|${from}|${to}`, () => api.get<T[]>(`/server/metrics?${new URLSearchParams({ from: String(from), to: String(to), ...(iface && { iface }) })}`), errorMessage)
  const [kept, setKept] = useState<{ of: string; rows: T[] } | null>(null)
  const of = JSON.stringify([period, iface])
  if (res.data && (kept?.rows !== res.data || kept.of !== of)) setKept({ of, rows: res.data })
  // A running period grows every minute: move its end, and keep the old points until the new ones are in.
  const again = () => {
    const next = periodBounds(period)
    if (next[1] === to && next[0] === from) return res.reload()
    setBounds(next)
  }
  useLive(again, { every: period.id === 'yesterday' ? 0 : 60_000 })
  const rows = res.data ?? (kept?.of === of ? kept.rows : null)
  const bucket = Math.ceil((to - from) / (720 * 60)) * 60
  return { rows, card: { period, onPeriod: choose, domain: bounds, gap: bucket * 3, onReload: again, loading: res.loading, error: res.error } }
}

function LoadCard({ cpus }: { cpus: number }) {
  const t = useT()
  const h = useHistory<MetricPoint>()
  const plots = useMemo<HistoryPlot[]>(
    () => [
      { title: t('Resource usage'), series: [{ name: t('Resource usage'), color: S2 }], points: pick(h.rows, (r) => pct(r.load1, cpus)), yMax: 100, yFormat: percent },
      {
        title: t('Load details'),
        series: [
          { name: t('1 min'), color: S1 },
          { name: t('5 min'), color: S2 },
          { name: t('15 min'), color: S3 },
        ],
        points: pick(h.rows, (r) => r.load1, (r) => r.load5, (r) => r.load15),
        yFormat: number,
      },
    ],
    [h.rows, cpus, t],
  )
  return <HistoryCard title={t('Load average')} className="xl:col-span-2" plots={plots} {...h.card} />
}

function PercentCard({ title, value, className }: { title: string; className?: string; value: (r: MetricPoint) => number | null }) {
  const h = useHistory<MetricPoint>()
  const plots = useMemo<HistoryPlot[]>(() => [{ title, series: [{ name: title, color: P }], points: pick(h.rows, value), yMax: 100, yFormat: percent }], [h.rows, title, value])
  return <HistoryCard title={title} className={className} plots={plots} {...h.card} />
}

type DiskView = 'speed' | 'ops' | 'wait'

function DiskCard() {
  const t = useT()
  const h = useHistory<MetricPoint>()
  // Bytes, counts and milliseconds need their own axis each.
  const [view, setView] = useState<DiskView>('speed')
  const plots = useMemo<HistoryPlot[]>(() => {
    const title = t('Disk I/O')
    if (view === 'ops') return [{ title, series: [{ name: t('Reads and writes per second'), color: P }], points: pick(h.rows, (r) => r.disk_ops), yFormat: number }]
    if (view === 'wait') return [{ title, series: [{ name: t('Wait per read or write'), color: P }], points: pick(h.rows, (r) => r.disk_wait), yFormat: (v) => `${number(v)} ms` }]
    return [
      {
        title,
        series: [
          { name: t('Read'), color: S1 },
          { name: t('Write'), color: S2 },
        ],
        points: pick(h.rows, (r) => r.disk_read, (r) => r.disk_write),
        yFormat: rate,
      },
    ]
  }, [h.rows, view, t])
  const choice = (
    <Segmented<DiskView>
      label={t('Show')}
      value={view}
      onChange={setView}
      options={[
        { value: 'speed', label: t('Speed') },
        { value: 'ops', label: t('Count') },
        { value: 'wait', label: t('Wait') },
      ]}
    />
  )
  return <HistoryCard title={t('Disk I/O')} extra={choice} plots={plots} {...h.card} />
}

function NetworkCard({ ifaces }: { ifaces: string[] }) {
  const t = useT()
  const [iface, setIface] = useState('')
  const h = useHistory<Net>(iface)
  const plots = useMemo<HistoryPlot[]>(
    () => [
      {
        title: t('Network I/O'),
        series: [
          { name: t('Upstream'), color: S2 },
          { name: t('Downstream'), color: S1 },
        ],
        points: pick(h.rows, (r) => r.net_tx, (r) => r.net_rx),
        yFormat: rate,
      },
    ],
    [h.rows, t],
  )
  const choice = (
    <Select aria-label={t('Network interface')} className="h-8 w-32" value={iface} onChange={(e) => setIface(e.target.value)}>
      <option value="">{t('All')}</option>
      {ifaces.map((i) => (
        <option key={i} value={i}>
          {i}
        </option>
      ))}
    </Select>
  )
  return <HistoryCard title={t('Network I/O')} extra={choice} plots={plots} {...h.card} />
}

/** Whether history is stored, for how long, and how much space it takes. */
function StorageBar({ info, reload }: { info: MetricsInfo; reload: () => void }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const [days, setDays] = useState('')
  const [busy, setBusy] = useState('')
  useSavedForm(info.days, (d) => setDays(String(d)))
  const valid = /^\d+$/.test(days) && Number(days) >= 1 && Number(days) <= 365
  const run = async (what: string, fn: () => Promise<unknown>, done: string) => {
    setBusy(what)
    try {
      await fn()
      toast('ok', done)
      reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }
  return (
    <Card className="mb-4 flex flex-wrap items-center gap-x-8 gap-y-3 px-5 py-3 text-[13px]">
      <div className="flex items-center gap-3">
        <span className="text-muted">{t('Monitoring status')}</span>
        <Switch
          label={t('Monitoring status')}
          checked={info.enabled}
          disabled={!!busy}
          onChange={(on) => run('switch', () => api.put('/settings', { metrics_enabled: on ? 'on' : 'off' }), on ? t('Monitoring is on') : t('Monitoring is off'))}
        />
      </div>
      <form
        className="flex items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid) void run('days', () => api.put('/settings', { metrics_retention_days: String(Number(days)) }), t('Settings saved'))
        }}
      >
        <label htmlFor="m-days" className="text-muted">
          {t('Days to keep')}
        </label>
        <Input id="m-days" inputMode="numeric" className="h-8 w-20" value={days} aria-invalid={!valid} onChange={(e) => setDays(e.target.value.trim())} />
        <Button type="submit" size="sm" variant="secondary" loading={busy === 'days'} disabled={!valid || Number(days) === info.days}>
          {t('Save')}
        </Button>
      </form>
      <div className="flex items-center gap-3">
        <span className="text-muted">
          {t('History size:')} <span className="font-medium text-fg tabular-nums">{bytes(info.size)}</span>
        </span>
        <Button
          size="sm"
          variant="secondary"
          loading={busy === 'clear'}
          onClick={async () => {
            if (await confirm({ title: t('Delete the monitoring history?'), message: t('Every chart starts empty again. Alerts, uptime checks and logs are kept.'), confirmLabel: t('Delete'), danger: true }))
              await run('clear', () => api.del('/server/metrics'), t('Monitoring history deleted'))
          }}
        >
          {t('Clear history')}
        </Button>
      </div>
    </Card>
  )
}

const cpuOf = (r: MetricPoint) => r.cpu
const memOf = (r: MetricPoint) => r.mem
const swapOf = (r: MetricPoint) => r.swap

// The tabs this page had before 0.35.
const moved: Record<string, string> = { alerts: '/alerts', uptime: '/uptime', processes: '/processes', notifications: '/settings?tab=notifications' }

export default function Monitoring() {
  const t = useT()
  const { can } = useAuth()
  const { panelName } = useBranding()
  const [params] = useSearchParams()
  useDocumentTitle(t('Monitoring'), panelName)
  const info = useApi<MetricsInfo>('/server/metrics/info')
  const server = useApi<Server>('/server')
  const [round, setRound] = useState(0) // remounts the charts after the history was deleted
  const old = moved[params.get('tab') ?? '']
  if (old) return <Navigate to={old} replace />
  return (
    <>
      <PageHeader title={t('Monitoring')} description={t('How busy this server was. Drag over a chart to zoom in.')} />
      {info.error && !info.data && <Alert>{info.error}</Alert>}
      {info.data && can('settings.manage') && (
        <StorageBar
          info={info.data}
          reload={() => {
            void info.reload()
            setRound((n) => n + 1)
          }}
        />
      )}
      {info.data && !info.data.enabled && (
        <div className="mb-4">
          <Alert tone="warn">{t('Monitoring is off: nothing new is recorded. Live values and alerts keep working.')}</Alert>
        </div>
      )}
      <div key={round} className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <LoadCard cpus={server.data?.cpus || 1} />
        <PercentCard title="CPU" value={cpuOf} />
        <PercentCard title={t('Memory')} value={memOf} />
        <DiskCard />
        <NetworkCard ifaces={info.data?.ifaces ?? []} />
        <PercentCard title={t('Swap usage')} value={swapOf} className="xl:col-span-2" />
      </div>
    </>
  )
}
