import { useState } from 'react'
import { Upload } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi } from '../lib/hooks'
import { includeAll, includeFor, isSiteBundle, noTarget, type BackupData, type BackupFile, type Include, type Kind } from '../lib/backup'
import { uploadBackupFile, type UploadedBackup } from '../lib/backupupload'
import { bytes, dateTime } from '../lib/format'
import { tt, useT } from '../lib/i18n'
import type { Job } from '../lib/types'
import { domainError } from '../lib/validate'
import { useBackupLock } from './backuplock'
import type { OpenJobs } from './jobs'
import { Alert, Button, Checkbox, Field, Input, Modal, Select, useToast } from './ui'

export const backingUp = (jobs: OpenJobs, kind: Kind, target: string) =>
  kind === 'full' ? jobs.running('backup.full') : jobs.running('backup.run', { kind, target }) || jobs.running('backup.site', { kind, target })

/** The website or database a backup is made of; databases are backed up with their website. */
export function WhatPicker({ data, kind, target, onKind, onTarget, idPrefix }: { data: BackupData; kind: Kind; target: string; onKind: (k: Kind) => void; onTarget: (id: string) => void; idPrefix: string }) {
  const t = useT()
  return (
    <>
      <Field label={t('What')} htmlFor={`${idPrefix}-kind`}>
        <Select id={`${idPrefix}-kind`} value={kind} onChange={(e) => onKind(e.target.value as Kind)}>
          <option value="full">{t('Full')}</option>
          <option value="site">{t('Website')}</option>
          <option value="panel">{t('Panel data')}</option>
        </Select>
      </Field>
      {kind === 'site' && (
        <Field label={t('Website')} htmlFor={`${idPrefix}-target`}>
          <Select id={`${idPrefix}-target`} value={target} onChange={(e) => onTarget(e.target.value)} disabled={!data.sites.length}>
            {!data.sites.length && <option value="">{t('Nothing to back up yet')}</option>}
            {data.sites.map((x) => (
              <option key={x.id} value={x.id}>
                {x.label}
              </option>
            ))}
          </Select>
        </Field>
      )}
    </>
  )
}

/** What a website backup holds besides the files, and its format when that is nothing. */
export function SiteOptions({ data, target, include, format, onInclude, onFormat, idPrefix }: { data: BackupData; target: string; include: Include; format: string; onInclude: (i: Include) => void; onFormat: (f: string) => void; idPrefix: string }) {
  const t = useT()
  const site = data.sites.find((x) => x.id === target)
  if (!site) return null
  const own = data.databases.filter((d) => d.site_id === target)
  const loose = data.databases.filter((d) => !d.site_id)
  const more = include.more ?? []
  return (
    <>
      <fieldset className="space-y-1">
        <legend className="mb-1 text-[13px] font-medium text-fg">{t('Also back up')}</legend>
        <Checkbox
          label={t('Databases of this website')}
          description={own.length ? own.map((d) => d.label).join(', ') : t('No database is linked to this website.')}
          checked={include.databases}
          onChange={(e) => onInclude({ ...include, databases: e.target.checked })}
        />
        <Checkbox
          label={t('Website settings')}
          description={t('Cron jobs, FTP/SFTP logins, WAF settings and backup schedules.')}
          checked={include.settings}
          onChange={(e) => onInclude({ ...include, settings: e.target.checked })}
        />
        {site.ssl && <Checkbox label={t('SSL certificate')} checked={include.ssl} onChange={(e) => onInclude({ ...include, ssl: e.target.checked })} />}
        {site.docker && (
          <Checkbox label={t('Docker volumes')} description={t('The containers stop for a moment while their data is copied.')} checked={include.volumes} onChange={(e) => onInclude({ ...include, volumes: e.target.checked })} />
        )}
      </fieldset>
      {loose.length > 0 && (
        <fieldset>
          <legend className="mb-1 text-[13px] font-medium text-fg">{t('Databases linked to no website')}</legend>
          <p className="mb-1 text-xs text-muted">{t('Tick the ones this website uses.')}</p>
          <div className="max-h-40 space-y-1 overflow-y-auto">
            {loose.map((d) => (
              <Checkbox
                key={d.id}
                label={d.label}
                checked={more.includes(d.id)}
                onChange={(e) => onInclude({ ...include, more: e.target.checked ? [...more, d.id] : more.filter((x) => x !== d.id) })}
              />
            ))}
          </div>
        </fieldset>
      )}
      {includeFor(include, site) ? (
        <p className="text-xs text-muted">{t('Everything ticked is kept in one file. A restore brings it all back, also after the website was deleted.')}</p>
      ) : (
        <Field label={t('Format')} htmlFor={`${idPrefix}-format`} hint={t('Only the files of the website, except tmp/.')}>
          <Select id={`${idPrefix}-format`} value={format} onChange={(e) => onFormat(e.target.value)}>
            <option value="">.tar.gz</option>
            <option value="zip">.zip</option>
          </Select>
        </Field>
      )}
    </>
  )
}

