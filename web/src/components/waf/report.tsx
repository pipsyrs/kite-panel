import { useState } from 'react'
import { Ban, Check, Download } from 'lucide-react'
import { dateTime } from '../../lib/format'
import { useApi } from '../../lib/hooks'
import { tt, useT } from '../../lib/i18n'
import { ruleLabels } from '../../lib/waf'
import { LineChart } from '../charts'
import { DataTable, downloadCSV, wrapText, type Column } from '../datatable'
import { Ranked, StatTile as Tile } from '../stats'
import { Alert, Button, Card, CardHeader, Field, IconButton, Input, Loading, Segmented, Select, cx } from '../ui'
import { countryName, flag } from '../worldmap'
import { Ip, RangeBar, type TabProps } from './common'

type View = 'summary' | 'ip' | 'uri'

export function Reports(props: TabProps) {
  const t = useT()
  const [view, setView] = useState<View>('summary')
  return (
    <>
      <div className="mb-4">
        <Segmented<View>
          label={t('Show')}
          value={view}
          onChange={setView}
          options={[
            { value: 'summary', label: t('Summary') },
            { value: 'ip', label: t('By IP address') },
            { value: 'uri', label: t('By page') },
          ]}
        />
      </div>
      {view === 'summary' ? <Summary /> : <Ranking key={view} by={view} {...props} />}
    </>
  )
}

interface Rank {
  key: string
  country?: string
  count: number
  others: number
  rules: string
  last: number
}

/** The 200 addresses or pages with the most blocked requests. */
function Ranking({ by, data, hours, setHours, actions }: TabProps & { by: 'ip' | 'uri' }) {
  const t = useT()
  const [site, setSite] = useState('')
  const [q, setQ] = useState('')
  const res = useApi<Rank[]>(`/waf/ranking?${new URLSearchParams({ by, hours, ...(site && { site }) })}`)
  const all = res.data ?? []
  const rows = q ? all.filter((r) => r.key.toLowerCase().includes(q.toLowerCase())) : all
  const rules = (r: Rank) => r.rules.split(',').map((x) => tt(ruleLabels[x]) ?? x).join(', ')
  const others = by === 'ip' ? t('Pages') : t('Addresses')
  const cols: Column<Rank>[] = [
    { key: 'key', header: by === 'ip' ? 'IP' : 'Page', primary: true, className: by === 'uri' ? wrapText : undefined, cell: (r) => (by === 'ip' ? <Ip ip={r.key} country={r.country} /> : <span className="font-mono text-xs">{r.key}</span>) },
    { key: 'count', header: 'Blocked', cell: (r) => <span className="font-medium tabular-nums">{r.count.toLocaleString()}</span> },
    { key: 'others', header: others, cell: (r) => <span className="tabular-nums">{r.others.toLocaleString()}</span> },
    { key: 'rules', header: 'Rules', className: wrapText, cell: (r) => <span className="text-muted">{rules(r)}</span> },
    { key: 'last', header: 'Last seen', cell: (r) => <span className="text-muted tabular-nums">{dateTime(r.last)}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (r) =>
        by === 'ip' ? (
          <IconButton label={t('Block {key}', { key: r.key })} onClick={() => actions.block(r.key)}>
            <Ban className="size-4" />
          </IconButton>
        ) : r.key.startsWith('/') && r.key !== '/' ? (
          <IconButton label={t('Allow {key}', { key: r.key })} onClick={() => actions.allow({ url: r.key })}>
            <Check className="size-4" />
          </IconButton>
        ) : null,
    },
  ]
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={{ ...res, data: null }} />
      {res.error && <Alert>{res.error}</Alert>}
      <Card>
        <div className="flex flex-wrap items-center gap-2 border-b border-border p-4">
          <Select aria-label={t('Website')} className="w-full sm:w-48" value={site} onChange={(e) => setSite(e.target.value)}>
            <option value="">{t('All websites')}</option>
            {data.sites.map((s) => (
              <option key={s.id}>{s.domain}</option>
            ))}
          </Select>
          <Input type="search" aria-label={t('Search')} placeholder={t('Search')} className="w-full sm:w-64" value={q} onChange={(e) => setQ(e.target.value)} />
          <Button
            size="sm"
            variant="ghost"
            className="ml-auto"
            icon={<Download className="size-3.5" />}
            disabled={!rows.length}
            onClick={() => downloadCSV(`waf-${by}.csv`, [by === 'ip' ? 'IP' : t('Page'), t('Country'), t('Blocked'), others, t('Rules'), t('Last seen')], rows.map((r) => [r.key, r.country, r.count, r.others, rules(r), dateTime(r.last)]))}
          >
            CSV
          </Button>
        </div>
        <DataTable rows={rows} columns={cols} rowKey={(r) => r.key} loading={res.loading} empty={t('Nothing blocked in this period.')} />
        <p className="border-t border-border px-5 py-2 text-xs text-muted">{t('The 200 with the most blocked requests.')}</p>
      </Card>
    </>
  )
}

