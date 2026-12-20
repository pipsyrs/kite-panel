import { useId, useState } from 'react'
import { CloudDownload, PlugZap, RefreshCw, Save, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi, useSavedForm } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { bytes, dateTime } from '../lib/format'
import type { Job } from '../lib/types'
import type { OpenJobs } from './jobs'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, EmptyState, Field, Input, Loading, Table, useConfirm, useToast } from './ui'

interface OffsiteSettings {
  enabled: boolean
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key: string
  secret_key?: string
  path_style: boolean
  passphrase?: string
  keep: number
  configured: boolean
  secret_key_set: boolean
  passphrase_set: boolean
  clear_passphrase?: boolean
}

interface RemoteBackup {
  kind: 'site' | 'database' | 'full'
  name: string
  file: string
  size: number
  time: number
  encrypted: boolean
}

const presets = [
  { label: 'Amazon S3', endpoint: 's3.eu-central-1.amazonaws.com', region: 'eu-central-1', path: false },
  { label: 'Cloudflare R2', endpoint: '<account-id>.r2.cloudflarestorage.com', region: 'auto', path: true },
  { label: 'Backblaze B2', endpoint: 's3.us-west-004.backblazeb2.com', region: 'us-west-004', path: false },
  { label: 'Wasabi', endpoint: 's3.eu-central-1.wasabisys.com', region: 'eu-central-1', path: false },
]

