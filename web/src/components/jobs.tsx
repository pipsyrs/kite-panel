import { useCallback, useEffect, useRef, useState } from 'react'
import { CheckCircle2, CircleDashed, CirclePause, CircleStop, Loader2, XCircle } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi } from '../lib/hooks'
import { useLive } from '../lib/live'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ago, dateTime } from '../lib/format'
import type { Job, JobStatus } from '../lib/types'
import { Alert, Badge, cx, EmptyState, Loading, Modal, Table, useToast } from './ui'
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

export function JobLogModal({ jobId, onClose }: { jobId: string | null; onClose: () => void }) {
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
          <pre ref={box} className="h-[360px] overflow-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed text-term-fg" aria-live="polite">
            {lines.length ? lines.join('\n') : jobFinished(job.status) ? t('This task wrote no output.') : t('Waiting for output…')}
          </pre>
        </div>
      )}
    </Modal>
  )
}

// Installs (apps, WordPress, Laravel), updates and Git deploys open the live log; every task reports with a toast when done.
const logActions = new Set(['app.install', 'app.update', 'agent.update', 'site.git_deploy', 'site.install', 'site.clone', 'wp.change', 'wp.copy', 'wp.remote'])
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

/** Follows a job just started from the UI; onClose runs when the log is closed or the task ends. */
export function JobProgress({ jobId, onClose }: { jobId: string | null; onClose: () => void }) {
  const [action, setAction] = useState<string | null>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const report = useJobToast()
  const withLog = action !== null && logActions.has(action)
  const withLogRef = useRef(withLog)
  withLogRef.current = withLog

  useEffect(() => {
    setAction(null)
    if (!jobId) return
    let live = true
    api.get<Job>(`/jobs/${jobId}`).then(
      (j) => live && setAction(j.action),
      () => live && closeRef.current(),
    )
    return () => {
      live = false
    }
  }, [jobId])

  useJobWatch(jobId, (j) => {
    report(j)
    // The log stays open for installs and updates; other tasks have nothing to show.
    if (!withLogRef.current && !logActions.has(j.action)) closeRef.current()
  })

  if (!jobId || !withLog) return null
  return <JobLogModal jobId={jobId} onClose={onClose} />
}

export function JobsTable({ siteId }: { siteId?: string }) {
  const t = useT()
  const { data, loading, error, reload } = useApi<Job[]>(siteId ? `/jobs?site_id=${siteId}` : '/jobs')
  const [open, setOpen] = useState<string | null>(null)
  const onEvent = useCallback(
    (e: RtEvent) => {
      if ((e.type === 'job.created' || e.type === 'job.done' || e.type === 'job.state') && (!siteId || (e.data as Job).site_id === siteId)) reload()
    },
    [siteId, reload],
  )
  useRealtimeEvent(onEvent)

  if (loading && !data) return <Loading />
  if (error && !data) return <Alert>{error}</Alert>
  if (!data?.length) return <EmptyState icon={<CircleDashed className="size-6" />} title={t('No activity yet')} description={t('Installs, website changes, SSL requests and other tasks appear here.')} />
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
          {data.map((j) => (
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
      <JobLogModal jobId={open} onClose={() => setOpen(null)} />
    </>
  )
}