interface WAFReport {
  period: 'month' | 'year'
  label: string
  from: number
  to: number
  requests: number
  blocked: number
  series: { t: number; requests: number; blocked: number }[]
  sites: { site: string; requests: number; blocked: number }[]
  rules: { key: string; count: number }[]
  ips: { key: string; count: number; country?: string }[]
  countries: { key: string; count: number }[]
}

const thisMonth = () => new Date().toISOString().slice(0, 7)

/** Monthly and yearly summaries from the permanent history, for audits: CSV or PDF. */
function Summary() {
  const t = useT()
  const [period, setPeriod] = useState<'month' | 'year'>('month')
  const [month, setMonth] = useState(thisMonth)
  const [year, setYear] = useState(String(new Date().getUTCFullYear()))
  const value = period === 'month' ? month : year
  const query = new URLSearchParams({ period, value })
  const rep = useApi<WAFReport>(value ? `/waf/report?${query}` : null)
  const years = Array.from({ length: 6 }, (_, i) => String(new Date().getUTCFullYear() - i))
  const href = (format: 'csv' | 'pdf') => `/api/waf/report?${new URLSearchParams({ period, value, format })}`
  const r = rep.data
  const fmt = (t: number) => new Date(t * 1000).toLocaleDateString(undefined, period === 'year' ? { month: 'short', timeZone: 'UTC' } : { day: 'numeric', month: 'short', timeZone: 'UTC' })
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader title={t('WAF report')} description={t('Requests and blocks of one month or year (UTC) from the history the panel keeps, with the websites, rules, countries and IP addresses. Download it as CSV for a spreadsheet or as PDF for an audit.')} />
        <div className="flex flex-wrap items-end gap-3 p-5">
          <Segmented
            label={t('Period')}
            value={period}
            onChange={setPeriod}
            options={[
              { value: 'month', label: t('Month') },
              { value: 'year', label: t('Year') },
            ]}
          />
          {period === 'month' ? (
            <Field label={t('Month')} htmlFor="waf-rep-month">
              <Input id="waf-rep-month" type="month" max={thisMonth()} value={month} onChange={(e) => setMonth(e.target.value)} className="w-44" />
            </Field>
          ) : (
            <Field label={t('Year')} htmlFor="waf-rep-year">
              <Select id="waf-rep-year" value={year} onChange={(e) => setYear(e.target.value)} className="w-32">
                {years.map((y) => (
                  <option key={y}>{y}</option>
                ))}
              </Select>
            </Field>
          )}
          <div className="flex gap-2">
            <a className={cx('inline-flex h-9 items-center gap-2 rounded-lg border border-border px-3 text-sm font-medium hover:bg-surface-2', !r && 'pointer-events-none opacity-50')} href={href('csv')} download>
              <Download className="size-4" /> CSV
            </a>
            <a className={cx('inline-flex h-9 items-center gap-2 rounded-lg bg-primary px-3 text-sm font-medium text-on-primary hover:bg-primary-hover', !r && 'pointer-events-none opacity-50')} href={href('pdf')} download>
              <Download className="size-4" /> PDF
            </a>
          </div>
        </div>
      </Card>
      {rep.error && <Alert>{rep.error}</Alert>}
      {!r ? (
        rep.loading && <Loading />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
            <Tile label={t('Requests')} value={r.requests.toLocaleString()} />
            <Tile label={t('Blocked')} value={r.blocked.toLocaleString()} />
            <Tile label={t('Blocked share')} value={r.requests ? `${((r.blocked / r.requests) * 100).toFixed(2)}%` : '-'} />
            <Tile label={t('Websites')} value={String(r.sites.length)} />
          </div>
          <Card className="p-5">
            <h2 className="mb-3 text-sm font-semibold">{period === 'year' ? t('Blocked requests per month') : t('Blocked requests per day')}</h2>
            <LineChart title={t('Blocked')} series={[{ name: t('Blocked'), color: 'var(--kp-series-1)' }]} points={r.series.map((b) => ({ t: b.t, v: [b.blocked] }))} yFormat={(v) => Math.round(v).toLocaleString()} xFormat={fmt} height={180} />
          </Card>
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
            <Card>
              <CardHeader title={t('Websites')} />
              <Ranked items={r.sites.map((x) => ({ key: x.site, count: x.blocked }))} label={(c) => c.key} />
            </Card>
            <Card>
              <CardHeader title={t('Rules')} />
              <Ranked items={r.rules.slice(0, 10)} label={(c) => tt(ruleLabels[c.key] ?? c.key)} />
            </Card>
            <Card>
              <CardHeader title={t('Countries')} />
              <Ranked items={r.countries.slice(0, 10)} label={(c) => `${flag(c.key)} ${countryName(c.key)}`} />
            </Card>
          </div>
        </>
      )}
    </div>
  )
}
