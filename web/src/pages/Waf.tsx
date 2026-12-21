import { useCallback, useEffect, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Ban, Download, Globe2, Pencil, Plus, RefreshCw, Search, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { chartTime, dateTime } from '../lib/format'
import type { Job } from '../lib/types'
import { useOpenJobs } from '../components/jobs'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, EmptyState, Field, IconButton, Input, LiveStamp, Loading, Modal, PageHeader, Segmented, Select, Tabs, Textarea, cx, useConfirm, useToast } from '../components/ui'
import { DataTable, downloadCSV, Pager, type Column } from '../components/datatable'
import { LineChart } from '../components/charts'
import { Ranked, StatTile as Tile } from '../components/stats'
import { countryName, flag } from '../components/worldmap'
import { LiveAttackMap } from '../components/attackmap'
import { ruleLabels } from '../lib/waf'
import { useWafLive } from '../lib/wafLive'
import { tt, useT } from '../lib/i18n'

interface Rule {
  field: 'uri' | 'ua'
  pattern: string
  note?: string
}
interface SiteWAF {
  id: string
  domain: string
  enabled: boolean
  mode: 'block' | 'log'
  sqli: boolean
  xss: boolean
  traversal: boolean
  scanner: boolean
  bad_ua: boolean
  region: boolean
  cc: { enabled: boolean; rate: number; burst: number }
  rules: Rule[]
}
interface AutoBan {
  enabled: boolean
  threshold: number
  minutes: number
}
interface WAFData {
  sites: SiteWAF[]
  blacklist: string[]
  whitelist: string[]
  countries: string[]
  auto_ban: AutoBan
  geo: { present: boolean; updated?: number } | null
}
interface Count {
  key: string
  count: number
  country?: string
}
interface Event {
  time: number
  ip: string
  method?: string
  path?: string
  status?: number
  result?: string
  ua?: string
  site: string
  country?: string
  hits?: number
}
interface Stats {
  since: number
  bucket: number
  requests: number
  blocked: number
  series: { t: number; requests: number; blocked: number }[]
  rules: Count[]
  sites: Count[]
  ips: Count[]
  countries: Count[]
  recent: Event[]
  geo: boolean
  approx: boolean
  bans: { ip: string; until: number; hits: number; site: string }[]
}

interface EventPage {
  events: Event[]
  total: number
  page: number
  per_page: number
  approx: boolean
}

type Tab = 'overview' | 'report' | 'map' | 'events' | 'sites' | 'lists' | 'region'

const ranges = [
  { value: '1', label: '1h' },
  { value: '24', label: '24h' },
  { value: '168', label: '7d' },
  { value: '720', label: '30d' },
  { value: '2160', label: '90d' },
  { value: '8760', label: '1y' },
] as const

function useJob(onDone: () => void) {
  const t = useT()
  const toast = useToast()
  const [ids] = useState(() => new Set<string>())
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type !== 'job.done') return
        const j = e.data as Job
        if (!ids.delete(j.id)) return
        toast(j.status === 'success' ? 'ok' : 'danger', j.status === 'success' ? t('WAF updated') : j.error || t('The WAF update failed. See Activity.'))
        onDone()
      },
      [ids, onDone, toast],
    ),
  )
  const jobs = useOpenJobs()
  const run = async (method: 'post' | 'put', url: string, body: object = {}) => {
    try {
      const j = method === 'post' ? await api.post<Job>(url, body) : await api.put<Job>(url, body)
      ids.add(j.id)
      jobs.track(j)
      return true
    } catch (e) {
      toast('danger', errorMessage(e))
      return false
    }
  }
  return { run, running: jobs.running }
}

function useStats(hours: string) {
  return useApi<Stats>(`/waf/stats?hours=${hours}`)
}

// Long ranges read days of logs on the server: refresh them less often.
const liveGaps = (hours: string, minGap: number) => (Number(hours) > 24 ? { minGap: Math.max(minGap, 15_000), every: 60_000 } : { minGap })

