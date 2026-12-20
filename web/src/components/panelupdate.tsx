import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { ArrowUpCircle, CheckCircle2, Circle, Download, Info, ListChecks, Loader2, PartyPopper, RefreshCw, RotateCcw, XCircle } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { realtime, useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { duration } from '../lib/format'
import { Alert, Button, ConfirmModal, CopyField, Modal, ProgressBar, cx, useToast } from './ui'
import { useT } from '../lib/i18n'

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
        {available ? <ArrowUpCircle className="size-3.5" aria-hidden /> : <Info className="size-3.5 sm:hidden" aria-hidden />}
        {available && <span className="sm:hidden">{check?.release?.version}</span>}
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
  return (
    <section aria-labelledby="whats-new" className="border-t border-border pt-4">
      <h3 id="whats-new" className="mb-3 text-sm font-semibold">
        {t('What’s new')}
      </h3>
      <div className="space-y-5">
        {(all ? list : list.slice(0, 1)).map((r) => (
          <article key={r.version}>
            <div className="mb-2 flex items-baseline gap-2">
              <span className="font-semibold tabular-nums">v{r.version}</span>
              {r.date && <span className="text-xs text-subtle">{r.date}</span>}
              {r.version === res.data?.current && <span className="rounded bg-primary-soft px-1.5 text-[11px] text-primary-text">{t('Installed')}</span>}
            </div>
            {r.sections.map((sec) => (
              <div key={sec.title} className="mb-2">
                <div className={`text-xs font-semibold tracking-wide uppercase ${sectionTone[sec.title] ?? 'text-muted'}`}>{sec.title}</div>
                <ul className="mt-1 list-disc space-y-1 pl-5 text-[13px] text-muted">
                  {sec.items.map((it, i) => (
                    <li key={i}>
                      <Inline text={it} />
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </article>
        ))}
      </div>
      {list.length > 1 && (
        <button type="button" className="mt-2 text-[13px] text-primary-text hover:underline" onClick={() => setAll((a) => !a)}>
          {all ? t('Show less') : t('Show earlier versions ({v0})', { v0: list.length - 1 })}
        </button>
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

/** The changes in a release, from its notes (changelog form). */
function ReleaseNotes({ release }: { release: NonNullable<UpdateInfo['release']> }) {
  const t = useT()
  const sections = parseNotes(release.notes ?? '')
  return (
    <div className="mt-3 max-h-[50vh] overflow-y-auto rounded-lg border border-border bg-surface p-3">
      {sections.length ? <NoteList sections={sections} max={Infinity} /> : <p className="text-[13px] text-muted">{t('This release has no notes.')}</p>}
      {release.url && (
        <a href={release.url} target="_blank" rel="noopener noreferrer" className="mt-2 inline-block text-[13px] text-primary-text underline">
          {t('Release notes on GitHub')}
        </a>
      )}
    </div>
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

/**
 * Runs the update: a progress bar and the stages on top, every log line below like a
 * terminal. When the restarted panel answers, the page reloads by itself.
 */
function UpdateRunner({ onClose }: { onClose: () => void }) {
  const t = useT()
  const [lines, setLines] = useState<string[]>([])
  const [state, setState] = useState<'running' | 'restarting' | 'done' | 'failed'>('running')
  const [step, setStep] = useState<{ key: StepKey; pct: number }>({ key: 'check', pct: 0 })
  const [countdown, setCountdown] = useState(RELOAD_SECONDS)
  const agentJob = useRef<string | null>(null)
  const box = useRef<HTMLPreElement>(null)
  const started = useRef(false)
  const add = useCallback((l: string) => setLines((x) => [...x, l]), [])

  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        const d = (e.data ?? {}) as { line?: string; job_id?: string; id?: string; action?: string; step?: StepKey; pct?: number }
        if (e.type === 'update.log' && d.line) add('$ ' + d.line)
        else if (e.type === 'update.step' && d.step) setStep({ key: d.step, pct: d.pct ?? 0 })
        else if (e.type === 'job.created' && d.action === 'agent.update') agentJob.current = d.id ?? null
        else if (e.type === 'job.log' && d.line && d.job_id && d.job_id === agentJob.current) add('  ' + d.line)
      },
      [add],
    ),
  )

  // This dialog already tells that the panel restarts.
  useEffect(() => {
    realtime.setQuiet(state !== 'failed')
    return () => realtime.setQuiet(false)
  }, [state])

  useEffect(() => {
    if (started.current) return
    started.current = true
    api
      .post('/system/update')
      .then(() => {
        setState('restarting')
        setStep({ key: 'restart', pct: 0 })
        add('$ ' + t('Waiting for the panel to come back…'))
        waitForPanel(
          undefined,
          () => {
            setState('failed')
            add(t('The panel did not answer within 90 seconds. Check the server with: systemctl status kitepanel'))
          },
          async () => {
            const v = await api
              .get<SystemInfo>('/system/info')
              .then((i) => i.version)
              .catch(() => '')
            add('$ ' + (v ? t('KitePanel {version} is running. Done.', { version: v }) : t('The panel is back. Done.')))
            setStep({ key: 'done', pct: 100 })
            setState('done')
          },
        )
      })
      .catch((e) => {
        setState('failed')
        const msg = errorMessage(e)
        setLines((x) => (x.some((l) => l.includes(msg)) ? x : [...x, t('Error: {msg}', { msg })]))
      })
  }, [add, t])

  // Done: reload by itself after a short countdown.
  useEffect(() => {
    if (state !== 'done') return
    if (countdown <= 0) {
      location.reload()
      return
    }
    const id = setTimeout(() => setCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [state, countdown])

  useEffect(() => {
    box.current?.scrollTo(0, box.current.scrollHeight)
  }, [lines])

  const done = state === 'done'
  const failed = state === 'failed'
  const current = STEPS.findIndex((s) => s.key === step.key)
  const value = progressOf(step.key, step.pct)
  return (
    <Modal
      open
      size="lg"
      keyboard={failed || done}
      onClose={() => (done ? location.reload() : failed && onClose())}
      title={failed ? t('Update failed') : done ? t('KitePanel was updated') : state === 'restarting' ? t('Restarting KitePanel…') : t('Updating KitePanel…')}
      description={
        failed
          ? t('The current version was kept.')
          : done
            ? t('Reloading the page in {n} s…', { n: Math.max(countdown, 0) })
            : t('Keep this window open until the update finishes.')
      }
      footer={
        failed ? (
          <Button variant="secondary" onClick={onClose}>
            {t('Close')}
          </Button>
        ) : (
          done && (
            <Button icon={<RefreshCw className="size-4" />} onClick={() => location.reload()}>
              {t('Reload now')}
            </Button>
          )
        )
      }
    >
      <div className="mb-4">
        <div className="mb-1.5 flex items-baseline justify-between text-[13px]">
          <span className="font-medium">{failed ? t('Stopped') : done ? t('Done') : t(STEPS[Math.max(current, 0)].label)}</span>
          <span className="tabular-nums text-muted">{Math.round(value)}%</span>
        </div>
        <ProgressBar value={value} label={t('Update progress')} tone={failed ? 'danger' : done ? 'ok' : 'primary'} />
        <ol className="mt-3 grid grid-cols-1 gap-x-4 gap-y-1.5 text-[13px] sm:grid-flow-col sm:grid-rows-3">
          {STEPS.map((s, i) => {
            const isDone = done || i < current
            const isNow = !done && i === current
            return (
              <li key={s.key} className={cx('flex items-center gap-2', isDone ? 'text-fg' : isNow ? (failed ? 'text-danger-text' : 'font-medium text-fg') : 'text-subtle')}>
                {isDone ? (
                  <CheckCircle2 className="size-4 shrink-0 text-ok" aria-hidden />
                ) : isNow && failed ? (
                  <XCircle className="size-4 shrink-0" aria-hidden />
                ) : isNow ? (
                  <Loader2 className="size-4 shrink-0 animate-spin text-primary" aria-hidden />
                ) : (
                  <Circle className="size-4 shrink-0" aria-hidden />
                )}
                {t(s.label)}
                {isNow && s.key === 'download' && !failed && <span className="tabular-nums text-muted">{step.pct}%</span>}
              </li>
            )
          })}
        </ol>
      </div>
      <pre
        ref={box}
        role="log"
        aria-live="polite"
        className="h-[32vh] overflow-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap text-term-fg"
      >
        {lines.map((l, i) => (
          <div key={i} className={l.startsWith('Error') ? 'text-[#ff8a8a]' : l.startsWith('$') ? 'text-[#9fe3b4]' : undefined}>
            {l}
          </div>
        ))}
        {!failed && !done && <span className="animate-pulse">▍</span>}
      </pre>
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
  const [showNotes, setShowNotes] = useState(false)

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="text-[13px] text-muted">{t('Installed version')}</div>
          <div className="text-lg font-semibold tabular-nums">{info.data?.version ?? '…'}</div>
          {info.data && (
            <div className="text-xs text-subtle">
              {t('{go} · {arch} · up {duration} · source github.com/{update_repo}', { go: info.data.go, arch: info.data.arch, duration: duration(info.data.uptime), update_repo: info.data.update_repo })}
            </div>
          )}
          {info.data?.agent_version && <div className="text-xs text-subtle">{t('Server agent {version}', { version: info.data.agent_version })}</div>}
        </div>
        <div className="flex gap-2">
          <Button variant="secondary" icon={<RotateCcw className="size-4" />} onClick={() => setConfirm('rollback')}>
            {t('Roll back')}
          </Button>
          <Button variant="secondary" loading={checking} icon={<RefreshCw className="size-4" />} onClick={runCheck}>
            {t('Check for updates')}
          </Button>
        </div>
      </div>
      {info.data && <AgentStatus info={info.data} reload={info.reload} />}
      {info.data && !info.data.signed_updates && <Alert tone="warn">{t('This is an unsigned development build, so self-update is disabled. Official release builds verify every update with an ed25519 signature.')}</Alert>}
      {check?.error && <Alert tone="warn">{check.error}</Alert>}
      {check && !check.error && !check.available && <Alert tone="ok">{t('You are on the latest version.')}</Alert>}
      {check?.available && check.release && (
        <div className="rounded-lg border border-primary-soft-2 bg-primary-soft p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <div className="font-semibold">{t('Version {version} is available', { version: check.release.version })}</div>
              {major(check.release.version) > major(check.current) && (
                <div className="text-[13px] text-warn-text">{t('Major update: read the release notes first; it may need manual steps.')}</div>
              )}
            </div>
            <div className="flex flex-wrap gap-2">
              <Button variant="secondary" icon={<ListChecks className="size-4" />} onClick={() => setShowNotes((v) => !v)}>
                {showNotes ? t('Hide changes') : t('What’s changed')}
              </Button>
              <Button icon={<Download className="size-4" />} disabled={!check.signed} onClick={() => setStep('notes')}>
                {t('Update now')}
              </Button>
            </div>
          </div>
          {showNotes && <ReleaseNotes release={check.release} />}
        </div>
      )}
      <WhatsNew />
      {check?.release && (
        <Modal
          open={step === 'notes'}
          onClose={() => setStep(null)}
          size="lg"
          title={t('Update KitePanel to {version}?', { version: check.release.version })}
          description={t('Read what changes first. The server agent is updated first, then the panel restarts for a few seconds. Websites keep running.')}
          footer={
            <>
              <Button variant="secondary" onClick={() => setStep(null)}>
                {t('Cancel')}
              </Button>
              <Button icon={<Download className="size-4" />} onClick={() => setStep('running')}>
                {t('Update & restart')}
              </Button>
            </>
          }
        >
          <ReleaseNotes release={check.release} />
        </Modal>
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

function NoteList({ sections, max = 6 }: { sections: NoteSection[]; max?: number }) {
  let left = max
  return (
    <div className="mt-2 space-y-2">
      {sections.map((sec) => {
        if (left <= 0) return null
        const items = sec.items.slice(0, left)
        left -= items.length
        return (
          <div key={sec.title}>
            {sec.title && <div className={`text-[11px] font-semibold tracking-wide uppercase ${sectionTone[sec.title] ?? 'text-muted'}`}>{sec.title}</div>}
            <ul className="mt-0.5 list-disc space-y-0.5 pl-5 text-[13px] text-muted">
              {items.map((it, i) => (
                <li key={i}>
                  <Inline text={it} />
                </li>
              ))}
            </ul>
          </div>
        )
      })}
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

  useEffect(() => {
    if (current && seen === null) {
      localStorage.setItem(SEEN_KEY, current) // first visit: nothing to announce
      setSeen(current)
    }
  }, [current, seen])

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
      <Modal
        open
        size="lg"
        onClose={later}
        title={t('KitePanel {version} is available', { version: rel.version })}
        description={t('Here is what changes. Update now, or later from the version button in the top bar; this reminder comes back tomorrow.')}
        footer={
          <>
            <Button variant="secondary" onClick={later}>
              {t('Later')}
            </Button>
            <Button icon={<Download className="size-4" />} disabled={!check?.signed} onClick={() => setOpen(true)}>
              {t('Update & restart')}
            </Button>
          </>
        }
      >
        <div className="flex items-start gap-3">
          <ArrowUpCircle className="mt-3 size-5 shrink-0 text-primary-text" aria-hidden />
          <div className="min-w-0 flex-1">
            <ReleaseNotes release={rel} />
          </div>
        </div>
      </Modal>
    )
  }

  if (current && seen && seen !== current) {
    const notes = changelog.data?.releases.find((r) => r.version === current)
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
        <div className="flex items-start gap-3">
          <PartyPopper className="mt-1 size-5 shrink-0 text-ok-text" aria-hidden />
          <div className="max-h-[55vh] min-w-0 flex-1 overflow-y-auto">{notes ? <NoteList sections={notes.sections} max={Infinity} /> : <p className="text-[13px] text-muted">{t('This release has no notes.')}</p>}</div>
        </div>
      </Modal>
    )
  }
  return null
}
