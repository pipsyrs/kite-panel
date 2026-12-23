import { useMemo } from 'react'
import { Ban } from 'lucide-react'
import { bytes, chartTime } from '../../lib/format'
import { useT, tt } from '../../lib/i18n'
import { ruleLabels } from '../../lib/waf'
import { useWafLive } from '../../lib/wafLive'
import { LineChart, type Series } from '../charts'
import { Ranked, StatTile as Tile } from '../stats'
import { Alert, Card, CardHeader, IconButton, Loading } from '../ui'
import { WorldMap } from '../worldmap'
import { Ip, RangeBar, liveGaps, useStats, type Bucket, type TabProps } from './common'

const S1 = 'var(--kp-series-1)'
const S2 = 'var(--kp-series-2)'
const S3 = 'var(--kp-series-3)'
const whole = (v: number) => Math.round(v).toLocaleString()
const perSec = (v: number) => (v >= 10 ? Math.round(v).toLocaleString() : v.toFixed(v < 1 ? 2 : 1))

/** "+12% than the period before", without a percentage when there is nothing to compare with. */
function useChange() {
  const t = useT()
  return (now: number, before: number) => {
    if (!before) return t('No data for the period before')
    const p = Math.round(((now - before) / before) * 100)
    return t('{change}% than the period before', { change: p > 0 ? `+${p}` : p })
  }
}

export function Overview({ hours, setHours, actions }: TabProps) {
  const t = useT()
  const change = useChange()
  const stats = useStats(hours)
  const updatedAt = useWafLive(stats.reload, liveGaps(hours, 3000))
  const s = stats.data
  const counts = useMemo(() => Object.fromEntries((s?.countries ?? []).map((c) => [c.key, c.count])), [s])
  const fmtX = (x: number) => chartTime(x, Number(hours))
  if (stats.error) return <Alert>{stats.error}</Alert>
  if (!s) return <Loading />
  const share = s.requests ? (s.blocked / s.requests) * 100 : 0
  const sum = (f: (b: Bucket) => number) => s.series.reduce((n, b) => n + f(b), 0)
  const timed = s.series.filter((b) => b.avg !== null)
  const avg = timed.length ? Math.round(timed.reduce((n, b) => n + b.avg!, 0) / timed.length) : null
  const chart = (title: string, series: Series[], pick: (b: Bucket) => number[], yFormat: (v: number) => string, rows = s.series) => (
    <Card className="min-w-0 p-5">
      <h2 className="mb-3 text-sm font-semibold">{title}</h2>
      <LineChart title={title} series={series} points={rows.map((b) => ({ t: b.t, v: pick(b) }))} yFormat={yFormat} xFormat={fmtX} height={180} />
    </Card>
  )
  const answers = [
    { key: '2xx', count: sum((b) => b.s2) },
    { key: '3xx', count: sum((b) => b.s3) },
    { key: '4xx', count: sum((b) => b.s4) },
    { key: '5xx', count: sum((b) => b.s5) },
  ].filter((a) => a.count > 0)
  const answerLabels: Record<string, string> = { '2xx': t('2xx answered'), '3xx': t('3xx redirected'), '4xx': t('4xx refused or not found'), '5xx': t('5xx server error') }
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={stats} updatedAt={updatedAt} />
      <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-3 2xl:grid-cols-6">
        <Tile label={t('Requests')} value={s.requests.toLocaleString()} sub={change(s.requests, s.prev.requests)} />
        <Tile label={t('Malicious requests')} value={s.blocked.toLocaleString()} sub={change(s.blocked, s.prev.blocked)} />
        <Tile label={t('Share blocked')} value={`${share.toFixed(share < 1 ? 2 : 1)}%`} sub={t('{n} addresses blocked right now', { n: s.bans.length })} />
        <Tile label={t('Requests per second')} value={perSec(s.now)} sub={t('Highest: {n}', { n: perSec(Math.max(s.peak, s.now)) })} />
        <Tile label={t('Traffic sent')} value={bytes(sum((b) => b.bytes))} sub={t('Answers without headers')} />
        <Tile label={t('Response time')} value={avg === null ? '–' : `${avg} ms`} sub={t('Average of a 10% sample')} />
      </div>
      <div className="mb-6 grid grid-cols-1 gap-6 xl:grid-cols-2">
        {chart(t('Requests per second'), [{ name: t('Requests per second'), color: S1 }], (b) => [b.requests / s.bucket], perSec)}
        {chart(t('Malicious requests'), [{ name: t('Blocked'), color: S2 }], (b) => [b.blocked], whole)}
        {chart(t('Traffic sent'), [{ name: t('Traffic sent'), color: S1 }], (b) => [b.bytes], (v) => bytes(v))}
        {chart(t('Response time'), [{ name: t('Response time'), color: S3 }], (b) => [b.avg ?? 0], (v) => `${Math.round(v)} ms`, timed)}
      </div>
      <div className="mb-6 grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
        <Card>
          <CardHeader title={t('Where attacks come from')} />
          <div className="p-5">
            <WorldMap counts={counts} />
          </div>
        </Card>
        <Card>
          <CardHeader title={t('Top blocked IPs')} />
          <Ranked
            empty={t('Nothing blocked in this period.')}
            items={s.ips.slice(0, 10)}
            label={(c) => <Ip ip={c.key} country={c.country} />}
            render={(c) => (
              <IconButton label={t('Block {key}', { key: c.key })} className="size-6" onClick={() => actions.block(c.key)}>
                <Ban className="size-3.5" />
              </IconButton>
            )}
          />
        </Card>
      </div>
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
        <Card>
          <CardHeader title={t('Attack types')} />
          <Ranked empty={t('Nothing blocked in this period.')} items={s.rules} label={(c) => tt(ruleLabels[c.key]) ?? c.key} />
        </Card>
        <Card>
          <CardHeader title={t('By website')} />
          <Ranked empty={t('Nothing blocked in this period.')} items={s.sites} label={(c) => c.key} />
        </Card>
        <Card>
          <CardHeader title={t('Answers')} description={t('HTTP status of all requests')} />
          <Ranked items={answers} label={(c) => answerLabels[c.key]} />
        </Card>
      </div>
    </>
  )
}
