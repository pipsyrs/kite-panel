import { useCallback, useState } from 'react'
import { Link } from 'react-router'
import { AtSign, ExternalLink, Forward, Globe, KeyRound, Mail as MailIcon, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, useTouched } from '../lib/hooks'
import { jobDone, useLive } from '../lib/live'
import { domainError, emailError, mailLocalError, systemPasswordError } from '../lib/validate'
import { bytes, dateTime } from '../lib/format'
import type { Job } from '../lib/types'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { ActionMenu, Alert, Badge, Button, CapacityBar, Card, CardHeader, ConfirmModal, CopyField, EmptyState, Field, Input, Loading, Modal, PageHeader, Select, Spinner, Table, Tabs, Textarea, useToast } from '../components/ui'
import { tt, useT } from '../lib/i18n'

interface Domain {
  id: string
  domain: string
}
interface Mailbox {
  id: string
  domain_id: string
  address: string
  quota_mb: number
  note: string
}
interface Alias {
  id: string
  domain_id: string
  address: string
  to: string[]
}
interface Settings {
  hostname: string
  max_message_mb: number
  email: string
}
interface MailData {
  installed: boolean
  certbot: boolean
  settings: Settings
  domains: Domain[]
  mailboxes: Mailbox[]
  aliases: Alias[]
}
interface Status {
  host: string
  ip?: string
  services: Record<string, string>
  certificate: 'letsencrypt' | 'self-signed'
  cert_expires: number
  usage: Record<string, number>
  queue: number
  port25?: 'open' | 'blocked'
}
interface DnsRecord {
  purpose: 'host' | 'mx' | 'spf' | 'dkim' | 'dmarc' | 'ptr'
  type: string
  name: string
  value: string
  state: 'ok' | 'missing' | 'different' | 'unknown'
  found?: string[]
}

type Tab = 'mailboxes' | 'forwarders' | 'domains' | 'settings'
type Created = { job: Job; password?: string }

const serviceLabel: Record<string, string> = { postfix: 'Postfix (SMTP)', dovecot: 'Dovecot (IMAP)', opendkim: 'OpenDKIM' }
const purposeLabel: Record<DnsRecord['purpose'], string> = {
  host: 'Address of the mail server',
  mx: 'Where mail for the domain goes',
  spf: 'SPF: who may send for the domain',
  dkim: 'DKIM: signature key',
  dmarc: 'DMARC: what to do with forged mail',
  ptr: 'Reverse DNS: set by your server provider',
}
const stateTone = { ok: 'ok', missing: 'danger', different: 'warn', unknown: 'neutral' } as const
const stateLabel = { ok: 'Correct', missing: 'Missing', different: 'Different', unknown: 'Not checked' } as const

