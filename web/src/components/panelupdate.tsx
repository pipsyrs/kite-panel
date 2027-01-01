import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { ArrowUpCircle, CheckCircle2, Circle, Download, Info, Loader2, RefreshCw, RotateCcw, XCircle, ArrowRight } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { realtime, useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { duration } from '../lib/format'
import { Alert, Button, ConfirmModal, CopyField, Modal, ProgressBar, cx, useToast, Badge } from './ui'
import { useT, tt } from '../lib/i18n'

// One shared update check for the top-bar button and the banner. The panel caches it and
// pushes "update.available" as soon as a release appears, so nothing is kept in the browser.
let updateState: UpdateInfo | null = null
const updateSubs = new Set<() => void>()

function setUpdate(u: UpdateInfo) {
  updateState = u
  updateSubs.forEach((f) => f())
}

function useUpdateCheck() {
  return useSyncExternalStore(
    (cb) => {
      updateSubs.add(cb)
      return () => updateSubs.delete(cb)
    },
    () => updateState,
  )
}

async function fetchUpdate(force = false): Promise<UpdateInfo> {
  const r = await api.get<UpdateInfo>(force ? '/system/update?force=1' : '/system/update')
  setUpdate(r)
  return r
}

/** Loads the update state once and follows the panel's update announcements. */
function useUpdateFeed(allowed: boolean) {
  const check = useUpdateCheck()
  useEffect(() => {
    if (allowed && !updateState) fetchUpdate().catch(() => {})
  }, [allowed])
  useRealtimeEvent(
    useCallback((e: RtEvent) => {
      if (e.type === 'update.available') setUpdate(e.data as UpdateInfo)
    }, []),
  )
  return check
}

/** Version button in the top bar: checks for panel updates in the background and opens the update dialog. */
export function UpdateMenu() {
  const t = useT()
  const { can } = useAuth()
  const allowed = can('panel.update')
  const check = useUpdateFeed(allowed)
  const [open, setOpen] = useState(false)
  if (!allowed) return null
  const available = !!check?.available
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className={cx(
          'inline-flex h-8 items-center gap-1.5 rounded-lg border px-2 text-xs font-medium transition-colors sm:px-2.5',
          available ? 'border-primary bg-primary-soft text-primary-text hover:bg-primary-soft-2' : 'border-border text-muted hover:bg-surface-2 hover:text-fg',
        )}
        aria-label={available ? t('Update available: {version}', { version: check?.release?.version }) : t('Panel version and updates')}
      >
        {available ? <ArrowUpCircle className="size-4 sm:size-3.5" aria-hidden /> : <Info className="size-4 sm:hidden" aria-hidden />}
        <span className="hidden whitespace-nowrap sm:inline">{available ? t('Update {version}', { version: check?.release?.version }) : check?.current ? `v${check.current.replace(/^v/, '')}` : t('Updates')}</span>
      </button>
      <Modal open={open} onClose={() => setOpen(false)} title={t('KitePanel updates')} description={t('Signed releases from GitHub. The panel restarts for a few seconds; websites keep running.')}>
        <UpdatesPanel check={check} />
      </Modal>
    </>
  )
}

interface UpdateInfo {
  current: string
  available: boolean
  signed?: boolean
  error?: string
  release?: { version: string; notes: string; url: string; published_at: string }
}

interface Release {
  version: string
  date: string
  sections: { title: string; items: string[] }[]
}

/** Renders **bold** and `code` from changelog lines as React nodes (no HTML injection). */
function Inline({ text }: { text: string }) {
  return (
    <>
      {text.split(/(\*\*[^*]+\*\*|`[^`]+`)/g).map((part, i) =>
        part.startsWith('**') ? (
          <strong key={i} className="font-semibold text-fg">
            {part.slice(2, -2)}
          </strong>
        ) : part.startsWith('`') ? (
          <code key={i} className="rounded bg-surface-2 px-1 font-mono text-[12px]">
            {part.slice(1, -1)}
          </code>
        ) : (
          part
        ),
      )}
    </>
  )
}

const sectionTone: Record<string, string> = { Added: 'text-ok-text', Changed: 'text-primary-text', Fixed: 'text-warn-text', Security: 'text-danger-text', Removed: 'text-danger-text', Deprecated: 'text-warn-text' }

