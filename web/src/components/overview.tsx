import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { BellRing, ChartLine, Clock, Cpu, Database as DbIcon, FileBadge, FolderUp, Globe, GripVertical, HeartPulse, KeyRound, NotebookPen, Package, Settings2, ShieldCheck, ShieldHalf } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { ago, fmtPct, pct } from '../lib/format'
import { useApi } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { jobDone, useLive } from '../lib/live'
import { moveItem } from '../lib/period'
import { useRealtime } from '../lib/realtime'
import type { Risks } from '../lib/security'
import type { Cron, Database, PanelAlert, ProcInfo, Server, Site, UptimeCheck } from '../lib/types'
import { Alert, Button, Card, CardHeader, IconButton, Modal, Switch, Textarea, cx, useToast } from './ui'

const MAX = 6
const MEMO_MAX = 10_000

interface Module {
  id: string
  label: string
  hint: string
  icon: typeof Globe
  /** Where a click leads; the memo opens its editor instead. */
  to?: string
  perm?: string
}

const modules: Module[] = [
  { id: 'sites', label: 'Websites', hint: 'Running and stopped websites', icon: Globe, to: '/websites' },
  { id: 'ftp', label: 'FTP', hint: 'SFTP and FTP accounts', icon: FolderUp, to: '/ftp' },
  { id: 'databases', label: 'Databases', hint: 'MariaDB, MySQL and PostgreSQL databases', icon: DbIcon, to: '/databases' },
  { id: 'security', label: 'Security', hint: 'Risks found on the server and its websites', icon: ShieldCheck, to: '/security', perm: 'security.manage' },
  { id: 'memo', label: 'Memo', hint: 'Your own notes, visible only to you', icon: NotebookPen },
  { id: 'monitor', label: 'Monitoring', hint: 'CPU and memory right now', icon: ChartLine, to: '/monitoring' },
  { id: 'waf', label: 'WAF', hint: 'Requests blocked in the last 24 hours', icon: ShieldHalf, to: '/waf', perm: 'waf.manage' },
  { id: 'ssh', label: 'SSH logins', hint: 'Successful and failed logins in the last 24 hours', icon: KeyRound, to: '/logs?tab=ssh', perm: 'logs.server' },
  { id: 'ssl', label: 'SSL certificates', hint: 'Certificates that expire soon', icon: FileBadge, to: '/websites' },
  { id: 'alerts', label: 'Alerts', hint: 'Open problems on this server', icon: BellRing, to: '/alerts' },
  { id: 'uptime', label: 'Uptime checks', hint: 'Whether your websites answer', icon: HeartPulse, to: '/uptime' },
  { id: 'processes', label: 'Processes', hint: 'What uses the CPU and memory', icon: Cpu, to: '/processes', perm: 'logs.server' },
  { id: 'cron', label: 'Cron jobs', hint: 'Scheduled tasks', icon: Clock, to: '/cron' },
  { id: 'services', label: 'Services', hint: 'Installed software that is running', icon: Package, to: '/apps' },
]
const byId = new Map(modules.map((m) => [m.id, m]))
const defaults = ['sites', 'databases', 'security', 'alerts', 'uptime', 'ssl']

/* ---------- What each module shows ---------- */

type Tone = 'ok' | 'warn' | 'danger' | 'muted'
const tones: Record<Tone, string> = { ok: 'text-ok-text', warn: 'text-warn-text', danger: 'text-danger-text', muted: 'text-muted' }

function Stat({ label, value, tone = 'muted' }: { label: string; value: ReactNode; tone?: Tone }) {
  return (
    <span className={cx('text-[13px]', tones[tone])}>
      {label}: <span className="font-semibold tabular-nums">{value}</span>
    </span>
  )
}
const Row = ({ children }: { children: ReactNode }) => <div className="flex flex-wrap justify-between gap-x-3">{children}</div>

