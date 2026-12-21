import { useState } from 'react'
import { Archive, Boxes, CalendarClock, Database as DbIcon, Download, Globe, History, Pencil, Play, Plus, Server, Trash2, Upload } from 'lucide-react'
import { api, ensureSudo, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { OffsiteTab } from '../components/offsite'
import { PleskTab } from '../components/plesk'
import { jobDone, useLive } from '../lib/live'
import { ago, bytes, dateTime } from '../lib/format'
import { holdPage } from '../lib/page'
import type { Job } from '../lib/types'
import { useBackupLock } from '../components/backuplock'
import { JobProgress, useOpenJobs, type OpenJobs } from '../components/jobs'
import { ActionMenu, Alert, Badge, Button, Card, Checkbox, ConfirmModal, EmptyState, Field, Input, LiveStamp, Loading, Modal, PageHeader, Select, Table, Tabs, useToast } from '../components/ui'
import { tt, useT } from '../lib/i18n'
import { rowProps } from '../components/datatable'

type Kind = 'full' | 'site' | 'database' | 'panel'

/** Kinds that back up a fixed thing, with no website or database to pick. */
const noTarget = (k: Kind) => k === 'panel' || k === 'full'

interface BackupFile {
  kind: Kind
  name: string
  file: string
  path?: string
  size: number
  time: number
  target_id: string
  uploaded?: boolean
}

interface Schedule {
  id: string
  kind: Kind
  target_id: string
  frequency: 'daily' | 'weekly'
  hour: number
  weekday: number
  keep: number
  format: '' | 'zip'
  enabled: boolean
  last_run: number | null
}

interface Target {
  id: string
  label: string
  /** Databases: the panel holds the password a restore signs in with. */
  login?: boolean
}

interface BackupData {
  backups: BackupFile[]
  schedules: Schedule[]
  sites: Target[]
  databases: Target[]
  agent: boolean
  root: string
}

const kindLabel: Record<Kind, string> = { full: 'Full server', site: 'Website', database: 'Database', panel: 'Panel' }
const kindIcon: Record<Kind, typeof Globe> = { full: Boxes, site: Globe, database: DbIcon, panel: Server }
const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
const hh = (h: number) => `${String(h).padStart(2, '0')}:00`

function targetLabel(d: BackupData, kind: Kind, id: string, fallback = '') {
  if (kind === 'panel') return tt('Panel data')
  if (kind === 'full') return tt('Full server')
  return (kind === 'site' ? d.sites : d.databases).find((t) => t.id === id)?.label ?? fallback
}

function downloadURL(b: BackupFile) {
  if (b.kind === 'panel') return `/api/backups/panel/${encodeURIComponent(b.file)}`
  return `/api/files/download?${new URLSearchParams({ site: '', path: b.path ?? '' })}`
}

function TargetPicker({ data, kind, target, onKind, onTarget, idPrefix }: { data: BackupData; kind: Kind; target: string; onKind: (k: Kind) => void; onTarget: (id: string) => void; idPrefix: string }) {
  const tr = useT()
  const targets = kind === 'site' ? data.sites : kind === 'database' ? data.databases : []
  return (
    <>
      <Field label={tr('What')} htmlFor={`${idPrefix}-kind`}>
        <Select id={`${idPrefix}-kind`} value={kind} onChange={(e) => onKind(e.target.value as Kind)}>
          <option value="full">{tr('Everything (full server)')}</option>
          <option value="site">{tr('Website files')}</option>
          <option value="database">{tr('Database')}</option>
          <option value="panel">{tr('Panel data (settings, users, records)')}</option>
        </Select>
      </Field>
      {!noTarget(kind) && (
        <Field label={kind === 'site' ? tr('Website') : tr('Database')} htmlFor={`${idPrefix}-target`}>
          <Select id={`${idPrefix}-target`} value={target} onChange={(e) => onTarget(e.target.value)} disabled={!targets.length}>
            {!targets.length && <option value={0}>{tr('Nothing to back up yet')}</option>}
            {targets.map((t) => (
              <option key={t.id} value={t.id}>
                {tt(t.label)}
              </option>
            ))}
          </Select>
        </Field>
      )}
    </>
  )
}

/** Archive format of a website backup. */
function FormatPicker({ value, onChange, idPrefix }: { value: string; onChange: (v: string) => void; idPrefix: string }) {
  const t = useT()
  return (
    <Field label={t('Format')} htmlFor={`${idPrefix}-format`}>
      <Select id={`${idPrefix}-format`} value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">.tar.gz</option>
        <option value="zip">.zip</option>
      </Select>
    </Field>
  )
}

const uploadChunk = 2 << 20
const uploadAccept: Record<Kind, string> = { full: '.tar.gz,.tgz,.tar', site: '.tar.gz,.tgz,.zip', database: '.sql,.gz,.dump', panel: '.tar.gz,.gz' }

function randomID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('')
}

