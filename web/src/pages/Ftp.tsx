import { useCallback, useState } from 'react'
import { Link } from 'react-router'
import { FolderUp, KeyRound, Plus, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, usePollWhile, useTouched } from '../lib/hooks'
import { ftpUserError, systemPasswordError } from '../lib/validate'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ago } from '../lib/format'
import type { Job, Site } from '../lib/types'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { ActionMenu, Alert, Badge, Button, Card, Checkbox, ConfirmModal, CopyField, EmptyState, Field, Input, Loading, Modal, PageHeader, Select, Table, useToast } from '../components/ui'
import { useT } from '../lib/i18n'

interface FTPAccount {
  id: string
  site_id: string
  domain: string
  username: string
  sftp: boolean
  ftp: boolean
  note: string
  status: 'pending' | 'active' | 'error' | 'deleting'
  created_at: number
}

interface FTPList {
  accounts: FTPAccount[]
  pureftpd: boolean
}

function Credentials({ info, onClose }: { info: { acc: FTPAccount; password: string } | null; onClose: () => void }) {
  const t = useT()
  if (!info) return null
  const { acc, password } = info
  return (
    <Modal open onClose={onClose} title={t('Save these login details')} description={t('The password is shown only now: KitePanel does not store it.')} footer={<Button onClick={onClose}>{t('Done')}</Button>}>
      <div className="space-y-3">
        <Field label={t('Host')}>
          <CopyField value={location.hostname} />
        </Field>
        <Field label={t('Username')}>
          <CopyField value={acc.username} />
        </Field>
        <Field label={t('Password')}>
          <CopyField value={password} />
        </Field>
        <ul className="space-y-1 text-[13px] text-muted">
          {acc.sftp && <li>{t('SFTP: port 22 (or the SSH port set in Security). Recommended.')}</li>}
          {acc.ftp && <li>{t('FTP: port 21, choose “explicit FTP over TLS” in your client.')}</li>}
          <li>
            {t('You start in')} <span className="font-mono">/{acc.domain}</span> {t('and can only open this website\'s folder.')}
          </li>
        </ul>
      </div>
    </Modal>
  )
}

