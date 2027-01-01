import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { CheckCircle2, CircleDashed, CirclePause, CircleStop, Loader2, XCircle } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi, useNow } from '../lib/hooks'
import { laterStep, parseStep, stepTitle, type JobStep } from '../lib/jobstep'
import { useLive } from '../lib/live'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ago, dateTime } from '../lib/format'
import type { Job, JobStatus } from '../lib/types'
import { Alert, Badge, Button, cx, EmptyState, Loading, LogBox, Modal, Table, TaskProgress, useToast } from './ui'
import { tt, useT } from '../lib/i18n'
import { rowProps } from './datatable'

const statusMap: Record<JobStatus, { tone: 'neutral' | 'primary' | 'ok' | 'danger' | 'warn'; icon: typeof CheckCircle2; label: string }> = {
  queued: { tone: 'neutral', icon: CircleDashed, label: 'Queued' },
  running: { tone: 'primary', icon: Loader2, label: 'Running' },
  paused: { tone: 'warn', icon: CirclePause, label: 'Paused' },
  success: { tone: 'ok', icon: CheckCircle2, label: 'Success' },
  failed: { tone: 'danger', icon: XCircle, label: 'Failed' },
  stopped: { tone: 'neutral', icon: CircleStop, label: 'Cancelled' },
}

export function JobStatusBadge({ status }: { status: JobStatus }) {
  const s = statusMap[status] ?? statusMap.queued
  return (
    <Badge tone={s.tone}>
      <s.icon className={`size-3.5 ${status === 'running' ? 'animate-spin' : ''}`} aria-hidden />
      {tt(s.label)}
    </Badge>
  )
}

// Server job titles are "<action> <target>": translate the action part.
const titlePrefixes = ['Update WordPress of', 'Change WordPress of', 'Install WP set on', 'Copy WordPress data to', 'Set up for Claude', 'Set up restored website', 'Remove from Claude', 'Install WordPress on', 'Install Laravel on', 'Update kite-agent to', 'Reset password of FTP account', 'Restore full server backup', 'Publish database tools on port', 'Issue wildcard SSL for', 'Reset password of', 'Create FTP account', 'Delete FTP account', 'Create database', 'Delete database', 'Create website', 'Delete website', 'Update website', 'Issue SSL for', 'Pull images for', 'Run cron job', 'Restart app', 'Start app', 'Stop app', 'Build app', 'Back up', 'Configure', 'Restore', 'Edit', 'Pull']
function translateTitle(s: string) {
  if (tt(s) !== s) return tt(s)
  const keep = /^Keep website logs for (\d+) days$/.exec(s)
  if (keep) return tt('Keep website logs for {n} days', { n: keep[1] })
  const full = /^Full server backup \((\d+) websites, (\d+) databases\)$/.exec(s)
  if (full) return tt('Full server backup ({sites} websites, {dbs} databases)', { sites: full[1], dbs: full[2] })
  const git = /^Deploy (\S+) from Git \((.+)\)$/.exec(s)
  if (git) return tt('Deploy {domain} from Git ({branch})', { domain: git[1], branch: git[2] })
  const p = titlePrefixes.find((x) => s.startsWith(x + ' '))
  return p ? `${tt(p)} ${s.slice(p.length + 1)}` : s
}

export function describeJob(j: Job): string {
  try {
    const p = JSON.parse(j.params) as { title?: string; action?: string; app?: string; version?: string }
    if (p.title) return translateTitle(p.title)
    const verb = tt({ install: 'Install', update: 'Update', remove: 'Remove' }[p.action ?? ''] ?? j.action)
    return `${verb} ${p.app ?? ''} ${p.version ?? ''}`.trim()
  } catch {
    return j.action
  }
}

