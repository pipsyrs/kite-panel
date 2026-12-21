import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { BellRing, CheckCircle2, Mail, Pencil, Play, Plus, Send, Trash2, Webhook, XCircle } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { useLive } from '../lib/live'
import { ago, bytes, dateTime } from '../lib/format'
import { useT } from '../lib/i18n'
import type { AlertRules, ChannelKind, NotifyChannel, PanelAlert, ProcInfo, Site, Threshold, UptimeCheck, UptimePoint } from '../lib/types'
import { DataTable, type Column } from '../components/datatable'
import {
  ActionMenu,
  Alert,
  Badge,
  Button,
  Card,
  CardHeader,
  Checkbox,
  EmptyState,
  Field,
  Input,
  Loading,
  Modal,
  PageHeader,
  Segmented,
  Select,
  Tabs,
  useConfirm,
  useToast,
} from '../components/ui'

type Tab = 'alerts' | 'uptime' | 'processes' | 'notifications'

const levelTone = { info: 'primary', warning: 'warn', critical: 'danger' } as const

export function AlertBadge({ a }: { a: PanelAlert }) {
  const t = useT()
  if (a.status === 'resolved') return <Badge tone="ok">{t('Resolved')}</Badge>
  return <Badge tone={levelTone[a.level] ?? 'neutral'}>{t(a.level === 'critical' ? 'Critical' : a.level === 'warning' ? 'Warning' : 'Info')}</Badge>
}

/* ---------- Alerts ---------- */