/** Off-site storage settings and the copies kept there. */
export function OffsiteTab({ jobs, onJob }: { jobs: OpenJobs; onJob: (j: Job) => void }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const res = useApi<OffsiteSettings>('/backups/offsite')
  const [f, setF] = useState<OffsiteSettings | null>(null)
  const [busy, setBusy] = useState('')
  const [files, setFiles] = useState<RemoteBackup[] | null>(null)
  const [listErr, setListErr] = useState('')
  const id = useId()

  const saved = useSavedForm(res.data, (d) => setF({ ...d, secret_key: '', passphrase: '' }))

  if (!f) return res.error ? <Alert>{res.error}</Alert> : <Loading />
  const set = (p: Partial<OffsiteSettings>) => setF({ ...f, ...p })

  const run = async (what: 'save' | 'test') => {
    setBusy(what)
    try {
      if (what === 'test') {
        await api.post('/backups/offsite/test', f)
        toast('ok', t('Connected: a test file was written and deleted.'))
      } else {
        await api.put('/backups/offsite', f)
        toast('ok', t('Off-site storage saved'))
        saved()
        res.reload()
      }
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }

  const list = async () => {
    setBusy('list')
    setListErr('')
    try {
      setFiles(await api.get<RemoteBackup[]>('/backups/offsite/files'))
    } catch (e) {
      setListErr(errorMessage(e))
    } finally {
      setBusy('')
    }
  }

  const fetchBack = async (b: RemoteBackup) => {
    setBusy(b.file)
    try {
      const job = await api.post<Job>('/backups/offsite/fetch', { kind: b.kind, name: b.name, file: b.file })
      onJob(job)
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }

  const remove = async () => {
    const ok = await confirm({
      title: t('Remove off-site storage?'),
      message: t('New backups stay on this server only. Copies already in the bucket are not deleted.'),
      confirmLabel: t('Remove'),
      danger: true,
    })
    if (!ok) return
    try {
      await api.del('/backups/offsite')
      setFiles(null)
      res.reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }

  return (
    <div className="space-y-5">
      <Card>
        <CardHeader
          title={t('Off-site storage')}
          description={t('Copy every new backup to S3-compatible storage, so a lost or broken server does not take the backups with it.')}
          actions={
            res.data?.configured && (
              <Button variant="ghost" icon={<Trash2 className="size-4" />} onClick={remove}>
                {t('Remove')}
              </Button>
            )
          }
        />
        <div className="space-y-4 p-5">
          <div className="flex flex-wrap gap-1.5" role="group" aria-label={t('Fill in for')}>
            {presets.map((p) => (
              <Button key={p.label} size="sm" variant="secondary" onClick={() => set({ endpoint: p.endpoint, region: p.region, path_style: p.path })}>
                {p.label}
              </Button>
            ))}
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t('Endpoint')} hint={t('Host name only; the connection always uses HTTPS.')} htmlFor={`${id}-ep`}>
              <Input id={`${id}-ep`} className="font-mono" value={f.endpoint} onChange={(e) => set({ endpoint: e.target.value })} placeholder="s3.eu-central-1.amazonaws.com" />
            </Field>
            <Field label={t('Region')} htmlFor={`${id}-region`}>
              <Input id={`${id}-region`} className="font-mono" value={f.region} onChange={(e) => set({ region: e.target.value })} placeholder="auto" />
            </Field>
            <Field label={t('Bucket')} htmlFor={`${id}-bucket`}>
              <Input id={`${id}-bucket`} className="font-mono" value={f.bucket} onChange={(e) => set({ bucket: e.target.value })} />
            </Field>
            <Field label={t('Folder in the bucket')} hint={t('Optional, for example the server name.')} htmlFor={`${id}-prefix`}>
              <Input id={`${id}-prefix`} className="font-mono" value={f.prefix} onChange={(e) => set({ prefix: e.target.value })} />
            </Field>
            <Field label={t('Access key ID')} htmlFor={`${id}-ak`}>
              <Input id={`${id}-ak`} className="font-mono" value={f.access_key} onChange={(e) => set({ access_key: e.target.value })} autoComplete="off" />
            </Field>
            <Field label={t('Secret access key')} hint={f.secret_key_set ? t('Saved. Leave empty to keep it.') : undefined} htmlFor={`${id}-sk`}>
              <Input id={`${id}-sk`} type="password" value={f.secret_key ?? ''} onChange={(e) => set({ secret_key: e.target.value })} autoComplete="new-password" />
            </Field>
            <Field
              label={t('Encryption passphrase')}
              hint={f.passphrase_set ? t('Saved. Leave empty to keep it.') : t('12+ characters. Backups are encrypted (AES-256) before they leave the server. Keep the passphrase somewhere safe: without it the copies cannot be restored.')}
              htmlFor={`${id}-pass`}
            >
              <Input id={`${id}-pass`} type="password" value={f.passphrase ?? ''} onChange={(e) => set({ passphrase: e.target.value, clear_passphrase: false })} autoComplete="new-password" />
            </Field>
            <Field label={t('Copies to keep per backup')} hint={t('0 keeps every copy. Uploaded backups are never removed.')} htmlFor={`${id}-keep`}>
              <Input id={`${id}-keep`} type="number" min={0} max={1000} value={f.keep} onChange={(e) => set({ keep: Math.max(0, Math.floor(Number(e.target.value)) || 0) })} />
            </Field>
          </div>
          <div className="space-y-1">
            <Checkbox label={t('Path-style addresses')} description={t('Needed by MinIO and some other services.')} checked={f.path_style} onChange={(e) => set({ path_style: e.target.checked })} />
            {f.passphrase_set && (
              <Checkbox
                label={t('Stop encrypting new copies')}
                checked={!!f.clear_passphrase}
                onChange={(e) => set({ clear_passphrase: e.target.checked, passphrase: '' })}
              />
            )}
            <Checkbox label={t('Copy every new backup')} description={t('Manual and scheduled backups of websites, databases and the full server.')} checked={f.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
          </div>
          {!f.passphrase_set && !f.passphrase && <Alert tone="warn">{t('Without a passphrase the copies are stored unencrypted: anyone with access to the bucket can read your files and databases.')}</Alert>}
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="secondary" icon={<PlugZap className="size-4" />} loading={busy === 'test'} disabled={!!busy} onClick={() => run('test')}>
              {t('Test connection')}
            </Button>
            <Button icon={<Save className="size-4" />} loading={busy === 'save'} disabled={!!busy} onClick={() => run('save')}>
              {t('Save')}
            </Button>
          </div>
        </div>
      </Card>

      {res.data?.configured && (
        <Card>
          <CardHeader
            title={t('Copies in the bucket')}
            description={t('Download a copy back to this server, then restore it from the Backups tab. Encrypted copies are decrypted on the way.')}
            actions={
              <Button variant="secondary" icon={<RefreshCw className="size-4" />} loading={busy === 'list'} disabled={!!busy} onClick={list}>
                {files ? t('Refresh') : t('Show copies')}
              </Button>
            }
          />
          {listErr && (
            <div className="p-5">
              <Alert>{listErr}</Alert>
            </div>
          )}
          {files && files.length === 0 && <EmptyState icon={<CloudDownload className="size-6" />} title={t('No copies yet')} description={t('New backups appear here once they are copied.')} />}
          {files && files.length > 0 && (
            <Table>
              <thead>
                <tr>
                  <th>{t('Backup')}</th>
                  <th>{t('Size')}</th>
                  <th>{t('Date')}</th>
                  <th className="w-px" />
                </tr>
              </thead>
              <tbody>
                {files.map((b) => (
                  <tr key={`${b.kind}/${b.name}/${b.file}`}>
                    <td>
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-mono text-[13px] break-all">{b.file}</span>
                        {b.encrypted && <Badge tone="ok">{t('Encrypted')}</Badge>}
                      </div>
                    </td>
                    <td className="whitespace-nowrap tabular-nums">{bytes(b.size)}</td>
                    <td className="whitespace-nowrap">{dateTime(b.time)}</td>
                    <td>
                      <Button size="sm" variant="secondary" icon={<CloudDownload className="size-4" />} loading={busy === b.file || jobs.running('backup.fetch', { kind: b.kind, name: b.name, file: b.file })} disabled={!!busy} onClick={() => fetchBack(b)}>
                        {t('Download to server')}
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </Card>
      )}
    </div>
  )
}
