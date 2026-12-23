import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Ban, Download, Search, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../../lib/api'
import { dateTime, duration } from '../../lib/format'
import { useApi } from '../../lib/hooks'
import { tt, useT } from '../../lib/i18n'
import { ruleLabels } from '../../lib/waf'
import { useWafLive } from '../../lib/wafLive'
import { DataTable, Pager, wrapText, type Column } from '../datatable'
import { Ranked } from '../stats'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, Field, Input, LiveStamp, Loading, Modal, Segmented, Select, buttonClass, useConfirm, useToast } from '../ui'
import { countryName } from '../worldmap'
import { Ip, RangeBar, digits, liveGaps, useRuleName, useStats, type AutoBan, type TabProps, type WAFData, type WAFEvent } from './common'

type View = 'requests' | 'ips' | 'rules'
const perPage = 50

export function Blockade(props: TabProps) {
  const t = useT()
  const [view, setView] = useState<View>('requests')
  return (
    <>
      <div className="mb-4">
        <Segmented<View>
          label={t('Show')}
          value={view}
          onChange={setView}
          options={[
            { value: 'requests', label: t('Blocked requests') },
            { value: 'ips', label: t('Blocked addresses') },
            { value: 'rules', label: t('Rule hits') },
          ]}
        />
      </div>
      {view === 'requests' ? <Requests {...props} /> : view === 'ips' ? <Addresses {...props} /> : <RuleHits {...props} />}
    </>
  )
}

function SearchBox({ value, onChange, label }: { value: string; onChange: (v: string) => void; label: string }) {
  return (
    <div className="relative w-full sm:w-64">
      <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" aria-hidden />
      <Input type="search" aria-label={label} className="pl-9" placeholder={label} value={value} onChange={(e) => onChange(e.target.value)} />
    </div>
  )
}

function useSearch() {
  const [input, setInput] = useState('')
  const [q, setQ] = useState('')
  useEffect(() => {
    const id = setTimeout(() => setQ(input.trim()), 300)
    return () => clearTimeout(id)
  }, [input])
  return { input, setInput, q }
}

function Requests({ data, hours, setHours, actions }: TabProps) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const [params, setParams] = useSearchParams()
  const site = params.get('site') ?? ''
  const [rule, setRule] = useState('')
  const { input, setInput, q } = useSearch()
  const [page, setPage] = useState(1)
  const [live, setLive] = useState(true)
  const [open, setOpen] = useState<WAFEvent | null>(null)
  useEffect(() => setPage(1), [hours, rule, q, site])
  const filter = { hours, ...(rule && { rule }), ...(q && { q }), ...(site && { site }) }
  const ev = useApi<{ events: WAFEvent[]; total: number; approx: boolean }>(`/waf/events?${new URLSearchParams({ ...filter, page: String(page), per_page: String(perPage) })}`)
  // Live: the first page follows new blocks as they are logged; older pages stay still.
  const following = live && page === 1
  const updatedAt = useWafLive(ev.reload, { enabled: following, ...liveGaps(hours, 2000) })
  const rows = ev.data?.events ?? []
  const cols: Column<WAFEvent>[] = [
    {
      key: 'time',
      header: 'Time',
      cell: (e) => (
        <span className="text-muted tabular-nums">
          {dateTime(e.time)}
          {(e.hits ?? 1) > 1 && (
            <span className="ml-1.5 rounded bg-surface-2 px-1 text-xs text-fg" title={t('{n} identical requests in this minute', { n: e.hits ?? 1 })}>
              ×{e.hits}
            </span>
          )}
        </span>
      ),
    },
    { key: 'rule', header: 'Rule', cell: (e) => <Badge tone={e.result === 'cc' ? 'warn' : 'danger'}>{tt(ruleLabels[e.result ?? '']) ?? e.result}</Badge> },
    {
      key: 'req',
      header: 'Request',
      primary: true,
      className: wrapText,
      cell: (e) => (
        <span>
          <span className="mr-1.5 font-mono text-xs text-subtle">{e.method}</span>
          <span className="font-mono text-xs">{e.path}</span>
        </span>
      ),
    },
    { key: 'ip', header: 'IP', cell: (e) => <Ip ip={e.ip} country={e.country} /> },
    { key: 'site', header: 'Website', cell: (e) => <span className="text-muted">{e.site}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (e) => (
        <Button size="sm" variant="ghost" onClick={() => setOpen(e)}>
          {t('Details')}
        </Button>
      ),
    },
  ]
  const clear = async () => {
    const ok = await confirm({
      title: t('Delete all blocked request records?'),
      message: t('The list of blocked requests becomes empty for every website. Charts, totals and monthly reports keep their numbers.'),
      confirmLabel: t('Delete'),
      danger: true,
    })
    if (!ok) return
    try {
      await api.del('/waf/events')
      toast('ok', t('Records deleted'))
      ev.reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={ev} />
      {ev.error && (
        <div className="mb-4">
          <Alert>{ev.error}</Alert>
        </div>
      )}
      <Card>
        <div className="flex flex-wrap items-center gap-2 border-b border-border p-4">
          <Select aria-label={t('Website')} className="w-full sm:w-48" value={site} onChange={(e) => setParams(e.target.value ? { tab: 'blockade', site: e.target.value } : { tab: 'blockade' }, { replace: true })}>
            <option value="">{t('All websites')}</option>
            {data.sites.map((s) => (
              <option key={s.id}>{s.domain}</option>
            ))}
          </Select>
          <Select aria-label={t('Rule')} className="w-full sm:w-48" value={rule} onChange={(e) => setRule(e.target.value)}>
            <option value="">{t('All rules')}</option>
            {Object.entries(ruleLabels).map(([k, v]) => (
              <option key={k} value={k}>
                {tt(v)}
              </option>
            ))}
          </Select>
          <SearchBox label={t('Search IP, path or website')} value={input} onChange={setInput} />
          <div className="ml-auto flex flex-wrap items-center gap-3">
            <Checkbox label={t('Live')} checked={live} onChange={(e) => setLive(e.target.checked)} />
            <LiveStamp at={updatedAt} timeOnly />
            <a className={buttonClass('ghost', 'sm')} href={`/api/waf/events?${new URLSearchParams({ ...filter, format: 'csv' })}`} download>
              <Download className="size-3.5" aria-hidden /> CSV
            </a>
            <Button size="sm" variant="ghost" icon={<Trash2 className="size-3.5" />} onClick={clear}>
              {t('Clear')}
            </Button>
          </div>
        </div>
        <DataTable rows={rows} columns={cols} rowKey={(e) => e.id} onRowClick={setOpen} loading={ev.loading} dense empty={t('No blocked requests in this period.')} />
        {/* The server pages through the newest 10,000 matches. */}
        {ev.data && <Pager page={page} total={Math.min(ev.data.total, 10_000)} perPage={perPage} onPage={setPage} />}
        <p className="border-t border-border px-5 py-2 text-xs text-muted">{following ? t('Live: new events appear automatically.') : t('Paused: turn on Live to follow new events.')}</p>
      </Card>
      {open && <Details event={open} data={data} actions={actions} onClose={() => setOpen(null)} />}
    </>
  )
}

