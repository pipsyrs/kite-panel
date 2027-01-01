import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import type { Include } from '../lib/backup'
import { useT } from '../lib/i18n'
import { stepTitle } from '../lib/jobstep'
import { holdPage } from '../lib/page'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job } from '../lib/types'
import { describeJob, StepNote, useJobStep, useJobToast, useJobWatch, useOpenJobs } from './jobs'
import { Button, ConfirmModal, Modal, TaskProgress, useToast } from './ui'

export interface BackupRequest {
  kind: string
  target_id: string
  format: string
  include?: Include | null
}

const lockActions = new Set(['backup.run', 'backup.full', 'backup.site', 'backup.restore', 'backup.full_restore', 'backup.site_restore'])
const isRestore = (j?: Job) => !!j && j.action.endsWith('restore')

interface Lock {
  /** Starts a backup; resolves with its task, or null when it is done already (panel data). */
  startBackup: (b: BackupRequest) => Promise<Job | null>
  /** Locks for a restore just started, without waiting for the next reload of the tasks. */
  track: (j: Job) => void
}

const LockContext = createContext<Lock>({ startBackup: () => Promise.resolve(null), track: () => {} })
export const useBackupLock = () => useContext(LockContext)

const RESTART_STEP = 'Restarting the panel' // the last step of a restore with the panel's data
const RESTART_LIMIT = 60_000

/**
 * Locks the panel with a progress dialog while a backup or restore of this user runs, on every
 * page and also after a reload. Scheduled backups and those of other users lock nobody.
 */
export function BackupLock({ children }: { children: ReactNode }) {
  const { me, can } = useAuth()
  const report = useJobToast()
  const jobs = useOpenJobs(undefined, can('backups.manage'))
  const [starting, setStarting] = useState(false)
  const [watched, setWatched] = useState<string | null>(null)
  // A restore of the panel's data is done a few seconds before the panel restarts: what is
  // changed in between would be lost.
  const [restarting, setRestarting] = useState<{ job: Job; sure: boolean } | null>(null)
  const { track } = jobs
  const job = jobs.open.find((j) => lockActions.has(j.action) && j.user_id === me?.user.id) ?? restarting?.job
  const id = job?.id
  useEffect(() => {
    if (id) setWatched(id)
  }, [id])
  useJobWatch(watched, (j) => {
    report(j)
    jobs.reload()
    if (j.action !== 'backup.full_restore' || j.status !== 'success') return
    setRestarting({ job: j, sure: false })
    // Only its log says whether the panel's data was in it.
    api.get<Job>(`/jobs/${j.id}`).then((d) => setRestarting(d.output?.includes(`] ${RESTART_STEP}`) ? { job: j, sure: true } : null), () => {})
  })
  useEffect(() => {
    if (!restarting) return
    const timer = setTimeout(() => setRestarting(null), RESTART_LIMIT)
    return () => clearTimeout(timer)
  }, [restarting])
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'connection.restored' && setRestarting(null), []))

  const startBackup = async (b: BackupRequest) => {
    setStarting(true)
    const release = holdPage() // leaving now would cut off the request
    try {
      const r = await api.post<Job | { ok: boolean }>('/backups', b)
      if (!('id' in r)) return null
      track(r)
      return r
    } finally {
      release()
      setStarting(false)
    }
  }

  return (
    <LockContext.Provider value={{ startBackup, track }}>
      {children}
      {(starting || job) && <LockDialog job={job} restarting={!!restarting?.sure} />}
    </LockContext.Provider>
  )
}

function LockDialog({ job, restarting }: { job?: Job; restarting: boolean }) {
  const t = useT()
  const id = job?.id
  const toast = useToast()
  const [asking, setAsking] = useState(false)
  const [cancelled, setCancelled] = useState<string>()
  const live = useJobStep(job)
  const step = restarting ? null : live
  const restore = isRestore(job)
  const title = restore ? t('Restore in progress') : t('Backup in progress')
  const pct = restarting ? 100 : (step?.pct ?? 0)
  const cancel = async () => {
    if (!id) return
    setCancelled(id) // stays until the task has ended
    try {
      await api.post(`/backups/${id}/cancel`)
    } catch (e) {
      setCancelled(undefined)
      toast('danger', errorMessage(e))
    }
  }
  return (
    <Modal
      open
      title={title}
      description={job && describeJob(job)}
      size="sm"
      // A restore has no way out: half of one would leave broken files or tables.
      footer={
        job &&
        !restore && (
          <Button variant="secondary" loading={cancelled === id} onClick={() => setAsking(true)}>
            {cancelled === id ? t('Cancelling…') : t('Cancel backup')}
          </Button>
        )
      }
    >
      <div className="space-y-3">
        <TaskProgress
          value={pct}
          label={title}
          step={restarting ? t(RESTART_STEP) : step ? stepTitle(step.title, t) : job?.status === 'queued' ? t('Waiting for another task to finish…') : restore ? t('Preparing the restore…') : t('Preparing the backup…')}
          note={job && step && <StepNote job={job} step={step} />}
        />
        <p className="text-[13px] text-muted">{restore ? t('Please wait: the panel can be used again as soon as the restore is done. Do not turn off the server.') : t('Please wait: the panel can be used again as soon as the backup is done.')}</p>
      </div>
      <ConfirmModal
        open={asking}
        danger
        title={t('Cancel this backup?')}
        message={t('The unfinished backup is deleted. Backups made earlier stay.')}
        confirmLabel={t('Yes, cancel')}
        cancelLabel={t('Keep running')}
        onConfirm={cancel}
        onClose={() => setAsking(false)}
      />
    </Modal>
  )
}