export function RunBackup({ data, jobs, onClose, onDone }: { data: BackupData; jobs: OpenJobs; onClose: () => void; onDone: (job: Job | null) => void }) {
  const t = useT()
  const toast = useToast()
  const { startBackup } = useBackupLock()
  const [kind, setKind] = useState<Kind>('full')
  const [target, setTarget] = useState('')
  const [include, setInclude] = useState(includeAll)
  const [format, setFormat] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const chosen = kind === 'site' ? target || data.sites[0]?.id || '' : ''
  const submit = async () => {
    setBusy(true)
    setError('')
    const inc = kind === 'site' ? includeFor(include, data.sites.find((x) => x.id === chosen)) : null
    try {
      onDone(await startBackup({ kind, target_id: chosen, format: kind === 'site' && !inc ? format : '', include: inc }))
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
        <WhatPicker data={data} kind={kind} target={chosen} onKind={setKind} onTarget={(id) => (setTarget(id), setInclude({ ...include, more: [] }))} idPrefix="run" />
        {kind === 'site' ? (
          <SiteOptions data={data} target={chosen} include={include} format={format} onInclude={setInclude} onFormat={setFormat} idPrefix="run" />
        ) : (
          <p className="text-xs text-muted">
            {kind === 'full'
              ? t('Every website, every database with its user, the panel data and the server configs KitePanel manages, in one archive. Needs free disk space about the size of your websites.')
              : t('A snapshot of the panel database and its encryption key. Keep it as safe as a password.')}
          </p>
        )}
      </div>
    </Modal>
  )
}

/** Uploads a backup: only the file is asked for, what it is a backup of is found out from it. */
export function UploadBackup({ root, onClose, onDone }: { root: string; onClose: () => void; onDone: (b: UploadedBackup) => void }) {
  const t = useT()
  const toast = useToast()
  const [file, setFile] = useState<File | null>(null)
  const [sent, setSent] = useState(-1)
  const [error, setError] = useState('')
  const busy = sent >= 0
  const submit = async () => {
    if (!file) return
    setError('')
    setSent(0)
    try {
      onDone(await uploadBackupFile(file, setSent))
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
      setSent(-1)
    }
  }
  const pct = file && file.size > 0 ? Math.round((Math.max(sent, 0) / file.size) * 100) : 0
  return (
    <Modal
      open
      onClose={busy ? () => {} : onClose}
      title={t('Upload backup')}
      description={t('Choose the file. The panel finds out what it is a backup of and lists it, ready to restore, also when the website or database was deleted.')}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!file} icon={<Upload className="size-4" />} onClick={submit}>
            {t('Upload')}
          </Button>
        </>
      }
    >
      <fieldset disabled={busy} className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={t('File')} htmlFor="up-file" hint={t('A KitePanel or Plesk backup, website files (.tar.gz or .zip) or a database dump (.sql, .sql.gz or .dump).')}>
          <Input id="up-file" type="file" accept=".tar,.gz,.tgz,.zip,.sql,.dump" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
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
        <p className="text-xs text-muted">{t('Large files upload faster from the old server with: rsync -avP server_*.tar.gz root@NEW-SERVER:{root}/full/server/', { root })}</p>
      </fieldset>
    </Modal>
  )
}

const NEW = 'new' // makes the deleted website or database again