function WhatsNew() {
  const t = useT()
  const res = useApi<{ current: string; releases: Release[] }>('/changelog')
  const [all, setAll] = useState(false)
  const list = res.data?.releases ?? []
  if (!list.length) return null
  return (
    <section aria-labelledby="whats-new">
      <h3 id="whats-new" className="mb-2 text-sm font-semibold">
        {t('What’s new')}
      </h3>
      <ul className="divide-y divide-border rounded-xl border border-border">
        {(all ? list : list.slice(0, 1)).map((r) => (
          <li key={r.version} className="px-4 py-3">
            <div className="mb-2 flex items-center gap-2">
              <span className="font-semibold tabular-nums">v{r.version}</span>
              {r.version === res.data?.current && <Badge tone="primary">{t('Installed')}</Badge>}
              {r.date && <span className="ml-auto text-xs text-subtle">{r.date}</span>}
            </div>
            <NoteList sections={r.sections} />
          </li>
        ))}
      </ul>
      {list.length > 1 && (
        <Button size="sm" variant="ghost" className="mt-2" onClick={() => setAll((a) => !a)}>
          {all ? t('Show less') : t('Show earlier versions ({v0})', { v0: list.length - 1 })}
        </Button>
      )}
    </section>
  )
}

const major = (v: string) => Number(v.replace(/^v/, '').split('.')[0])

/** Compares "1.2.3" style versions; a "-suffix" sorts before the release (like the server). */
export function compareVersions(a: string, b: string) {
  const [an, ap = ''] = a.replace(/^v/, '').split('-')
  const [bn, bp = ''] = b.replace(/^v/, '').split('-')
  const x = an.split('.').map(Number)
  const y = bn.split('.').map(Number)
  for (let i = 0; i < 3; i++) if ((x[i] || 0) !== (y[i] || 0)) return (x[i] || 0) > (y[i] || 0) ? 1 : -1
  if (ap === bp) return 0
  return ap === '' ? 1 : bp === '' ? -1 : ap > bp ? 1 : -1
}

interface SystemInfo {
  version: string
  uptime: number
  signed_updates: boolean
  update_repo: string
  go: string
  arch: string
  agent_version: string
  agent_self_update: string
}

/** Shows the agent version and brings an older agent up to the panel's version. */
function AgentStatus({ info, reload }: { info: SystemInfo; reload: () => void }) {
  const t = useT()
  const toast = useToast()
  const [busy, setBusy] = useState(false)
  const panel = info.version.replace(/-dev$/, '')
  if (!info.agent_version) return <Alert tone="warn">{t('The server agent is offline.')}</Alert>
  if (compareVersions(info.agent_version, panel) >= 0) return null
  if (compareVersions(info.agent_version, info.agent_self_update) < 0) {
    const base = `https://github.com/${info.update_repo}/releases/download/v${panel}/kitepanel_linux_${info.arch}.tar.gz`
    const cmd = [
      `cd /tmp && curl -fsSLO ${base} \\`,
      `  && curl -fsSL ${base}.sha256 | sed 's/$/  kitepanel_linux_${info.arch}.tar.gz/' | sha256sum -c - \\`,
      `  && tar -xzf kitepanel_linux_${info.arch}.tar.gz kite-agent-linux-${info.arch} \\`,
      `  && sudo install -o root -g root -m 0755 kite-agent-linux-${info.arch} /opt/kitepanel/bin/kite-agent \\`,
      `  && sudo systemctl restart kite-agent`,
    ].join('\n')
    return (
      <Alert tone="warn">
        <div className="space-y-2">
          <p>{t('The server agent ({agent}) is too old to update itself. Run this once on the server; later updates happen from the panel.', { agent: info.agent_version })}</p>
          <CopyField value={cmd} multiline />
        </div>
      </Alert>
    )
  }
  return (
    <Alert tone="info">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span>{t('The server agent runs {agent}, the panel {panel}.', { agent: info.agent_version, panel })}</span>
        <Button
          size="sm"
          loading={busy}
          disabled={!info.signed_updates}
          onClick={async () => {
            setBusy(true)
            try {
              await api.post('/system/agent-update')
              toast('ok', t('Server agent updated to {version}', { version: panel }))
              reload()
            } catch (e) {
              toast('danger', errorMessage(e))
            } finally {
              setBusy(false)
            }
          }}
        >
          {t('Update agent')}
        </Button>
      </div>
    </Alert>
  )
}