function RangeBar({
  hours,
  setHours,
  stats,
  updatedAt,
}: {
  hours: string
  setHours: (h: string) => void
  stats: { data: { approx: boolean } | null; loading: boolean; reload: () => void }
  updatedAt?: number
}) {
  const t = useT()
  return (
    <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
      <Segmented label={t('Time range')} value={hours} onChange={setHours} options={ranges.map((r) => ({ value: r.value, label: r.label }))} />
      <div className="flex items-center gap-3 text-xs text-muted">
        {stats.data?.approx && <span>{t('Over 10,000 matches: the newest 10,000 are listed. Narrow the time range or filter for older ones.')}</span>}
        {updatedAt !== undefined && <LiveStamp at={updatedAt} />}
        <IconButton label={t('Refresh')} onClick={stats.reload}>
          <RefreshCw className={cx('size-4', stats.loading && 'animate-spin')} />
        </IconButton>
      </div>
    </div>
  )
}

function Overview({ hours, setHours, block }: { hours: string; setHours: (h: string) => void; block: (ip: string) => void }) {
  const tr = useT()
  const stats = useStats(hours)
  const updatedAt = useWafLive(stats.reload, liveGaps(hours, 3000))
  const s = stats.data
  const fmtX = (t: number) => chartTime(t, Number(hours))
  if (stats.error) return <Alert>{stats.error}</Alert>
  if (!s) return <Loading />
  const rate = s.requests ? (s.blocked / s.requests) * 100 : 0
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={stats} updatedAt={updatedAt} />
      <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
        <Tile label={tr('Requests')} value={s.requests.toLocaleString()} sub={tt("on protected websites")} />
        <Tile label={tr('Blocked')} value={s.blocked.toLocaleString()} sub={tr('{pct}% of requests', { pct: rate.toFixed(rate < 1 ? 2 : 1) })} />
        <Tile label={tr('Attacking IPs')} value={s.ips.length >= 20 ? '20+' : String(s.ips.length)} />
        <Tile label={tr('Auto-banned now')} value={String(s.bans.length)} />
      </div>
      <div className="mb-6 grid grid-cols-1 gap-6 xl:grid-cols-2">
        <Card className="p-5">
          <h2 className="mb-3 text-sm font-semibold">{tr('Requests')}</h2>
          <LineChart title={tr('Requests')} series={[{ name: 'Requests', color: 'var(--kp-series-1)' }]} points={s.series.map((b) => ({ t: b.t, v: [b.requests] }))} yFormat={(v) => Math.round(v).toLocaleString()} xFormat={fmtX} height={180} />
        </Card>
        <Card className="p-5">
          <h2 className="mb-3 text-sm font-semibold">{tr('Blocked requests')}</h2>
          <LineChart title={tr('Blocked requests')} series={[{ name: 'Blocked', color: 'var(--kp-series-2)' }]} points={s.series.map((b) => ({ t: b.t, v: [b.blocked] }))} yFormat={(v) => Math.round(v).toLocaleString()} xFormat={fmtX} height={180} />
        </Card>
      </div>
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
        <Card>
          <CardHeader title={tr('Attack types')} />
          <Ranked empty={tr('Nothing blocked in this period.')} items={s.rules} label={(c) => tt(ruleLabels[c.key]) ?? c.key} />
        </Card>
        <Card>
          <CardHeader title={tr('Top blocked IPs')} />
          <Ranked
            empty={tr('Nothing blocked in this period.')}
            items={s.ips.slice(0, 10)}
            label={(c) => (
              <span className="font-mono text-xs">
                {c.country && <span title={countryName(c.country)}>{flag(c.country)} </span>}
                {c.key}
              </span>
            )}
            render={(c) => (
              <IconButton label={tr('Block {key}', { key: c.key })} className="size-6" onClick={() => block(c.key)}>
                <Ban className="size-3.5" />
              </IconButton>
            )}
          />
        </Card>
        <Card>
          <CardHeader title={tr('By website')} />
          <Ranked empty={tr('Nothing blocked in this period.')} items={s.sites} label={(c) => c.key} />
        </Card>
      </div>
    </>
  )
}