/** Restores a website or database backup, also when that was deleted since. */
export function RestoreBackup({ backup: b, data, onClose, onStarted }: { backup: BackupFile; data: BackupData; onClose: () => void; onStarted: (j: Job) => void }) {
  const t = useT()
  const toast = useToast()
  const bundle = isSiteBundle(b)
  const site = b.kind === 'site'
  const engine = b.name.split('-')[0]
  const canMake = !site || !domainError(b.name)
  const others = site ? data.sites : data.databases.filter((d) => d.engine === engine)
  const [target, setTarget] = useState(b.target_id || (canMake ? NEW : (others[0]?.id ?? '')))
  const [into, setInto] = useState(canMake ? '' : 'docroot')
  const [parts, setParts] = useState(['sites', 'databases'])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const fresh = target === NEW
  const login = useApi<{ source: string; username: string; domain: string }>(!site && !b.target_id ? `/backups/login?${new URLSearchParams({ name: b.name })}` : null)
  const dbs = b.contents?.databases ?? []
  const label = site ? b.name : b.name.slice(engine.length + 1)
  const chosenParts = parts.filter((p) => p === 'sites' || dbs.length)
  const time = dateTime(b.time)
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      onStarted(
        await api.post<Job>('/backups/restore', {
          kind: b.kind,
          name: b.name,
          file: b.file,
          target_id: fresh || bundle ? '' : target,
          into: site && !bundle && !fresh ? into : '',
          parts: bundle ? chosenParts : [],
        }),
      )
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  const part = (id: string, text: string, hint: string) => (
    <Checkbox label={text} description={hint} checked={parts.includes(id)} onChange={(e) => setParts((x) => (e.target.checked ? [...x, id] : x.filter((y) => y !== id)))} />
  )
  return (
    <Modal
      open
      onClose={busy ? () => {} : onClose}
      title={t('Restore {v0} from this backup?', { v0: label })}
      description={`${b.file} · ${bytes(b.size)} · ${time}`}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button variant="danger" loading={busy} disabled={bundle ? !chosenParts.length : !target} onClick={submit}>
            {t('Restore')}
          </Button>
        </>
      }
    >
      <div className="space-y-4 text-sm">
        {error && <Alert>{error}</Alert>}
        {bundle ? (
          <>
            <p>
              {b.target_id
                ? t('The current files and databases are replaced by the backup. A backup of them is made first.')
                : t('The website was deleted. It is made again with its settings, files and databases, and then runs as before.')}
            </p>
            {b.uploaded && <Alert tone="warn">{t('Only restore a file you trust: its databases are loaded with full rights.')}</Alert>}
            {dbs.length > 0 && (
              <fieldset className="space-y-1">
                <legend className="mb-1 text-[13px] font-medium text-fg">{t('What to restore')}</legend>
                {part('sites', t('Website'), t('Files, and the settings and SSL certificate in the backup that are missing here.'))}
                {part('databases', t('Databases'), dbs.join(', '))}
              </fieldset>
            )}
          </>
        ) : (
          <>
            {(!b.target_id || b.uploaded) && (
              <Field label={t('Restore into')} htmlFor="restore-target">
                <Select id="restore-target" value={target} onChange={(e) => setTarget(e.target.value)}>
                  {!b.target_id && canMake && <option value={NEW}>{t('{name} (made again)', { name: label })}</option>}
                  {others.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.label}
                    </option>
                  ))}
                </Select>
              </Field>
            )}
            {!target && <Alert tone="warn">{t('The file does not say which website it is of. Create the website first, then restore into it.')}</Alert>}
            {site && target && !fresh && b.uploaded && (
              <Field label={t('Folder')} htmlFor="restore-into" hint={into ? t('If the archive holds one top folder (for example public_html/), its contents are used. Logs and panel folders are kept.') : undefined}>
                <Select id="restore-into" value={into} onChange={(e) => setInto(e.target.value)}>
                  <option value="">{t('The whole website folder (a KitePanel backup)')}</option>
                  <option value="docroot">{t('The document root only (website files from another host)')}</option>
                </Select>
              </Field>
            )}
            {fresh && site && <p>{t('The website was deleted. It is made again as a PHP website with these files. This backup holds no databases or settings.')}</p>}
            {fresh && !site && login.data && <NewDatabaseNote login={login.data} />}
            {!fresh && target && site && <p>{t('The website\'s current files are replaced by the backup from {dateTime}. A backup of the current files is made first.', { dateTime: time })}</p>}
            {!fresh && target && !site && (
              <>
                <p>{t('All tables of the database are replaced by the backup from {dateTime}. A backup of the current contents is made first.', { dateTime: time })}</p>
                <p className="text-xs text-muted">{t('The backup is loaded as the database\'s own user, so it cannot change other databases.')}</p>
                {data.databases.find((d) => d.id === target)?.login === false && (
                  <Alert tone="warn">{t('The panel does not hold this database\'s password. Reset it in Databases first; the restore signs in with it.')}</Alert>
                )}
              </>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}

/** Which login a deleted database comes back with. */
function NewDatabaseNote({ login }: { login: { source: string; username: string; domain: string } }) {
  if (!login.source)
    return (
      <Alert tone="warn">
        {tt('The database was deleted and its old login is not known here. It is made again with a new user and password: see them in Databases afterwards and put them in the configuration of the website that uses it.')}
      </Alert>
    )
  return (
    <p>
      {login.domain
        ? tt('The database was deleted. It is made again with the login {domain} uses ({user}), so the website works again right away.', { domain: login.domain, user: login.username })
        : tt('The database was deleted. It is made again with its old login ({user}), so what used it works again right away.', { user: login.username })}
    </p>
  )
}