/** Polls the panel until it answers again after a restart, then reloads the page (or calls onBack). */
function waitForPanel(onStart?: () => void, onGiveUp?: () => void, onBack: () => void = () => location.reload()) {
  onStart?.()
  const started = Date.now()
  const poll = async () => {
    try {
      await api.get('/health')
      onBack()
    } catch {
      if (Date.now() - started < 90_000) setTimeout(poll, 2000)
      else onGiveUp?.()
    }
  }
  setTimeout(poll, 3000)
}

/** From the installed version to the new one. */
function VersionJump({ from, to }: { from: string; to: string }) {
  const t = useT()
  const v = (s: string) => `v${s.replace(/^v/, '')}`
  return (
    <div className="flex items-center justify-center gap-5 rounded-xl bg-surface-2 px-4 py-3">
      <div className="text-center">
        <div className="text-xs text-muted">{t('Installed')}</div>
        <div className="font-semibold tabular-nums">{v(from)}</div>
      </div>
      <ArrowRight className="size-4 shrink-0 text-subtle" aria-hidden />
      <div className="text-center">
        <div className="text-xs text-muted">{t('New')}</div>
        <div className="font-semibold text-primary-text tabular-nums">{v(to)}</div>
      </div>
    </div>
  )
}

/** Asks before an update: both versions and what changes. */
function UpdateDialog({ check, title, description, cancel, onCancel, onUpdate }: { check: UpdateInfo; title: string; description: string; cancel: string; onCancel: () => void; onUpdate: () => void }) {
  const t = useT()
  const rel = check.release
  if (!rel) return null
  const sections = parseNotes(rel.notes ?? '')
  return (
    <Modal
      open
      size="lg"
      onClose={onCancel}
      title={title}
      description={description}
      footer={
        <>
          <Button variant="secondary" onClick={onCancel}>
            {cancel}
          </Button>
          <Button icon={<Download className="size-4" />} disabled={!check.signed} onClick={onUpdate}>
            {t('Update & restart')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <VersionJump from={check.current} to={rel.version} />
        {major(rel.version) > major(check.current) && <Alert tone="warn">{t('Major update: read the release notes first; it may need manual steps.')}</Alert>}
        {sections.length ? <NoteList sections={sections} /> : <p className="text-[13px] text-muted">{t('This release has no notes.')}</p>}
        {rel.url && (
          <a href={rel.url} target="_blank" rel="noopener noreferrer" className="inline-block text-[13px] text-primary-text underline">
            {t('Release notes on GitHub')}
          </a>
        )}
      </div>
    </Modal>
  )
}

// Update stages in order, with their share of the progress bar (download moves with its %).
const STEPS = [
  { key: 'check', label: 'Check the release', weight: 5 },
  { key: 'agent', label: 'Update the server agent', weight: 25 },
  { key: 'download', label: 'Download and verify', weight: 40 },
  { key: 'install', label: 'Install', weight: 5 },
  { key: 'restart', label: 'Restart the panel', weight: 25 },
] as const
type StepKey = (typeof STEPS)[number]['key'] | 'done'
const RELOAD_SECONDS = 3

function progressOf(step: StepKey, pct: number) {
  if (step === 'done') return 100
  let sum = 0
  for (const s of STEPS) {
    if (s.key === step) return sum + (s.key === 'download' ? (s.weight * pct) / 100 : s.weight / 3)
    sum += s.weight
  }
  return sum
}

/** Runs the update and can start it again after it failed. */
function UpdateRunner({ onClose }: { onClose: () => void }) {
  const [attempt, setAttempt] = useState(0)
  return <UpdateProgress key={attempt} onClose={onClose} onRetry={() => setAttempt((n) => n + 1)} />
}

/** The stages of the update with a progress bar. When the restarted panel answers, the page reloads by itself. */
function UpdateProgress({ onClose, onRetry }: { onClose: () => void; onRetry: () => void }) {
  const t = useT()
  const [state, setState] = useState<'running' | 'restarting' | 'done' | 'failed'>('running')
  const [step, setStep] = useState<{ key: StepKey; pct: number }>({ key: 'check', pct: 0 })
  const [error, setError] = useState('')
  const [agentManual, setAgentManual] = useState(false)
  const [countdown, setCountdown] = useState(RELOAD_SECONDS)
  const started = useRef(false)

  useRealtimeEvent(
    useCallback((e: RtEvent) => {
      const d = (e.data ?? {}) as { step?: StepKey; pct?: number }
      if (e.type === 'update.step' && d.step) setStep({ key: d.step, pct: d.pct ?? 0 })
    }, []),
  )

  // This dialog already tells that the panel restarts.
  useEffect(() => {
    realtime.setQuiet(state !== 'failed')
    return () => realtime.setQuiet(false)
  }, [state])

  useEffect(() => {
    if (started.current) return
    started.current = true
    const fail = (msg: string) => {
      setError(msg)
      setState('failed')
    }
    api
      .post<{ agent_manual?: boolean }>('/system/update')
      .then((r) => {
        setAgentManual(!!r.agent_manual)
        setState('restarting')
        setStep({ key: 'restart', pct: 0 })
        waitForPanel(
          undefined,
          () => fail(t('The panel did not answer within 90 seconds. Check the server with: systemctl status kitepanel')),
          () => {
            setStep({ key: 'done', pct: 100 })
            setState('done')
          },
        )
      })
      .catch((e) => fail(t(errorMessage(e))))
  }, [t])

  // Done: reload by itself after a short countdown, unless there is something left to read.
  useEffect(() => {
    if (state !== 'done' || agentManual) return
    if (countdown <= 0) {
      location.reload()
      return
    }
    const id = setTimeout(() => setCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [state, countdown, agentManual])

  const done = state === 'done'
  const failed = state === 'failed'
  const installed = step.key === 'restart' // what fails now fails after the new version is in place
  const current = STEPS.findIndex((s) => s.key === step.key)
  const value = progressOf(step.key, step.pct)
  return (
    <Modal
      open
      keyboard={failed || done}
      onClose={failed ? onClose : done ? () => location.reload() : undefined}
      title={failed ? t('Update failed') : done ? t('KitePanel was updated') : state === 'restarting' ? t('Restarting KitePanel…') : t('Updating KitePanel…')}
      description={failed ? (installed ? t('The new version is installed, but the panel does not answer yet.') : t('The current version was kept.')) : done ? (agentManual ? undefined : t('Reloading the page in {n} s…', { n: Math.max(countdown, 0) })) : t('Keep this window open until the update finishes.')}
      footer={
        failed ? (
          <>
            <Button variant="secondary" onClick={onClose}>
              {t('Close')}
            </Button>
            {!installed && (
              <Button icon={<RefreshCw className="size-4" />} onClick={onRetry}>
                {t('Try again')}
              </Button>
            )}
          </>
        ) : (
          done && (
            <Button icon={<RefreshCw className="size-4" />} onClick={() => location.reload()}>
              {t('Reload now')}
            </Button>
          )
        )
      }
    >
      <div className="space-y-5">
        <div className="flex items-center gap-3">
          <div className="flex-1">
            <ProgressBar value={value} label={t('Update progress')} tone={failed ? 'danger' : done ? 'ok' : 'primary'} />
          </div>
          <span className="w-10 text-right text-sm font-medium tabular-nums">{Math.round(value)}%</span>
        </div>
        <ol className="space-y-3 text-sm">
          {STEPS.map((s, i) => {
            const isDone = done || i < current
            const isNow = !done && i === current
            return (
              <li key={s.key} aria-current={isNow ? 'step' : undefined} className={cx('flex items-center gap-3', isNow ? (failed ? 'font-medium text-danger-text' : 'font-medium') : !isDone && 'text-subtle')}>
                {isDone ? (
                  <CheckCircle2 className="size-5 shrink-0 text-ok-text" aria-hidden />
                ) : isNow && failed ? (
                  <XCircle className="size-5 shrink-0" aria-hidden />
                ) : isNow ? (
                  <Loader2 className="size-5 shrink-0 animate-spin text-primary" aria-hidden />
                ) : (
                  <Circle className="size-5 shrink-0" aria-hidden />
                )}
                <span className="flex-1">{t(s.label)}</span>
                {isNow && s.key === 'download' && !failed && <span className="font-normal text-muted tabular-nums">{step.pct}%</span>}
              </li>
            )
          })}
        </ol>
        {failed && (
          <Alert>
            <span className="wrap-anywhere">{error}</span>
          </Alert>
        )}
        {agentManual && <Alert tone="warn">{t('The server agent could not update itself. Open the version button in the top bar to see how to update it.')}</Alert>}
      </div>
    </Modal>
  )
}

function UpdatesPanel({ check }: { check: UpdateInfo | null }) {
  const t = useT()
  const toast = useToast()
  const info = useApi<SystemInfo>('/system/info')
  const [checking, setChecking] = useState(false)
  const [confirm, setConfirm] = useState<'rollback' | null>(null)

  const runCheck = async () => {
    setChecking(true)
    try {
      await fetchUpdate(true)
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setChecking(false)
    }
  }

  const [step, setStep] = useState<'notes' | 'running' | null>(null)
  const latest = check && !check.error && !check.available
  const facts: [string, string][] = info.data
    ? [
        [t('Server agent'), info.data.agent_version || t('Offline')],
        [t('Platform'), `${info.data.go} · ${info.data.arch}`],
        [t('Running for'), duration(info.data.uptime)],
        [t('Source'), `github.com/${info.data.update_repo}`],
      ]
    : []

  return (
    <div className="space-y-5">
      <div className="rounded-xl border border-border">
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div>
            <div className="text-[13px] text-muted">{t('Installed version')}</div>
            <div className="mt-0.5 flex items-center gap-2">
              <span className="text-xl font-semibold tabular-nums">{info.data ? `v${info.data.version.replace(/^v/, '')}` : '…'}</span>
              {latest && <Badge tone="ok">{t('Up to date')}</Badge>}
            </div>
          </div>
          <Button variant="secondary" loading={checking} icon={<RefreshCw className="size-4" />} onClick={runCheck}>
            {t('Check for updates')}
          </Button>
        </div>
        <dl className="grid grid-cols-1 gap-x-6 gap-y-2 border-t border-border px-4 py-3 text-[13px] sm:grid-cols-2">
          {facts.map(([k, v]) => (
            <div key={k} className="flex min-w-0 justify-between gap-3">
              <dt className="shrink-0 text-muted">{k}</dt>
              <dd className="truncate" title={v}>{v}</dd>
            </div>
          ))}
        </dl>
      </div>
      {check?.available && check.release && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-primary-soft px-4 py-3">
          <div className="flex items-center gap-2.5 font-medium text-primary-text">
            <ArrowUpCircle className="size-5 shrink-0" aria-hidden />
            {t('Version {version} is available', { version: check.release.version })}
          </div>
          <Button icon={<Download className="size-4" />} disabled={!check.signed} onClick={() => setStep('notes')}>
            {t('View and update')}
          </Button>
        </div>
      )}
      {info.data && <AgentStatus info={info.data} reload={info.reload} />}
      {info.data && !info.data.signed_updates && <Alert tone="warn">{t('This is an unsigned development build, so self-update is disabled. Official release builds verify every update with an ed25519 signature.')}</Alert>}
      {check?.error && <Alert tone="warn">{check.error}</Alert>}
      <WhatsNew />
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
        <p className="text-[13px] text-muted">{t('Problems after an update? Go back to the version before it.')}</p>
        <Button size="sm" variant="secondary" icon={<RotateCcw className="size-4" />} onClick={() => setConfirm('rollback')}>
          {t('Roll back')}
        </Button>
      </div>
      {step === 'notes' && check?.release && (
        <UpdateDialog
          check={check}
          title={t('Update KitePanel to {version}?', { version: check.release.version })}
          description={t('The server agent is updated first, then the panel restarts for a few seconds. Websites keep running.')}
          cancel={t('Cancel')}
          onCancel={() => setStep(null)}
          onUpdate={() => setStep('running')}
        />
      )}
      {step === 'running' && <UpdateRunner onClose={() => setStep(null)} />}
      <ConfirmModal
        open={!!confirm}
        title={t('Roll back to the previous version?')}
        confirmLabel={t('Roll back & restart')}
        message={t('The panel restarts for a few seconds. Agents reconnect automatically and running servers are not affected.')}
        onClose={() => setConfirm(null)}
        onConfirm={async () => {
          try {
            await api.post('/system/rollback')
            waitForPanel(() => toast('info', t('Panel is restarting…')))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
    </div>
  )
}


type NoteSection = { title: string; items: string[] }

/** Reads release notes in changelog form ("### Fixed" headings with "- item" lines). */
export function parseNotes(md: string): NoteSection[] {
  const out: NoteSection[] = []
  for (const raw of md.split('\n')) {
    const line = raw.trim()
    if (line.startsWith('### ')) out.push({ title: line.slice(4).trim(), items: [] })
    else if (line.startsWith('- ')) {
      if (!out.length) out.push({ title: '', items: [] })
      out[out.length - 1].items.push(line.slice(2))
    }
  }
  return out.filter((s) => s.items.length)
}

function NoteList({ sections }: { sections: NoteSection[] }) {
  return (
    <div className="space-y-3">
      {sections.map((sec) => (
        <div key={sec.title}>
          {sec.title && <div className={cx('text-[11px] font-semibold tracking-wide uppercase', sectionTone[sec.title] ?? 'text-muted')}>{tt(sec.title)}</div>}
          <ul className="mt-1 list-disc space-y-1 pl-5 text-[13px] text-muted">
            {sec.items.map((it, i) => (
              <li key={i}>
                <Inline text={it} />
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  )
}

const SHOWN_KEY = 'kp-update-shown' // when the "update available" dialog last opened (ms) and for which version
const DAY = 24 * 3600 * 1000
const SEEN_KEY = 'kp-version-seen'

/**
 * Dialogs: a new release with its changes, at once and then once a day until the panel is updated,
 * and what changed, once after an update.
 */
export function UpdateBanner() {
  const t = useT()
  const { can } = useAuth()
  const allowed = can('panel.update')
  const check = useUpdateFeed(allowed)
  const changelog = useApi<{ current: string; releases: Release[] }>(allowed ? '/changelog' : null)
  const [open, setOpen] = useState(false)
  // Read once per page load: the version the dialog last showed, and when.
  const [shown] = useState(() => (localStorage.getItem(SHOWN_KEY) ?? '').split(' '))
  const [closed, setClosed] = useState('') // version closed on this page
  const [seen, setSeen] = useState(() => localStorage.getItem(SEEN_KEY))
  const current = changelog.data?.current
  const notes = changelog.data?.releases.find((r) => r.version === current)

  useEffect(() => {
    // First visit, or a release without notes: nothing to announce.
    if (current && (seen === null || (seen !== current && !notes))) {
      localStorage.setItem(SEEN_KEY, current)
      setSeen(current)
    }
  }, [current, seen, notes])

  const rel = allowed && check?.available ? check.release : undefined
  const version = rel?.version ?? ''
  const offer = !!version && closed !== version && (shown[1] !== version || Date.now() - Number(shown[0]) >= DAY)
  useEffect(() => {
    if (offer) localStorage.setItem(SHOWN_KEY, `${Date.now()} ${version}`)
  }, [offer, version])

  if (!allowed) return null

  if (rel && offer) {
    const later = () => setClosed(rel.version)
    if (open) return <UpdateRunner onClose={() => setOpen(false)} />
    return (
      <UpdateDialog
        check={check!}
        title={t('KitePanel {version} is available', { version: rel.version })}
        description={t('Here is what changes. Update now, or later from the version button in the top bar; this reminder comes back tomorrow.')}
        cancel={t('Later')}
        onCancel={later}
        onUpdate={() => setOpen(true)}
      />
    )
  }

  if (current && notes && seen && seen !== current) {
    const ok = () => {
      localStorage.setItem(SEEN_KEY, current)
      setSeen(current)
    }
    return (
      <Modal
        open
        size="lg"
        onClose={ok}
        title={t('KitePanel was updated to {version}', { version: current })}
        description={t('What’s new in this version.')}
        footer={<Button onClick={ok}>{t('Got it')}</Button>}
      >
        <NoteList sections={notes.sections} />
      </Modal>
    )
  }
  return null
}
