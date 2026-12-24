import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Download, RefreshCw, Search, ShieldAlert, ShieldCheck, Users as UsersIcon } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { bytes, dateTime } from '../lib/format'
import type { AuditEntry } from '../lib/types'
import { Alert, Badge, Button, Card, Checkbox, Input, LiveStamp, PageHeader, Select, Tabs } from '../components/ui'
import { DataTable, downloadCSV, FilterBar, LoadMore, Pager, type Column, wrapText } from '../components/datatable'
import { ApiKeys } from '../components/apikeys'
import { tt, useT } from '../lib/i18n'
import { useLive } from '../lib/live'
import type { RtEvent } from '../lib/realtime'

export interface LogEntry {
  time?: number
  level?: string
  ip?: string
  method?: string
  path?: string
  status?: number
  bytes?: number
  referer?: string
  ua?: string
  user?: string
  result?: string
  auth?: string
  host?: string
  unit?: string
  message?: string
  raw?: string
}

interface LogPage {
  entries: LogEntry[]
  before: number
}

type Tab = 'panel' | 'sites' | 'ssh' | 'system' | 'software' | 'keys'

const ranges = [
  { value: '', label: 'Any time' },
  { value: '3600', label: 'Last hour' },
  { value: '86400', label: 'Last 24 hours' },
  { value: '604800', label: 'Last 7 days' },
  { value: '2592000', label: 'Last 30 days' },
]

/** Start of a time range, fixed when the range is picked: a new value is a new request, on every render. */
const useSince = (r: string) => useMemo(() => (r ? String(Math.floor(Date.now() / 1000) - Number(r)) : ''), [r])

function qs(params: Record<string, string | number | undefined>) {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '' && v !== 0) p.set(k, String(v))
  return p.toString()
}

/** Loads newest-first log pages with a "load older" cursor. */
function useLogPages(path: string | null) {
  const [entries, setEntries] = useState<LogEntry[]>([])
  const [before, setBefore] = useState(0)
  const [paged, setPaged] = useState(false) // older pages loaded: live refresh would drop them
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const seq = useRef(0)
  const busy = useRef(false)
  // quiet: a live refresh, which changes nothing on screen until new data is here
  const load = useCallback(
    async (more: boolean, cursor = 0, quiet = false) => {
      if (!path || (quiet && busy.current)) return false // a slow answer must not be replaced over and over
      const n = ++seq.current
      busy.current = true
      if (!quiet) {
        setLoading(true)
        setError('')
      }
      try {
        const sep = path.includes('?') ? '&' : '?'
        const r = await api.get<LogPage>(path + (more && cursor ? `${sep}before=${cursor}` : ''))
        if (n !== seq.current) return false
        setEntries((old) => (more ? [...old, ...r.entries] : r.entries))
        setBefore(r.before)
        setPaged(more)
        setError('')
        return true
      } catch (e) {
        if (n === seq.current) {
          setError(errorMessage(e))
          if (!more && !quiet) setEntries([])
        }
        return false
      } finally {
        if (n === seq.current) {
          busy.current = false
          setLoading(false)
        }
      }
    },
    [path],
  )
  useEffect(() => {
    setEntries([])
    setBefore(0)
    load(false)
  }, [load])
  return { entries, before, paged, loading, error, reload: () => load(false), refresh: () => load(false, 0, true), more: () => load(true, before) }
}

/** Live follow for a log view: on by default, paused by the user or while older pages are open. */
function useFollow(reload: () => unknown, { blocked = false, every = 5000, on }: { blocked?: boolean; every?: number; on?: (e: RtEvent) => boolean } = {}) {
  const [live, setLive] = useState(true)
  const updatedAt = useLive(reload, { enabled: live && !blocked, every, on })
  return { live, setLive, updatedAt, paused: !live || blocked }
}
type Follow = ReturnType<typeof useFollow>

function Time({ t }: { t?: number }) {
  return <span className="text-muted tabular-nums">{t ? dateTime(t) : '-'}</span>
}

