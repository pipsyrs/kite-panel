import { useMemo, useState } from 'react'
import { chartTime } from '../../lib/format'
import { tt, useT } from '../../lib/i18n'
import { ruleLabels } from '../../lib/waf'
import { useWafLive } from '../../lib/wafLive'
import { LiveAttackMap } from '../attackmap'
import { LineChart } from '../charts'
import { Ranked } from '../stats'
import { Alert, Card, CardHeader, Loading } from '../ui'
import { countryName, flag } from '../worldmap'
import { Details } from './blockade'
import { RangeBar, liveGaps, useStats, type TabProps, type WAFEvent } from './common'

export function AttackMap({ data, hours, setHours, actions }: TabProps) {
  const t = useT()
  const [open, setOpen] = useState<WAFEvent | null>(null)
  const stats = useStats(hours)
  const week = useStats('168')
  const updatedAt = useWafLive(stats.reload, { every: 30_000, ...liveGaps(hours, 10_000) })
  const s = stats.data
  const counts = useMemo(() => Object.fromEntries((s?.countries ?? []).map((c) => [c.key, c.count])), [s])
  if (stats.error) return <Alert>{stats.error}</Alert>
  if (!s) return <Loading />
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={stats} updatedAt={updatedAt} />
      {!s.geo && (
        <div className="mb-4">
          <Alert tone="info">{t('The country database is being downloaded automatically; attack origins appear once it is ready.')}</Alert>
        </div>
      )}
      <LiveAttackMap counts={counts} block={actions.block} onOpen={(e) => setOpen({ ...e, id: 0, time: e.t, result: e.rule })} />
      <div className="mt-6 grid grid-cols-1 gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader title={t('Top 20 countries')} description={t('In the selected time range')} />
          <Ranked empty={t('Nothing blocked in this period.')} items={s.countries.slice(0, 20)} label={(c) => `${flag(c.key)} ${countryName(c.key)}`} />
        </Card>
        <div className="min-w-0 space-y-6">
          <Card className="p-5">
            <h2 className="mb-3 text-sm font-semibold">{t('Blocked requests, last 7 days')}</h2>
            {week.data ? (
              <LineChart title={t('Blocked requests, last 7 days')} series={[{ name: t('Blocked'), color: 'var(--kp-series-2)' }]} points={week.data.series.map((b) => ({ t: b.t, v: [b.blocked] }))} yFormat={(v) => Math.round(v).toLocaleString()} xFormat={(x) => chartTime(x, 168)} height={180} />
            ) : (
              <Loading rows={3} />
            )}
          </Card>
          <Card>
            <CardHeader title={t('Block types')} description={t('In the selected time range')} />
            <Ranked empty={t('Nothing blocked in this period.')} items={s.rules} label={(c) => tt(ruleLabels[c.key]) ?? c.key} />
          </Card>
        </div>
      </div>
      <p className="mt-3 text-xs text-subtle">
        {t('IP to country data by')}{' '}
        <a className="underline" href="https://db-ip.com" target="_blank" rel="noreferrer">
          {t('DB-IP.com')}
        </a>{' '}
        {t('(CC BY 4.0). Map from Natural Earth.')}
      </p>
      {open && <Details event={open} data={data} actions={actions} onClose={() => setOpen(null)} />}
    </>
  )
}
