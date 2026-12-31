import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { ArrowDownWideNarrow, ArrowUpNarrowWide } from 'lucide-react'
import { bytes } from '../../lib/format'
import { useApi } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import { dayTime, perDay, topSites, type WPMetric, type WPStats } from '../../lib/wordpress'
import { LineChart } from '../charts'
import { Alert, Button, IconButton, Loading, Modal, cx } from '../ui'

const metrics: { value: WPMetric; label: string; hint: string }[] = [
  { value: 'bytes', label: 'Traffic', hint: 'Data sent to visitors.' },
  { value: 'requests', label: 'Requests', hint: 'Every request, files included.' },
  { value: 'ips', label: 'IPs', hint: 'Different addresses.' },
  { value: 'visitors', label: 'Visitors', hint: 'Different address and browser, without known bots.' },
  { value: 'views', label: 'Page views', hint: 'Pages opened, without files and known bots.' },
]
const show = (m: WPMetric, v: number) => (m === 'bytes' ? bytes(v) : Math.round(v).toLocaleString())
const dayLabel = (unix: number) => new Date(unix * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'short' })

/** Traffic of all WordPress websites together. */
export function StatsModal({ onClose }: { onClose: () => void }) {
  const t = useT()
  const { data, error } = useApi<WPStats>('/wordpress/stats')
  const [metric, setMetric] = useState<WPMetric>('requests')
  const [desc, setDesc] = useState(true)
  const sites = useMemo(() => data?.sites ?? [], [data])
  const points = useMemo(() => perDay(sites, metric).map((d) => ({ t: dayTime(d.date), v: [d.value] })), [sites, metric])
  const top = topSites(sites, metric, desc)
  const peak = Math.max(1, ...top.map((s) => s.value))
  const label = t(metrics.find((m) => m.value === metric)!.label)
  return (
    <Modal open onClose={onClose} title={t('Statistics')} description={t('All WordPress websites together, from their access logs.')} size="xl" footer={<Button onClick={onClose}>{t('Close')}</Button>}>
      {error && <Alert>{error}</Alert>}
      {!data && !error && (
        <>
          <Loading />
          <p className="text-center text-xs text-muted">{t('Reading the logs of the last 7 days. The first time can take a moment.')}</p>
        </>
      )}
      {data && (
        <div className="space-y-6">
          {data.partial && <Alert tone="warn">{t('Some websites could not be read and are missing here.')}</Alert>}
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-5">
            {metrics.map((m) => {
              const d = perDay(sites, m.value)
              const at = (n: number) => show(m.value, d.at(n)?.value ?? 0)
              return (
                <button
                  key={m.value}
                  type="button"
                  aria-pressed={metric === m.value}
                  title={t(m.hint)}
                  onClick={() => setMetric(m.value)}
                  className={cx('rounded-lg border p-3 text-left transition-colors', metric === m.value ? 'border-primary bg-primary-soft' : 'border-border hover:bg-surface-2')}
                >
                  <div className="text-xs text-muted">{t(m.label)}</div>
                  <div className="mt-1 text-lg font-semibold tabular-nums">{at(-1)}</div>
                  <dl className="mt-1 grid grid-cols-[1fr_auto] gap-x-2 text-xs text-subtle tabular-nums">
                    <dt>{t('Yesterday')}</dt>
                    <dd>{at(-2)}</dd>
                    <dt>{t('Day before')}</dt>
                    <dd>{at(-3)}</dd>
                  </dl>
                </button>
              )
            })}
          </div>
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-[2fr_3fr]">
            <section>
              <div className="mb-2 flex items-center justify-between">
                <h3 className="text-sm font-medium">{t(desc ? 'Top 5 today · {metric}' : 'Lowest 5 today · {metric}', { metric: label })}</h3>
                <IconButton label={t(desc ? 'Show the lowest' : 'Show the highest')} onClick={() => setDesc(!desc)}>
                  {desc ? <ArrowDownWideNarrow className="size-4" /> : <ArrowUpNarrowWide className="size-4" />}
                </IconButton>
              </div>
              <ol className="space-y-3">
                {top.map((s) => (
                  <li key={s.id}>
                    <div className="flex justify-between gap-3 text-[13px]">
                      <Link to={`/websites/${s.id}?tab=monitoring`} className="min-w-0 truncate hover:text-primary-text">
                        {s.domain}
                      </Link>
                      <span className="font-medium tabular-nums">{show(metric, s.value)}</span>
                    </div>
                    <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-surface-2" aria-hidden>
                      <div className="h-full rounded-full bg-primary" style={{ width: `${(s.value / peak) * 100}%` }} />
                    </div>
                  </li>
                ))}
              </ol>
            </section>
            <section className="min-w-0">
              <h3 className="mb-2 text-sm font-medium">{t('Last 7 days · {metric}', { metric: label })}</h3>
              <LineChart title={label} series={[{ name: label, color: 'var(--kp-series-1)' }]} points={points} yFormat={(v) => show(metric, v)} xFormat={dayLabel} height={220} />
            </section>
          </div>
          <p className="text-xs text-subtle">{t('IPs and visitors are counted per website and then added up. Days follow the server\'s clock.')}</p>
        </div>
      )}
    </Modal>
  )
}