/** The log of a task as a terminal. Only Activity shows it; other pages show JobProgress. */
function JobLogModal({ jobId, onClose }: { jobId: string | null; onClose: () => void }) {
  const t = useT()
  const [job, setJob] = useState<Job | null>(null)
  const [lines, setLines] = useState<string[]>([])
  const [error, setError] = useState('')
  const box = useRef<HTMLPreElement>(null)

  useEffect(() => {
    if (!jobId) return
    let live = true
    setJob(null)
    setLines([])
    setError('')
    api.get<Job>(`/jobs/${jobId}`).then(
      (j) => {
        if (!live) return
        setJob(j)
        setLines((j.output ?? '').split('\n').filter(Boolean))
      },
      (e) => live && setError(errorMessage(e)),
    )
    return () => {
      live = false
    }
  }, [jobId])

  const onEvent = useCallback(
    (e: RtEvent) => {
      const d = e.data as { job_id?: string; line?: string; id?: string } & Partial<Job>
      if (e.type === 'job.log' && d.job_id === jobId && d.line !== undefined) {
        setLines((l) => [...l.slice(-4000), d.line!])
        setJob((j) => (j && j.status === 'queued' ? { ...j, status: 'running' } : j))
      }
      if ((e.type === 'job.done' || e.type === 'job.state') && d.id === jobId) setJob((j) => (j ? { ...j, ...(d as Job), output: j.output } : j))
    },
    [jobId],
  )
  useRealtimeEvent(onEvent)
  useJobWatch(jobId, (j) => {
    setJob((cur) => (cur ? { ...cur, ...j } : j))
    const show = (d: Job) => d.output && setLines(d.output.split('\n').filter(Boolean))
    // The event carries no log: load it, for lines written or missed at the very end.
    if (j.output) show(j)
    else api.get<Job>(`/jobs/${j.id}`).then((d) => d.id === jobId && show(d), () => {})
  })

  useEffect(() => {
    const el = box.current
    if (el && el.scrollHeight - el.scrollTop - el.clientHeight < 80) el.scrollTop = el.scrollHeight
  }, [lines])

  return (
    <Modal open={!!jobId} onClose={onClose} title={job ? describeJob(job) : t('Job')} description={job ? t('Job #{id} · started {dateTime}', { id: job.id, dateTime: dateTime(job.created_at) }) : undefined} size="lg">
      {!job ? (
        error ? <Alert>{error}</Alert> : <Loading />
      ) : (
        <div className="space-y-3">
          <div className="flex items-center gap-2">
            <JobStatusBadge status={job.status} />
            {job.error && <span className={cx('text-[13px]', job.status === 'success' ? 'text-warn-text' : 'text-danger-text')}>{job.error}</span>}
          </div>
          <LogBox ref={box} className="h-[360px]" aria-live="polite">
            {lines.length ? lines.join('\n') : jobFinished(job.status) ? t('This task wrote no output.') : t('Waiting for output…')}
          </LogBox>
        </div>
      )}
    </Modal>
  )
}

// Long tasks show a dialog with their progress; the others only report with a toast when done.
const dialogActions = new Set(['app.install', 'app.update', 'agent.update', 'site.git_deploy', 'site.install', 'site.clone', 'wp.change', 'wp.copy', 'wp.remote'])
/** The task's log in Activity. */
export const jobLogPath = (id: string) => `/jobs?job=${id}`
export const jobFinished = (s: JobStatus) => s === 'success' || s === 'failed' || s === 'stopped'
const pollEvery = 3000

/**
 * Calls onDone once when the job ends. Realtime events are the fast path; a slow poll covers
 * a dropped or reconnecting socket, so the page never waits forever.
 */
export function useJobWatch(jobId: string | null, onDone: (j: Job) => void) {
  const cb = useRef(onDone)
  cb.current = onDone
  const fired = useRef<string | null>(null)
  const fire = useCallback(
    (j: Job) => {
      if (!jobId || j.id !== jobId || fired.current === j.id || !jobFinished(j.status)) return
      fired.current = j.id
      cb.current(j)
    },
    [jobId],
  )
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && fire(e.data as Job), [fire]))
  useEffect(() => {
    if (!jobId) return
    let live = true
    const poll = () => api.get<Job>(`/jobs/${jobId}`).then((j) => live && fire(j), () => {})
    poll()
    const id = setInterval(() => fired.current !== jobId && poll(), pollEvery)
    return () => {
      live = false
      clearInterval(id)
    }
  }, [jobId, fire])
}

/** What a job works on, as the server stores it in its params. */
export interface JobTarget {
  id?: string
  app?: string
  version?: string
  op?: string
  kind?: string
  target?: string
  name?: string
  file?: string
  path?: string
}

function jobTarget(j: Job): JobTarget {
  try {
    return JSON.parse(j.params) as JobTarget
  } catch {
    return {}
  }
}

export interface OpenJobs {
  open: Job[]
  reload: () => void
  /** True while a task with this action (and target) is queued, running or paused. */
  running: (action: string, target?: JobTarget) => boolean
  /** Adds a task just started, so its button stays busy without a gap. */
  track: (j: Job) => void
}