/** The loaded content, a dash while loading, or why it is missing. */
function Loaded<T>({ res, children }: { res: { data: T | null; error: string | null }; children: (d: T) => ReactNode }) {
  if (res.data) return children(res.data)
  return <span className="text-[13px] text-subtle">{res.error ?? '…'}</span>
}

interface Ctx {
  server: Server
  sites: Site[] | null
  memo: string
}

function Sites({ sites }: Ctx) {
  const t = useT()
  const running = sites?.filter((s) => s.enabled).length
  return (
    <>
      <Row>
        <Stat label={t('Running')} value={running ?? '–'} tone="ok" />
        <Stat label={t('Stopped')} value={sites ? sites.length - running! : '–'} />
      </Row>
      <Stat label={t('All')} value={sites?.length ?? '–'} />
    </>
  )
}

function Ftp() {
  const t = useT()
  const res = useApi<{ accounts: unknown[] }>('/ftp')
  useLive(res.reload, { every: 60_000, on: jobDone('ftp.', 'site.') })
  return <Loaded res={res}>{(d) => <Stat label={t('Accounts')} value={d.accounts.length} tone="ok" />}</Loaded>
}

function Databases() {
  const t = useT()
  const res = useApi<{ databases: Database[] }>('/databases')
  useLive(res.reload, { every: 60_000, on: jobDone('db.', 'site.') })
  return <Loaded res={res}>{(d) => <Stat label={t('All')} value={d.databases.length} tone="ok" />}</Loaded>
}

function Security() {
  const t = useT()
  const res = useApi<Risks>('/security/risks')
  useLive(res.reload, { every: 5 * 60_000, on: (e) => jobDone('security.')(e) || e.type === 'malware.done' })
  return (
    <Loaded res={res}>
      {(d) => {
        const all = d.high + d.medium + d.low
        return (
          <>
            <Row>
              <Stat label={t('Risks')} value={all} tone={d.high ? 'danger' : all ? 'warn' : 'ok'} />
              <Stat label={t('Score')} value={d.score} />
            </Row>
            <Stat label={t('High risk')} value={d.high} tone={d.high ? 'danger' : 'muted'} />
          </>
        )
      }}
    </Loaded>
  )
}

function Memo({ memo }: Ctx) {
  const t = useT()
  return <p className="line-clamp-2 text-[13px] wrap-anywhere whitespace-pre-line text-muted">{memo.trim() || t('Empty: click to write a note.')}</p>
}

function Monitor({ server }: Ctx) {
  const t = useT()
  const rt = useRealtime()
  const m = rt.latest ?? (rt.online === false ? undefined : server.metrics)
  const tone = (v: number): Tone => (v >= 90 ? 'danger' : v >= 70 ? 'warn' : 'ok')
  if (!m) return <span className="text-[13px] text-subtle">{t('Agent offline')}</span>
  const mem = pct(m.mem_used, m.mem_total)
  return (
    <>
      <Stat label="CPU" value={fmtPct(m.cpu)} tone={tone(m.cpu)} />
      <Stat label={t('Memory')} value={fmtPct(mem)} tone={tone(mem)} />
    </>
  )
}

function Waf() {
  const t = useT()
  const res = useApi<{ requests: number; blocked: number }>('/waf/stats?hours=24')
  useLive(res.reload, { every: 60_000 })
  return (
    <Loaded res={res}>
      {(d) => (
        <>
          <Stat label={t('Blocked')} value={d.blocked.toLocaleString()} tone={d.blocked ? 'warn' : 'ok'} />
          <Stat label={t('Requests')} value={d.requests.toLocaleString()} />
        </>
      )}
    </Loaded>
  )
}

const SSH_ROWS = 300

function Ssh() {
  const t = useT()
  const [since] = useState(() => Math.floor(Date.now() / 1000) - 86400)
  const res = useApi<{ entries: { result?: string }[] | null }>(`/logs/ssh?since=${since}&limit=${SSH_ROWS}`)
  useLive(res.reload, { every: 2 * 60_000 })
  return (
    <Loaded res={res}>
      {(d) => {
        const rows = d.entries ?? []
        const failed = rows.filter((e) => e.result === 'failed').length
        const more = rows.length >= SSH_ROWS ? '+' : ''
        return (
          <>
            <Stat label={t('Failed')} value={failed + more} tone={failed ? 'danger' : 'ok'} />
            <Stat label={t('Successful')} value={rows.length - failed + more} />
          </>
        )
      }}
    </Loaded>
  )
}