function StatusBadge({ code }: { code?: number }) {
  if (!code) return <span className="text-subtle">-</span>
  const tone = code >= 500 ? 'danger' : code >= 400 ? 'warn' : code >= 300 ? 'neutral' : 'ok'
  return <Badge tone={tone}>{code}</Badge>
}

function LevelBadge({ level }: { level?: string }) {
  if (!level) return <span className="text-subtle">-</span>
  const tone = ['emerg', 'alert', 'crit', 'error'].includes(level) ? 'danger' : level === 'warning' || level === 'warn' ? 'warn' : 'neutral'
  return <Badge tone={tone}>{level}</Badge>
}

function SearchInput({ value, onChange, placeholder }: { value: string; onChange: (v: string) => void; placeholder?: string }) {
  return (
    <div className="relative w-full sm:w-64">
      <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" aria-hidden />
      <Input aria-label={placeholder} className="pl-9" value={value} placeholder={placeholder ?? tt('Search')} onChange={(e) => onChange(e.target.value)} />
    </div>
  )
}

/** Debounces a text filter so typing does not fire a request per key. */
function useDebounced<T>(v: T, ms = 350) {
  const [d, setD] = useState(v)
  useEffect(() => {
    const t = setTimeout(() => setD(v), ms)
    return () => clearTimeout(t)
  }, [v, ms])
  return d
}

function ResultHeader({
  title,
  count,
  loading,
  onRefresh,
  onExport,
  follow,
}: {
  title: string
  count: number
  loading: boolean
  onRefresh: () => void
  onExport?: () => void
  follow?: Follow
}) {
  const t = useT()
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-5 py-3">
      <div className="text-[13px] text-muted">
        <span className="font-medium text-fg">{title}</span> {t('· {v1} shown', { v1: count.toLocaleString() })}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        {follow && (
          <>
            <Checkbox label={t('Live')} checked={follow.live} onChange={(e) => follow.setLive(e.target.checked)} />
            <LiveStamp at={follow.updatedAt} timeOnly />
          </>
        )}
        {onExport && (
          <Button size="sm" variant="ghost" icon={<Download className="size-3.5" />} disabled={count === 0} onClick={onExport}>
            CSV
          </Button>
        )}
        <Button size="sm" variant="secondary" icon={<RefreshCw className="size-3.5" />} loading={loading} onClick={onRefresh}>
          {t('Refresh')}
        </Button>
      </div>
    </div>
  )
}

/* ---------- Panel (audit trail of panel actions) ---------- */

const actionGroups = [
  { value: '', label: 'All actions' },
  { value: 'auth.', label: 'Sign-in & 2FA' },
  { value: 'site.', label: 'Websites' },
  { value: 'db.', label: 'Databases' },
  { value: 'cron.', label: 'Cron' },
  { value: 'app.', label: 'App Store' },
  { value: 'user.', label: 'Users' },
  { value: 'settings.', label: 'Settings' },
  { value: 'terminal.', label: 'Terminal' },
  { value: 'file', label: 'Files' },
  { value: 'docker.', label: 'Docker' },
  { value: 'security.', label: 'Security' },
  { value: 'waf.', label: 'WAF' },
  { value: 'apikey.', label: 'API keys' },
  { value: 'mcp.', label: 'Claude' },
  { value: 'panel.', label: 'Panel updates' },
]

