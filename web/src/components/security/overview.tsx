import { useState } from 'react'
import { Bug, CheckCircle2, ChevronRight, Globe, ShieldAlert } from 'lucide-react'
import { Link } from 'react-router'
import { useApi } from '../../lib/hooks'
import { useLive } from '../../lib/live'
import { ago } from '../../lib/format'
import { useT } from '../../lib/i18n'
import { privatePorts, scoreLabel, scoreTone, trend, type Listener, type MalwareStatus, type Risks, type SecurityTab, type SiteRisks } from '../../lib/security'
import { LineChart } from '../charts'
import { DataTable, type Column } from '../datatable'
import { Badge, Card, CardHeader, Segmented, cx } from '../ui'
import { LevelBadge } from './common'

const day = 86400

export function OverviewTab({ d, go }: { d: Risks; go: (t: SecurityTab) => void }) {
  const t = useT()
  const [days, setDays] = useState('30')
  const malware = useApi<MalwareStatus>('/security/malware')
  const sites = useApi<SiteRisks>('/security/sites')
  useLive(() => (malware.reload(), sites.reload()), { every: 60_000, on: (e) => e.type === 'malware.done' || e.type === 'security.sites' })
  const open = d.checks.filter((c) => !c.ok && !c.ignored)
  const to = Math.floor(Date.now() / 1000)
  const from = to - Number(days) * day
  const points = trend(d.history).filter((p) => p.t >= from)
  const last = malware.data?.scans.find((s) => s.status === 'done')
  const issues = sites.data?.sites.flatMap((s) => s.issues.filter((i) => !i.ignored))
  const found = malware.data ? malware.data.high + malware.data.medium : null
  const tiles: { tab: SecurityTab; icon: typeof Bug; label: string; value: number | null | undefined; bad: boolean; sub: string }[] = [
    { tab: 'risks', icon: ShieldAlert, label: t('Risks'), value: open.length, bad: d.high > 0, sub: t('{high} high, {medium} medium, {low} low', { high: d.high, medium: d.medium, low: d.low }) },
    { tab: 'malware', icon: Bug, label: t('Malware findings'), value: found, bad: !!malware.data?.high, sub: malware.data?.progress ? t('Scanning now') : last ? t('Last scan {ago}', { ago: ago(last.finished_at) }) : t('Not scanned yet') },
    { tab: 'sites', icon: Globe, label: t('Website weaknesses'), value: issues?.length, bad: !!issues?.some((i) => i.level === 'high'), sub: t('{n} websites', { n: sites.data?.sites.length ?? 0 }) },
  ]
  return (
    <div className="space-y-6">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card className="flex items-center gap-4 p-4">
          <div className={cx('text-5xl font-semibold tabular-nums', scoreTone(d.score))}>{d.score}</div>
          <div>
            <div className="text-[13px] text-muted">{t('Security score')}</div>
            <div className="font-medium">{t(scoreLabel(d.score))}</div>
            <div className="text-xs text-subtle">{t('Checked {ago}', { ago: ago(d.at) })}</div>
          </div>
        </Card>
        {tiles.map(({ tab, icon: Icon, label, value, bad, sub }) => (
          <button key={tab} type="button" onClick={() => go(tab)} className="rounded-xl text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary">
            <Card className="h-full p-4 transition-colors hover:bg-surface-2/60">
              <div className="flex items-center gap-2 text-[13px] text-muted">
                <Icon className="size-4" /> {label} <ChevronRight className="ml-auto size-4" />
              </div>
              <div className={cx('mt-1 text-2xl font-semibold tabular-nums', bad ? 'text-danger-text' : value ? 'text-warn-text' : '')}>{value ?? '–'}</div>
              <div className="mt-0.5 text-xs text-subtle">{sub}</div>
            </Card>
          </button>
        ))}
      </div>
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
        <Card>
          <CardHeader
            title={t('Score over time')}
            actions={
              <Segmented
                label={t('Period')}
                value={days}
                onChange={setDays}
                options={[
                  { value: '7', label: t('7 days') },
                  { value: '30', label: t('30 days') },
                  { value: '90', label: t('90 days') },
                ]}
              />
            }
          />
          <div className="p-4">
            {points.length < 2 ? (
              <p className="py-16 text-center text-[13px] text-muted">{t('The score is kept once a day. The trend shows here from tomorrow.')}</p>
            ) : (
              <LineChart
                title={t('Security score')}
                series={[{ name: t('Score'), color: 'var(--kp-series-1)' }]}
                points={points}
                yMax={100}
                range={[from, to]}
                gap={3 * day}
                yFormat={(v) => String(Math.round(v))}
                xFormat={(x) => new Date(x * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'short', timeZone: 'UTC' })}
              />
            )}
          </div>
        </Card>
        <Card>
          <CardHeader title={t('To do first')} />
          {open.length === 0 ? (
            <p className="flex items-center justify-center gap-2 px-5 py-16 text-[13px] text-muted">
              <CheckCircle2 className="size-4 text-ok" /> {t('Everything we check looks good.')}
            </p>
          ) : (
            <ul className="divide-y divide-border">
              {open.slice(0, 6).map((c) => (
                <li key={c.id}>
                  <Link to={`/security?tab=risks`} className="flex items-center gap-3 px-5 py-3 text-sm hover:bg-surface-2/60">
                    <LevelBadge level={c.level} />
                    <span className="min-w-0 flex-1">{t(c.risk)}</span>
                    <ChevronRight className="size-4 shrink-0 text-muted" />
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>
    </div>
  )
}

export function Ports({ list }: { list: Listener[] }) {
  const t = useT()
  const cols: Column<Listener>[] = [
    { key: 'port', header: 'Port', primary: true, cell: (l) => <span className="font-mono text-[13px]">{l.port}/{l.proto}</span> },
    { key: 'proc', header: 'Process', cell: (l) => <span>{l.process || '-'}</span> },
    { key: 'addr', header: 'Address', cell: (l) => <span className="font-mono text-xs text-muted">{l.address}</span> },
    {
      key: 'exp',
      header: 'Reachable',
      cell: (l) => (l.public ? <Badge tone={privatePorts[l.port] ? 'danger' : 'neutral'}>{privatePorts[l.port] ? t('Public: should be private') : t('Public')}</Badge> : <Badge tone="ok">{t('Local only')}</Badge>),
    },
  ]
  return (
    <Card className="mt-6">
      <CardHeader title={t('Listening ports')} description={t('Services accepting connections on this server.')} />
      <DataTable rows={list} columns={cols} rowKey={(l) => `${l.proto}${l.port}${l.address}`} dense empty={t('Could not read listening ports.')} />
    </Card>
  )
}