function Ssl({ sites }: Ctx) {
  const t = useT()
  const now = Date.now() / 1000
  const certs = (sites ?? []).filter((s) => s.ssl)
  const expired = certs.filter((s) => s.ssl_expires_at && s.ssl_expires_at < now).length
  const soon = certs.filter((s) => s.ssl_expires_at && s.ssl_expires_at >= now && s.ssl_expires_at - now < 14 * 86400).length
  return (
    <>
      <Row>
        <Stat label={t('Expiring soon')} value={soon} tone={soon ? 'warn' : 'ok'} />
        <Stat label={t('Expired')} value={expired} tone={expired ? 'danger' : 'muted'} />
      </Row>
      <Stat label={t('All')} value={certs.length} />
    </>
  )
}

function Alerts() {
  const t = useT()
  const res = useApi<{ items: PanelAlert[]; total: number }>('/alerts?status=firing')
  useLive(res.reload, { on: (e) => e.type === 'alert', every: 60_000 })
  return (
    <Loaded res={res}>
      {(d) => (
        <>
          <Stat label={t('Open problems')} value={d.total} tone={d.total ? 'danger' : 'ok'} />
          <span className="line-clamp-1 text-[13px] text-muted">{d.items[0] ? `${d.items[0].title} · ${ago(d.items[0].created_at)}` : t('All clear')}</span>
        </>
      )}
    </Loaded>
  )
}

function Uptime() {
  const t = useT()
  const res = useApi<UptimeCheck[]>('/uptime')
  useLive(res.reload, { on: (e) => e.type === 'uptime', every: 60_000, minGap: 5000 })
  return (
    <Loaded res={res}>
      {(d) => {
        const on = d.filter((c) => c.enabled)
        const down = on.filter((c) => c.up === false).length
        return (
          <>
            <Row>
              <Stat label={t('Up')} value={on.filter((c) => c.up).length} tone="ok" />
              <Stat label={t('Down')} value={down} tone={down ? 'danger' : 'muted'} />
            </Row>
            <Stat label={t('All')} value={d.length} />
          </>
        )
      }}
    </Loaded>
  )
}

function Processes() {
  const t = useT()
  const res = useApi<{ processes: ProcInfo[]; total: number }>('/system/processes?sort=cpu')
  useLive(res.reload, { every: 30_000 })
  return (
    <Loaded res={res}>
      {(d) => (
        <>
          <Stat label={t('All')} value={d.total} tone="ok" />
          {d.processes[0] && (
            <span className="line-clamp-1 text-[13px] text-muted">
              {d.processes[0].name} · {d.processes[0].cpu.toFixed(1)}% CPU
            </span>
          )}
        </>
      )}
    </Loaded>
  )
}

function Crons() {
  const t = useT()
  const res = useApi<Cron[]>('/crons')
  useLive(res.reload, { every: 60_000, on: jobDone('cron.') })
  return (
    <Loaded res={res}>
      {(d) => (
        <>
          <Stat label={t('On')} value={d.filter((c) => c.enabled).length} tone="ok" />
          <Stat label={t('All')} value={d.length} />
        </>
      )}
    </Loaded>
  )
}

function Services({ server }: Ctx) {
  const t = useT()
  const all = server.apps.filter((a) => a.status)
  const running = all.filter((a) => a.status === 'active').length
  return (
    <>
      <Row>
        <Stat label={t('Running')} value={running} tone="ok" />
        <Stat label={t('Stopped')} value={all.length - running} tone={all.some((a) => a.status === 'failed') ? 'danger' : 'muted'} />
      </Row>
      <Stat label={t('Installed')} value={server.apps.length} />
    </>
  )
}