function PanelLogs() {
  const t = useT()
  const [q, setQ] = useState('')
  const [action, setAction] = useState('')
  const [range, setRange] = useState('')
  const [page, setPage] = useState(1)
  const dq = useDebounced(q)
  useEffect(() => setPage(1), [dq, action, range])
  const from = useSince(range)
  const res = useApi<{ items: AuditEntry[]; total: number; page: number; per_page: number }>(`/logs/panel?${qs({ q: dq, action, since: from, page, limit: 50 })}`)
  const follow = useFollow(res.reload, { blocked: page !== 1, every: 30_000, on: (e) => e.type === 'audit.new' })
  const items = res.data?.items ?? []
  const cols: Column<AuditEntry>[] = [
    { key: 'time', header: 'Time', cell: (e) => <Time t={e.created_at} /> },
    { key: 'user', header: 'User', primary: true, cell: (e) => <span className="font-medium">{e.username || tt('system')}</span> },
    { key: 'action', header: 'Action', cell: (e) => <code className="font-mono text-xs">{e.action}</code> },
    { key: 'target', header: 'Target', className: wrapText, cell: (e) => e.target || '-' },
    { key: 'ip', header: 'IP', cell: (e) => <span className="font-mono text-xs text-muted">{e.ip || '-'}</span> },
  ]
  return (
    <Card>
      <div className="border-b border-border p-4">
        <FilterBar>
          <SearchInput value={q} onChange={setQ} placeholder={t('Search user, action, target, IP')} />
          <Select aria-label={t('Action')} className="w-full sm:w-44" value={action} onChange={(e) => setAction(e.target.value)}>
            {actionGroups.map((a) => (
              <option key={a.value} value={a.value}>
                {tt(a.label)}
              </option>
            ))}
          </Select>
          <Select aria-label={t('Time range')} className="w-full sm:w-40" value={range} onChange={(e) => setRange(e.target.value)}>
            {ranges.map((r) => (
              <option key={r.value} value={r.value}>
                {tt(r.label)}
              </option>
            ))}
          </Select>
        </FilterBar>
      </div>
      <ResultHeader
        title={t('Panel activity')}
        count={items.length}
        loading={res.loading}
        onRefresh={res.reload}
        follow={follow}
        onExport={() => downloadCSV('panel-log.csv', ['time', 'user', 'action', 'target', 'ip'], items.map((e) => [new Date(e.created_at * 1000).toISOString(), e.username, e.action, e.target, e.ip]))}
      />
      {res.error && <div className="p-4"><Alert>{res.error}</Alert></div>}
      <DataTable rows={items} columns={cols} rowKey={(e) => e.id} loading={res.loading} dense empty={t('No panel activity matches these filters.')} />
      {res.data && <Pager page={res.data.page} total={res.data.total} perPage={res.data.per_page} onPage={setPage} />}
    </Card>
  )
}

/* ---------- Website logs ---------- */

interface LogSite {
  id: string
  domain: string
  logs: string[]
}

const logLabels: Record<string, string> = { access: 'Access', error: 'Error', app: 'App output', waf: 'WAF blocks' }

function accessCols(filterIP: (ip: string) => void): Column<LogEntry>[] {
  return [
    { key: 'time', header: 'Time', cell: (e) => <Time t={e.time} /> },
    {
      key: 'request',
      header: 'Request',
      primary: true,
      className: wrapText,
      cell: (e) => (
        <span>
          <span className="mr-1.5 font-mono text-xs text-subtle">{e.method}</span>
          <span className="font-mono text-xs">{e.path ?? e.raw}</span>
        </span>
      ),
    },
    { key: 'status', header: 'Status', cell: (e) => <StatusBadge code={e.status} /> },
    {
      key: 'ip',
      header: 'IP',
      cell: (e) => (
        <button type="button" className="font-mono text-xs text-primary-text hover:underline" onClick={() => e.ip && filterIP(e.ip)} title={tt('Filter by this IP')}>
          {e.ip}
        </button>
      ),
    },
    { key: 'bytes', header: 'Size', align: 'right', hideMobile: true, cell: (e) => <span className="text-muted tabular-nums">{e.bytes != null ? bytes(e.bytes) : '-'}</span> },
    { key: 'ua', header: 'User agent', hideMobile: true, className: 'min-w-48 whitespace-normal wrap-anywhere', cell: (e) => <span className="text-xs text-muted">{e.ua || '-'}</span> },
  ]
}