export function Details({ event: e, data, actions, onClose }: { event: WAFEvent; data: WAFData; actions: TabProps['actions']; onClose: () => void }) {
  const t = useT()
  const ruleName = useRuleName(data)
  const page = (e.path ?? '').split('?')[0]
  const rows: [string, React.ReactNode][] = [
    [t('Time'), dateTime(e.time)],
    [t('Website'), e.site],
    [t('Rule'), `${tt(ruleLabels[e.result ?? '']) ?? e.result}${e.rule_id ? ` · ${ruleName(e.rule_id)}` : ''}`],
    ['IP', <Ip key="ip" ip={e.ip} country={e.country} />],
    [t('Country'), e.country ? countryName(e.country) : t('Unknown')],
    [t('Request'), <span key="r" className="font-mono text-xs">{e.method} {e.path}</span>],
    [t('User agent'), <span key="u" className="font-mono text-xs">{e.ua || '–'}</span>],
    [t('Answer'), `HTTP ${e.status ?? '–'}`],
    [t('Identical requests'), String(e.hits ?? 1)],
  ]
  const act = (fn: () => void) => () => {
    onClose()
    fn()
  }
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={t('Blocked request')}
      footer={
        <>
          {page.startsWith('/') && page !== '/' && (
            <Button variant="secondary" onClick={act(() => actions.allow({ url: page }))}>
              {t('Allow this page')}
            </Button>
          )}
          <Button variant="secondary" onClick={act(() => actions.allow({ ip: e.ip }))}>
            {t('Allow this IP')}
          </Button>
          <Button variant="danger" icon={<Ban className="size-4" />} onClick={act(() => actions.block(e.ip))}>
            {t('Block this IP')}
          </Button>
        </>
      }
    >
      <dl className="divide-y divide-border text-[13px]">
        {rows.map(([k, v]) => (
          <div key={k} className="grid grid-cols-1 gap-1 py-2.5 sm:grid-cols-[10rem_1fr]">
            <dt className="text-muted">{k}</dt>
            <dd className="min-w-0 wrap-anywhere">{v}</dd>
          </div>
        ))}
      </dl>
    </Modal>
  )
}

interface BanRow {
  ip: string
  since: number
  until: number
  hits: number
  site: string
  rule: string
  country?: string
  released?: number
}