/** Runs a change and reports its error in the dialog and as a toast. */
function useSubmit() {
  const toast = useToast()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const run = async (f: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try {
      await f()
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, run }
}

function FormModal({ title, description, submit, disabled, form, onClose, children }: { title: string; description?: string; submit: string; disabled: boolean; form: { busy: boolean; error: string; run: () => void }; onClose: () => void; children: React.ReactNode }) {
  const t = useT()
  return (
    <Modal
      open
      onClose={onClose}
      title={title}
      description={description}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={form.busy} disabled={disabled} onClick={form.run}>
            {submit}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {form.error && <Alert>{form.error}</Alert>}
        {children}
      </div>
    </Modal>
  )
}

/** Address field: the name, then one of the domains. */
function AddressField({ domains, local, domain, error, hint, onLocal, onDomain, onBlur }: { domains: Domain[]; local: string; domain: string; error?: string; hint?: string; onLocal: (v: string) => void; onDomain: (id: string) => void; onBlur?: () => void }) {
  const t = useT()
  return (
    <Field label={t('Address')} htmlFor="mail-local" error={error} hint={hint}>
      <div className="flex items-center gap-2">
        <Input id="mail-local" autoComplete="off" maxLength={64} className="min-w-0 flex-1" value={local} onBlur={onBlur} onChange={(e) => onLocal(e.target.value.toLowerCase().trim())} />
        <span className="text-muted">@</span>
        <Select aria-label={t('Domain')} className="min-w-0 flex-1" value={domain} onChange={(e) => onDomain(e.target.value)}>
          {domains.map((d) => (
            <option key={d.id} value={d.id}>
              {d.domain}
            </option>
          ))}
        </Select>
      </div>
    </Field>
  )
}

function Credentials({ info, host, onClose }: { info: { address: string; password: string } | null; host: string; onClose: () => void }) {
  const t = useT()
  if (!info) return null
  return (
    <Modal open onClose={onClose} title={t('Save these login details')} description={t('The password is shown only now: KitePanel does not store it.')} footer={<Button onClick={onClose}>{t('Done')}</Button>}>
      <div className="space-y-3">
        <Field label={t('Username')}>
          <CopyField value={info.address} />
        </Field>
        <Field label={t('Password')}>
          <CopyField value={info.password} />
        </Field>
        <Field label={t('Server for receiving and sending')}>
          <CopyField value={host || location.hostname} />
        </Field>
        <ul className="space-y-1 text-[13px] text-muted">
          <li>{t('Receiving: IMAP, port 993, SSL/TLS.')}</li>
          <li>{t('Sending: SMTP, port 465 with SSL/TLS, or 587 with STARTTLS. Same username and password.')}</li>
        </ul>
      </div>
    </Modal>
  )
}

function MailboxForm({ domains, initial, onClose, onDone }: { domains: Domain[]; initial?: Mailbox; onClose: () => void; onDone: (r: Created | null, address: string) => void }) {
  const t = useT()
  const [f, setF] = useState({ domain_id: initial?.domain_id ?? domains[0].id, local: '', password: '', quota_mb: initial?.quota_mb ?? 1024, note: initial?.note ?? '' })
  const touched = useTouched()
  const form = useSubmit()
  const errs = { local: mailLocalError(f.local), password: systemPasswordError(f.password) }
  const run = () =>
    form.run(async () => {
      if (initial) {
        await api.put(`/mail/mailboxes/${initial.id}`, { quota_mb: f.quota_mb, note: f.note })
        onDone(null, initial.address)
        return
      }
      const address = `${f.local}@${domains.find((d) => d.id === f.domain_id)?.domain}`
      onDone(await api.post<Created>('/mail/mailboxes', f), address)
    })
  return (
    <FormModal title={initial ? t('Edit {name}', { name: initial.address }) : t('Create mailbox')} submit={initial ? t('Save') : t('Create')} disabled={!initial && (!f.local || !!errs.local || !!errs.password)} form={{ ...form, run }} onClose={onClose}>
      {!initial && (
        <>
          <AddressField domains={domains} local={f.local} domain={f.domain_id} error={touched.show('local', errs.local)} onBlur={touched.blur('local')} onLocal={(local) => setF({ ...f, local })} onDomain={(domain_id) => setF({ ...f, domain_id })} />
          <Field label={t('Password')} htmlFor="mail-pass" error={touched.show('password', errs.password)} hint={t('Leave empty to generate a strong one.')}>
            <Input id="mail-pass" type="password" autoComplete="new-password" onBlur={touched.blur('password')} value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} />
          </Field>
        </>
      )}
      <Field label={t('Size limit (MB)')} htmlFor="mail-quota" hint={t('0 means no limit.')}>
        <Input id="mail-quota" type="number" min={0} max={1048576} value={f.quota_mb} onChange={(e) => setF({ ...f, quota_mb: Math.max(0, Math.min(1048576, Math.round(Number(e.target.value)) || 0)) })} />
      </Field>
      <Field label={t('Note')} htmlFor="mail-note">
        <Input id="mail-note" maxLength={255} value={f.note} onChange={(e) => setF({ ...f, note: e.target.value })} />
      </Field>
    </FormModal>
  )
}