const errorCols: Column<LogEntry>[] = [
  { key: 'time', header: 'Time', cell: (e) => <Time t={e.time} /> },
  { key: 'level', header: 'Level', cell: (e) => <LevelBadge level={e.level} /> },
  { key: 'msg', header: 'Message', primary: true, className: wrapText, cell: (e) => <span className="font-mono text-xs">{e.message}</span> },
  { key: 'ip', header: 'Client', cell: (e) => <span className="font-mono text-xs text-muted">{e.ip || '-'}</span> },
]

const wafCols: Column<LogEntry>[] = [
  { key: 'time', header: 'Time', cell: (e) => <Time t={e.time} /> },
  { key: 'rule', header: 'Rule', cell: (e) => <Badge tone="danger">{e.result || '-'}</Badge> },
  {
    key: 'request',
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
  { key: 'ip', header: 'IP', cell: (e) => <span className="font-mono text-xs">{e.ip}</span> },
  { key: 'status', header: 'Status', cell: (e) => <StatusBadge code={e.status} /> },
]

function Summary({ entries }: { entries: LogEntry[] }) {
  const t = useT()
  const s = useMemo(() => {
    const cls: Record<string, number> = {}
    const ips: Record<string, number> = {}
    for (const e of entries) {
      if (e.status) cls[`${Math.floor(e.status / 100)}xx`] = (cls[`${Math.floor(e.status / 100)}xx`] ?? 0) + 1
      if (e.ip) ips[e.ip] = (ips[e.ip] ?? 0) + 1
    }
    return { cls, top: Object.entries(ips).sort((a, b) => b[1] - a[1]).slice(0, 5) }
  }, [entries])
  if (!entries.length) return null
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-b border-border px-5 py-3 text-xs text-muted">
      {['2xx', '3xx', '4xx', '5xx'].map((c) => (
        <span key={c}>
          {c} <span className="font-semibold text-fg tabular-nums">{s.cls[c] ?? 0}</span>
        </span>
      ))}
      {s.top.length > 0 && (
        <span className="min-w-0">
          {t('Top IPs:')}{' '}
          {s.top.map(([ip, n]) => (
            <span key={ip} className="mr-2 font-mono">
              {ip} <span className="text-subtle">×{n}</span>
            </span>
          ))}
        </span>
      )}
    </div>
  )
}