function Addresses({ data, jobs }: TabProps) {
  const t = useT()
  const toast = useToast()
  const { input, setInput, q } = useSearch()
  const [page, setPage] = useState(1)
  useEffect(() => setPage(1), [q])
  const res = useApi<{ bans: BanRow[]; total: number }>(`/waf/bans?${new URLSearchParams({ page: String(page), ...(q && { q }) })}`)
  const updatedAt = useWafLive(res.reload)
  const now = Date.now() / 1000
  const unban = async (ip: string) => {
    try {
      await api.post('/waf/unban', { ip })
      toast('ok', t('Unbanned {ip}', { ip }))
    } catch (e) {
      toast('danger', errorMessage(e))
    }
    res.reload()
  }
  const cols: Column<BanRow>[] = [
    { key: 'ip', header: 'IP', primary: true, cell: (b) => <Ip ip={b.ip} country={b.country} /> },
    { key: 'since', header: 'Blocked at', cell: (b) => <span className="text-muted tabular-nums">{dateTime(b.since)}</span> },
    { key: 'len', header: 'For', cell: (b) => duration(b.until - b.since) },
    { key: 'why', header: 'Reason', cell: (b) => <span className="text-muted">{t('{rule}, {n} blocked requests', { rule: tt(ruleLabels[b.rule]) ?? '–', n: b.hits })}</span> },
    { key: 'site', header: 'Website', cell: (b) => <span className="text-muted">{b.site}</span> },
    { key: 'state', header: 'Status', cell: (b) => (b.released ? <Badge>{t('Unblocked')}</Badge> : b.until > now ? <Badge tone="danger">{t('Blocked')}</Badge> : <Badge>{t('Ended')}</Badge>) },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (b) =>
        !b.released && b.until > now ? (
          <Button size="sm" variant="ghost" onClick={() => unban(b.ip)}>
            {t('Unban')}
          </Button>
        ) : null,
    },
  ]
  return (
    <div className="space-y-6">
      <AutoBanCard key={JSON.stringify(data.auto_ban)} value={data.auto_ban} jobs={jobs} />
      <Card>
        <CardHeader title={t('Temporary blocks')} description={t('Addresses blocked by auto-ban or a traffic limit, kept for a year. Permanent blocks are in the Black & white list tab.')} actions={<LiveStamp at={updatedAt} />} />
        <div className="border-b border-border p-4">
          <SearchBox label={t('Search IP or website')} value={input} onChange={setInput} />
        </div>
        {res.error && <Alert>{res.error}</Alert>}
        <DataTable rows={res.data?.bans ?? []} columns={cols} rowKey={(b) => `${b.ip}${b.since}`} loading={res.loading} empty={t('No address has been blocked yet.')} />
        {res.data && <Pager page={page} total={res.data.total} perPage={perPage} onPage={setPage} />}
      </Card>
    </div>
  )
}

function AutoBanCard({ value, jobs: { run, running } }: { value: AutoBan; jobs: TabProps['jobs'] }) {
  const t = useT()
  const [ab, setAb] = useState(value)
  return (
    <Card>
      <CardHeader title={t('Auto-ban')} description={t('Temporarily blocks IPs that keep hitting WAF rules.')} />
      <div className="grid grid-cols-1 items-end gap-4 p-5 sm:grid-cols-4">
        <Checkbox label={t('Enabled')} checked={ab.enabled} onChange={(e) => setAb({ ...ab, enabled: e.target.checked })} />
        <Field label={t('Blocks within one minute')} htmlFor="ab-t">
          <Input id="ab-t" inputMode="numeric" value={String(ab.threshold)} onChange={(e) => setAb({ ...ab, threshold: digits(e.target.value) })} />
        </Field>
        <Field label={t('Ban for (minutes)')} htmlFor="ab-m">
          <Input id="ab-m" inputMode="numeric" value={String(ab.minutes)} onChange={(e) => setAb({ ...ab, minutes: digits(e.target.value) })} />
        </Field>
        <Button loading={running('waf.sync')} disabled={JSON.stringify(ab) === JSON.stringify(value)} onClick={() => run('put', '/waf/global', { auto_ban: ab })}>
          {t('Save & apply')}
        </Button>
      </div>
    </Card>
  )
}

function RuleHits({ data, hours, setHours }: TabProps) {
  const t = useT()
  const ruleName = useRuleName(data)
  const stats = useStats(hours)
  const updatedAt = useWafLive(stats.reload, liveGaps(hours, 5000))
  if (stats.error) return <Alert>{stats.error}</Alert>
  if (!stats.data) return <Loading />
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={stats} updatedAt={updatedAt} />
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader title={t('Rule hits')} />
          <Ranked empty={t('Nothing blocked in this period.')} items={stats.data.rules} label={(c) => tt(ruleLabels[c.key]) ?? c.key} />
        </Card>
        <Card>
          <CardHeader title={t('Your own rules')} description={t('Custom and region rules')} />
          <Ranked empty={t('Nothing blocked in this period.')} items={stats.data.custom} label={(c) => ruleName(c.key)} />
        </Card>
      </div>
    </>
  )
}
