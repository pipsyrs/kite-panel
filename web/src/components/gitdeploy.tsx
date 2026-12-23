import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { GitBranch, History, KeyRound, Link2, Rocket, Save, ScrollText, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi, useSavedForm } from '../lib/hooks'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ago, dateTime } from '../lib/format'
import { DataTable } from './datatable'
import { JobLogModal, JobStatusBadge, type OpenJobs } from './jobs'
import { useT } from '../lib/i18n'
import type { Job, Site } from '../lib/types'
import { Alert, Button, Card, CardHeader, CopyField, EmptyState, Field, IconButton, Input, Loading, useConfirm, useToast } from './ui'

interface GitSettings {
  repo: string
  branch: string
  dir: string
  command: string
  webhook: boolean
  ssh: boolean
}

/** Deploys the website from a Git repository: by hand, or on every push with a webhook. */
export function GitTab({ site, jobs, onJob, canEdit }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void; canEdit: boolean }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const res = useApi<GitSettings>(`/sites/${site.id}/git`)
  const [f, setF] = useState<GitSettings | null>(null)
  const [key, setKey] = useState('')
  const [hookURL, setHookURL] = useState('')
  const [busy, setBusy] = useState('')
  const id = useId()

  // Without the webhook state: a new or removed address keeps fields that are not saved yet.
  const fields = useMemo(() => res.data && { repo: res.data.repo, branch: res.data.branch, dir: res.data.dir, command: res.data.command }, [res.data])
  const reset = useSavedForm(fields, (d) => setF((x) => ({ ...(x ?? res.data!), ...d })))

  if (!f || !res.data) return res.error ? <Alert>{res.error}</Alert> : <Loading />
  const saved = res.data
  const dirty = f.repo !== saved.repo || f.branch !== saved.branch || f.dir !== saved.dir || f.command !== saved.command
  const ssh = f.repo !== '' && !f.repo.startsWith('https://')
  const set = (p: Partial<GitSettings>) => setF({ ...f, ...p })

  const act = async (what: string, fn: () => Promise<void>) => {
    setBusy(what)
    try {
      await fn()
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }
  const save = () =>
    act('save', async () => {
      await api.put(`/sites/${site.id}/git`, { repo: f.repo, branch: f.branch, dir: f.dir, command: f.command })
      toast('ok', t('Git settings saved'))
      reset()
      res.reload()
    })
  const loadKey = () => act('key', async () => setKey((await api.get<{ key: string }>(`/sites/${site.id}/git/key`)).key))
  const deploy = () =>
    act('deploy', async () => {
      const j = await api.post<Job>(`/sites/${site.id}/git/deploy`)
      onJob(j)
    })
  const newHook = async () => {
    if (saved.webhook && !(await confirm({ title: t('Make a new webhook address?'), message: t('The old address stops working.'), confirmLabel: t('Make new address') }))) return
    act('hook', async () => {
      const r = await api.post<{ path: string }>(`/sites/${site.id}/git/webhook`)
      setHookURL(window.location.origin + r.path)
      res.reload()
    })
  }
  const removeHook = () =>
    act('unhook', async () => {
      await api.del(`/sites/${site.id}/git/webhook`)
      setHookURL('')
      res.reload()
    })

  return (
    <div className="space-y-5">
      <Card>
        <CardHeader
          title={t('Git deploy')}
          description={t('Pull the website\'s files from a Git repository. Files that are not in the repository, like uploads and .env, are kept.')}
          actions={
            saved.repo && (
              <Button icon={<Rocket className="size-4" />} loading={busy === 'deploy' || jobs.running('site.git_deploy')} disabled={!!busy || dirty || site.status === 'pending'} onClick={deploy}>
                {t('Deploy now')}
              </Button>
            )
          }
        />
        <div className="grid gap-4 p-5 sm:grid-cols-2">
          <Field label={t('Repository')} hint={t('https://github.com/owner/repo.git (public) or git@github.com:owner/repo.git (private, with the deploy key).')} htmlFor={`${id}-repo`}>
            <Input id={`${id}-repo`} className="font-mono" value={f.repo} disabled={!canEdit} onChange={(e) => set({ repo: e.target.value.trim() })} placeholder="git@github.com:owner/repo.git" />
          </Field>
          <Field label={t('Branch')} htmlFor={`${id}-branch`}>
            <Input id={`${id}-branch`} className="font-mono" value={f.branch} disabled={!canEdit} onChange={(e) => set({ branch: e.target.value.trim() })} />
          </Field>
          <Field label={t('Deploy folder')} hint={t('Inside the website folder; . is the website folder itself. Point the document root at the right subfolder (for example public).')} htmlFor={`${id}-dir`}>
            <Input id={`${id}-dir`} className="font-mono" value={f.dir} disabled={!canEdit} onChange={(e) => set({ dir: e.target.value })} />
          </Field>
          <Field label={t('Command after each deploy')} hint={t('Optional. Runs in the deploy folder as the website user, e.g. composer install --no-dev or npm ci && npm run build.')} htmlFor={`${id}-cmd`}>
            <Input id={`${id}-cmd`} className="font-mono" value={f.command} disabled={!canEdit} onChange={(e) => set({ command: e.target.value })} />
          </Field>
          {canEdit && (
            <div className="flex justify-end sm:col-span-2">
              <Button icon={<Save className="size-4" />} loading={busy === 'save'} disabled={!!busy || !dirty} onClick={save}>
                {t('Save')}
              </Button>
            </div>
          )}
        </div>
      </Card>

      {saved.repo && <DeployHistory site={site} />}

      {ssh && canEdit && (
        <Card>
          <CardHeader
            title={t('Deploy key')}
            description={t('Add this public key to the repository as a read-only deploy key (GitHub: Settings → Deploy keys). It works for this website only.')}
            actions={
              !key && (
                <Button variant="secondary" icon={<KeyRound className="size-4" />} loading={busy === 'key'} disabled={!!busy} onClick={loadKey}>
                  {t('Show key')}
                </Button>
              )
            }
          />
          {key && (
            <div className="p-5">
              <CopyField value={key} multiline />
            </div>
          )}
        </Card>
      )}

      {saved.repo && canEdit && (
        <Card>
          <CardHeader
            title={t('Deploy on push')}
            description={t('Add a webhook in the repository (GitHub: Settings → Webhooks, content type application/json). Pushes to {branch} start a deploy; other branches are ignored.', { branch: saved.branch })}
            actions={
              <div className="flex gap-2">
                {saved.webhook && (
                  <Button variant="ghost" icon={<Trash2 className="size-4" />} loading={busy === 'unhook'} disabled={!!busy} onClick={removeHook}>
                    {t('Turn off')}
                  </Button>
                )}
                <Button variant="secondary" icon={<Link2 className="size-4" />} loading={busy === 'hook'} disabled={!!busy} onClick={newHook}>
                  {saved.webhook ? t('New address') : t('Turn on')}
                </Button>
              </div>
            }
          />
          <div className="space-y-3 p-5">
            {hookURL ? (
              <>
                <Alert tone="warn">{t('Copy the address now: it is shown only once. Anyone with it can start a deploy.')}</Alert>
                <CopyField value={hookURL} />
              </>
            ) : (
              <p className="flex items-center gap-2 text-[13px] text-muted">
                <GitBranch className="size-4" aria-hidden />
                {saved.webhook ? t('A webhook address is active.') : t('No webhook yet.')}
              </p>
            )}
            <p className="text-xs text-muted">{t('The panel must be reachable from the Git host for webhooks to work.')}</p>
            <p className="text-xs text-muted">{t('Leave the Secret field empty: the address itself is the secret. If the panel uses its own (self-signed) certificate, turn SSL verification off in the webhook.')}</p>
          </div>
        </Card>
      )}
    </div>
  )
}