function SiteLogs() {
  const t = useT()
  const [params, setParams] = useSearchParams()
  const sites = useApi<LogSite[]>('/logs/sites')
  const domain = params.get('site') ?? sites.data?.[0]?.domain ?? ''
  const site = sites.data?.find((s) => s.domain === domain)
  const [log, setLog] = useState('access')
  const [q, setQ] = useState('')
  const [ip, setIP] = useState('')
  const [status, setStatus] = useState('')
  const [method, setMethod] = useState('')
  const [range, setRange] = useState('')
  const dq = useDebounced(q)
  const dip = useDebounced(ip)
  const kind = site?.logs.includes(log) ? log : 'access'
  const from = useSince(range)
  const path = domain ? `/logs/sites/${domain}/${kind}?${qs({ q: dq, ip: dip, status: kind === 'access' ? status : '', method: kind === 'access' ? method : '', since: from, limit: 200 })}` : null
  const res = useLogPages(path)
  const follow = useFollow(res.refresh, { blocked: res.paged })

  if (sites.loading && !sites.data) return <Card className="p-10 text-center text-muted">{t('Loading…')}</Card>
  if (!sites.data?.length) return <Card className="p-10 text-center text-[13px] text-muted">{t('No websites yet.')}</Card>

  const cols = kind === 'access' ? accessCols(setIP) : kind === 'waf' ? wafCols : errorCols
  return (
    <Card>
      <div className="space-y-3 border-b border-border p-4">
        <FilterBar>
          <Select
            aria-label={t('Website')}
            className="w-full sm:w-60"
            value={domain}
            onChange={(e) => {
              params.set('site', e.target.value)
              setParams(params, { replace: true })
            }}
          >
            {sites.data.map((s) => (
              <option key={s.id} value={s.domain}>
                {s.domain}
              </option>
            ))}
          </Select>
          <Select aria-label={t('Log')} className="w-full sm:w-40" value={kind} onChange={(e) => setLog(e.target.value)}>
            {(site?.logs ?? ['access']).map((l) => (
              <option key={l} value={l}>
                {tt(logLabels[l]) ?? l}
              </option>
            ))}
          </Select>
          <Select aria-label={t('Time range')} className="w-full sm:w-40" value={range} onChange={(e) => setRange(e.target.value)}>
            {ranges.map((r) => (
              <option key={r.value} value={r.value}>
                {tt(r.label)}
              </option>
            ))}
          </Select>
        </FilterBar>
        <FilterBar>
          <SearchInput value={q} onChange={setQ} placeholder={t('Search in lines')} />
          <Input aria-label={t('IP address')} className="w-full font-mono text-[13px] sm:w-44" value={ip} placeholder={t('IP address')} onChange={(e) => setIP(e.target.value.trim())} />
          {kind === 'access' && (
            <>
              <Select aria-label={t('Status')} className="w-full sm:w-36" value={status} onChange={(e) => setStatus(e.target.value)}>
                <option value="">{t('Any status')}</option>
                {['2xx', '3xx', '4xx', '5xx', '403', '404', '429', '500', '502'].map((s) => (
                  <option key={s} value={s}>
                    {s}
                  </option>
                ))}
              </Select>
              <Select aria-label={t('Method')} className="w-full sm:w-36" value={method} onChange={(e) => setMethod(e.target.value)}>
                <option value="">{t('Any method')}</option>
                {['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].map((m) => (
                  <option key={m} value={m}>
                    {m}
                  </option>
                ))}
              </Select>
            </>
          )}
          {(q || ip || status || method || range) && (
            <Button size="sm" variant="ghost" onClick={() => [setQ(''), setIP(''), setStatus(''), setMethod(''), setRange('')]}>
              {t('Clear filters')}
            </Button>
          )}
        </FilterBar>
      </div>
      <ResultHeader
        title={`${domain} · ${tt(logLabels[kind])}`}
        count={res.entries.length}
        loading={res.loading}
        onRefresh={res.reload}
        follow={follow}
        onExport={() =>
          downloadCSV(
            `${domain}-${kind}.csv`,
            ['time', 'ip', 'method', 'path', 'status', 'bytes', 'level', 'rule', 'message', 'user_agent'],
            res.entries.map((e) => [e.time ? new Date(e.time * 1000).toISOString() : '', e.ip, e.method, e.path, e.status, e.bytes, e.level, e.result, e.message ?? e.raw, e.ua]),
          )
        }
      />
      {kind === 'access' && <Summary entries={res.entries} />}
      {res.error && <div className="p-4"><Alert>{res.error}</Alert></div>}
      {kind === 'app' ? (
        <RawLines entries={res.entries} loading={res.loading} />
      ) : (
        <DataTable rows={res.entries} columns={cols} rowKey={(_, i) => i} loading={res.loading} dense empty={t('No log lines match.')} />
      )}
      <LoadMore hasMore={res.before > 0} loading={res.loading} onClick={res.more} />
    </Card>
  )
}

function RawLines({ entries, loading }: { entries: LogEntry[]; loading: boolean }) {
  const box = useRef<HTMLPreElement>(null)
  const atEnd = useRef(true)
  useEffect(() => {
    if (atEnd.current) box.current?.scrollTo(0, box.current.scrollHeight)
  }, [entries])
  return (
    <div className="p-4">
      <pre
        ref={box}
        onScroll={(e) => {
          const el = e.currentTarget
          atEnd.current = el.scrollTop + el.clientHeight >= el.scrollHeight - 40
        }}
        className="max-h-[560px] min-h-40 overflow-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all text-term-fg">
        {entries.length ? [...entries].reverse().map((e) => (e.time ? `${dateTime(e.time)}  ` : '') + (e.unit ? `${e.unit}: ` : '') + (e.message ?? e.raw ?? '')).join('\n') : loading ? tt('Loading…') : tt('No lines.')}
      </pre>
    </div>
  )
}