function AttackMap({ hours, setHours, block }: { hours: string; setHours: (h: string) => void; block: (ip: string) => void }) {
  const t = useT()
  const stats = useStats(hours)
  const updatedAt = useWafLive(stats.reload, { every: 30_000, ...liveGaps(hours, 10_000) })
  const s = stats.data
  const counts = useMemo(() => Object.fromEntries((s?.countries ?? []).map((c) => [c.key, c.count])), [s])
  if (stats.error) return <Alert>{stats.error}</Alert>
  if (!s) return <Loading />
  return (
    <>
      <RangeBar hours={hours} setHours={setHours} stats={stats} updatedAt={updatedAt} />
      {!s.geo && <div className="mb-4"><Alert tone="info">{t('The country database is being downloaded automatically; attack origins appear once it is ready.')}</Alert></div>}
      <LiveAttackMap counts={counts} block={block} />
      <div className="mt-6">
        <Card>
          <CardHeader title={t('Top countries')} description={t('In the selected time range')} />
          <Ranked
            empty={t('Nothing blocked in this period.')}
            items={s.countries.slice(0, 12)}
            label={(c) => (
              <span>
                {flag(c.key)} {countryName(c.key)}
              </span>
            )}
          />
        </Card>
      </div>
      <p className="mt-3 text-xs text-subtle">
        {t('IP to country data by')}{' '}
        <a className="underline" href="https://db-ip.com" target="_blank" rel="noreferrer">
          {t('DB-IP.com')}
        </a>{' '}
        {t('(CC BY 4.0). Map from Natural Earth.')}
      </p>
    </>
  )
}

const perPage = 50

function Events({ hours, setHours, block }: { hours: string; setHours: (h: string) => void; block: (ip: string) => void }) {
  const t = useT()
  const [rule, setRule] = useState('')
  const [input, setInput] = useState('')
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [live, setLive] = useState(true)
  useEffect(() => {
    const id = setTimeout(() => setQ(input.trim()), 300)
    return () => clearTimeout(id)
  }, [input])
  useEffect(() => setPage(1), [hours, rule, q])
  const qs = new URLSearchParams({ hours, page: String(page), per_page: String(perPage) })
  if (rule) qs.set('rule', rule)
  if (q) qs.set('q', q)
  const ev = useApi<EventPage>(`/waf/events?${qs}`)
  const reload = ev.reload
  // Live: the first page follows new blocks as they are logged; older pages stay still.
  const following = live && page === 1
  const updatedAt = useWafLive(reload, { enabled: following, ...liveGaps(hours, 2000) })
  const rows = ev.data?.events ?? []
  const cols: Column<Event>[] = [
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
      className: 'max-w-[26rem] truncate',
      cell: (e) => (
        <span title={e.path}>
          <span className="mr-1.5 font-mono text-xs text-subtle">{e.method}</span>
          <span className="font-mono text-xs">{e.path}</span>
        </span>
      ),
    },
    {
      key: 'ip',
      header: 'IP',
      cell: (e) => (
        <span className="font-mono text-xs">
          {e.country && <span title={countryName(e.country)}>{flag(e.country)} </span>}
          {e.ip}
        </span>
      ),
    },
    { key: 'site', header: 'Website', cell: (e) => <span className="text-muted">{e.site}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (e) => (
        <IconButton label={t('Block {ip}', { ip: e.ip })} onClick={() => block(e.ip)}>
          <Ban className="size-4" />
        </IconButton>
      ),
    },
  ]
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
          <Select aria-label={t('Rule')} className="w-full sm:w-52" value={rule} onChange={(e) => setRule(e.target.value)}>
            <option value="">{t('All rules')}</option>
            {Object.entries(ruleLabels).map(([k, v]) => (
              <option key={k} value={k}>
                {tt(v)}
              </option>
            ))}
          </Select>
          <div className="relative w-full sm:w-64">
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" aria-hidden />
            <Input type="search" aria-label={t('Search IP, path or website')} className="pl-9" placeholder={t('Search IP, path or website')} value={input} onChange={(e) => setInput(e.target.value)} />
          </div>
          <div className="ml-auto flex items-center gap-3">
            <Checkbox label={t('Live')} checked={live} onChange={(e) => setLive(e.target.checked)} />
            <LiveStamp at={updatedAt} timeOnly />
            <Button
              size="sm"
              variant="ghost"
              icon={<Download className="size-3.5" />}
              disabled={!rows.length}
              onClick={() => downloadCSV('waf-events.csv', ['time', 'hits', 'rule', 'method', 'path', 'status', 'ip', 'country', 'site', 'user_agent'], rows.map((e) => [new Date(e.time * 1000).toISOString(), e.hits ?? 1, e.result, e.method, e.path, e.status, e.ip, e.country, e.site, e.ua]))}
            >
              CSV
            </Button>
          </div>
        </div>
        <DataTable rows={rows} columns={cols} rowKey={(e, i) => `${e.time}${e.ip}${e.site}${i}`} loading={ev.loading} dense empty={t('No blocked requests in this period.')} />
        {/* The agent pages through the newest 10,000 matches. */}
        {ev.data && <Pager page={page} total={Math.min(ev.data.total, 10_000)} perPage={perPage} onPage={setPage} />}
        <p className="border-t border-border px-5 py-2 text-xs text-muted">
          {following ? t('Live: new events appear automatically.') : t('Paused: turn on Live to follow new events.')}
        </p>
      </Card>
    </>
  )
}