const isRunning = (j: Job) => j.status === 'queued' || j.status === 'running' || j.status === 'paused'

function seconds(n: number) {
  const s = Math.max(0, Math.round(n))
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`
}

/** Time a job took, counting up every second while it runs. */
function Elapsed({ job }: { job: Job }) {
  const running = isRunning(job)
  const [now, setNow] = useState(() => Date.now() / 1000)
  useEffect(() => {
    if (!running) return
    const id = setInterval(() => setNow(Date.now() / 1000), 1000)
    return () => clearInterval(id)
  }, [running])
  return <span className="tabular-nums">{seconds((job.finished_at ?? (running ? now : job.created_at)) - job.created_at)}</span>
}

/** Recent deploys of this website with their status, live, and their logs. */
function DeployHistory({ site }: { site: Site }) {
  const t = useT()
  const res = useApi<Job[]>(`/jobs?site_id=${site.id}&action=site.git_deploy`)
  const [open, setOpen] = useState<string | null>(null)
  const reload = res.reload
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        const j = e.data as Job
        if ((e.type === 'job.created' || e.type === 'job.state' || e.type === 'job.done') && j.site_id === site.id && j.action === 'site.git_deploy') reload()
      },
      [site.id, reload],
    ),
  )
  const jobs = res.data ?? []
  const current = jobs.find(isRunning)
  const last = jobs.find((j) => !isRunning(j))
  return (
    <Card>
      <CardHeader
        title={t('Deploy history')}
        description={
          current
            ? t('A deploy is running. Open its log to follow each step.')
            : last
              ? t('Last deploy {when}: {result}.', { when: ago(last.created_at), result: t(last.status === 'success' ? 'succeeded' : last.status === 'failed' ? 'failed' : 'stopped') })
              : t('Each deploy, by hand or on push, is listed here with its log.')
        }
        actions={
          current && (
            <Button variant="secondary" icon={<ScrollText className="size-4" />} onClick={() => setOpen(current.id)}>
              {t('Show log')}
            </Button>
          )
        }
      />
      {res.error && !res.data ? (
        <div className="p-5">
          <Alert>{res.error}</Alert>
        </div>
      ) : jobs.length === 0 && !res.loading ? (
        <EmptyState icon={<History className="size-6" />} title={t('No deploys yet')} description={t('Press Deploy now or push to the branch.')} />
      ) : (
        <DataTable
          rows={jobs.slice(0, 20)}
          rowKey={(j) => j.id}
          loading={res.loading}
          dense
          onRowClick={(j) => setOpen(j.id)}
          columns={[
            { key: 'status', header: 'Status', primary: true, cell: (j) => <JobStatusBadge status={j.status} /> },
            {
              key: 'started',
              header: 'Started',
              cell: (j) => (
                <span className="text-muted" title={dateTime(j.created_at)}>
                  {ago(j.created_at)}
                </span>
              ),
            },
            { key: 'took', header: 'Duration', cell: (j) => <Elapsed job={j} /> },
            { key: 'trigger', header: 'Started by', cell: (j) => <span className="text-muted">{t(j.user_id ? 'Manual' : 'Push (webhook)')}</span> },
            {
              key: 'error',
              header: 'Result',
              className: 'min-w-56 whitespace-normal wrap-anywhere',
              cell: (j) => (j.error ? <span className="text-danger-text">{t(j.error)}</span> : <span className="text-subtle">-</span>),
            },
            {
              key: 'actions',
              header: '',
              align: 'right',
              cell: (j) => (
                <IconButton label={t('Show log')} onClick={() => setOpen(j.id)}>
                  <ScrollText className="size-4" />
                </IconButton>
              ),
            },
          ]}
        />
      )}
      <JobLogModal jobId={open} onClose={() => setOpen(null)} />
    </Card>
  )
}