/**
 * The unfinished tasks on the server, of one website or all. Buttons that start a task stay busy
 * with it until it ends, also after a page reload or when another user started it.
 */
export function useOpenJobs(siteId?: string, enabled = true): OpenJobs {
  const { data, setData, reload } = useApi<Job[]>(!enabled ? null : siteId ? `/jobs?open=1&site_id=${siteId}` : '/jobs?open=1')
  const open = data?.filter((j) => !jobFinished(j.status)) ?? []
  useLive(reload, {
    every: open.length ? 4000 : 0, // in case the event of its end is missed
    minGap: 0,
    enabled,
    on: (e) => (e.type === 'job.created' || e.type === 'job.done') && (!siteId || (e.data as Job).site_id === siteId),
  })
  return {
    open,
    reload,
    running: (action, target = {}) =>
      open.some((j) => {
        if (j.action !== action) return false
        const p = jobTarget(j)
        return (Object.keys(target) as (keyof JobTarget)[]).every((k) => p[k] === target[k])
      }),
    track: (j) => {
      setData((l) => [j, ...(l ?? [])])
      reload()
    },
  }
}

/** Toast for a finished job: done, or the error. */
export function useJobToast() {
  const t = useT()
  const toast = useToast()
  return useCallback(
    (j: Job) => {
      const name = describeJob(j)
      if (j.status === 'success' && j.error) toast('danger', `${name}: ${j.error}`) // done, but not all of it
      else if (j.status === 'success') toast('ok', t('{name}: done', { name }))
      else if (j.status === 'stopped') toast('info', t('{name}: cancelled', { name }))
      else toast('danger', j.error ? `${name}: ${j.error}` : t('{name}: failed. See Activity.', { name }))
    },
    [t, toast],
  )
}

/** Starts tasks that report with a toast only; onDone runs when one ends. */
export function useTasks(onDone: () => void, text: { done: string; failed: string }) {
  const toast = useToast()
  const [ids] = useState(() => new Set<string>())
  const cb = useRef({ onDone, text })
  cb.current = { onDone, text }
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        const j = e.data as Job
        if (e.type !== 'job.done' || !ids.delete(j.id)) return
        if (j.status === 'success') toast('ok', cb.current.text.done)
        else toast('danger', j.error || cb.current.text.failed)
        cb.current.onDone()
      },
      [ids, toast],
    ),
  )
  const { track, running } = useOpenJobs()
  const start = async (request: Promise<Job>) => {
    const j = await request
    ids.add(j.id)
    track(j)
  }
  return { start, running }
}

/** How far a task is, live. */
export function useJobStep(job: Job | null | undefined): JobStep | null {
  const id = job?.id
  const [live, setLive] = useState<{ id: string; line: string } | null>(null)
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        const d = e.data as { job_id?: string; line?: string }
        if (e.type === 'job.log' && id && d.job_id === id && d.line?.startsWith('==> [')) setLive({ id, line: d.line.slice(4) })
      },
      [id],
    ),
  )
  return laterStep(parseStep(live?.id === id ? live?.line : undefined), parseStep(job?.step))
}