function AlertsTab() {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const [status, setStatus] = useState<'firing' | ''>('firing')
  const [page, setPage] = useState(1)
  const { data, reload, loading, error } = useApi<{ items: PanelAlert[]; total: number; per_page: number }>(`/alerts?status=${status}&page=${page}`)
  useLive(reload, { on: (e) => e.type === 'alert', every: 30_000 })
  useEffect(() => setPage(1), [status])
  const pages = data ? Math.max(1, Math.ceil(data.total / data.per_page)) : 1
  return (
    <Card>
      <CardHeader
        title={t('Alerts')}
        description={t('Problems found on this server and its websites. Firing alerts close by themselves when the problem is gone.')}
        actions={<Segmented label={t('Show')} value={status} onChange={setStatus} options={[{ value: 'firing', label: t('Open') }, { value: '', label: t('All') }]} />}
      />
      {loading && !data ? (
        <Loading />
      ) : error && !data ? (
        <div className="p-5"><Alert>{error}</Alert></div>
      ) : !data?.items.length ? (
        <EmptyState icon={<CheckCircle2 />} title={status === 'firing' ? t('All clear') : t('No alerts yet')} description={t('Alerts appear here and go to your notification channels.')} />
      ) : (
        <ul className="divide-y divide-border">
          {data.items.map((a) => (
            <li key={a.id} className="flex flex-wrap items-start gap-3 px-5 py-3">
              <AlertBadge a={a} />
              <div className="min-w-0 flex-1">
                <div className="font-medium">{a.title}</div>
                {a.message && <p className="text-[13px] text-muted">{a.message}</p>}
                <div className="mt-0.5 text-xs text-subtle">
                  {dateTime(a.created_at)}
                  {a.resolved_at && <> · {t('resolved {when}', { when: ago(a.resolved_at) })}</>}
                  {a.site_id && (
                    <>
                      {' · '}
                      <Link className="text-primary-text hover:underline" to={`/websites/${a.site_id}`}>
                        {t('Open website')}
                      </Link>
                    </>
                  )}
                </div>
              </div>
              {a.status === 'firing' && can('audit.view') && (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={async () => {
                    try {
                      await api.post(`/alerts/${a.id}/resolve`)
                      reload()
                    } catch (e) {
                      toast('danger', errorMessage(e))
                    }
                  }}
                >
                  {t('Mark resolved')}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {pages > 1 && (
        <div className="flex items-center justify-end gap-2 border-t border-border px-5 py-3 text-[13px]">
          <Button size="sm" variant="secondary" disabled={page <= 1} onClick={() => setPage(page - 1)}>
            {t('Previous')}
          </Button>
          <span className="text-muted">{t('Page {page} of {pages}', { page, pages })}</span>
          <Button size="sm" variant="secondary" disabled={page >= pages} onClick={() => setPage(page + 1)}>
            {t('Next')}
          </Button>
        </div>
      )}
    </Card>
  )
}

/* ---------- Uptime ---------- */

const intervals = [60, 300, 600, 1800, 3600]

function intervalLabel(t: ReturnType<typeof useT>, s: number) {
  return s < 3600 ? t('Every {m} min', { m: s / 60 }) : t('Every hour')
}

function UptimeForm({ check, sites, onClose, onSaved }: { check: UptimeCheck | 'new'; sites: Site[]; onClose: () => void; onSaved: () => void }) {
  const t = useT()
  const toast = useToast()
  const isNew = check === 'new'
  const [f, setF] = useState(() =>
    isNew
      ? { site_id: sites[0]?.id ?? '', path: '/', https: !!sites[0]?.ssl, expect_status: '', keyword: '', interval_sec: 300, enabled: true }
      : { site_id: check.site_id, path: check.path, https: check.https, expect_status: check.expect_status ? String(check.expect_status) : '', keyword: check.keyword, interval_sec: check.interval_sec, enabled: check.enabled },
  )
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => setF((x) => ({ ...x, [k]: v }))
  return (
    <Modal
      open
      onClose={onClose}
      title={isNew ? t('Add uptime check') : t('Edit uptime check')}
      description={t('The panel requests the page from this server every few minutes and alerts you when it fails.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button type="submit" form="uptime-form" loading={busy} disabled={!f.site_id}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <form
        id="uptime-form"
        className="space-y-4"
        onSubmit={async (e) => {
          e.preventDefault()
          setBusy(true)
          setError('')
          const body = { ...f, expect_status: Number(f.expect_status) || 0 }
          try {
            if (isNew) await api.post('/uptime', body)
            else await api.put(`/uptime/${check.id}`, body)
            toast('ok', t('Uptime check saved'))
            onSaved()
          } catch (err) {
            setError(errorMessage(err))
          } finally {
            setBusy(false)
          }
        }}
      >
        {error && <Alert>{error}</Alert>}
        <Field label={t('Website')} htmlFor="u-site">
          <Select id="u-site" value={f.site_id} disabled={!isNew} onChange={(e) => {
            const s = sites.find((x) => x.id === e.target.value)
            setF((x) => ({ ...x, site_id: e.target.value, https: !!s?.ssl }))
          }}>
            {sites.map((s) => (
              <option key={s.id} value={s.id}>
                {s.domain}
              </option>
            ))}
          </Select>
        </Field>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field label={t('Path')} htmlFor="u-path" hint={t('For example / or /health')}>
            <Input id="u-path" className="font-mono" value={f.path} onChange={(e) => set('path', e.target.value)} />
          </Field>
          <Field label={t('Check every')} htmlFor="u-int">
            <Select id="u-int" value={f.interval_sec} onChange={(e) => set('interval_sec', Number(e.target.value))}>
              {intervals.map((s) => (
                <option key={s} value={s}>
                  {intervalLabel(t, s)}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('Expected status')} htmlFor="u-status" hint={t('Empty: any status below 400.')}>
            <Input id="u-status" inputMode="numeric" maxLength={3} value={f.expect_status} onChange={(e) => set('expect_status', e.target.value.replace(/\D/g, ''))} placeholder="200" />
          </Field>
          <Field label={t('Page must contain')} htmlFor="u-kw" hint={t('Optional text that proves the page works.')}>
            <Input id="u-kw" value={f.keyword} maxLength={200} onChange={(e) => set('keyword', e.target.value)} />
          </Field>
        </div>
        <Checkbox label={t('Use HTTPS')} checked={f.https} onChange={(e) => set('https', e.target.checked)} />
        <Checkbox label={t('Enabled')} checked={f.enabled} onChange={(e) => set('enabled', e.target.checked)} />
      </form>
    </Modal>
  )
}

function UptimeHistory({ check, onClose }: { check: UptimeCheck; onClose: () => void }) {
  const t = useT()
  const [hours, setHours] = useState<'24' | '168'>('24')
  const { data, error } = useApi<UptimePoint[]>(`/uptime/${check.id}/history?hours=${hours}`)
  const stats = useMemo(() => {
    const pts = data ?? []
    const up = pts.filter((p) => p.up).length
    const avg = pts.length ? Math.round(pts.reduce((s, p) => s + p.ms, 0) / pts.length) : 0
    return { pct: pts.length ? (up * 100) / pts.length : null, avg, n: pts.length }
  }, [data])
  // At most 120 bars: each shows the worst result of its slice.
  const bars = useMemo(() => {
    const pts = data ?? []
    const n = Math.min(120, pts.length)
    return Array.from({ length: n }, (_, i) => {
      const slice = pts.slice(Math.floor((i * pts.length) / n), Math.floor(((i + 1) * pts.length) / n))
      return { up: slice.every((p) => p.up), ts: slice[0]?.ts ?? 0 }
    })
  }, [data])
  return (
    <Modal open onClose={onClose} title={check.domain + check.path} size="lg" footer={<Button onClick={onClose}>{t('Close')}</Button>}>
      <div className="space-y-4">
        <Segmented label={t('Range')} value={hours} onChange={setHours} options={[{ value: '24', label: t('24 hours') }, { value: '168', label: t('7 days') }]} />
        <div className="grid grid-cols-3 gap-3 text-center">
          <div className="rounded-lg border border-border p-3">
            <div className="text-xl font-semibold">{stats.pct == null ? '—' : `${stats.pct.toFixed(2)}%`}</div>
            <div className="text-xs text-muted">{t('Uptime')}</div>
          </div>
          <div className="rounded-lg border border-border p-3">
            <div className="text-xl font-semibold">{stats.avg} ms</div>
            <div className="text-xs text-muted">{t('Average response')}</div>
          </div>
          <div className="rounded-lg border border-border p-3">
            <div className="text-xl font-semibold">{stats.n}</div>
            <div className="text-xs text-muted">{t('Checks')}</div>
          </div>
        </div>
        {bars.length ? (
          <div className="flex h-10 items-stretch gap-px" role="img" aria-label={t('Uptime history')}>
            {bars.map((b, i) => (
              <div key={i} title={dateTime(b.ts)} className={b.up ? 'flex-1 rounded-sm bg-ok' : 'flex-1 rounded-sm bg-danger'} />
            ))}
          </div>
        ) : (
          <p className="text-[13px] text-muted">{error ?? t('No results yet.')}</p>
        )}
      </div>
    </Modal>
  )
}

function UptimeTab() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const { can } = useAuth()
  const { data, reload, loading, error } = useApi<UptimeCheck[]>('/uptime')
  const sites = useApi<Site[]>('/sites')
  const [editing, setEditing] = useState<UptimeCheck | 'new' | null>(null)
  const [history, setHistory] = useState<UptimeCheck | null>(null)
  useLive(reload, { on: (e) => e.type === 'uptime', every: 60_000, minGap: 5000 })
  const manage = can('sites.manage')

  const columns: Column<UptimeCheck>[] = [
    {
      key: 'url',
      header: t('Page'),
      primary: true,
      cell: (c) => (
        <div className="min-w-0">
          <div className="truncate font-medium">
            {c.https ? 'https://' : 'http://'}
            {c.domain}
            <span className="text-muted">{c.path}</span>
          </div>
          <div className="text-xs text-subtle">{intervalLabel(t, c.interval_sec)}{c.keyword && <> · “{c.keyword}”</>}</div>
        </div>
      ),
    },
    {
      key: 'status',
      header: t('Status'),
      cell: (c) =>
        !c.enabled ? (
          <Badge>{t('Paused')}</Badge>
        ) : c.up == null ? (
          <Badge>{t('Waiting')}</Badge>
        ) : c.up ? (
          <Badge tone="ok">{t('Up')} · {c.last_code}</Badge>
        ) : (
          <span title={c.last_error}>
            <Badge tone="danger">{t('Down')}{c.last_code ? ` · ${c.last_code}` : ''}</Badge>
          </span>
        ),
    },
    { key: 'ms', header: t('Response'), align: 'right', cell: (c) => (c.last_checked_at ? `${c.last_ms} ms` : '—') },
    { key: 'uptime', header: t('24h uptime'), align: 'right', hideMobile: true, cell: (c) => (c.uptime_24h == null ? '—' : `${c.uptime_24h.toFixed(1)}%`) },
    { key: 'checked', header: t('Last check'), hideMobile: true, cell: (c) => (c.last_checked_at ? ago(c.last_checked_at) : '—') },
    {
      key: 'actions',
      header: '',
      align: 'right',
      cell: (c) => (
        <ActionMenu
          items={[
            {
              label: t('Check now'),
              icon: <Play />,
              hidden: !manage,
              onClick: async () => {
                try {
                  const r = await api.post<{ up: boolean; code: number; ms: number; error: string }>(`/uptime/${c.id}/run`)
                  toast(r.up ? 'ok' : 'danger', r.up ? t('Up: {code} in {ms} ms', { code: r.code, ms: r.ms }) : t('Down: {error}', { error: r.error }))
                  reload()
                } catch (e) {
                  toast('danger', errorMessage(e))
                }
              },
            },
            { label: t('History'), icon: <BellRing />, onClick: () => setHistory(c) },
            { label: t('Edit'), icon: <Pencil />, hidden: !manage, onClick: () => setEditing(c) },
            {
              label: t('Delete'),
              icon: <Trash2 />,
              danger: true,
              hidden: !manage,
              onClick: async () => {
                if (!(await confirm({ title: t('Delete this uptime check?'), message: c.domain + c.path, confirmLabel: t('Delete'), danger: true }))) return
                try {
                  await api.del(`/uptime/${c.id}`)
                  reload()
                } catch (e) {
                  toast('danger', errorMessage(e))
                }
              },
            },
          ]}
        />
      ),
    },
  ]
  return (
    <Card>
      <CardHeader
        title={t('Uptime checks')}
        description={t('Requests each page on this server on a schedule; a failure raises an alert.')}
        actions={
          manage && (
            <Button size="sm" icon={<Plus className="size-4" />} disabled={!sites.data?.length} onClick={() => setEditing('new')}>
              {t('Add check')}
            </Button>
          )
        }
      />
      <DataTable
        rows={data ?? []}
        columns={columns}
        rowKey={(c) => c.id}
        loading={loading}
        onRowClick={(c) => setHistory(c)}
        empty={error && !data ? error : sites.data && !sites.data.length ? t('Add a website first.') : t('No uptime checks yet.')}
      />
      {editing && sites.data && (
        <UptimeForm
          check={editing}
          sites={sites.data}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            reload()
          }}
        />
      )}
      {history && <UptimeHistory check={history} onClose={() => setHistory(null)} />}
    </Card>
  )
}

/* ---------- Processes ---------- */

function ProcessesTab() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const { can } = useAuth()
  const [sort, setSort] = useState<'cpu' | 'mem'>('cpu')
  const [filter, setFilter] = useState('')
  const { data, reload, loading, error } = useApi<{ processes: ProcInfo[]; total: number }>(`/system/processes?sort=${sort}`)
  useLive(reload, { every: 5000 })
  const rows = useMemo(() => {
    const q = filter.trim().toLowerCase()
    return (data?.processes ?? []).filter((p) => !q || p.name.toLowerCase().includes(q) || p.command.toLowerCase().includes(q) || p.user.toLowerCase().includes(q) || String(p.pid) === q)
  }, [data, filter])
  const signal = async (p: ProcInfo, sig: 'TERM' | 'KILL') => {
    const ok = await confirm({
      title: sig === 'KILL' ? t('Force kill {name}?', { name: p.name }) : t('Stop {name}?', { name: p.name }),
      message: (
        <>
          <span className="font-mono break-all">{p.command || p.name}</span>
          <br />
          {sig === 'KILL' ? t('The process ends at once without saving anything.') : t('The process is asked to exit cleanly.')}
        </>
      ),
      confirmLabel: sig === 'KILL' ? t('Force kill') : t('Stop'),
      danger: true,
    })
    if (!ok) return
    try {
      await api.post(`/system/processes/${p.pid}/kill`, { signal: sig })
      toast('ok', t('Signal sent to {name}', { name: p.name }))
      setTimeout(reload, 700)
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const columns: Column<ProcInfo>[] = [
    { key: 'pid', header: 'PID', cell: (p) => <span className="font-mono">{p.pid}</span> },
    {
      key: 'name',
      header: t('Process'),
      primary: true,
      className: 'max-w-[28rem]',
      cell: (p) => (
        <div className="min-w-0">
          <div className="font-medium">{p.name}</div>
          {p.command && <div className="truncate font-mono text-xs text-subtle" title={p.command}>{p.command}</div>}
        </div>
      ),
    },
    { key: 'user', header: t('User'), hideMobile: true, cell: (p) => p.user },
    { key: 'cpu', header: 'CPU', align: 'right', cell: (p) => `${p.cpu.toFixed(1)}%` },
    { key: 'mem', header: t('Memory'), align: 'right', cell: (p) => `${bytes(p.mem_rss)} (${p.mem_pct.toFixed(1)}%)` },
    { key: 'started', header: t('Started'), hideMobile: true, cell: (p) => (p.start ? ago(p.start) : '—') },
    {
      key: 'actions',
      header: '',
      align: 'right',
      cell: (p) =>
        can('terminal') && !p.kernel ? (
          <ActionMenu
            items={[
              { label: t('Stop (TERM)'), icon: <XCircle />, onClick: () => signal(p, 'TERM') },
              { label: t('Force kill (KILL)'), icon: <Trash2 />, danger: true, onClick: () => signal(p, 'KILL') },
            ]}
          />
        ) : null,
    },
  ]
  return (
    <Card>
      <CardHeader
        title={t('Processes')}
        description={data ? t('Top {n} of {total} processes, refreshed every 5 seconds.', { n: data.processes.length, total: data.total }) : t('What uses the CPU and memory right now.')}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Input aria-label={t('Filter')} placeholder={t('Filter')} className="h-8 w-40" value={filter} onChange={(e) => setFilter(e.target.value)} />
            <Segmented label={t('Sort by')} value={sort} onChange={setSort} options={[{ value: 'cpu', label: 'CPU' }, { value: 'mem', label: t('Memory') }]} />
          </div>
        }
      />
      {error && !data ? <div className="p-5"><Alert>{error}</Alert></div> : <DataTable rows={rows} columns={columns} rowKey={(p) => p.pid} loading={loading} dense />}
    </Card>
  )
}

/* ---------- Notifications ---------- */

const kindIcon = { email: Mail, telegram: Send, webhook: Webhook }

function ChannelForm({ channel, onClose, onSaved }: { channel: NotifyChannel | ChannelKind; onClose: () => void; onSaved: () => void }) {
  const t = useT()
  const toast = useToast()
  const isNew = typeof channel === 'string'
  const kind: ChannelKind = isNew ? channel : channel.kind
  const c = isNew ? {} : channel.config
  const str = (k: string, d = '') => (typeof c[k] === 'string' ? (c[k] as string) : d)
  const [name, setName] = useState(isNew ? '' : channel.name)
  const [enabled, setEnabled] = useState(isNew ? true : channel.enabled)
  const [cfg, setCfg] = useState<Record<string, string>>({
    smtp_host: str('smtp_host'),
    smtp_port: String(c.smtp_port ?? 587),
    smtp_user: str('smtp_user'),
    smtp_pass: '',
    smtp_tls: str('smtp_tls', 'starttls'),
    from: str('from'),
    to: str('to'),
    bot_token: '',
    chat_id: str('chat_id'),
    url: str('url'),
    secret: '',
  })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const set = (k: string, v: string) => setCfg((x) => ({ ...x, [k]: v }))
  const keep = (k: string) => (!isNew && c[`${k}_set`] ? t('Leave empty to keep the saved value.') : undefined)
  return (
    <Modal
      open
      onClose={onClose}
      title={isNew ? t('Add {kind} channel', { kind: t(kind === 'email' ? 'email' : kind === 'telegram' ? 'Telegram' : 'webhook') }) : t('Edit channel')}
      description={t('Passwords and tokens are encrypted on the panel and never shown again.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button type="submit" form="channel-form" loading={busy} disabled={!name.trim()}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <form
        id="channel-form"
        className="space-y-4"
        onSubmit={async (e) => {
          e.preventDefault()
          setBusy(true)
          setError('')
          const config: Record<string, string | number> =
            kind === 'email'
              ? { smtp_host: cfg.smtp_host, smtp_port: Number(cfg.smtp_port) || 0, smtp_user: cfg.smtp_user, smtp_pass: cfg.smtp_pass, smtp_tls: cfg.smtp_tls, from: cfg.from, to: cfg.to }
              : kind === 'telegram'
                ? { bot_token: cfg.bot_token, chat_id: cfg.chat_id }
                : { url: cfg.url, secret: cfg.secret }
          try {
            const body = { name, kind, enabled, config }
            if (isNew) await api.post('/notify/channels', body)
            else await api.put(`/notify/channels/${channel.id}`, body)
            toast('ok', t('Channel saved'))
            onSaved()
          } catch (err) {
            setError(errorMessage(err))
          } finally {
            setBusy(false)
          }
        }}
      >
        {error && <Alert>{error}</Alert>}
        <Field label={t('Name')} htmlFor="ch-name">
          <Input id="ch-name" maxLength={60} value={name} onChange={(e) => setName(e.target.value)} placeholder={t('e.g. Ops team')} />
        </Field>
        {kind === 'email' && (
          <>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-[1fr_7rem_9rem]">
              <Field label={t('SMTP server')} htmlFor="ch-host">
                <Input id="ch-host" value={cfg.smtp_host} onChange={(e) => set('smtp_host', e.target.value)} placeholder="smtp.example.com" />
              </Field>
              <Field label={t('Port')} htmlFor="ch-port">
                <Input id="ch-port" inputMode="numeric" value={cfg.smtp_port} onChange={(e) => set('smtp_port', e.target.value.replace(/\D/g, ''))} />
              </Field>
              <Field label={t('Encryption')} htmlFor="ch-tls">
                <Select id="ch-tls" value={cfg.smtp_tls} onChange={(e) => set('smtp_tls', e.target.value)}>
                  <option value="starttls">STARTTLS</option>
                  <option value="tls">SSL/TLS</option>
                  <option value="none">{t('None')}</option>
                </Select>
              </Field>
            </div>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Field label={t('Username')} htmlFor="ch-user">
                <Input id="ch-user" autoComplete="off" value={cfg.smtp_user} onChange={(e) => set('smtp_user', e.target.value)} />
              </Field>
              <Field label={t('Password')} htmlFor="ch-pass" hint={keep('smtp_pass')}>
                <Input id="ch-pass" type="password" autoComplete="new-password" value={cfg.smtp_pass} onChange={(e) => set('smtp_pass', e.target.value)} />
              </Field>
              <Field label={t('From')} htmlFor="ch-from">
                <Input id="ch-from" type="email" value={cfg.from} onChange={(e) => set('from', e.target.value)} placeholder="panel@example.com" />
              </Field>
              <Field label={t('To')} htmlFor="ch-to" hint={t('Comma-separated addresses.')}>
                <Input id="ch-to" value={cfg.to} onChange={(e) => set('to', e.target.value)} placeholder="ops@example.com" />
              </Field>
            </div>
          </>
        )}
        {kind === 'telegram' && (
          <>
            <Field label={t('Bot token')} htmlFor="ch-bot" hint={keep('bot_token') ?? t('Create a bot with @BotFather and paste its token.')}>
              <Input id="ch-bot" type="password" autoComplete="off" className="font-mono" value={cfg.bot_token} onChange={(e) => set('bot_token', e.target.value.trim())} />
            </Field>
            <Field label={t('Chat ID')} htmlFor="ch-chat" hint={t('Your user or group id (e.g. -100123…), or @channelname. Send the bot a message first.')}>
              <Input id="ch-chat" className="font-mono" value={cfg.chat_id} onChange={(e) => set('chat_id', e.target.value.trim())} />
            </Field>
          </>
        )}
        {kind === 'webhook' && (
          <>
            <Field label={t('URL')} htmlFor="ch-url" hint={t('Receives a JSON POST. Slack, Discord, Mattermost and ntfy-style hooks work as is.')}>
              <Input id="ch-url" type="url" className="font-mono" value={cfg.url} onChange={(e) => set('url', e.target.value.trim())} placeholder="https://hooks.example.com/…" />
            </Field>
            <Field label={t('Secret header')} htmlFor="ch-secret" hint={keep('secret') ?? t('Optional; sent as X-KitePanel-Secret so the receiver can check the sender.')}>
              <Input id="ch-secret" type="password" autoComplete="off" value={cfg.secret} onChange={(e) => set('secret', e.target.value)} />
            </Field>
          </>
        )}
        <Checkbox label={t('Enabled')} checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
      </form>
    </Modal>
  )
}

function ThresholdRow({ label, value, onChange, unit, max }: { label: string; value: Threshold; onChange: (v: Threshold) => void; unit: string; max: number }) {
  const t = useT()
  return (
    <div className="flex flex-wrap items-center gap-3">
      <div className="w-44">
        <Checkbox label={label} checked={value.on} onChange={(e) => onChange({ ...value, on: e.target.checked })} />
      </div>
      <label className="flex items-center gap-1.5 text-[13px] text-muted">
        {t('at')}
        <Input type="number" min={1} max={max} step={unit === '%' ? 1 : 0.5} className="h-8 w-20" disabled={!value.on} value={value.value} onChange={(e) => onChange({ ...value, value: Number(e.target.value) })} />
        {unit}
      </label>
      <label className="flex items-center gap-1.5 text-[13px] text-muted">
        {t('for')}
        <Input type="number" min={0} max={1440} className="h-8 w-20" disabled={!value.on} value={value.minutes} onChange={(e) => onChange({ ...value, minutes: Number(e.target.value) })} />
        {t('minutes')}
      </label>
    </div>
  )
}

function RulesCard() {
  const t = useT()
  const toast = useToast()
  const { data, setData, error } = useApi<AlertRules>('/alerts/rules')
  const [busy, setBusy] = useState(false)
  if (!data) return <Card className="p-5">{error ? <Alert>{error}</Alert> : <Loading />}</Card>
  const set = <K extends keyof AlertRules>(k: K, v: AlertRules[K]) => setData({ ...data, [k]: v })
  const num = (k: 'ssl_days' | 'login_failed' | 'waf_spike' | 'repeat', label: string, hint: string, max: number) => (
    <Field label={label} htmlFor={`r-${k}`} hint={hint}>
      <Input id={`r-${k}`} type="number" min={0} max={max} className="w-32" value={data[k]} onChange={(e) => set(k, Math.max(0, Number(e.target.value) || 0))} />
    </Field>
  )
  return (
    <Card>
      <CardHeader title={t('Alert rules')} description={t('Choose what raises an alert. Every alert is sent to all enabled channels.')} />
      <form
        className="space-y-5 p-5"
        onSubmit={async (e) => {
          e.preventDefault()
          setBusy(true)
          try {
            setData(await api.put<AlertRules>('/alerts/rules', data))
            toast('ok', t('Alert rules saved'))
          } catch (err) {
            toast('danger', errorMessage(err))
          } finally {
            setBusy(false)
          }
        }}
      >
        <div className="space-y-3">
          <ThresholdRow label={t('CPU usage')} value={data.cpu} onChange={(v) => set('cpu', v)} unit="%" max={100} />
          <ThresholdRow label={t('Memory usage')} value={data.memory} onChange={(v) => set('memory', v)} unit="%" max={100} />
          <ThresholdRow label={t('Disk usage')} value={data.disk} onChange={(v) => set('disk', v)} unit="%" max={100} />
          <ThresholdRow label={t('Load per CPU core')} value={data.load} onChange={(v) => set('load', v)} unit="" max={100} />
        </div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <Checkbox label={t('A service fails')} description={t('Nginx, PHP-FPM, databases…')} checked={data.service} onChange={(e) => set('service', e.target.checked)} />
          <Checkbox label={t('The agent goes offline')} checked={data.agent} onChange={(e) => set('agent', e.target.checked)} />
          <Checkbox label={t('An uptime check fails')} checked={data.uptime} onChange={(e) => set('uptime', e.target.checked)} />
          <Checkbox label={t('A backup fails')} checked={data.backup} onChange={(e) => set('backup', e.target.checked)} />
          <Checkbox label={t('Sign-in from a new address')} checked={data.login_new_ip} onChange={(e) => set('login_new_ip', e.target.checked)} />
          <Checkbox label={t('A panel update is available')} checked={data.update} onChange={(e) => set('update', e.target.checked)} />
          <Checkbox label={t('A website exceeds its disk quota')} description={t('Set the quota in the website\'s Monitoring tab.')} checked={data.quota} onChange={(e) => set('quota', e.target.checked)} />
        </div>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {num('ssl_days', t('SSL expires within (days)'), t('0 turns it off.'), 60)}
          {num('login_failed', t('Failed sign-ins in 15 minutes'), t('0 turns it off.'), 10000)}
          {num('waf_spike', t('WAF blocks in 5 minutes'), t('0 turns it off.'), 1000000)}
          {num('repeat', t('Remind every (minutes)'), t('Repeat open alerts; 0 sends them once.'), 10080)}
        </div>
        <Button type="submit" loading={busy}>
          {t('Save rules')}
        </Button>
      </form>
    </Card>
  )
}

function NotificationsTab() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const { data, reload, loading, error } = useApi<NotifyChannel[]>('/notify/channels')
  const [editing, setEditing] = useState<NotifyChannel | ChannelKind | null>(null)
  const [testing, setTesting] = useState('')
  const test = useCallback(
    async (c: NotifyChannel) => {
      setTesting(c.id)
      try {
        await api.post(`/notify/channels/${c.id}/test`)
        toast('ok', t('Test sent to {name}', { name: c.name }))
      } catch (e) {
        toast('danger', errorMessage(e))
      } finally {
        setTesting('')
        reload()
      }
    },
    [reload, t, toast],
  )
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={t('Notification channels')}
          description={t('Where alerts are sent.')}
          actions={
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" icon={<Mail className="size-4" />} onClick={() => setEditing('email')}>
                {t('Email')}
              </Button>
              <Button size="sm" variant="secondary" icon={<Send className="size-4" />} onClick={() => setEditing('telegram')}>
                Telegram
              </Button>
              <Button size="sm" variant="secondary" icon={<Webhook className="size-4" />} onClick={() => setEditing('webhook')}>
                Webhook
              </Button>
            </div>
          }
        />
        {loading && !data ? (
          <Loading />
        ) : error && !data ? (
          <div className="p-5"><Alert>{error}</Alert></div>
        ) : !data?.length ? (
          <EmptyState icon={<BellRing />} title={t('No channels yet')} description={t('Add email, Telegram or a webhook to hear about problems right away.')} />
        ) : (
          <ul className="divide-y divide-border">
            {data.map((c) => {
              const Icon = kindIcon[c.kind]
              return (
                <li key={c.id} className="flex flex-wrap items-center gap-3 px-5 py-3">
                  <Icon className="size-4 text-muted" aria-hidden />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2 font-medium">
                      {c.name}
                      {!c.enabled && <Badge>{t('Off')}</Badge>}
                      {c.last_error && <Badge tone="danger">{t('Last send failed')}</Badge>}
                    </div>
                    <div className="truncate text-[13px] text-muted" title={c.last_error || undefined}>
                      {c.last_error ? c.last_error : c.last_sent_at ? t('Last sent {when}', { when: ago(c.last_sent_at) }) : t('Nothing sent yet')}
                    </div>
                  </div>
                  <Button size="sm" variant="secondary" loading={testing === c.id} onClick={() => test(c)}>
                    {t('Send test')}
                  </Button>
                  <ActionMenu
                    items={[
                      { label: t('Edit'), icon: <Pencil />, onClick: () => setEditing(c) },
                      {
                        label: t('Delete'),
                        icon: <Trash2 />,
                        danger: true,
                        onClick: async () => {
                          if (!(await confirm({ title: t('Delete channel {name}?', { name: c.name }), confirmLabel: t('Delete'), danger: true }))) return
                          try {
                            await api.del(`/notify/channels/${c.id}`)
                            reload()
                          } catch (e) {
                            toast('danger', errorMessage(e))
                          }
                        },
                      },
                    ]}
                  />
                </li>
              )
            })}
          </ul>
        )}
      </Card>
      <RulesCard />
      {editing && (
        <ChannelForm
          channel={editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            reload()
          }}
        />
      )}
    </div>
  )
}

export default function Monitoring() {
  const t = useT()
  const { can } = useAuth()
  const { panelName } = useBranding()
  useDocumentTitle(t('Monitoring'), panelName)
  const [params, setParams] = useSearchParams()
  const tabs: { value: Tab; label: string }[] = [
    { value: 'alerts', label: t('Alerts') },
    { value: 'uptime', label: t('Uptime') },
    ...(can('logs.server') ? [{ value: 'processes' as Tab, label: t('Processes') }] : []),
    ...(can('settings.manage') ? [{ value: 'notifications' as Tab, label: t('Notifications') }] : []),
  ]
  const want = params.get('tab') as Tab | null
  const tab: Tab = tabs.some((x) => x.value === want) ? want! : 'alerts'
  return (
    <>
      <PageHeader title={t('Monitoring')} description={t('Alerts, uptime checks, running processes and where notifications go.')} />
      <div className="mb-6">
        <Tabs value={tab} onChange={(v) => setParams({ tab: v }, { replace: true })} tabs={tabs} />
      </div>
      {tab === 'alerts' && <AlertsTab />}
      {tab === 'uptime' && <UptimeTab />}
      {tab === 'processes' && <ProcessesTab />}
      {tab === 'notifications' && <NotificationsTab />}
    </>
  )
}