const protections: { key: keyof SiteWAF; label: string; hint: string }[] = [
  { key: 'sqli', label: 'SQL injection', hint: 'UNION SELECT, sleep(), always-true conditions' },
  { key: 'xss', label: 'Cross-site scripting', hint: '<script>, javascript:, inline event handlers' },
  { key: 'traversal', label: 'Path traversal', hint: '../ sequences, /etc/passwd, /proc/self' },
  { key: 'scanner', label: 'Scanner probes', hint: '/.env, /.git, phpunit, actuator' },
  { key: 'bad_ua', label: 'Malicious bots', hint: 'sqlmap, nikto, nuclei, masscan and similar' },
  { key: 'region', label: 'Region blocking', hint: 'Apply the blocked countries from the Region tab' },
]

function SiteEditor({ site, onClose, save }: { site: SiteWAF; onClose: () => void; save: (s: SiteWAF) => Promise<boolean> }) {
  const t = useT()
  const [v, setV] = useState<SiteWAF>(site)
  const [busy, setBusy] = useState(false)
  const set = (p: Partial<SiteWAF>) => setV({ ...v, ...p })
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={t('WAF · {domain}', { domain: site.domain })}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            loading={busy}
            onClick={async () => {
              setBusy(true)
              if (await save(v)) onClose()
              setBusy(false)
            }}
          >
            {t('Save & apply')}
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        <div className="flex flex-wrap items-center gap-4">
          <Checkbox label={t('Protect this website')} checked={v.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
          <Segmented
            label={t('Mode')}
            value={v.mode}
            onChange={(mode) => set({ mode })}
            options={[
              { value: 'block', label: t('Block') },
              { value: 'log', label: t('Log only') },
            ]}
          />
        </div>
        {v.mode === 'log' && <Alert tone="info">{t('Log only: matches are recorded but not blocked. Use it to check for false positives first.')}</Alert>}
        <fieldset className="grid grid-cols-1 gap-1 sm:grid-cols-2">
          <legend className="mb-1 text-[13px] font-medium">{t('Protections')}</legend>
          {protections.map((p) => (
            <Checkbox key={p.key} label={tt(p.label)} description={tt(p.hint)} checked={v[p.key] as boolean} onChange={(e) => set({ [p.key]: e.target.checked } as Partial<SiteWAF>)} />
          ))}
        </fieldset>
        <fieldset className="rounded-lg border border-border p-3">
          <legend className="px-1 text-[13px] font-medium">{t('Rate limit (CC protection)')}</legend>
          <Checkbox label={t('Limit requests per IP')} description={t('Over the limit, nginx answers 429. Allowed IPs are never limited.')} checked={v.cc.enabled} onChange={(e) => set({ cc: { ...v.cc, enabled: e.target.checked } })} />
          {v.cc.enabled && (
            <div className="mt-2 grid grid-cols-2 gap-4 pl-7">
              <Field label={t('Requests / second')} htmlFor="cc-rate">
                <Input id="cc-rate" inputMode="numeric" value={String(v.cc.rate)} onChange={(e) => set({ cc: { ...v.cc, rate: Number(e.target.value.replace(/\D/g, '')) } })} />
              </Field>
              <Field label={t('Burst')} htmlFor="cc-burst" hint={t('Extra requests allowed at once')}>
                <Input id="cc-burst" inputMode="numeric" value={String(v.cc.burst)} onChange={(e) => set({ cc: { ...v.cc, burst: Number(e.target.value.replace(/\D/g, '')) } })} />
              </Field>
            </div>
          )}
        </fieldset>
        <fieldset>
          <legend className="mb-1 text-[13px] font-medium">{t('Custom rules')}</legend>
          <p className="mb-2 text-xs text-muted">{t('Block requests whose URL or user agent contains the text (case-insensitive). Use * as a wildcard.')}</p>
          <div className="space-y-2">
            {v.rules.map((r, i) => (
              <div key={i} className="flex gap-2">
                <Select aria-label={t('Field')} className="w-32 shrink-0" value={r.field} onChange={(e) => set({ rules: v.rules.map((x, k) => (k === i ? { ...x, field: e.target.value as Rule['field'] } : x)) })}>
                  <option value="uri">URL</option>
                  <option value="ua">{t('User agent')}</option>
                </Select>
                <Input aria-label={t('Pattern')} className="min-w-0 flex-1 font-mono text-[13px]" placeholder="/xmlrpc.php" value={r.pattern} onChange={(e) => set({ rules: v.rules.map((x, k) => (k === i ? { ...x, pattern: e.target.value } : x)) })} />
                <IconButton label={t('Remove rule')} onClick={() => set({ rules: v.rules.filter((_, k) => k !== i) })}>
                  <Trash2 className="size-4" />
                </IconButton>
              </div>
            ))}
            <Button size="sm" variant="secondary" icon={<Plus className="size-3.5" />} onClick={() => set({ rules: [...v.rules, { field: 'uri', pattern: '' }] })}>
              {t('Add rule')}
            </Button>
          </div>
        </fieldset>
        <p className="text-xs text-subtle">{t('Request bodies (POST data) are not inspected; this WAF checks the URL, user agent, IP and request rate.')}</p>
      </div>
    </Modal>
  )
}