/* ---------- SSH logins ---------- */

function SSHLogs() {
  const t = useT()
  const [status, setStatus] = useState('')
  const [ip, setIP] = useState('')
  const [range, setRange] = useState('604800')
  const dip = useDebounced(ip)
  const from = useSince(range)
  const res = useLogPages(`/logs/ssh?${qs({ status, ip: dip, since: from, limit: 300 })}`)
  const follow = useFollow(res.refresh, { blocked: res.paged, every: 15_000 })
  const stats = useMemo(() => {
    const ok = res.entries.filter((e) => e.result === 'success').length
    const failed = res.entries.length - ok
    const ips: Record<string, number> = {}
    for (const e of res.entries) if (e.result === 'failed' && e.ip) ips[e.ip] = (ips[e.ip] ?? 0) + 1
    return { ok, failed, top: Object.entries(ips).sort((a, b) => b[1] - a[1]).slice(0, 8) }
  }, [res.entries])
  const cols: Column<LogEntry>[] = [
    { key: 'time', header: 'Time', cell: (e) => <Time t={e.time} /> },
    { key: 'result', header: 'Result', cell: (e) => <Badge tone={e.result === 'success' ? 'ok' : 'danger'}>{e.result === 'success' ? t('Success') : t('Failed')}</Badge> },
    { key: 'user', header: 'User', primary: true, cell: (e) => <span className="font-medium">{e.user}</span> },
    {
      key: 'ip',
      header: 'IP',
      cell: (e) => (
        <button type="button" className="font-mono text-xs text-primary-text hover:underline" onClick={() => e.ip && setIP(e.ip)}>
          {e.ip}
        </button>
      ),
    },
    { key: 'auth', header: 'Method', cell: (e) => <span className="text-muted">{e.auth}</span> },
  ]
  return (
    <div className="space-y-6">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <Card className="p-4">
          <div className="flex items-center gap-2 text-[13px] text-muted">
            <ShieldCheck className="size-4 text-ok" aria-hidden /> {t('Successful logins')}
          </div>
          <div className="mt-1 text-2xl font-semibold tabular-nums">{stats.ok}</div>
        </Card>
        <Card className="p-4">
          <div className="flex items-center gap-2 text-[13px] text-muted">
            <ShieldAlert className="size-4 text-danger" aria-hidden /> {t('Failed attempts')}
          </div>
          <div className="mt-1 text-2xl font-semibold tabular-nums">{stats.failed}</div>
        </Card>
        <Card className="p-4">
          <div className="flex items-center gap-2 text-[13px] text-muted">
            <UsersIcon className="size-4" aria-hidden /> {t('Top failing IPs')}
          </div>
          <div className="mt-1 flex flex-wrap gap-1.5">
            {stats.top.length ? (
              stats.top.map(([ip, n]) => (
                <button key={ip} type="button" onClick={() => setIP(ip)} className="rounded-md bg-surface-2 px-1.5 py-0.5 font-mono text-xs hover:bg-primary-soft">
                  {ip} <span className="text-subtle">×{n}</span>
                </button>
              ))
            ) : (
              <span className="text-[13px] text-subtle">{t('None')}</span>
            )}
          </div>
        </Card>
      </div>
      <Card>
        <div className="border-b border-border p-4">
          <FilterBar>
            <Select aria-label={t('Result')} className="w-full sm:w-40" value={status} onChange={(e) => setStatus(e.target.value)}>
              <option value="">{t('All logins')}</option>
              <option value="success">{t('Successful')}</option>
              <option value="failed">{t('Failed')}</option>
            </Select>
            <Input aria-label={t('IP address')} className="w-full font-mono text-[13px] sm:w-44" value={ip} placeholder={t('IP address')} onChange={(e) => setIP(e.target.value.trim())} />
            <Select aria-label={t('Time range')} className="w-full sm:w-40" value={range} onChange={(e) => setRange(e.target.value)}>
              {ranges.map((r) => (
                <option key={r.value} value={r.value}>
                  {tt(r.label)}
                </option>
              ))}
            </Select>
          </FilterBar>
        </div>
        <ResultHeader
          title={t('SSH logins')}
          count={res.entries.length}
          loading={res.loading}
          onRefresh={res.reload}
          follow={follow}
          onExport={() => downloadCSV('ssh-logins.csv', ['time', 'result', 'user', 'ip', 'method'], res.entries.map((e) => [e.time ? new Date(e.time * 1000).toISOString() : '', e.result, e.user, e.ip, e.auth]))}
        />
        {res.error && <div className="p-4"><Alert>{res.error}</Alert></div>}
        <DataTable rows={res.entries} columns={cols} rowKey={(_, i) => i} loading={res.loading} dense empty={t('No SSH logins in this range.')} />
        <LoadMore hasMore={res.before > 0} loading={res.loading} onClick={res.more} />
      </Card>
    </div>
  )
}