/** Uploads a backup file in 2 MiB chunks; the server checks its content when it is complete. */
function UploadBackup({ data, onClose, onDone }: { data: BackupData; onClose: () => void; onDone: (file: string) => void }) {
  const t = useT()
  const toast = useToast()
  const [kind, setKind] = useState<Kind>('full')
  const [target, setTarget] = useState('')
  const [file, setFile] = useState<File | null>(null)
  const [sent, setSent] = useState(-1)
  const [error, setError] = useState('')
  const list = kind === 'site' ? data.sites : data.databases
  const chosen = noTarget(kind) ? '' : target || list[0]?.id || ''
  const busy = sent >= 0
  const submit = async () => {
    if (!file) return
    setError('')
    setSent(0)
    const release = holdPage()
    const id = randomID()
    try {
      let res: { file?: string } = {}
      for (let off = 0; off < file.size || off === 0; ) {
        const end = Math.min(off + uploadChunk, file.size)
        const done = end >= file.size
        const q = new URLSearchParams({ kind, target_id: chosen, id, offset: String(off), size: String(file.size), done: done ? '1' : '0' })
        res = await api.upload<{ file?: string }>(`/backups/upload?${q}`, file.slice(off, end))
        setSent(end)
        if (done) break
        off = end
      }
      onDone(res.file ?? file.name)
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
      setSent(-1)
    } finally {
      release()
    }
  }
  const pct = file && file.size > 0 ? Math.round((Math.max(sent, 0) / file.size) * 100) : 0
  return (
    <Modal
      open
      onClose={busy ? () => {} : onClose}
      title={t('Upload backup')}
      description={t('Bring a backup from another server or from your computer. It is checked when the upload is complete and then listed with the other backups.')}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!file || (!noTarget(kind) && !chosen)} icon={<Upload className="size-4" />} onClick={submit}>
            {t('Upload')}
          </Button>
        </>
      }
    >
      <fieldset disabled={busy} className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <TargetPicker data={data} kind={kind} target={chosen} onKind={(k) => (setKind(k), setTarget(''), setFile(null))} onTarget={setTarget} idPrefix="up" />
        <Field label={t('File')} htmlFor="up-file" hint={uploadHint(kind)}>
          <Input key={kind} id="up-file" type="file" accept={uploadAccept[kind]} onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
        </Field>
        {busy && file && (
          <div aria-live="polite">
            <div className="mb-1 flex justify-between text-xs text-muted">
              <span>{t('Uploading…')}</span>
              <span>
                {bytes(Math.max(sent, 0))} / {bytes(file.size)} · {pct}%
              </span>
            </div>
            <div className="h-2 overflow-hidden rounded-full bg-border" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
              <div className="h-full bg-primary transition-[width]" style={{ width: `${pct}%` }} />
            </div>
          </div>
        )}
        {kind === 'full' && <p className="text-xs text-muted">{t('Large files upload faster from the old server with: rsync -avP server_*.tar.gz root@NEW-SERVER:{root}/full/server/', { root: data.root })}</p>}
      </fieldset>
    </Modal>
  )
}

function uploadHint(kind: Kind) {
  switch (kind) {
    case 'full':
      return tt('A full server backup made by KitePanel (server_*.tar.gz).')
    case 'site':
      return tt('A .tar.gz or .zip archive: a KitePanel website backup, or website files from another host (restore those into the document root).')
    case 'database':
      return tt('A .sql or .sql.gz dump, or a PostgreSQL .dump (pg_dump -Fc).')
    default:
      return tt('A panel backup (panel_*.tar.gz). It holds the panel encryption key.')
  }
}

const backingUp = (jobs: OpenJobs, kind: Kind, target: string) => (kind === 'full' ? jobs.running('backup.full') : jobs.running('backup.run', { kind, target }))