function Sites({ data, jobs: { run, running } }: { data: WAFData; jobs: ReturnType<typeof useJob> }) {
  const t = useT()
  const [edit, setEdit] = useState<SiteWAF | null>(null)
  const [toggled, setToggled] = useState('')
  const applying = running('waf.sync')
  const stats = useStats('24')
  const updatedAt = useWafLive(stats.reload)
  const blocked = useMemo(() => new Map((stats.data?.sites ?? []).map((c) => [c.key, c.count])), [stats.data])
  const save = (s: SiteWAF) => {
    const { id, domain: _d, ...body } = s
    return run('put', `/waf/sites/${id}`, { ...body, rules: body.rules.filter((r) => r.pattern.trim()) })
  }
  const cols: Column<SiteWAF>[] = [
    { key: 'domain', header: 'Website', primary: true, cell: (s) => <span className="font-medium">{s.domain}</span> },
    { key: 'state', header: 'WAF', cell: (s) => (s.enabled ? <Badge tone={s.mode === 'block' ? 'ok' : 'warn'}>{s.mode === 'block' ? t('Blocking') : t('Log only')}</Badge> : <Badge>{t('Off')}</Badge>) },
    {
      key: 'prot',
      header: 'Protections',
      cell: (s) => <span className="text-muted">{s.enabled ? `${protections.filter((p) => s[p.key]).length}/${protections.length}${s.rules.length ? ` · ${tt('{n} custom', { n: s.rules.length })}` : ''}` : '-'}</span>,
    },
    { key: 'cc', header: 'Rate limit', cell: (s) => <span className="text-muted">{s.enabled && s.cc.enabled ? tt('{rate}/s, burst {burst}', { rate: s.cc.rate, burst: s.cc.burst }) : '-'}</span> },
    {
      key: 'blocked',
      header: 'Blocked (24h)',
      align: 'right',
      cell: (s) => <span className="font-medium tabular-nums">{stats.data ? (blocked.get(s.domain) ?? 0).toLocaleString() : '-'}</span>,
    },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (s) => (
        <span className="inline-flex items-center gap-2">
          <Button size="sm" variant="secondary" loading={applying && toggled === s.id} disabled={applying} onClick={() => (setToggled(s.id), save({ ...s, enabled: !s.enabled }))}>
            {s.enabled ? t('Turn off') : t('Turn on')}
          </Button>
          <IconButton label={t('Configure {domain}', { domain: s.domain })} onClick={() => setEdit(s)}>
            <Pencil className="size-4" />
          </IconButton>
        </span>
      ),
    },
  ]
  return (
    <Card>
      <CardHeader
        title={t('Websites')}
        description={t('Turn the WAF on per website. New protections start in the mode you choose; try Log only first on busy sites.')}
        actions={<LiveStamp at={updatedAt} />}
      />
      {data.sites.length === 0 ? <EmptyState icon={<Globe2 className="size-5" />} title={t('No websites yet')} /> : <DataTable rows={data.sites} columns={cols} rowKey={(s) => s.id} onRowClick={setEdit} />}
      {edit && <SiteEditor site={edit} onClose={() => setEdit(null)} save={save} />}
    </Card>
  )
}

const toLines = (l: string[]) => l.join('\n')
const fromLines = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean)