/* ---------- System & software logs ---------- */

interface Source {
  id: string
  label: string
  path?: string
  available: boolean
}

const journalCols: Column<LogEntry>[] = [
  { key: 'time', header: 'Time', cell: (e) => <Time t={e.time} /> },
  { key: 'level', header: 'Level', cell: (e) => <LevelBadge level={e.level} /> },
  { key: 'unit', header: 'Source', cell: (e) => <span className="text-muted">{e.unit || '-'}</span> },
  { key: 'msg', header: 'Message', primary: true, className: wrapText, cell: (e) => <span className="font-mono text-xs">{e.message}</span> },
]

function SourceLogs({ sourcesPath, logPath, header }: { sourcesPath: string | null; logPath: (source: string) => string; header?: React.ReactNode }) {
  const t = useT()
  const sources = useApi<Source[]>(sourcesPath)
  const [source, setSource] = useState('')
  const [q, setQ] = useState('')
  const [level, setLevel] = useState('')
  const dq = useDebounced(q)
  const list = sources.data ?? []
  const current = list.find((s) => s.id === source && s.available) ?? list.find((s) => s.available)
  const isJournal = current && !current.path
  const res = useLogPages(current ? `${logPath(current.id)}?${qs({ q: dq, level: isJournal ? level : '', limit: 300 })}` : null)
  const follow = useFollow(res.refresh, { blocked: res.paged || !current })
  return (
    <Card>
      <div className="border-b border-border p-4">
        <FilterBar>
          {header}
          <Select aria-label={t('Log source')} className="w-full sm:w-64" value={current?.id ?? ''} onChange={(e) => setSource(e.target.value)}>
            {list.map((s) => (
              <option key={s.id} value={s.id} disabled={!s.available}>
                {tt(s.label)}
                {s.available ? '' : t(' (not present)')}
              </option>
            ))}
          </Select>
          <SearchInput value={q} onChange={setQ} placeholder={t('Search')} />
          {isJournal && (
            <Select aria-label={t('Minimum level')} className="w-full sm:w-40" value={level} onChange={(e) => setLevel(e.target.value)}>
              <option value="">{t('All levels')}</option>
              <option value="error">{t('Errors')}</option>
              <option value="warning">{t('Warnings and up')}</option>
              <option value="notice">{t('Notice and up')}</option>
            </Select>
          )}
        </FilterBar>
        {current?.path && <p className="mt-2 font-mono text-xs text-subtle">{current.path}</p>}
      </div>
      {sources.error && <div className="p-4"><Alert>{sources.error}</Alert></div>}
      {current ? (
        <>
          <ResultHeader
            title={tt(current.label)}
            count={res.entries.length}
            loading={res.loading}
            onRefresh={res.reload}
            follow={follow}
            onExport={() => downloadCSV(`${current.id}.csv`, ['time', 'level', 'source', 'message'], res.entries.map((e) => [e.time ? new Date(e.time * 1000).toISOString() : '', e.level, e.unit, e.message]))}
          />
          {res.error && <div className="p-4"><Alert>{res.error}</Alert></div>}
          {isJournal ? <DataTable rows={res.entries} columns={journalCols} rowKey={(_, i) => i} loading={res.loading} dense empty={t('No entries.')} /> : <RawLines entries={res.entries} loading={res.loading} />}
          <LoadMore hasMore={res.before > 0} loading={res.loading} onClick={res.more} />
        </>
      ) : (
        !sources.loading && <div className="p-10 text-center text-[13px] text-muted">{t('No log sources available.')}</div>
      )}
    </Card>
  )
}