function RunBackup({ data, jobs, onClose, onDone }: { data: BackupData; jobs: OpenJobs; onClose: () => void; onDone: (job: Job | null) => void }) {
  const t = useT()
  const toast = useToast()
  const { startBackup } = useBackupLock()
  const [kind, setKind] = useState<Kind>('full')
  const [target, setTarget] = useState('')
  const [format, setFormat] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const list = kind === 'site' ? data.sites : data.databases
  const chosen = noTarget(kind) ? '' : target || list[0]?.id || ''
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      onDone(await startBackup({ kind, target_id: chosen, format: kind === 'site' ? format : '' }))
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Back up now')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy || backingUp(jobs, kind, chosen)} disabled={!noTarget(kind) && !chosen} onClick={submit}>
            {t('Start backup')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <TargetPicker data={data} kind={kind} target={chosen} onKind={(k) => (setKind(k), setTarget(''))} onTarget={setTarget} idPrefix="run" />
        {kind === 'site' && <FormatPicker value={format} onChange={setFormat} idPrefix="run" />}
        <p className="text-xs text-muted">
          {kind === 'site' && t('All files of the website except tmp/, as a {ext} archive.', { ext: format === 'zip' ? '.zip' : '.tar.gz' })}
          {kind === 'database' && t('A consistent dump made while the database stays online.')}
          {kind === 'full' &&
            t('Every website, every database with its user, the panel data and the server configs KitePanel manages, in one archive. Needs free disk space about the size of your websites.')}
          {kind === 'panel' && t('A snapshot of the panel database and its encryption key. Keep it as safe as a password.')}
        </p>
      </div>
    </Modal>
  )
}

function EditSchedule({ data, initial, onClose, onSaved }: { data: BackupData; initial: Schedule | null; onClose: () => void; onSaved: () => void }) {
  const t = useT()
  const toast = useToast()
  const [s, setS] = useState({
    kind: initial?.kind ?? ('site' as Kind),
    target_id: initial?.target_id ?? '',
    frequency: initial?.frequency ?? 'daily',
    hour: initial?.hour ?? 3,
    weekday: initial?.weekday ?? 0,
    keep: initial?.keep ?? 7,
    format: initial?.format ?? '',
    enabled: initial?.enabled ?? true,
  })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const list = s.kind === 'site' ? data.sites : data.databases
  const target = noTarget(s.kind) ? '' : s.target_id || list[0]?.id || ''
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      await api.put('/backups/schedules', { ...s, target_id: target, format: s.kind === 'site' ? s.format : '' })
      onSaved()
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={initial ? t('Edit schedule') : t('Add schedule')}
      description={t('Times use the server\'s clock. A run missed while the server was offline is caught up within 6 hours.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!noTarget(s.kind) && !target} onClick={submit}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        {initial ? (
          <p className="text-sm">
            <span className="text-muted">{tt(kindLabel[s.kind])}:</span> <span className="font-medium">{targetLabel(data, s.kind, s.target_id, tt('(deleted)'))}</span>
          </p>
        ) : (
          <TargetPicker data={data} kind={s.kind} target={target} onKind={(k) => setS({ ...s, kind: k, target_id: '' })} onTarget={(id) => setS({ ...s, target_id: id })} idPrefix="sch" />
        )}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <Field label={t('Frequency')} htmlFor="sch-freq">
            <Select id="sch-freq" value={s.frequency} onChange={(e) => setS({ ...s, frequency: e.target.value as 'daily' | 'weekly' })}>
              <option value="daily">{t('Daily')}</option>
              <option value="weekly">{t('Weekly')}</option>
            </Select>
          </Field>
          {s.frequency === 'weekly' && (
            <Field label={t('Day')} htmlFor="sch-day">
              <Select id="sch-day" value={s.weekday} onChange={(e) => setS({ ...s, weekday: Number(e.target.value) })}>
                {weekdays.map((d, i) => (
                  <option key={d} value={i}>
                    {tt(d)}
                  </option>
                ))}
              </Select>
            </Field>
          )}
          <Field label={t('Time')} htmlFor="sch-hour">
            <Select id="sch-hour" value={s.hour} onChange={(e) => setS({ ...s, hour: Number(e.target.value) })}>
              {Array.from({ length: 24 }, (_, h) => (
                <option key={h} value={h}>
                  {hh(h)}
                </option>
              ))}
            </Select>
          </Field>
        </div>
        {s.kind === 'site' && <FormatPicker value={s.format} onChange={(v) => setS({ ...s, format: v as '' | 'zip' })} idPrefix="sch" />}
        <Field label={t('Keep the newest')} htmlFor="sch-keep" hint={t('Older backups of this target are deleted after each run (manual backups count too, uploaded ones are kept).')}>
          <Input id="sch-keep" type="number" min={1} max={100} value={s.keep} onChange={(e) => setS({ ...s, keep: Math.max(1, Math.min(100, Number(e.target.value) || 1)) })} />
        </Field>
        <Checkbox label={t('Enabled')} checked={s.enabled} onChange={(e) => setS({ ...s, enabled: e.target.checked })} />
      </div>
    </Modal>
  )
}