function Lists({ data, jobs: { run, running } }: { data: WAFData; jobs: ReturnType<typeof useJob> }) {
  const t = useT()
  const toast = useToast()
  const [black, setBlack] = useState(toLines(data.blacklist))
  const [white, setWhite] = useState(toLines(data.whitelist))
  const [ab, setAb] = useState<AutoBan>(data.auto_ban)
  const [busy, setBusy] = useState(false)
  const bans = useStats('1')
  const updatedAt = useWafLive(bans.reload)
  const save = async () => {
    setBusy(true)
    await run('put', '/waf/global', { blacklist: fromLines(black), whitelist: fromLines(white), countries: data.countries, auto_ban: ab })
    setBusy(false)
  }
  return (
    <div className="space-y-6">
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <Card className="p-5">
          <Field label={t('Block list')} htmlFor="bl" hint={t('One IP or CIDR per line. Applies to every protected website.')}>
            <Textarea id="bl" spellCheck={false} className="h-48 font-mono text-xs" value={black} onChange={(e) => setBlack(e.target.value)} placeholder={'203.0.113.7\n198.51.100.0/24'} />
          </Field>
        </Card>
        <Card className="p-5">
          <Field label={t('Allow list')} htmlFor="wl" hint={t('Never blocked or rate-limited: your office, monitoring, payment webhooks.')}>
            <Textarea id="wl" spellCheck={false} className="h-48 font-mono text-xs" value={white} onChange={(e) => setWhite(e.target.value)} placeholder="192.0.2.10" />
          </Field>
        </Card>
      </div>
      <Card>
        <CardHeader title={t('Auto-ban')} description={t('Temporarily blocks IPs that keep hitting WAF rules.')} />
        <div className="grid grid-cols-1 items-end gap-4 p-5 sm:grid-cols-3">
          <Checkbox label={t('Enabled')} checked={ab.enabled} onChange={(e) => setAb({ ...ab, enabled: e.target.checked })} />
          <Field label={t('Blocks within one minute')} htmlFor="ab-t">
            <Input id="ab-t" inputMode="numeric" value={String(ab.threshold)} onChange={(e) => setAb({ ...ab, threshold: Number(e.target.value.replace(/\D/g, '')) })} />
          </Field>
          <Field label={t('Ban for (minutes)')} htmlFor="ab-m">
            <Input id="ab-m" inputMode="numeric" value={String(ab.minutes)} onChange={(e) => setAb({ ...ab, minutes: Number(e.target.value.replace(/\D/g, '')) })} />
          </Field>
        </div>
        <div className="flex justify-end border-t border-border px-5 py-3">
          <Button loading={busy || running('waf.sync')} onClick={save}>
            {t('Save & apply')}
          </Button>
        </div>
      </Card>
      <Card>
        <CardHeader title={t('Currently auto-banned')} actions={<LiveStamp at={updatedAt} />} />
        {(bans.data?.bans ?? []).length === 0 ? (
          <p className="px-5 py-8 text-center text-[13px] text-muted">{t('No IPs are banned right now.')}</p>
        ) : (
          <ul className="divide-y divide-border">
            {bans.data!.bans.map((b) => (
              <li key={b.ip} className="flex flex-wrap items-center gap-3 px-5 py-3 text-[13px]">
                <span className="font-mono">{b.ip}</span>
                <span className="text-muted">
                  {t('{hits} blocks on {site} · lifted at {dateTime}', { hits: b.hits, site: b.site, dateTime: dateTime(b.until) })}
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  className="ml-auto"
                  onClick={async () => {
                    try {
                      await api.post('/waf/unban', { ip: b.ip })
                      toast('ok', t('Unbanned {ip}', { ip: b.ip }))
                    } catch (e) {
                      toast('danger', errorMessage(e))
                    }
                    bans.reload()
                  }}
                >
                  {t('Unban')}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Card>
    </div>
  )
}

const common = ['CN', 'RU', 'KP', 'IR', 'BR', 'IN', 'VN', 'ID', 'US', 'NL', 'DE', 'SG', 'UA', 'PK', 'NG', 'TR', 'RO', 'KR', 'HK', 'TW']

function Region({ data, jobs: { run, running } }: { data: WAFData; jobs: ReturnType<typeof useJob> }) {
  const t = useT()
  const [sel, setSel] = useState<string[]>(data.countries)
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState(false)
  const all = useMemo(() => {
    const codes = new Set([...common, ...data.countries])
    for (let a = 65; a <= 90; a++) for (let b = 65; b <= 90; b++) codes.add(String.fromCharCode(a, b))
    return [...codes].filter((c) => countryName(c) !== c).sort((x, y) => countryName(x).localeCompare(countryName(y)))
  }, [data.countries])
  const shown = q ? all.filter((c) => countryName(c).toLowerCase().includes(q.toLowerCase()) || c === q.toUpperCase()) : common.filter((c) => all.includes(c))
  const toggle = (c: string) => setSel((s) => (s.includes(c) ? s.filter((x) => x !== c) : [...s, c]))
  const stats = useStats('24')
  const updatedAt = useWafLive(stats.reload)
  const byRegion = stats.data?.rules.find((r) => r.key === 'region')?.count ?? 0
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={t('Blocked countries')}
          description={t('Visitors from these countries get 403 on websites with Region blocking turned on.')}
          actions={<LiveStamp at={updatedAt} />}
        />
        {stats.data && (
          <p className="border-b border-border px-5 py-3 text-[13px] text-muted">
            {t('Blocked by region in the last 24 hours')}: <span className="font-semibold text-fg tabular-nums">{byRegion.toLocaleString()}</span>
          </p>
        )}
        <div className="space-y-4 p-5">
          {sel.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {sel.map((c) => (
                <button key={c} type="button" onClick={() => toggle(c)} className="inline-flex items-center gap-1 rounded-md bg-danger-soft px-2 py-1 text-xs text-danger-text hover:opacity-80" aria-label={t('Unblock {countryName}', { countryName: countryName(c) })}>
                  {flag(c)} {countryName(c)} <span aria-hidden>×</span>
                </button>
              ))}
            </div>
          )}
          <Input aria-label={t('Search countries')} placeholder={t('Search countries')} value={q} onChange={(e) => setQ(e.target.value)} className="sm:w-72" />
          <div className="grid max-h-72 grid-cols-1 gap-1 overflow-y-auto sm:grid-cols-2 lg:grid-cols-4">
            {shown.map((c) => (
              <Checkbox key={c} label={`${flag(c)} ${countryName(c)}`} checked={sel.includes(c)} onChange={() => toggle(c)} />
            ))}
          </div>
          {!q && <p className="text-xs text-muted">{t('Showing common sources of attacks. Search to find any country.')}</p>}
        </div>
        <div className="flex justify-end border-t border-border px-5 py-3">
          <Button
            loading={busy || running('waf.sync')}
            onClick={async () => {
              setBusy(true)
              await run('put', '/waf/global', { blacklist: data.blacklist, whitelist: data.whitelist, countries: sel, auto_ban: data.auto_ban })
              setBusy(false)
            }}
          >
            {t('Save & apply')}
          </Button>
        </div>
      </Card>
    </div>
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
function Reports() {
  const tr = useT()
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
        <CardHeader title={tr('WAF report')} description={tr('Requests and blocks of one month or year (UTC) from the history the panel keeps, with the websites, rules, countries and IP addresses. Download it as CSV for a spreadsheet or as PDF for an audit.')} />
        <div className="flex flex-wrap items-end gap-3 p-5">
          <Segmented
            label={tr('Period')}
            value={period}
            onChange={setPeriod}
            options={[
              { value: 'month', label: tr('Month') },
              { value: 'year', label: tr('Year') },
            ]}
          />
          {period === 'month' ? (
            <Field label={tr('Month')} htmlFor="waf-rep-month">
              <Input id="waf-rep-month" type="month" max={thisMonth()} value={month} onChange={(e) => setMonth(e.target.value)} className="w-44" />
            </Field>
          ) : (
            <Field label={tr('Year')} htmlFor="waf-rep-year">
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
            <Tile label={tr('Requests')} value={r.requests.toLocaleString()} />
            <Tile label={tr('Blocked')} value={r.blocked.toLocaleString()} />
            <Tile label={tr('Blocked share')} value={r.requests ? `${((r.blocked / r.requests) * 100).toFixed(2)}%` : '-'} />
            <Tile label={tr('Websites')} value={String(r.sites.length)} />
          </div>
          <Card className="p-5">
            <h2 className="mb-3 text-sm font-semibold">{period === 'year' ? tr('Blocked requests per month') : tr('Blocked requests per day')}</h2>
            <LineChart title={tr('Blocked')} series={[{ name: tr('Blocked'), color: 'var(--kp-series-1)' }]} points={r.series.map((b) => ({ t: b.t, v: [b.blocked] }))} yFormat={(v) => Math.round(v).toLocaleString()} xFormat={fmt} height={180} />
          </Card>
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
            <Card>
              <CardHeader title={tr('Websites')} />
              <Ranked items={r.sites.map((x) => ({ key: x.site, count: x.blocked }))} label={(c) => c.key} />
            </Card>
            <Card>
              <CardHeader title={tr('Rules')} />
              <Ranked items={r.rules.slice(0, 10)} label={(c) => tt(ruleLabels[c.key] ?? c.key)} />
            </Card>
            <Card>
              <CardHeader title={tr('Countries')} />
              <Ranked items={r.countries.slice(0, 10)} label={(c) => `${flag(c.key)} ${countryName(c.key)}`} />
            </Card>
          </div>
        </>
      )}
    </div>
  )
}

export default function Waf() {
  const tr = useT()
  const { panelName } = useBranding()
  useDocumentTitle('WAF', panelName)
  const toast = useToast()
  const confirm = useConfirm()
  const [params, setParams] = useSearchParams()
  const [hours, setHours] = useState('24')
  const data = useApi<WAFData>('/waf')
  const jobs = useJob(data.reload)
  // Changes by another admin (or an IP blocked from another tab) show up here too.
  const reloadData = data.reload
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type === 'job.done' && (e.data as Job).action === 'waf.sync') reloadData()
      },
      [reloadData],
    ),
  )
  const tabs: { value: Tab; label: string }[] = [
    { value: 'overview', label: tr('Overview') },
    { value: 'map', label: tr('Attack map') },
    { value: 'events', label: tr('Events') },
    { value: 'sites', label: tr('Websites') },
    { value: 'lists', label: tr('Block & allow') },
    { value: 'region', label: tr('Region') },
    { value: 'report', label: tr('Reports') },
  ]
  const asked = params.get('tab') as Tab | null
  const tab = tabs.some((t) => t.value === asked) ? (asked as Tab) : 'overview'
  const block = async (ip: string) => {
    const ok = await confirm({
      title: tr('Block {ip}?', { ip }),
      message: tr('Every protected website refuses requests from this address until you remove it under Block & allow.'),
      confirmLabel: tr('Block'),
      danger: true,
    })
    if (!ok) return
    try {
      await api.post('/waf/block', { ip })
      toast('ok', tr('Blocking {ip}…', { ip }))
      data.reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const active = data.data?.sites.filter((s) => s.enabled).length ?? 0
  return (
    <>
      <PageHeader
        title="WAF"
        description={tr('Blocks common web attacks, floods and unwanted visitors in nginx before they reach your websites.')}
        actions={data.data && <Badge tone={active ? 'ok' : 'neutral'}>{active ? tr('Protecting {active} website{v1}', { active, v1: active === 1 ? '' : 's' }) : tr('Not protecting any website')}</Badge>}
      />
      <div className="mb-6">
        <Tabs value={tab} onChange={(t) => setParams({ tab: t }, { replace: true })} tabs={tabs} />
      </div>
      {data.error && <Alert>{data.error}</Alert>}
      {!data.data ? (
        data.loading && <Loading />
      ) : (
        <div>
          {active === 0 && ['overview', 'map', 'events'].includes(tab) && (
            <div className="mb-4">
              <Alert tone="info">
                {tr('The WAF is off on every website.')}{' '}
                <button type="button" className="font-medium underline" onClick={() => setParams({ tab: 'sites' }, { replace: true })}>
                  {tr('Turn it on per website')}
                </button>
                .
              </Alert>
            </div>
          )}
          {tab === 'overview' && <Overview hours={hours} setHours={setHours} block={block} />}
          {tab === 'map' && <AttackMap hours={hours} setHours={setHours} block={block} />}
          {tab === 'events' && <Events hours={hours} setHours={setHours} block={block} />}
          {tab === 'sites' && <Sites data={data.data} jobs={jobs} />}
          {tab === 'lists' && <Lists key={JSON.stringify([data.data.blacklist, data.data.whitelist, data.data.auto_ban])} data={data.data} jobs={jobs} />}
          {tab === 'region' && <Region key={data.data.countries.join()} data={data.data} jobs={jobs} />}
          {tab === 'report' && <Reports />}
        </div>
      )}
    </>
  )
}