function SoftwareLogs() {
  const t = useT()
  const apps = useApi<{ app: string; version: string; name: string }[]>('/logs/software')
  const [sel, setSel] = useState('')
  const list = apps.data ?? []
  const cur = list.find((a) => `${a.app}/${a.version}` === sel) ?? list[0]
  if (apps.loading && !apps.data) return <Card className="p-10 text-center text-muted">{t('Loading…')}</Card>
  if (!cur) return <Card className="p-10 text-center text-[13px] text-muted">{t('No software installed yet. Install apps from the App Store.')}</Card>
  const key = `${cur.app}/${cur.version}`
  return (
    <SourceLogs
      key={key}
      sourcesPath={`/logs/software/${key}`}
      logPath={(src) => `/logs/software/${key}/${src}`}
      header={
        <Select aria-label={t('Software')} className="w-full sm:w-52" value={key} onChange={(e) => setSel(e.target.value)}>
          {list.map((a) => (
            <option key={`${a.app}/${a.version}`} value={`${a.app}/${a.version}`}>
              {a.name} {a.version}
            </option>
          ))}
        </Select>
      }
    />
  )
}

export default function Logs() {
  const tr = useT()
  const { panelName } = useBranding()
  const { can } = useAuth()
  useDocumentTitle(tr('Logs'), panelName)
  const [params, setParams] = useSearchParams()
  const server = can('logs.server')
  const tabs: { value: Tab; label: string }[] = [
    ...(can('audit.view') ? [{ value: 'panel' as const, label: tr('Panel') }] : []),
    { value: 'sites', label: tr('Websites') },
    ...(server
      ? [
          { value: 'ssh' as const, label: tr('SSH logins') },
          { value: 'system' as const, label: tr('System audit') },
          { value: 'software' as const, label: tr('Software') },
        ]
      : []),
    ...(can('apikeys.manage') ? [{ value: 'keys' as const, label: tr('API keys') }] : []),
  ]
  const asked = params.get('tab') as Tab | null
  const tab = tabs.some((t) => t.value === asked) ? (asked as Tab) : tabs[0].value
  return (
    <>
      <PageHeader title={tr('Logs')} description={tr('Everything that happened on this server and panel, with filters, CSV export and a read-only API for external tools.')} />
      <div className="mb-6">
        <Tabs
          value={tab}
          onChange={(t) => {
            const p = new URLSearchParams()
            p.set('tab', t)
            setParams(p, { replace: true })
          }}
          tabs={tabs}
        />
      </div>
      <div>
        {tab === 'panel' && <PanelLogs />}
        {tab === 'sites' && <SiteLogs />}
        {tab === 'ssh' && <SSHLogs />}
        {tab === 'system' && <SourceLogs sourcesPath="/logs/system" logPath={(src) => `/logs/system/${src}`} />}
        {tab === 'software' && <SoftwareLogs />}
        {tab === 'keys' && <ApiKeys />}
      </div>
    </>
  )
}
