import { useCallback, useState } from 'react'
import { useNavigate } from 'react-router'
import { FileArchive, Trash2, Upload } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi, usePollWhile } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { bytes, dateTime } from '../lib/format'
import { holdPage } from '../lib/page'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, ConfirmModal, EmptyState, Field, Input, Loading, Table, useToast } from './ui'

interface PleskFile {
  file: string
  size: number
  time: number
  scanned: boolean
  scanning: boolean
}
interface PleskDatabase {
  name: string
  engine: string
  user?: string
  dumps?: { path: string }[]
}
interface PleskDomain {
  name: string
  www_root?: string
  files?: { path: string }[]
  databases?: PleskDatabase[]
  manual?: Record<string, number>
}
interface ScanReply {
  scanning: boolean
  scan?: { domains: PleskDomain[]; warnings?: string[] }
  existing?: string[]
  engines?: Record<string, boolean>
  php?: string
}
interface ImportResult {
  domain: string
  site_id?: string
  error?: string
}

const chunk = 2 << 20

function randomID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('')
}

/** Import websites and databases from a Plesk backup; the rest is listed to set up by hand. */
export function PleskTab() {
  const t = useT()
  const toast = useToast()
  const list = useApi<{ files: PleskFile[] }>('/plesk')
  const [open, setOpen] = useState<string | null>(null)
  const [deleting, setDeleting] = useState<string | null>(null)
  const [file, setFile] = useState<File | null>(null)
  const [sent, setSent] = useState(-1)
  const upload = async () => {
    if (!file) return
    setSent(0)
    const release = holdPage()
    const id = randomID()
    try {
      let res: { file?: string } = {}
      for (let off = 0; off < file.size || off === 0; ) {
        const end = Math.min(off + chunk, file.size)
        const done = end >= file.size
        const q = new URLSearchParams({ kind: 'plesk', id, offset: String(off), size: String(file.size), done: done ? '1' : '0' })
        res = await api.upload<{ file?: string }>(`/backups/upload?${q}`, file.slice(off, end))
        setSent(end)
        if (done) break
        off = end
      }
      setFile(null)
      list.reload()
      if (res.file) setOpen(res.file)
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setSent(-1)
      release()
    }
  }
  const busy = sent >= 0
  const pct = file && file.size > 0 ? Math.round((Math.max(sent, 0) / file.size) * 100) : 0
  if (open) return <PleskImport file={open} onBack={() => (setOpen(null), list.reload())} />
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader title={t('Import from Plesk')} description={t('Upload a backup made in Plesk (Backup Manager → Download, one .tar file without a password). Websites, their files and databases are imported; mail, DNS, cron jobs, FTP accounts and certificates are listed for you to set up again.')} />
        <div className="flex flex-wrap items-end gap-3 p-5">
          <Field label={t('Plesk backup')} htmlFor="plesk-file">
            <Input id="plesk-file" type="file" accept=".tar,.tgz,.tar.gz" disabled={busy} onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
          </Field>
          <Button icon={<Upload className="size-4" />} loading={busy} disabled={!file} onClick={upload}>
            {busy ? `${pct}%` : t('Upload')}
          </Button>
        </div>
      </Card>
      <Card>
        {list.loading && !list.data ? (
          <Loading />
        ) : !list.data?.files.length ? (
          <EmptyState icon={<FileArchive className="size-6" />} title={t('No Plesk backups uploaded')} description={t('Uploaded backups are kept in the backup folder until you delete them.')} />
        ) : (
          <Table>
            <thead>
              <tr>
                <th>{t('File')}</th>
                <th>{t('Size')}</th>
                <th className="hidden md:table-cell">{t('Uploaded')}</th>
                <th className="w-px" aria-label={t('Actions')} />
              </tr>
            </thead>
            <tbody>
              {list.data.files.map((f) => (
                <tr key={f.file}>
                  <td className="font-mono text-[13px]">{f.file}</td>
                  <td className="text-muted">{bytes(f.size)}</td>
                  <td className="hidden text-muted md:table-cell">{dateTime(f.time)}</td>
                  <td>
                    <div className="flex justify-end gap-2">
                      <Button size="sm" variant="secondary" onClick={() => setOpen(f.file)}>
                        {t('Import…')}
                      </Button>
                      <Button size="sm" variant="ghost" className="hover:text-danger-text" icon={<Trash2 className="size-3.5" />} onClick={() => setDeleting(f.file)} aria-label={t('Delete {file}', { file: f.file })} />
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      <ConfirmModal
        open={!!deleting}
        title={t('Delete {file}?', { file: deleting })}
        message={t('The uploaded Plesk backup is removed from this server. Websites already imported stay.')}
        confirmLabel={t('Delete')}
        danger
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            await api.del(`/plesk/${deleting}`)
            toast('ok', t('Deleted'))
            list.reload()
          } catch (e) {
            toast('danger', errorMessage(e))
          }
          setDeleting(null)
        }}
      />
    </div>
  )
}

const manualLabel: Record<string, string> = {
  mailboxes: 'Mailboxes',
  dns_records: 'DNS records',
  ftp_accounts: 'FTP accounts',
  cron_jobs: 'Cron jobs',
  certificates: 'SSL certificates',
  subdomains: 'Subdomains',
  additional_domains: 'Additional domains',
  domain_aliases: 'Domain aliases',
  protected_folders: 'Protected folders',
  mailing_lists: 'Mailing lists',
}

function PleskImport({ file, onBack }: { file: string; onBack: () => void }) {
  const t = useT()
  const toast = useToast()
  const navigate = useNavigate()
  const res = useApi<ScanReply>(`/plesk/${file}`)
  const reload = res.reload
  usePollWhile(!!res.data?.scanning, useCallback(() => reload(), [reload]))
  const [picked, setPicked] = useState<string[]>([])
  const [withDb, setWithDb] = useState(true)
  const [ssl, setSsl] = useState(false)
  const [busy, setBusy] = useState(false)
  const [results, setResults] = useState<ImportResult[] | null>(null)
  if (res.loading && !res.data) return <Loading />
  if (!res.data) return <Alert>{res.error ?? t('Could not read the backup')}</Alert>
  const d = res.data
  const header = (
    <div className="mb-4 flex items-center justify-between gap-3">
      <h2 className="font-mono text-sm">{file}</h2>
      <Button size="sm" variant="secondary" onClick={onBack}>
        {t('Back')}
      </Button>
    </div>
  )
  if (d.scanning || !d.scan) {
    return (
      <>
        {header}
        <Card>
          <EmptyState icon={<FileArchive className="size-6" />} title={t('Reading the backup…')} description={t('Large backups take a few minutes. This page updates by itself.')} />
        </Card>
      </>
    )
  }
  const existing = new Set(d.existing ?? [])
  const domains = d.scan.domains
  const importable = domains.filter((x) => !existing.has(x.name))
  const run = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ results: ImportResult[] }>(`/plesk/${file}/import`, { domains: picked.map((name) => ({ name, ssl, databases: withDb })) })
      setResults(r.results)
      toast('ok', t('Import started: follow it on each website\'s Activity tab'))
    } catch (e) {
      const data = (e as { data?: { results?: ImportResult[] } }).data
      if (data?.results) setResults(data.results)
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      {header}
      {d.scan.warnings?.map((w) => (
        <div key={w} className="mb-3">
          <Alert tone="warn">{w}</Alert>
        </div>
      ))}
      {!d.php && <div className="mb-3"><Alert tone="warn">{t('PHP is not installed: websites are imported as static websites. Install PHP from the App Store first for PHP applications.')}</Alert></div>}
      {results && (
        <Card className="mb-4">
          <CardHeader title={t('Import started')} />
          <ul className="space-y-2 p-5 text-sm">
            {results.map((r) => (
              <li key={r.domain} className="flex flex-wrap items-center gap-2">
                <span className="font-medium">{r.domain}</span>
                {r.error ? (
                  <Badge tone="danger">{r.error}</Badge>
                ) : (
                  <Button size="sm" variant="ghost" onClick={() => navigate(`/websites/${r.site_id}?tab=activity`)}>
                    {t('Follow the import')}
                  </Button>
                )}
              </li>
            ))}
          </ul>
        </Card>
      )}
      <Card>
        {domains.length === 0 ? (
          <EmptyState icon={<FileArchive className="size-6" />} title={t('No websites found in this backup')} />
        ) : (
          <Table>
            <thead>
              <tr>
                <th className="w-px">
                  <input
                    type="checkbox"
                    aria-label={t('Select all')}
                    checked={importable.length > 0 && picked.length === importable.length}
                    onChange={(e) => setPicked(e.target.checked ? importable.map((x) => x.name) : [])}
                  />
                </th>
                <th>{t('Domain')}</th>
                <th>{t('Files')}</th>
                <th>{t('Databases')}</th>
                <th>{t('Set up again by hand')}</th>
              </tr>
            </thead>
            <tbody>
              {domains.map((x) => {
                const taken = existing.has(x.name)
                const manual = Object.entries(x.manual ?? {}).filter(([, n]) => n > 0)
                return (
                  <tr key={x.name}>
                    <td>
                      <input
                        type="checkbox"
                        aria-label={x.name}
                        disabled={taken}
                        checked={picked.includes(x.name)}
                        onChange={(e) => setPicked((p) => (e.target.checked ? [...p, x.name] : p.filter((n) => n !== x.name)))}
                      />
                    </td>
                    <td>
                      <span className="font-medium">{x.name}</span>
                      {taken && (
                        <Badge className="ml-2" tone="warn">
                          {t('Website exists')}
                        </Badge>
                      )}
                      {x.www_root && <div className="text-xs text-muted">{t('Document root: {v0}', { v0: x.www_root })}</div>}
                    </td>
                    <td className="text-muted">{x.files?.length ? t('Yes') : t('No')}</td>
                    <td className="text-muted">
                      {x.databases?.length
                        ? x.databases.map((db) => (
                            <div key={db.engine + db.name} className={d.engines?.[db.engine] ? '' : 'line-through'} title={d.engines?.[db.engine] ? undefined : t('{v0} is not installed', { v0: db.engine })}>
                              {db.name} {!db.dumps?.length && <span className="text-xs">({t('no dump')})</span>}
                            </div>
                          ))
                        : '-'}
                    </td>
                    <td className="text-muted">
                      {manual.length ? manual.map(([k, n]) => <div key={k}>{`${n} × ${t(manualLabel[k] ?? k)}`}</div>) : '-'}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </Table>
        )}
        <div className="flex flex-wrap items-center justify-between gap-4 border-t border-border p-5">
          <div className="space-y-2">
            <Checkbox label={t('Import the databases')} description={t('Each gets a new user and password; WordPress and Laravel are pointed at them.')} checked={withDb} onChange={(e) => setWithDb(e.target.checked)} />
            <Checkbox label={t('Request SSL certificates')} description={t('Only when the domains already point to this server.')} checked={ssl} onChange={(e) => setSsl(e.target.checked)} />
          </div>
          <Button loading={busy} disabled={picked.length === 0} onClick={run}>
            {t('Import {n} websites', { n: picked.length })}
          </Button>
        </div>
      </Card>
    </>
  )
}