const bodies: Record<string, (c: Ctx) => ReactNode> = {
  sites: Sites, ftp: Ftp, databases: Databases, security: Security, memo: Memo, monitor: Monitor, waf: Waf, ssh: Ssh,
  ssl: Ssl, alerts: Alerts, uptime: Uptime, processes: Processes, cron: Crons, services: Services,
}

/* ---------- The overview ---------- */

/** Up to six modules the user picks and orders; every one opens its page. */
export function Overview({ server, sites }: { server: Server; sites: Site[] | null }) {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const saved = useApi<{ modules: string[] | null; memo: string }>('/dashboard')
  const [picking, setPicking] = useState(false)
  const [writing, setWriting] = useState(false)
  const allowed = (id: string) => {
    const m = byId.get(id)
    return !!m && (!m.perm || can(m.perm))
  }
  const shown = (saved.data?.modules ?? defaults).filter(allowed)
  const memo = saved.data?.memo ?? ''

  const save = async (next: string[]) => {
    const before = saved.data
    saved.setData((d) => ({ memo: d?.memo ?? '', modules: next }))
    try {
      await api.put('/dashboard/modules', { modules: next })
    } catch (e) {
      saved.setData(before)
      toast('danger', errorMessage(e))
    }
  }

  // While dragging, cards only change their CSS order: moving their elements would end a touch drag.
  const [drag, setDrag] = useState<{ id: string; order: string[] } | null>(null)
  const dragRef = useRef(drag)
  dragRef.current = drag
  const saveRef = useRef(save)
  saveRef.current = save
  const dragging = drag?.id
  useEffect(() => {
    if (!dragging) return
    const move = (e: PointerEvent) => {
      const over = document.elementFromPoint(e.clientX, e.clientY)?.closest<HTMLElement>('[data-module]')?.dataset.module
      const d = dragRef.current
      if (d && over && over !== d.id) setDrag({ ...d, order: moveItem(d.order, d.order.indexOf(d.id), d.order.indexOf(over)) })
    }
    const stop = (keep: boolean) => () => {
      const d = dragRef.current
      setDrag(null)
      if (keep && d) void saveRef.current(d.order)
    }
    const up = stop(true)
    const cancel = stop(false)
    const key = (e: KeyboardEvent) => e.key === 'Escape' && cancel()
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
    window.addEventListener('pointercancel', cancel)
    window.addEventListener('keydown', key)
    return () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      window.removeEventListener('pointercancel', cancel)
      window.removeEventListener('keydown', key)
    }
  }, [dragging])

  const openMemo = useCallback(() => setWriting(true), [])
  if (saved.loading && !saved.data) return <Card className="mb-6 h-40 animate-pulse">{null}</Card>
  const order = drag?.order ?? shown
  return (
    <Card className="mb-6">
      <CardHeader
        title={t('Overview')}
        actions={
          <IconButton label={t('Customize overview')} onClick={() => setPicking(true)}>
            <Settings2 className="size-4" />
          </IconButton>
        }
      />
      {shown.length === 0 ? (
        <p className="px-5 py-8 text-center text-[13px] text-muted">{t('No modules chosen.')}</p>
      ) : (
        <ul className="grid grid-cols-1 gap-2 p-3 sm:grid-cols-2 lg:grid-cols-3 2xl:grid-cols-6">
          {shown.map((id, i) => {
            const m = byId.get(id)!
            const Body = bodies[id]
            const Icon = m.icon
            const cover = 'after:absolute after:inset-0 after:rounded-lg focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-primary'
            return (
              <li
                key={id}
                data-module={id}
                style={{ order: order.indexOf(id) }}
                className={cx('group relative rounded-lg border border-transparent p-3 transition-colors hover:border-border hover:bg-surface-2/60', dragging === id && 'border-primary! bg-surface-2 opacity-70')}
              >
                <div className="mb-2 flex items-center gap-2">
                  <Icon className="size-4 shrink-0 text-primary-text" aria-hidden />
                  <h3 className="min-w-0 flex-1 text-sm font-medium">
                    {m.to ? (
                      <Link to={m.to} className={cover} draggable={false}>
                        {t(m.label)}
                      </Link>
                    ) : (
                      <button type="button" className={cover} onClick={openMemo}>
                        {t(m.label)}
                      </button>
                    )}
                  </h3>
                  <button
                    type="button"
                    aria-label={t('Move {name} (drag, or use the arrow keys)', { name: t(m.label) })}
                    className="relative z-10 -mr-1 cursor-grab touch-none rounded p-1 text-subtle opacity-60 transition-opacity group-hover:opacity-100 hover:text-fg focus-visible:opacity-100"
                    onPointerDown={(e) => {
                      if (e.button !== 0) return
                      e.currentTarget.releasePointerCapture(e.pointerId) // touch captures by itself
                      setDrag({ id, order: shown })
                    }}
                    onKeyDown={(e) => {
                      const by = e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : 0
                      if (!by) return
                      e.preventDefault()
                      const next = moveItem(shown, i, i + by)
                      if (next !== shown) void save(next)
                    }}
                  >
                    <GripVertical className="size-4" aria-hidden />
                  </button>
                </div>
                <div className="flex flex-col gap-1">
                  <Body server={server} sites={sites} memo={memo} />
                </div>
              </li>
            )
          })}
        </ul>
      )}
      {picking && <Picker chosen={shown} options={modules.filter((m) => allowed(m.id))} save={save} onClose={() => setPicking(false)} />}
      {writing && (
        <MemoEditor
          memo={memo}
          onClose={() => setWriting(false)}
          onSaved={(text) => {
            saved.setData((d) => ({ modules: d?.modules ?? null, memo: text }))
            setWriting(false)
          }}
        />
      )}
    </Card>
  )
}

