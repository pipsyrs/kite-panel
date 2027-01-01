import { useCallback, useState } from 'react'
import { Link } from 'react-router'
import { Download, Pause, Play, X } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ago, dateTime } from '../lib/format'
import { stepTitle } from '../lib/jobstep'
import { useT } from '../lib/i18n'
import type { Job } from '../lib/types'
import { AppLogo } from './applogo'
import { describeJob, JobStatusBadge, useJobStep } from './jobs'
import { Alert, Button, ConfirmModal, cx, EmptyState, IconButton, Loading, Modal, ProgressBar, useToast } from './ui'

type Control = 'pause' | 'resume' | 'stop'

// Only these are listed: a waiting or paused job still has to be cancelled or resumed here.
const openStates = new Set(['queued', 'running', 'paused'])

function params(j: Job): { action?: string; app?: string; version?: string } {
  try {
    return JSON.parse(j.params)
  } catch {
    return {}
  }
}

/** Top-bar button: running App Store installs, updates and removals with pause, resume and cancel. */
export function DownloadsMenu() {
  const { can } = useAuth()
  const t = useT()
  const [open, setOpen] = useState(false)
  const { data, reload } = useApi<Job[]>(can('apps.manage') ? '/downloads' : null)
  const running = data && data.filter((j) => openStates.has(j.status))
  const active = running?.length ?? 0

  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type === 'job.created' || e.type === 'job.done' || e.type === 'job.state') reload()
      },
      [reload],
    ),
  )
  if (!can('apps.manage')) return null
  return (
    <>
      <IconButton label={active ? t('Downloads ({n} active)', { n: active }) : t('Downloads')} onClick={() => setOpen(true)} className={cx('relative', !active && 'max-sm:hidden')}>
        <Download className="size-[18px]" />
        {active > 0 && (
          <span className="absolute -top-0.5 -right-0.5 grid min-w-4 place-items-center rounded-full bg-primary px-1 text-[10px] leading-4 font-semibold text-on-primary" aria-hidden>
            {active}
          </span>
        )}
      </IconButton>
      <Modal open={open} onClose={() => setOpen(false)} size="lg" title={t('Downloads')} description={t('Installs, updates and removals from the App Store.')}>
        <DownloadsList jobs={running} reload={reload} />
        <p className="mt-3 text-[13px] text-muted">
          <Link to="/jobs" className="text-primary-text hover:underline" onClick={() => setOpen(false)}>
            {t('Finished, failed and cancelled jobs are in Activity.')}
          </Link>
        </p>
      </Modal>
    </>
  )
}

function DownloadsList({ jobs, reload }: { jobs: Job[] | null; reload: () => void }) {
  const t = useT()
  const toast = useToast()
  const [busy, setBusy] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<Job | null>(null)

  const control = async (j: Job, action: Control) => {
    setBusy(j.id + action)
    try {
      await api.post(`/jobs/${j.id}/control`, { action })
      toast('ok', t({ pause: 'Paused', resume: 'Resumed', stop: 'Cancelled' }[action]))
      reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(null)
    }
  }

  if (!jobs) return <Loading />
  if (!jobs.length) return <EmptyState icon={<Download className="size-6" />} title={t('Nothing is downloading')} description={t('Installs and updates from the App Store appear here while they run.')} />
  const anyPaused = jobs.some((j) => j.status === 'paused')

  return (
    <div className="space-y-3">
      {anyPaused && <Alert tone="warn">{t('A paused job keeps the package manager locked: other installs wait until you resume or cancel it.')}</Alert>}
      <ul className="divide-y divide-border rounded-lg border border-border">
        {jobs.map((j) => (
          <DownloadRow key={j.id} job={j} busy={busy} onControl={control} onCancel={setConfirm} />
        ))}
      </ul>
      <ConfirmModal
        open={!!confirm}
        danger
        title={t('Cancel {name}?', { name: confirm ? describeJob(confirm) : '' })}
        message={t('The running command is ended. Packages that were half installed are finished with their existing config, so the package manager keeps working. You can start it again from the App Store.')}
        confirmLabel={t('Yes, cancel')}
        cancelLabel={t('Keep running')}
        onConfirm={async () => {
          if (confirm) await control(confirm, 'stop')
          setConfirm(null)
        }}
        onClose={() => setConfirm(null)}
      />
    </div>
  )
}

function DownloadRow({ job: j, busy, onControl, onCancel }: { job: Job; busy: string | null; onControl: (j: Job, a: Control) => void; onCancel: (j: Job) => void }) {
  const t = useT()
  const p = params(j)
  const step = useJobStep(j)
  const app = j.action.startsWith('app.')
  return (
    <li className="space-y-2 px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-3">
        <AppLogo id={p.app ?? 'kitepanel'} name={p.app ?? 'KitePanel'} size="sm" />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{describeJob(j)}</span>
            <JobStatusBadge status={j.status} />
          </div>
          <div className="truncate text-xs text-muted" title={dateTime(j.created_at)}>
            {step ? stepTitle(step.title, t) : ago(j.created_at)}
          </div>
        </div>
        {app && (
          <div className="flex items-center gap-1">
            {j.status === 'running' && (
              <Button size="sm" variant="secondary" icon={<Pause className="size-3.5" />} loading={busy === j.id + 'pause'} onClick={() => onControl(j, 'pause')}>
                {t('Pause')}
              </Button>
            )}
            {j.status === 'paused' && (
              <Button size="sm" variant="secondary" icon={<Play className="size-3.5" />} loading={busy === j.id + 'resume'} onClick={() => onControl(j, 'resume')}>
                {t('Start')}
              </Button>
            )}
            <Button size="sm" variant="secondary" icon={<X className="size-3.5" />} onClick={() => onCancel(j)}>
              {t('Cancel')}
            </Button>
          </div>
        )}
      </div>
      {j.status === 'running' && <ProgressBar value={step?.pct} label={describeJob(j)} />}
    </li>
  )
}