/** Time a task took, counting up every second while it runs. */
export function Elapsed({ job }: { job: Job }) {
  const running = !jobFinished(job.status)
  const now = useNow(running)
  const s = Math.max(0, Math.round((job.finished_at ?? (running ? now : job.created_at)) - job.created_at))
  return <span className="tabular-nums">{s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`}</span>
}

/** "Step 2 of 5 · 1m 20s" under a progress bar. */
export function StepNote({ job, step }: { job: Job; step: JobStep | null }) {
  const t = useT()
  return (
    <>
      {step && <>{t('Step {n} of {total}', { n: step.n, total: step.total })} · </>}
      <Elapsed job={job} />
    </>
  )
}

/** Progress of one task, and what went wrong when it failed. Its log is in Activity. */
function JobDialog({ job, onClose }: { job: Job; onClose: () => void }) {
  const t = useT()
  const step = useJobStep(job)
  const ended = jobFinished(job.status)
  const failed = ended && job.status !== 'success'
  const label = describeJob(job)
  const now = failed
    ? t('Stopped')
    : ended
      ? t('Done')
      : job.status === 'queued'
        ? t('Waiting for another task to finish…')
        : job.status === 'paused'
          ? t('Paused')
          : step
            ? stepTitle(step.title, t)
            : t('Working on it…')
  return (
    <Modal
      open
      size="sm"
      onClose={onClose}
      title={label}
      footer={
        <Button variant="secondary" onClick={onClose}>
          {ended ? t('Close') : t('Continue in the background')}
        </Button>
      }
    >
      <div className="space-y-3">
        <TaskProgress value={ended && !failed ? 100 : failed ? (step?.pct ?? 0) : step?.pct} label={label} step={now} note={<StepNote job={job} step={ended ? null : step} />} tone={failed ? 'danger' : ended ? 'ok' : 'primary'} />
        {ended && (failed || job.error) && (
          <Alert tone={failed ? 'danger' : 'warn'}>
            <p className="wrap-anywhere">{job.error ? t(job.error) : t('The task failed without saying why.')}</p>
            <Link to={jobLogPath(job.id)} className="mt-1 inline-block font-medium underline">
              {t('See the log in Activity')}
            </Link>
          </Alert>
        )}
      </div>
    </Modal>
  )
}

/** Follows a task just started from the page: a dialog with its progress for long ones, a toast at the end. */
export function JobProgress({ jobId, onClose }: { jobId: string | null; onClose: () => void }) {
  const [job, setJob] = useState<Job | null>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const report = useJobToast()

  useEffect(() => {
    setJob(null)
    if (!jobId) return
    let live = true
    api.get<Job>(`/jobs/${jobId}`).then(
      (j) => live && setJob((cur) => cur ?? j), // its end may have come first
      () => live && closeRef.current(),
    )
    return () => {
      live = false
    }
  }, [jobId])

  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        const d = e.data as { job_id?: string } & Partial<Job>
        if (e.type === 'job.log' && d.job_id === jobId) setJob((j) => (j?.status === 'queued' ? { ...j, status: 'running' } : j))
        else if (e.type === 'job.state' && d.id === jobId) setJob((j) => j && { ...j, ...d })
      },
      [jobId],
    ),
  )

  useJobWatch(jobId, (j) => {
    setJob(j)
    // The dialog itself tells what went wrong, until it is closed.
    if (dialogActions.has(j.action) && j.status !== 'stopped' && (j.status === 'failed' || j.error)) return
    report(j)
    closeRef.current()
  })

  if (!jobId || job?.id !== jobId || !dialogActions.has(job.action)) return null
  return <JobDialog job={job} onClose={onClose} />
}

/** Activity: tasks with their logs. openId opens the log of one, also of one no longer listed. */
export function JobsTable({ siteId, openId = null, onClose }: { siteId?: string; openId?: string | null; onClose?: () => void }) {
  const t = useT()
  const { data, loading, error, reload } = useApi<Job[]>(siteId ? `/jobs?site_id=${siteId}` : '/jobs')
  const [open, setOpen] = useState(openId)
  useEffect(() => setOpen(openId), [openId])
  const onEvent = useCallback(
    (e: RtEvent) => {
      if ((e.type === 'job.created' || e.type === 'job.done' || e.type === 'job.state') && (!siteId || (e.data as Job).site_id === siteId)) reload()
    },
    [siteId, reload],
  )
  useRealtimeEvent(onEvent)

  if (loading && !data) return <Loading />
  if (error && !data) return <Alert>{error}</Alert>
  if (!data?.length && !open) return <EmptyState icon={<CircleDashed className="size-6" />} title={t('No activity yet')} description={t('Installs, website changes, SSL requests and other tasks appear here.')} />
  return (
    <>
      <Table>
        <thead>
          <tr>
            <th>{t('Task')}</th>
            <th>{t('Status')}</th>
            <th className="text-right">{t('Started')}</th>
          </tr>
        </thead>
        <tbody>
          {(data ?? []).map((j) => (
            <tr key={j.id} {...rowProps(() => setOpen(j.id))}>
              <td>
                <button type="button" className="text-left font-medium hover:text-primary-text" onClick={() => setOpen(j.id)}>
                  {describeJob(j)}
                </button>
                {j.user_id === null && <div className="text-xs text-subtle">{tt('automatic')}</div>}
              </td>
              <td>
                <JobStatusBadge status={j.status} />
              </td>
              <td className="text-right text-muted" title={dateTime(j.created_at)}>
                {ago(j.created_at)}
              </td>
            </tr>
          ))}
        </tbody>
      </Table>
      <JobLogModal
        jobId={open}
        onClose={() => {
          setOpen(null)
          onClose?.()
        }}
      />
    </>
  )
}