export default function Backups() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle(t('Backups'), panelName)
  const toast = useToast()
  const { can } = useAuth()
  const res = useApi<BackupData>('/backups')
  const [tab, setTab] = useState<'backups' | 'schedules' | 'offsite' | 'plesk'>('backups')
  const [filter, setFilter] = useState<'all' | Kind>('all')
  const [running, setRunning] = useState(false)
  const [uploading, setUploading] = useState(false)
  const [into, setInto] = useState('')
  const [editing, setEditing] = useState<Schedule | 'new' | null>(null)
  const [restoring, setRestoring] = useState<BackupFile | null>(null)
  const [fullRestore, setFullRestore] = useState<BackupFile | null>(null)
  const [deleting, setDeleting] = useState<BackupFile | null>(null)
  const [unscheduling, setUnscheduling] = useState<Schedule | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const jobs = useOpenJobs()
  const lock = useBackupLock()
  const onJob = (j: Job) => {
    jobs.track(j)
    setJobId(j.id)
  }
  const onRestore = (j: Job) => {
    jobs.track(j)
    lock.track(j)
  }
  const reload = res.reload
  // Scheduled backups finish on their own: follow them.
  const updatedAt = useLive(reload, { every: 30_000, on: jobDone('backup.') })

  if (res.loading && !res.data) return <Loading />
  if (!res.data) return <Alert>{res.error ?? t('Could not load backups')}</Alert>
  const data = res.data
  const shown = data.backups.filter((b) => filter === 'all' || b.kind === filter)
  const total = data.backups.reduce((n, b) => n + b.size, 0)

  return (
    <>
      <PageHeader
        title={t('Backups')}
        description={t('Full server, website files, databases and panel data. Stored on this server in {root} (root only); download copies to keep them safe elsewhere.', { root: data.root })}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <LiveStamp at={updatedAt} />
            <Button variant="secondary" icon={<Upload className="size-4" />} onClick={() => setUploading(true)}>
              {t('Upload backup')}
            </Button>
            <Button variant="secondary" icon={<CalendarClock className="size-4" />} onClick={() => setEditing('new')}>
              {t('Add schedule')}
            </Button>
            <Button icon={<Archive className="size-4" />} onClick={() => setRunning(true)}>
              {t('Back up now')}
            </Button>
          </div>
        }
      />
      {!data.agent && (
        <div className="mb-5">
          <Alert tone="warn">{t('The server agent is offline: only panel backups are listed.')}</Alert>
        </div>
      )}
      <div className="mb-4">
        <Tabs
          value={tab}
          onChange={setTab}
          tabs={[
            { value: 'backups', label: t('Backups ({length})', { length: data.backups.length }) },
            { value: 'schedules', label: t('Schedules ({length})', { length: data.schedules.length }) },
            { value: 'offsite', label: t('Off-site storage') },
            ...(can('sites.create') ? [{ value: 'plesk' as const, label: t('Import from Plesk') }] : []),
          ]}
        />
      </div>

      {tab === 'plesk' ? (
        <PleskTab />
      ) : tab === 'offsite' ? (
        <OffsiteTab jobs={jobs} onJob={onJob} />
      ) : tab === 'backups' ? (
        <Card>
          <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-3">
            <div className="flex flex-wrap gap-1.5" role="group" aria-label={t('Filter by type')}>
              {(['all', 'full', 'site', 'database', 'panel'] as const).map((k) => (
                <Button key={k} size="sm" variant={filter === k ? 'primary' : 'ghost'} aria-pressed={filter === k} onClick={() => setFilter(k)}>
                  {k === 'all' ? t('All') : k === 'panel' ? t('Panel') : k === 'full' ? t('Full') : t(k === 'site' ? 'Websites' : 'Databases')}
                </Button>
              ))}
            </div>
            <span className="text-[13px] text-muted">
              {t('{length} backups · {n3}', { length: data.backups.length, n3: bytes(total) })}
            </span>
          </div>
          {shown.length === 0 && data.backups.length > 0 ? (
            <EmptyState icon={<Archive className="size-6" />} title={t('No backups of this type')} />
          ) : shown.length === 0 ? (
            <EmptyState icon={<Archive className="size-6" />} title={t('No backups yet')} description={t('Back up now, or add a schedule so backups happen every day or week.')} />
          ) : (
            <Table>
              <thead>
                <tr>
                  <th>{t('Target')}</th>
                  <th className="hidden lg:table-cell">{t('File')}</th>
                  <th className="hidden sm:table-cell">{t('Size')}</th>
                  <th className="hidden sm:table-cell">{t('Created')}</th>
                  <th className="w-px" aria-label={t('Actions')} />
                </tr>
              </thead>
              <tbody>
                {shown.map((b) => {
                  const Icon = kindIcon[b.kind]
                  const gone = !noTarget(b.kind) && !b.target_id
                  return (
                    <tr key={b.kind + b.file}>
                      <td>
                        <div className="flex items-center gap-2.5">
                          <Icon className="size-4 shrink-0 text-muted" aria-label={tt(kindLabel[b.kind])} />
                          <span className="font-medium">{noTarget(b.kind) ? targetLabel(data, b.kind, '') : b.kind === 'site' ? b.name : targetLabel(data, 'database', b.target_id, b.name)}</span>
                          {gone && <Badge>{t('deleted')}</Badge>}
                          {b.uploaded && <Badge>{t('uploaded')}</Badge>}
                        </div>
                        <div className="mt-0.5 pl-[26px] text-xs text-muted sm:hidden">
                          {ago(b.time)} · {bytes(b.size)}
                        </div>
                      </td>
                      <td className="hidden font-mono text-xs text-muted lg:table-cell">{b.file}</td>
                      <td className="hidden whitespace-nowrap text-muted sm:table-cell">{bytes(b.size)}</td>
                      <td className="hidden whitespace-nowrap text-muted sm:table-cell" title={dateTime(b.time)}>
                        {ago(b.time)}
                      </td>
                      <td>
                        <ActionMenu
                          items={[
                            {
                              label: t('Download'),
                              icon: <Download />,
                              // Panel backups hold the encryption key: they need a confirmed session.
                              onClick: async () => {
                                if (b.kind === 'panel' && !(await ensureSudo().catch(() => false))) return
                                window.open(downloadURL(b), '_self')
                              },
                            },
                            { label: t('Restore'), icon: <History />, loading: jobs.running(b.kind === 'full' ? 'backup.full_restore' : 'backup.restore', { file: b.file }), hidden: b.kind === 'panel' || gone, onClick: () => (b.kind === 'full' ? setFullRestore(b) : (setInto(''), setRestoring(b))) },
                            { label: t('Delete'), icon: <Trash2 />, danger: true, onClick: () => setDeleting(b) },
                          ]}
                        />
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </Table>
          )}
          {data.backups.some((b) => noTarget(b.kind)) && (
            <p className="border-t border-border px-5 py-3 text-xs text-muted">
              {t('To restore panel data only, run this on the server. A full server backup works too.')} <span className="font-mono">{t('kitepanel restore <file>')}</span>
            </p>
          )}
        </Card>
      ) : (
        <Card>
          {data.schedules.length === 0 ? (
            <EmptyState
              icon={<CalendarClock className="size-6" />}
              title={t('No schedules')}
              description={t('Back up websites, databases or the panel automatically and keep only the newest copies.')}
              action={
                <Button icon={<Plus className="size-4" />} onClick={() => setEditing('new')}>
                  {t('Add schedule')}
                </Button>
              }
            />
          ) : (
            <Table>
              <thead>
                <tr>
                  <th>{t('Target')}</th>
                  <th className="hidden sm:table-cell">{t('When')}</th>
                  <th className="hidden md:table-cell">{t('Keep')}</th>
                  <th className="hidden md:table-cell">{t('Last run')}</th>
                  <th className="w-px" aria-label={t('Actions')} />
                </tr>
              </thead>
              <tbody>
                {data.schedules.map((s) => {
                  const Icon = kindIcon[s.kind]
                  return (
                    <tr key={s.id} {...rowProps(() => setEditing(s))}>
                      <td>
                        <div className="flex items-center gap-2.5">
                          <Icon className="size-4 shrink-0 text-muted" aria-label={tt(kindLabel[s.kind])} />
                          <span className="font-medium">{targetLabel(data, s.kind, s.target_id, tt('(deleted)'))}</span>
                          {!s.enabled && <Badge>{t('paused')}</Badge>}
                        </div>
                        <div className="mt-0.5 pl-[26px] text-xs text-muted sm:hidden">
                          {s.frequency === 'daily' ? t('Daily') : t('Weekly, {v0}', { v0: tt(weekdays[s.weekday].slice(0, 3)) })} {t('at {hh} · keep {keep}', { hh: hh(s.hour), keep: s.keep })}
                        </div>
                      </td>
                      <td className="hidden text-muted sm:table-cell">
                        {s.frequency === 'daily' ? t('Daily') : t('Weekly, {v0}', { v0: tt(weekdays[s.weekday].slice(0, 3)) })} {t('at {hh}', { hh: hh(s.hour) })}
                      </td>
                      <td className="hidden text-muted md:table-cell">{t('{keep} newest', { keep: s.keep })}</td>
                      <td className="hidden text-muted md:table-cell">{s.last_run ? ago(s.last_run) : t('Not yet')}</td>
                      <td>
                        <ActionMenu
                          items={[
                            {
                              label: t('Run now'),
                              icon: <Play />,
                              loading: backingUp(jobs, s.kind, s.target_id),
                              onClick: async () => {
                                try {
                                  const r = await lock.startBackup({ kind: s.kind, target_id: s.target_id, format: s.format })
                                  if (r) jobs.track(r)
                                  else toast('ok', t('Panel backup created'))
                                  reload()
                                } catch (e) {
                                  toast('danger', errorMessage(e))
                                }
                              },
                            },
                            { label: t('Edit'), icon: <Pencil />, onClick: () => setEditing(s) },
                            { label: t('Delete'), icon: <Trash2 />, danger: true, onClick: () => setUnscheduling(s) },
                          ]}
                        />
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </Table>
          )}
        </Card>
      )}

      {uploading && (
        <UploadBackup
          data={data}
          onClose={() => setUploading(false)}
          onDone={(file) => {
            setUploading(false)
            toast('ok', t('Uploaded as {file}', { file }))
            reload()
          }}
        />
      )}
      {running && (
        <RunBackup
          data={data}
          jobs={jobs}
          onClose={() => setRunning(false)}
          onDone={(job) => {
            setRunning(false)
            if (job) jobs.track(job)
            else toast('ok', t('Panel backup created'))
            reload()
          }}
        />
      )}
      {editing && (
        <EditSchedule
          data={data}
          initial={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            setTab('schedules')
            toast('ok', t('Schedule saved'))
            reload()
          }}
        />
      )}
      <ConfirmModal
        open={!!restoring}
        danger
        title={t('Restore {v0} from this backup?', { v0: restoring?.kind === 'site' ? restoring?.name : t('database') })}
        message={
          restoring?.kind === 'site' ? (
            <div className="space-y-3">
              <p>{t('The website\'s current files are replaced by the backup from {dateTime}. A backup of the current files is made first.', { dateTime: dateTime(restoring?.time) })}</p>
              <Field label={t('Restore into')} htmlFor="restore-into">
                <Select id="restore-into" value={into} onChange={(e) => setInto(e.target.value)}>
                  <option value="">{t('The whole website folder (a KitePanel backup)')}</option>
                  <option value="docroot">{t('The document root only (website files from another host)')}</option>
                </Select>
              </Field>
              {into === 'docroot' && <p className="text-xs text-muted">{t('If the archive holds one top folder (for example public_html/), its contents are used. Logs and panel folders are kept.')}</p>}
            </div>
          ) : (
            <div className="space-y-3">
              <p>{t('All tables of the database are replaced by the backup from {dateTime}. A backup of the current contents is made first.', { dateTime: dateTime(restoring?.time ?? 0) })}</p>
              <p className="text-xs text-muted">{t('The backup is loaded as the database\'s own user, so it cannot change other databases.')}</p>
              {data.databases.find((d) => d.id === restoring?.target_id)?.login === false && (
                <Alert tone="warn">{t('The panel does not hold this database\'s password. Reset it in Databases first; the restore signs in with it.')}</Alert>
              )}
            </div>
          )
        }
        confirmLabel={t('Restore')}
        onClose={() => setRestoring(null)}
        onConfirm={async () => {
          try {
            const j = await api.post<Job>('/backups/restore', { kind: restoring!.kind, target_id: restoring!.target_id, file: restoring!.file, into: restoring!.kind === 'site' ? into : '' })
            onRestore(j)
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <ConfirmModal
        open={!!deleting}
        danger
        title={t('Delete this backup?')}
        message={deleting?.file ?? ''}
        confirmLabel={t('Delete backup')}
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            await api.post('/backups/delete', { kind: deleting!.kind, name: deleting!.name, file: deleting!.file })
            toast('ok', t('Backup deleted'))
            reload()
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <ConfirmModal
        open={!!unscheduling}
        danger
        title={t('Delete this schedule?')}
        message={t('Existing backups are kept.')}
        confirmLabel={t('Delete schedule')}
        onClose={() => setUnscheduling(null)}
        onConfirm={async () => {
          try {
            await api.del(`/backups/schedules/${unscheduling!.id}`)
            toast('ok', t('Schedule deleted'))
            reload()
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      {fullRestore && (
        <FullRestore
          backup={fullRestore}
          onClose={() => setFullRestore(null)}
          onStarted={(j) => {
            setFullRestore(null)
            onRestore(j)
          }}
        />
      )}
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}

const fullParts = [
  { id: 'sites', label: 'Website files', hint: 'Each website folder is replaced, extracted as the website\'s own user.' },
  { id: 'databases', label: 'Databases', hint: 'Missing databases and their users are created again; existing ones get exactly the contents of the backup.' },
  { id: 'mail', label: 'Mail', hint: 'Mail domains, mailboxes with their mail, forwarders and DKIM keys, when the backup has them.' },
  { id: 'configs', label: 'Server configs', hint: 'Nginx and PHP-FPM site configs, App Store settings, SSL certificates, cron, app services, SSH/FTP/Fail2ban/firewall rules.' },
  { id: 'panel', label: 'Panel data', hint: 'Users, settings, websites list and history of the panel. It restarts, and everyone signs in again with the users and passwords of the backup.' },
] as const

/** Restores chosen parts of a full server backup; asks the user to type RESTORE first. */
function FullRestore({ backup, onClose, onStarted }: { backup: BackupFile; onClose: () => void; onStarted: (j: Job) => void }) {
  const t = useT()
  const toast = useToast()
  const { me } = useAuth()
  const choices = fullParts.filter((p) => p.id !== 'panel' || me?.user.role === 'owner')
  const [parts, setParts] = useState<string[]>(choices.map((p) => p.id))
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      onStarted(await api.post<Job>('/backups/restore', { kind: 'full', file: backup.file, parts }))
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      title={t('Restore full server backup')}
      description={`${backup.file} · ${bytes(backup.size)} · ${dateTime(backup.time)}`}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button variant="danger" loading={busy} disabled={!parts.length || confirm !== 'RESTORE'} onClick={submit}>
            {t('Restore')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Alert tone="warn">{t('Current files, tables and configs are overwritten. Make a fresh full backup first if you might need them.')}</Alert>
        <fieldset className="space-y-1">
          <legend className="mb-1 text-[13px] font-medium text-fg">{t('What to restore')}</legend>
          {choices.map((p) => (
            <Checkbox
              key={p.id}
              label={tt(p.label)}
              description={tt(p.hint)}
              checked={parts.includes(p.id)}
              onChange={(e) => setParts((x) => (e.target.checked ? [...x, p.id] : x.filter((y) => y !== p.id)))}
            />
          ))}
        </fieldset>
        <p className="text-xs text-muted">
          {t('The backup is checked first; a damaged one changes nothing. FTP passwords are not stored, so set them again when the logins are new here.')}
        </p>
        <Field label={t('Type "RESTORE" to confirm')} htmlFor="full-confirm">
          <Input id="full-confirm" autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
      </div>
    </Modal>
  )
}