function CreateAccount({ sites, pureftpd, onClose, onCreated }: { sites: Site[]; pureftpd: boolean; onClose: () => void; onCreated: (acc: FTPAccount, password: string) => void }) {
  const t = useT()
  const toast = useToast()
  const [f, setF] = useState({ site_id: sites[0]?.id ?? '', username: '', password: '', sftp: true, ftp: false, note: '' })
  const touched = useTouched()
  const errs = { username: ftpUserError(f.username), password: systemPasswordError(f.password) }
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await api.post<{ account: FTPAccount; password: string }>('/ftp', f)
      onCreated(r.account, r.password)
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
      title={t('Create FTP account')}
      description={t('A login for one website. Files it uploads belong to the website.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!f.site_id || f.username.length < 3 || (!f.sftp && !f.ftp) || Object.values(errs).some(Boolean)} onClick={submit}>
            {t('Create')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={t('Website')} htmlFor="ftp-site">
          <Select id="ftp-site" value={f.site_id} onChange={(e) => setF({ ...f, site_id: e.target.value })}>
            {sites.map((s) => (
              <option key={s.id} value={s.id}>
                {s.domain}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t('Username')} htmlFor="ftp-user" error={touched.show('username', errs.username)} hint={t('3-32 lowercase letters, digits or _; must start with a letter.')}>
          <Input id="ftp-user" onBlur={touched.blur('username')} autoComplete="off" maxLength={32} className="font-mono" value={f.username} onChange={(e) => setF({ ...f, username: e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, '') })} />
        </Field>
        <Field label={t('Password')} htmlFor="ftp-pass" error={touched.show('password', errs.password)} hint={t('Leave empty to generate a strong one.')}>
          <Input id="ftp-pass" onBlur={touched.blur('password')} type="password" autoComplete="new-password" value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} />
        </Field>
        <fieldset className="space-y-2">
          <legend className="mb-1 text-[13px] font-medium">{t('Protocols')}</legend>
          <Checkbox label={t('SFTP (recommended)')} description={t('Encrypted, through the SSH server. Needs nothing extra.')} checked={f.sftp} onChange={(e) => setF({ ...f, sftp: e.target.checked })} />
          <Checkbox
            label="FTP / FTPS"
            description={pureftpd ? t('For old clients and tools. Uses Pure-FTPd with optional TLS.') : t('Install Pure-FTPd from the App Store to enable FTP.')}
            checked={f.ftp}
            disabled={!pureftpd}
            onChange={(e) => setF({ ...f, ftp: e.target.checked })}
          />
        </fieldset>
        <Field label={t('Note')} htmlFor="ftp-note">
          <Input id="ftp-note" maxLength={255} value={f.note} onChange={(e) => setF({ ...f, note: e.target.value })} />
        </Field>
      </div>
    </Modal>
  )
}

export default function Ftp() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle('FTP', panelName)
  const { can } = useAuth()
  const toast = useToast()
  const list = useApi<FTPList>('/ftp')
  const sites = useApi<Site[]>('/sites')
  const [creating, setCreating] = useState(false)
  const [creds, setCreds] = useState<{ acc: FTPAccount; password: string } | null>(null)
  const [resetting, setResetting] = useState<FTPAccount | null>(null)
  const [deleting, setDeleting] = useState<FTPAccount | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const jobs = useOpenJobs()
  const reload = list.reload
  useRealtimeEvent(useCallback((e: RtEvent) => (e.type === 'server.apps' || (e.type === 'job.done' && (e.data as Job).action === 'ftp.account')) && reload(), [reload]))
  usePollWhile(!!list.data?.accounts.some((a) => a.status === 'pending' || a.status === 'deleting'), reload)

  if (list.loading && !list.data) return <Loading />
  if (!list.data) return <Alert>{list.error ?? t('Could not load FTP accounts')}</Alert>
  const { accounts, pureftpd } = list.data
  const manage = can('sites.manage') && (sites.data?.length ?? 0) > 0

  return (
    <>
      <PageHeader
        title="FTP"
        description={t('SFTP and FTP logins locked to one website\'s folder. Passwords are never stored by the panel.')}
        actions={
          manage && (
            <Button icon={<Plus className="size-4" />} onClick={() => setCreating(true)}>
              {t('Create account')}
            </Button>
          )
        }
      />
      {!pureftpd && can('apps.manage') && (
        <div className="mb-5">
          <Alert tone="info">
            {t('SFTP works out of the box. For plain FTP / FTPS,')}{' '}
            <Link to="/apps?install=pureftpd" className="font-medium underline">
              {t('install Pure-FTPd from the App Store')}
            </Link>
            .
          </Alert>
        </div>
      )}
      <Card>
        {accounts.length === 0 ? (
          <EmptyState icon={<FolderUp className="size-6" />} title={t('No FTP accounts yet')} description={t('Create a login to upload a website\'s files with FileZilla, WinSCP or any SFTP client.')} />
        ) : (
          <Table>
            <thead>
              <tr>
                <th>{t('Username')}</th>
                <th className="hidden sm:table-cell">{t('Website')}</th>
                <th className="hidden sm:table-cell">{t('Protocols')}</th>
                <th className="hidden md:table-cell">{t('Note')}</th>
                <th className="hidden md:table-cell">{t('Created')}</th>
                {manage && <th className="w-px" aria-label={t('Actions')} />}
              </tr>
            </thead>
            <tbody>
              {accounts.map((a) => (
                <tr key={a.id}>
                  <td>
                    <span className="font-mono text-[13px] font-medium">{a.username}</span>
                    {a.status !== 'active' && (
                      <Badge className="ml-2" tone={a.status === 'error' ? 'danger' : 'primary'}>
                        {a.status === 'pending' ? t('Creating…') : a.status === 'deleting' ? t('Deleting…') : t('Error')}
                      </Badge>
                    )}
                    <div className="mt-0.5 text-xs text-muted sm:hidden">
                      {a.domain} · {[a.sftp && 'SFTP', a.ftp && 'FTP'].filter(Boolean).join(' + ')}
                    </div>
                  </td>
                  <td className="hidden sm:table-cell">
                    <Link to={`/websites/${a.site_id}`} className="hover:text-primary-text">
                      {a.domain}
                    </Link>
                  </td>
                  <td className="hidden sm:table-cell">
                    <div className="flex gap-1.5">
                      {a.sftp && <Badge tone="ok">SFTP</Badge>}
                      {a.ftp && <Badge>FTP</Badge>}
                    </div>
                  </td>
                  <td className="hidden max-w-56 truncate text-muted md:table-cell">{a.note || '-'}</td>
                  <td className="hidden text-muted md:table-cell">{ago(a.created_at)}</td>
                  {manage && (
                    <td>
                      <div className="flex justify-end">
                        <ActionMenu
                          items={[
                            { label: t('Reset password'), icon: <KeyRound />, loading: jobs.running('ftp.account', { id: a.id }), hidden: a.status !== 'active', onClick: () => setResetting(a) },
                            { label: t('Delete'), icon: <Trash2 />, danger: true, loading: jobs.running('ftp.account', { id: a.id }), hidden: a.status === 'deleting' || a.status === 'pending', onClick: () => setDeleting(a) },
                          ]}
                        />
                      </div>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      {creating && (
        <CreateAccount
          sites={sites.data ?? []}
          pureftpd={pureftpd}
          onClose={() => setCreating(false)}
          onCreated={(acc, password) => {
            setCreating(false)
            toast('ok', t('FTP account created'))
            setCreds({ acc, password })
            reload()
          }}
        />
      )}
      <Credentials info={creds} onClose={() => setCreds(null)} />
      <ConfirmModal
        open={!!resetting}
        title={t('Reset password of {username}?', { username: resetting?.username })}
        message={t('A new strong password is generated; open sessions keep working until they disconnect.')}
        confirmLabel={t('Reset password')}
        onClose={() => setResetting(null)}
        onConfirm={async () => {
          try {
            const r = await api.post<{ password: string }>(`/ftp/${resetting!.id}/password`, { password: '' })
            setCreds({ acc: resetting!, password: r.password })
            toast('ok', t('Password reset'))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <ConfirmModal
        open={!!deleting}
        danger
        title={t('Delete FTP account {username}?', { username: deleting?.username })}
        message={t('The login is removed and its open sessions are closed. The website\'s files are kept.')}
        confirmLabel={t('Delete account')}
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            const j = await api.del<Job>(`/ftp/${deleting!.id}`)
            setJobId(j.id)
            reload()
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}