function ForwarderForm({ domains, initial, onClose, onDone }: { domains: Domain[]; initial?: Alias; onClose: () => void; onDone: () => void }) {
  const t = useT()
  const [f, setF] = useState({ domain_id: initial?.domain_id ?? domains[0].id, local: '', to: initial?.to.join('\n') ?? '' })
  const touched = useTouched()
  const form = useSubmit()
  const to = f.to.split(/[\s,;]+/).filter(Boolean)
  const errs = { local: mailLocalError(f.local), to: to.map(emailError).find(Boolean) ?? '' }
  const run = () =>
    form.run(async () => {
      const body = { ...f, to }
      await (initial ? api.put(`/mail/aliases/${initial.id}`, body) : api.post('/mail/aliases', body))
      onDone()
    })
  return (
    <FormModal title={initial ? t('Edit {name}', { name: initial.address }) : t('Add forwarder')} submit={initial ? t('Save') : t('Add')} disabled={!to.length || !!errs.local || !!errs.to} form={{ ...form, run }} onClose={onClose}>
      {!initial && <AddressField domains={domains} local={f.local} domain={f.domain_id} error={touched.show('local', errs.local)} hint={t('Leave the name empty to catch every address of the domain that has no mailbox.')} onBlur={touched.blur('local')} onLocal={(local) => setF({ ...f, local })} onDomain={(domain_id) => setF({ ...f, domain_id })} />}
      <Field label={t('Forward to')} htmlFor="mail-to" error={touched.show('to', errs.to)} hint={t('One address per line. Add the mailbox itself to keep a copy there.')}>
        <Textarea id="mail-to" rows={4} onBlur={touched.blur('to')} value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />
      </Field>
    </FormModal>
  )
}

function DomainForm({ onClose, onDone }: { onClose: () => void; onDone: (d: Domain) => void }) {
  const t = useT()
  const [domain, setDomain] = useState('')
  const touched = useTouched()
  const form = useSubmit()
  const err = domainError(domain)
  const run = () => form.run(async () => onDone((await api.post<{ domain: Domain }>('/mail/domains', { domain })).domain))
  return (
    <FormModal title={t('Add mail domain')} description={t('The domain after the @. The DNS records to set are shown next.')} submit={t('Add')} disabled={!domain || !!err} form={{ ...form, run }} onClose={onClose}>
      <Field label={t('Domain')} htmlFor="mail-domain" error={touched.show('domain', err)}>
        <Input id="mail-domain" autoComplete="off" placeholder="example.com" onBlur={touched.blur('domain')} value={domain} onChange={(e) => setDomain(e.target.value)} />
      </Field>
    </FormModal>
  )
}

/** The records a domain needs, next to what DNS answers now. */
function DnsModal({ domain, onClose }: { domain: Domain; onClose: () => void }) {
  const t = useT()
  const res = useApi<{ host: string; records: DnsRecord[] }>(`/mail/domains/${domain.id}/dns`)
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={t('DNS records of {domain}', { domain: domain.domain })}
      description={t('Set these where the domain\'s DNS is managed. Without them other servers refuse the mail or mark it as spam.')}
      footer={
        <>
          <Button variant="secondary" icon={<RefreshCw className="size-4" />} loading={res.loading} onClick={() => res.reload()}>
            {t('Check again')}
          </Button>
          <Button onClick={onClose}>{t('Done')}</Button>
        </>
      }
    >
      {res.error && <Alert>{res.error}</Alert>}
      {!res.data && !res.error && (
        <div className="flex justify-center py-8">
          <Spinner className="size-6" />
        </div>
      )}
      <ul className="divide-y divide-border">
        {res.data?.records.map((r) => (
          <li key={r.purpose} className="space-y-2 py-3 first:pt-0 last:pb-0">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[13px] font-medium">{tt(purposeLabel[r.purpose])}</span>
              <Badge tone={stateTone[r.state]}>{tt(stateLabel[r.state])}</Badge>
            </div>
            <div className="grid gap-2 sm:grid-cols-[4rem_minmax(0,1fr)]">
              <span className="font-mono text-[13px] text-muted sm:pt-2">{r.type}</span>
              <div className="min-w-0 space-y-2">
                <CopyField value={r.name} />
                {r.value ? <CopyField value={r.value} /> : <p className="text-xs text-muted">{r.purpose === 'host' ? t('The public address of this server (it is behind NAT, so the panel cannot tell).') : t('Not ready yet: check again in a moment.')}</p>}
              </div>
            </div>
            {r.state === 'different' && (
              <p className="text-xs break-all text-muted">
                {t('DNS answers now:')} <span className="font-mono">{r.found?.join(', ')}</span>
              </p>
            )}
          </li>
        ))}
      </ul>
    </Modal>
  )
}