function Picker({ chosen, options, save, onClose }: { chosen: string[]; options: Module[]; save: (next: string[]) => Promise<void>; onClose: () => void }) {
  const t = useT()
  const full = chosen.length >= MAX
  return (
    <Modal open onClose={onClose} title={t('Customize overview')} size="lg">
      <Alert tone="info">{t('Choose up to {max} modules. {n} chosen.', { max: MAX, n: chosen.length })}</Alert>
      <ul className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
        {options.map((m) => {
          const on = chosen.includes(m.id)
          const Icon = m.icon
          return (
            <li key={m.id} className="flex items-start gap-3 rounded-lg border border-border p-3">
              <Icon className="mt-0.5 size-4 shrink-0 text-primary-text" aria-hidden />
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium">{t(m.label)}</div>
                <div className="text-xs text-muted">{t(m.hint)}</div>
                {m.to && (
                  <Link to={m.to} className="mt-1 inline-block text-xs font-medium text-primary-text hover:underline">
                    {t('Open')}
                  </Link>
                )}
              </div>
              <Switch label={t('Show {name}', { name: t(m.label) })} checked={on} disabled={!on && full} onChange={(v) => void save(v ? [...chosen, m.id] : chosen.filter((x) => x !== m.id))} />
            </li>
          )
        })}
      </ul>
    </Modal>
  )
}

function MemoEditor({ memo, onClose, onSaved }: { memo: string; onClose: () => void; onSaved: (text: string) => void }) {
  const t = useT()
  const toast = useToast()
  const [text, setText] = useState(memo)
  const [busy, setBusy] = useState(false)
  const save = async () => {
    setBusy(true)
    try {
      await api.put('/dashboard/memo', { memo: text })
      onSaved(text)
    } catch (e) {
      toast('danger', errorMessage(e))
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Memo')}
      description={t('Only you can see this. Do not store passwords here.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={text === memo} onClick={save}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <Textarea aria-label={t('Memo')} rows={10} maxLength={MEMO_MAX} value={text} onChange={(e) => setText(e.target.value)} />
    </Modal>
  )
}