function SettingsTab({ data, status, onJob }: { data: MailData; status: Status | null; onJob: (j: Job) => void }) {
  const t = useT()
  const toast = useToast()
  const [f, setF] = useState(data.settings)
  const touched = useTouched()
  const form = useSubmit()
  const jobs = useOpenJobs()
  const [port25, setPort25] = useState<Status['port25'] | 'busy'>()
  const errs = { hostname: domainError(f.hostname), email: emailError(f.email) }
  const save = () => form.run(async () => onJob(await api.put<Job>('/mail/settings', f)))
  const issue = async () => {
    try {
      onJob(await api.post<Job>('/mail/certificate'))
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const probe = async () => {
    setPort25('busy')
    try {
      setPort25((await api.get<Status>('/mail/status?probe=1')).port25)
    } catch (e) {
      setPort25(undefined)
      toast('danger', errorMessage(e))
    }
  }
  return (
    <div className="grid gap-5 lg:grid-cols-2">
      <Card className="self-start">
        <CardHeader title={t('Settings')} />
        <div className="space-y-4 p-5">
          {form.error && <Alert>{form.error}</Alert>}
          <Field label={t('Mail server name')} htmlFor="mail-host" error={touched.show('hostname', errs.hostname)} hint={t('For example mail.example.com. It must point to this server, and the reverse DNS of the server should be the same name.')}>
            <Input id="mail-host" placeholder={status?.host} onBlur={touched.blur('hostname')} value={f.hostname} onChange={(e) => setF({ ...f, hostname: e.target.value.trim() })} />
          </Field>
          <Field label={t('Largest message (MB)')} htmlFor="mail-max">
            <Input id="mail-max" type="number" min={1} max={500} value={f.max_message_mb} onChange={(e) => setF({ ...f, max_message_mb: Math.max(1, Math.min(500, Math.round(Number(e.target.value)) || 1)) })} />
          </Field>
          <Field label={t('Email for certificate notices')} htmlFor="mail-email" error={touched.show('email', errs.email)} hint={t('Optional. Let\'s Encrypt writes there when a certificate is about to expire.')}>
            <Input id="mail-email" type="email" onBlur={touched.blur('email')} value={f.email} onChange={(e) => setF({ ...f, email: e.target.value.trim() })} />
          </Field>
          <Button loading={form.busy} disabled={!!errs.hostname || !!errs.email} onClick={save}>
            {t('Save')}
          </Button>
        </div>
      </Card>
      <div className="space-y-5">
        <Card>
          <CardHeader title={t('Certificate')} />
          <div className="space-y-3 p-5 text-[13px]">
            {status?.certificate === 'letsencrypt' ? (
              <p>{t('Let\'s Encrypt, valid until {date}. It renews by itself.', { date: dateTime(status.cert_expires) })}</p>
            ) : (
              <p className="text-muted">{t('Self-signed: mail programs show a warning. Set the mail server name, point it to this server, then get a free certificate.')}</p>
            )}
            {!data.certbot ? (
              <Link to="/apps?install=certbot" className="font-medium text-primary-text underline">
                {t('Install Certbot from the App Store')}
              </Link>
            ) : (
              <Button variant="secondary" icon={<ShieldCheck className="size-4" />} loading={jobs.running('mail.cert')} disabled={!data.settings.hostname} onClick={issue}>
                {t('Get certificate')}
              </Button>
            )}
          </div>
        </Card>
        <Card>
          <CardHeader title={t('Sending to other servers')} />
          <div className="space-y-3 p-5 text-[13px]">
            <p className="text-muted">{t('Many providers block outgoing port 25. Then mail arrives here, but mail to Gmail and others stays in the queue until the provider opens it.')}</p>
            {port25 === 'open' && <Alert tone="ok">{t('Port 25 is open: this server can send.')}</Alert>}
            {port25 === 'blocked' && <Alert tone="warn">{t('Port 25 is blocked: ask your server provider to open it.')}</Alert>}
            <Button variant="secondary" loading={port25 === 'busy'} onClick={probe}>
              {t('Test port 25')}
            </Button>
          </div>
        </Card>
      </div>
    </div>
  )
}

export default function Mail() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle('Mail', panelName)
  const toast = useToast()
  const list = useApi<MailData>('/mail')
  const installed = !!list.data?.installed
  const status = useApi<Status>(installed ? '/mail/status' : null)
  const [tab, setTab] = useState<Tab>('mailboxes')
  const [form, setForm] = useState<'mailbox' | 'forwarder' | 'domain' | null>(null)
  const [editBox, setEditBox] = useState<Mailbox | null>(null)
  const [editAlias, setEditAlias] = useState<Alias | null>(null)
  const [dns, setDns] = useState<Domain | null>(null)
  const [resetting, setResetting] = useState<Mailbox | null>(null)
  const [deleting, setDeleting] = useState<{ path: string; name: string; message: string; typed?: string } | null>(null)
  const [typed, setTyped] = useState('')
  const [creds, setCreds] = useState<{ address: string; password: string } | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const { reload } = list
  const reloadStatus = status.reload
  const refresh = useCallback(() => Promise.all([reload(), reloadStatus()]), [reload, reloadStatus])
  useLive(refresh, { on: jobDone('mail.', 'app.', 'backup.full_restore'), every: 30_000 })

  if (list.loading && !list.data) return <Loading />
  if (!list.data) return <Alert>{list.error ?? t('Could not load the mail server')}</Alert>
  const { domains, mailboxes, aliases } = list.data
  const st = status.data
  const header = t('Mailboxes and forwarders for your domains.')

  if (!installed) {
    return (
      <>
        <PageHeader title={t('Mail')} description={header} />
        <Card>
          <EmptyState
            icon={<MailIcon className="size-6" />}
            title={t('The mail server is not installed')}
            description={t('It installs Postfix, Dovecot and OpenDKIM. You need a domain, and a server provider that allows port 25.')}
            action={
              <Link to="/apps?install=mailserver">
                <Button>{t('Install from the App Store')}</Button>
              </Link>
            }
          />
        </Card>
      </>
    )
  }

  const done = (message: string) => {
    toast('ok', message)
    refresh()
  }
  const down = Object.entries(st?.services ?? {}).filter(([, s]) => s !== 'active')
  const noDomain = (
    <EmptyState
      icon={<Globe className="size-6" />}
      title={t('Add a domain first')}
      description={t('The domain after the @. The DNS records to set are shown next.')}
      action={
        <Button icon={<Plus className="size-4" />} onClick={() => setForm('domain')}>
          {t('Add domain')}
        </Button>
      }
    />
  )
  const add = { mailboxes: ['mailbox', t('Create mailbox')], forwarders: ['forwarder', t('Add forwarder')], domains: ['domain', t('Add domain')], settings: null }[tab] as [typeof form, string] | null

  return (
    <>
      <PageHeader
        title={t('Mail')}
        description={header}
        actions={
          <div className="flex flex-wrap gap-2">
            <WebmailButton />
            {add && (tab === 'domains' || domains.length > 0) && (
              <Button icon={<Plus className="size-4" />} onClick={() => setForm(add[0])}>
                {add[1]}
              </Button>
            )}
          </div>
        }
      />
      {down.length > 0 && (
        <div className="mb-5">
          <Alert>{t('Not running: {names}. Start the mail server in the App Store.', { names: down.map(([n]) => serviceLabel[n] ?? n).join(', ') })}</Alert>
        </div>
      )}
      {st && (
        <dl className="mb-5 grid grid-cols-2 gap-3 lg:grid-cols-4">
          {[
            [t('Mail server name'), st.host],
            [t('Certificate'), st.certificate === 'letsencrypt' ? "Let's Encrypt" : t('Self-signed')],
            [t('Waiting to be sent'), String(st.queue)],
            [t('Mailboxes'), String(mailboxes.length)],
          ].map(([k, v]) => (
            <div key={k} className="min-w-0 rounded-xl border border-border bg-surface px-4 py-3">
              <dt className="text-xs text-muted">{k}</dt>
              <dd className="mt-0.5 truncate text-sm font-semibold" title={v}>
                {v}
              </dd>
            </div>
          ))}
        </dl>
      )}
      <div className="mb-4">
        <Tabs<Tab>
          value={tab}
          onChange={setTab}
          tabs={[
            { value: 'mailboxes', label: t('Mailboxes') },
            { value: 'forwarders', label: t('Forwarders') },
            { value: 'domains', label: t('Domains') },
            { value: 'settings', label: t('Settings') },
          ]}
        />
      </div>

      {tab === 'mailboxes' && (
        <Card>
          {!domains.length ? (
            noDomain
          ) : !mailboxes.length ? (
            <EmptyState icon={<AtSign className="size-6" />} title={t('No mailboxes yet')} description={t('Create one, then sign in with any mail program over IMAP and SMTP.')} />
          ) : (
            <Table>
              <thead>
                <tr>
                  <th>{t('Address')}</th>
                  <th className="hidden sm:table-cell">{t('Used')}</th>
                  <th className="hidden md:table-cell">{t('Note')}</th>
                  <th className="w-px" aria-label={t('Actions')} />
                </tr>
              </thead>
              <tbody>
                {mailboxes.map((m) => {
                  const used = st?.usage[m.address] ?? 0
                  const pct = m.quota_mb ? Math.min(100, (used / (m.quota_mb * 1048576)) * 100) : 0
                  return (
                    <tr key={m.id}>
                      <td className="max-w-0 truncate font-medium sm:max-w-none">{m.address}</td>
                      <td className="hidden w-56 sm:table-cell">
                        <span className="text-[13px] text-muted">
                          {bytes(used)}
                          {m.quota_mb > 0 && ` / ${bytes(m.quota_mb * 1048576)}`}
                        </span>
                        {m.quota_mb > 0 && <CapacityBar label={t('Used')} value={pct} />}
                      </td>
                      <td className="hidden max-w-56 truncate text-muted md:table-cell">{m.note || '-'}</td>
                      <td>
                        <div className="flex justify-end">
                          <ActionMenu
                            items={[
                              { label: t('Edit'), icon: <Pencil />, onClick: () => setEditBox(m) },
                              { label: t('Reset password'), icon: <KeyRound />, onClick: () => setResetting(m) },
                              { label: t('Delete'), icon: <Trash2 />, danger: true, onClick: () => (setTyped(''), setDeleting({ path: `/mail/mailboxes/${m.id}`, name: m.address, message: t('The mailbox and all mail in it are deleted.') })) },
                            ]}
                          />
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </Table>
          )}
        </Card>
      )}

      {tab === 'forwarders' && (
        <Card>
          {!domains.length ? (
            noDomain
          ) : !aliases.length ? (
            <EmptyState icon={<Forward className="size-6" />} title={t('No forwarders yet')} description={t('A forwarder sends mail for one address on to others, here or elsewhere.')} />
          ) : (
            <Table>
              <thead>
                <tr>
                  <th>{t('Address')}</th>
                  <th>{t('Forward to')}</th>
                  <th className="w-px" aria-label={t('Actions')} />
                </tr>
              </thead>
              <tbody>
                {aliases.map((a) => (
                  <tr key={a.id}>
                    <td className="font-medium break-all">
                      {a.address.startsWith('@') ? (
                        <>
                          {a.address} <Badge>{t('all other addresses')}</Badge>
                        </>
                      ) : (
                        a.address
                      )}
                    </td>
                    <td className="break-all text-muted">{a.to.join(', ')}</td>
                    <td>
                      <div className="flex justify-end">
                        <ActionMenu
                          items={[
                            { label: t('Edit'), icon: <Pencil />, onClick: () => setEditAlias(a) },
                            { label: t('Delete'), icon: <Trash2 />, danger: true, onClick: () => (setTyped(''), setDeleting({ path: `/mail/aliases/${a.id}`, name: a.address, message: t('Mail to this address is no longer forwarded.') })) },
                          ]}
                        />
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </Card>
      )}

      {tab === 'domains' && (
        <Card>
          {!domains.length ? (
            noDomain
          ) : (
            <Table>
              <thead>
                <tr>
                  <th>{t('Domain')}</th>
                  <th className="hidden sm:table-cell">{t('Mailboxes')}</th>
                  <th className="w-px" aria-label={t('Actions')} />
                </tr>
              </thead>
              <tbody>
                {domains.map((d) => (
                  <tr key={d.id}>
                    <td className="font-medium break-all">{d.domain}</td>
                    <td className="hidden sm:table-cell">{mailboxes.filter((m) => m.domain_id === d.id).length}</td>
                    <td>
                      <div className="flex items-center justify-end gap-2">
                        <Button size="sm" variant="secondary" onClick={() => setDns(d)}>
                          {t('DNS records')}
                        </Button>
                        <ActionMenu
                          items={[
                            {
                              label: t('Delete'),
                              icon: <Trash2 />,
                              danger: true,
                              onClick: () => (setTyped(''), setDeleting({ path: `/mail/domains/${d.id}?confirm=${encodeURIComponent(d.domain)}`, name: d.domain, typed: d.domain, message: t('All mailboxes of this domain, their mail and its DKIM key are deleted.') })),
                            },
                          ]}
                        />
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </Card>
      )}

      {tab === 'settings' && <SettingsTab data={list.data} status={st} onJob={(j) => setJobId(j.id)} />}

      {(form === 'mailbox' || editBox) && (
        <MailboxForm
          domains={domains}
          initial={editBox ?? undefined}
          onClose={() => (setForm(null), setEditBox(null))}
          onDone={(r, address) => {
            setForm(null)
            setEditBox(null)
            done(r ? t('Mailbox created') : t('Saved'))
            if (r?.password) setCreds({ address, password: r.password })
          }}
        />
      )}
      {(form === 'forwarder' || editAlias) && (
        <ForwarderForm
          domains={domains}
          initial={editAlias ?? undefined}
          onClose={() => (setForm(null), setEditAlias(null))}
          onDone={() => {
            setForm(null)
            setEditAlias(null)
            done(t('Saved'))
          }}
        />
      )}
      {form === 'domain' && (
        <DomainForm
          onClose={() => setForm(null)}
          onDone={(d) => {
            setForm(null)
            setTab('domains')
            done(t('Mail domain added'))
            setDns(d)
          }}
        />
      )}
      {dns && <DnsModal domain={dns} onClose={() => setDns(null)} />}
      <Credentials info={creds} host={st?.host ?? ''} onClose={() => setCreds(null)} />
      <ConfirmModal
        open={!!resetting}
        title={t('Reset password of {username}?', { username: resetting?.address })}
        message={t('A new strong password is generated. Mail programs must sign in again with it.')}
        confirmLabel={t('Reset password')}
        onClose={() => setResetting(null)}
        onConfirm={async () => {
          try {
            const r = await api.post<Created>(`/mail/mailboxes/${resetting!.id}/password`, { password: '' })
            setCreds({ address: resetting!.address, password: r.password! })
            toast('ok', t('Password reset'))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <ConfirmModal
        open={!!deleting}
        danger
        title={t('Delete {name}?', { name: deleting?.name })}
        message={
          <div className="space-y-3">
            <p>{deleting?.message}</p>
            {deleting?.typed && (
              <Field label={t('Type {name} to confirm', { name: deleting.typed })} htmlFor="mail-confirm">
                <Input id="mail-confirm" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} />
              </Field>
            )}
          </div>
        }
        confirmLabel={t('Delete')}
        confirmDisabled={!!deleting?.typed && typed !== deleting.typed}
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            setJobId((await api.del<Job>(deleting!.path)).id)
            refresh()
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}

interface WebmailState {
  installed: boolean
  ready: boolean
  publishing: boolean
  port?: number
  path?: string
}

/** Opens Roundcube, publishes it next to the database tools, or points to the App Store. */
function WebmailButton() {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const res = useApi<WebmailState>('/mail/webmail')
  const [busy, setBusy] = useState(false)
  useLive(res.reload, { on: jobDone('dbtools.', 'app.') })
  const w = res.data
  if (!w) return null
  if (w.ready && w.port && w.path) {
    const url = `https://${location.hostname}:${w.port}${w.path}`
    return (
      <a href={url} target="_blank" rel="noopener noreferrer" className="inline-flex h-9 items-center gap-2 rounded-lg border border-border px-3 text-sm font-medium hover:bg-surface-2" title={url}>
        {t('Webmail')} <ExternalLink className="size-3.5 text-subtle" aria-hidden />
      </a>
    )
  }
  if (!can('apps.manage')) return null
  if (!w.installed) {
    return (
      <Link to="/apps?install=roundcube" className="inline-flex h-9 items-center gap-2 rounded-lg border border-border px-3 text-sm font-medium hover:bg-surface-2">
        {t('Add webmail')}
      </Link>
    )
  }
  return (
    <Button
      variant="secondary"
      loading={busy || w.publishing}
      onClick={async () => {
        setBusy(true)
        try {
          await api.post('/dbtools', { port: 0 })
          toast('info', t('Publishing webmail next to the database tools…'))
          res.reload()
        } catch (e) {
          toast('danger', errorMessage(e))
        } finally {
          setBusy(false)
        }
      }}
    >
      {t('Publish webmail')}
    </Button>
  )
}
