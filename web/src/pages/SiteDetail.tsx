import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { Copy, ExternalLink, FolderOpen, Hammer, Lock, Play, RefreshCw, RotateCw, Square, SquareTerminal, Trash2 } from 'lucide-react'
import { LineChart } from '../components/charts'
import { Ranked, StatTile, type Count } from '../components/stats'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, usePollWhile } from '../lib/hooks'
import { jobDone, useLive } from '../lib/live'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { bytes, chartTime, dateTime } from '../lib/format'
import type { AppStatus, Job, Server, Site } from '../lib/types'
import { canChooseWeb, formToBody, isAppType, runsApp, SiteFields, siteToForm, webServerName, type SiteFormValue } from '../components/siteform'
import { DeleteSiteModal } from '../components/sitedelete'
import { JobProgress, JobsTable, useOpenJobs, type OpenJobs } from '../components/jobs'
import { Alert, Badge, Breadcrumbs, Button, Card, CardHeader, Checkbox, CopyField, cx, Field, IconButton, Input, LiveStamp, Loading, Modal, Segmented, Select, Tabs, useToast } from '../components/ui'
import { SiteStatus, SSLBadge, siteTypeLabel } from './Websites'
import { tt, useT } from '../lib/i18n'
import { TerminalModal } from '../components/terminalview'
import { ConfigEditor, ErrorPagesTab, SnippetEditor } from '../components/sitenginx'
import { ExtrasTab } from '../components/siteextras'
import { GitTab } from '../components/gitdeploy'
import { DiskCard } from '../components/sitedisk'
import { CloneSiteModal } from '../components/siteclone'

type Tab = 'settings' | 'monitoring' | 'app' | 'web' | 'ssl' | 'extras' | 'git' | 'errors' | 'nginx' | 'logs' | 'activity' | 'danger'

function SettingsTab({ site, server, jobs, onJob }: { site: Site; server?: Server; jobs: OpenJobs; onJob: (j: Job) => void }) {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const [form, setForm] = useState<SiteFormValue>(() => siteToForm(site))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // Only when the saved settings changed: a finished job also reloads the website, and must not
  // throw away what is being typed.
  const saved = JSON.stringify(siteToForm(site))
  useEffect(() => setForm(JSON.parse(saved) as SiteFormValue), [saved])
  const readOnly = !can('sites.manage')
  const save = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await api.put<{ job: Job }>(`/sites/${site.id}`, formToBody(form))
      onJob(r.job)
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="grid grid-cols-1 gap-6 xl:grid-cols-3">
      <Card className="xl:col-span-2">
        <CardHeader title={t('Website settings')} description={t('Saving rewrites the Nginx and PHP-FPM configuration; it is validated first and rolled back on error.')} />
        <fieldset disabled={readOnly} className="space-y-4 p-5">
          {error && <Alert>{error}</Alert>}
          <SiteFields value={form} onChange={setForm} server={server} isNew={false} siteId={can('files') ? site.id : undefined} />
          {!readOnly && (
            <div className="flex justify-end border-t border-border pt-4">
              <Button loading={busy || jobs.running('site.apply')} onClick={save}>
                {t('Save changes')}
              </Button>
            </div>
          )}
        </fieldset>
      </Card>
      <Card className="self-start">
        <CardHeader title={t('Files & access')} />
        <div className="space-y-4 p-5 text-[13px]">
          {site.type !== 'proxy' && (
            <Field label={runsApp(site.type) ? t('App folder') : t('Document root')} hint={t('Upload your website here with Files, SFTP or the Terminal.')}>
              <CopyField value={sitePath(site)} />
            </Field>
          )}
          <Field label={t('Linux user')} hint={site.type === 'compose' ? t('Owns the website files and runs its cron jobs. The containers run under Docker.') : isAppType(site.type) ? t('The app, its build and this website\'s cron jobs run as this user.') : t('PHP and this website\'s cron jobs run as this user.')}>
            <CopyField value={site.sys_user} />
          </Field>
          <Field label={t('Logs')}>
            <CopyField value={`/var/log/kitepanel/sites/${site.domain}/`} />
          </Field>
          <p className="text-muted">{t('Created')} {dateTime(site.created_at)}</p>
        </div>
      </Card>
    </div>
  )
}

interface DNSAccount {
  id: string
  name: string
  provider: string
  hint: string
}

/** Adds a DNS provider API token (admins), used for wildcard certificates. */
function AddDNSAccount({ providers, onClose, onAdded }: { providers: Record<string, string>; onClose: () => void; onAdded: (a: DNSAccount) => void }) {
  const t = useT()
  const toast = useToast()
  const [f, setF] = useState({ name: '', provider: 'cloudflare', token: '' })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const help: Record<string, string> = {
    cloudflare: tt('Cloudflare → My Profile → API Tokens → Create Token → "Edit zone DNS" template, limited to this zone.'),
    digitalocean: tt('DigitalOcean → API → Generate New Token with write scope for Domains.'),
    linode: tt('Linode Cloud Manager → API Tokens → Create a Personal Access Token with Domains: Read/Write.'),
    dnsimple: tt('DNSimple → Account → Access Tokens → New access token.'),
    nsone: tt('NS1 portal → Account settings → API Keys → Add key with DNS zone management.'),
  }
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      onAdded(await api.post<DNSAccount>('/dns-accounts', f))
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
      title={t('Add DNS account')}
      description={t('The token is encrypted on the panel and written only into certbot\'s root-only credentials file.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!f.name || f.token.length < 20} onClick={submit}>
            {t('Add')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={t('Name')} htmlFor="dns-name">
          <Input id="dns-name" maxLength={60} placeholder={t('e.g. Cloudflare main')} value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} />
        </Field>
        <Field label={t('Provider')} htmlFor="dns-provider">
          <Select id="dns-provider" value={f.provider} onChange={(e) => setF({ ...f, provider: e.target.value })}>
            {Object.entries(providers).map(([id, name]) => (
              <option key={id} value={id}>
                {name}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t('API token')} htmlFor="dns-token" hint={help[f.provider]}>
          <Input id="dns-token" type="password" autoComplete="off" className="font-mono" value={f.token} onChange={(e) => setF({ ...f, token: e.target.value.trim() })} />
        </Field>
      </div>
    </Modal>
  )
}

function SSLTab({ site, server, jobs, onJob }: { site: Site; server?: Server; jobs: OpenJobs; onJob: (j: Job) => void }) {
  const t = useT()
  const { me, can } = useAuth()
  const toast = useToast()
  const [email, setEmail] = useState(me?.user.email ?? '')
  const [method, setMethod] = useState<'http' | 'dns'>(site.ssl_dns ? 'dns' : 'http')
  const [account, setAccount] = useState(site.ssl_dns ?? '')
  const [wildcard, setWildcard] = useState(site.ssl_dns ? !!site.wildcard : true)
  const [adding, setAdding] = useState(false)
  const [busy, setBusy] = useState(false)
  const dns = useApi<{ accounts: DNSAccount[]; providers: Record<string, string> }>(can('sites.manage') ? '/dns-accounts' : null)
  const issuing = jobs.running('site.ssl')
  const applying = jobs.running('site.apply')
  const hasCertbot = server?.apps.some((a) => a.id === 'certbot')
  const manage = can('sites.manage')
  const accounts = dns.data?.accounts ?? []
  const chosen = account || accounts[0]?.id || ''

  const issue = async () => {
    setBusy(true)
    try {
      const j = await api.post<Job>(`/sites/${site.id}/ssl`, { email: email.trim(), method, dns_account: chosen, wildcard: method === 'dns' && wildcard })
      onJob(j)
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  const toggle = async (patch: Partial<SiteFormValue>) => {
    try {
      const r = await api.put<{ job: Job }>(`/sites/${site.id}`, formToBody({ ...siteToForm(site), ...patch }))
      onJob(r.job)
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const names = [site.domain, ...site.aliases, ...(method === 'dns' && wildcard ? [`*.${site.domain}`] : [])]

  return (
    <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
      <Card>
        <CardHeader title={t('Let\'s Encrypt certificate')} description={t('Free certificate, renewed automatically by certbot.')} />
        <div className="space-y-4 p-5">
          <div className="flex flex-wrap items-center gap-3">
            <SSLBadge site={site} />
            {site.wildcard && <Badge tone="primary">{t('Wildcard')}</Badge>}
            {site.ssl_expires_at && <span className="text-[13px] text-muted">{t('expires {date}', { date: dateTime(site.ssl_expires_at) })}</span>}
          </div>
          {!hasCertbot && <Alert tone="info">{t('Install Certbot from the App Store (Security) to request certificates.')}</Alert>}
          {manage && (
            <>
              <Segmented
                label={t('Verification')}
                value={method}
                onChange={(v) => setMethod(v as 'http' | 'dns')}
                options={[
                  { value: 'http', label: t('HTTP (file)') },
                  { value: 'dns', label: t('DNS (wildcard)') },
                ]}
              />
              {method === 'http' ? (
                <Alert tone="info">{t('Every name ({v1}) must resolve to this server and port 80 must be open.', { v1: names.join(', ') })}</Alert>
              ) : (
                <div className="space-y-3">
                  <Alert tone="info">{t('Let\'s Encrypt checks a TXT record that certbot creates through your DNS provider\'s API. Works behind firewalls and CDNs, and is required for wildcards.')}</Alert>
                  <Field label={t('DNS account')} htmlFor="ssl-dns">
                    <div className="flex gap-2">
                      <Select id="ssl-dns" className="min-w-0 flex-1" value={chosen} onChange={(e) => setAccount(e.target.value)} disabled={!accounts.length}>
                        {!accounts.length && <option value="">{t('No DNS account yet')}</option>}
                        {accounts.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.name} · {dns.data?.providers[a.provider] ?? a.provider} · …{a.hint}
                          </option>
                        ))}
                      </Select>
                      {can('apps.manage') && (
                        <Button variant="secondary" onClick={() => setAdding(true)}>
                          {t('Add')}
                        </Button>
                      )}
                    </div>
                  </Field>
                  <Checkbox label={t('Wildcard: also *.{domain}', { domain: site.domain })} description={t('Serves and secures every subdomain with this website.')} checked={wildcard} onChange={(e) => setWildcard(e.target.checked)} />
                  <p className="text-xs text-muted">{t('Certificate for:')} {names.join(', ')}</p>
                </div>
              )}
              <Field label={t('Email for expiry notices')} htmlFor="ssl-email" hint={t('Optional, sent to Let\'s Encrypt only.')}>
                <Input id="ssl-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} />
              </Field>
              <Button loading={busy || issuing} disabled={!hasCertbot || (method === 'dns' && !chosen)} icon={site.ssl ? <RefreshCw className="size-4" /> : <Lock className="size-4" />} onClick={issue}>
                {site.ssl ? t('Renew / re-issue now') : t('Issue certificate')}
              </Button>
            </>
          )}
        </div>
      </Card>
      <Card className="self-start">
        <CardHeader title={t('HTTPS options')} />
        <div className="space-y-3 p-5">
          <Checkbox label={t('Serve over HTTPS')} description={t('Turn off to serve plain HTTP only (the certificate is kept).')} checked={site.ssl} disabled={!manage || applying || issuing || (!site.ssl && !site.ssl_expires_at)} onChange={(e) => toggle({ ssl: e.target.checked, force_https: e.target.checked && site.force_https })} />
          <Checkbox label={t('Force HTTPS')} description={t('Redirect every HTTP request to HTTPS and send HSTS.')} checked={site.force_https} disabled={!manage || applying || issuing || !site.ssl} onChange={(e) => toggle({ force_https: e.target.checked })} />
        </div>
      </Card>
      {adding && dns.data && (
        <AddDNSAccount
          providers={dns.data.providers}
          onClose={() => setAdding(false)}
          onAdded={(a) => {
            setAdding(false)
            toast('ok', t('DNS account added'))
            setAccount(a.id)
            dns.reload()
          }}
        />
      )}
    </div>
  )
}

function LogsTab({ site }: { site: Site }) {
  const t = useT()
  const [log, setLog] = useState<'access' | 'error' | 'app'>('access')
  const res = useApi<{ text: string }>(`/sites/${site.id}/log?log=${log}`)
  const updatedAt = useLive(res.reload, { every: 5000 })
  return (
    <Card>
      <CardHeader
        title={t('Logs')}
        description={log === 'app' ? t('Last 300 lines written by the app (stdout and stderr).') : t('Last 300 lines from Nginx.')}
        actions={
          <>
            <LiveStamp at={updatedAt} />
            <Segmented
              label={t('Log file')}
              value={log}
              onChange={setLog}
              options={[
                { value: 'access', label: t('Access') },
                { value: 'error', label: t('Error') },
                ...(runsApp(site.type) ? [{ value: 'app' as const, label: t('App') }] : hasWeb(site) ? [{ value: 'app' as const, label: webServerName(site.web_server) }] : []),
              ]}
            />
            <Button size="sm" variant="secondary" icon={<RefreshCw className="size-3.5" />} loading={res.loading} onClick={res.reload}>
              {t('Refresh')}
            </Button>
          </>
        }
      />
      <div className="p-4">
        {res.error ? (
          <Alert>{res.error}</Alert>
        ) : (
          <pre className="h-[420px] overflow-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed whitespace-pre text-term-fg">{(!res.stale && res.data?.text) || (res.loading ? t('Loading…') : t('The log is empty.'))}</pre>
        )}
      </div>
    </Card>
  )
}

/** This website runs a web server of its own behind nginx. */
const hasWeb = (s: Site) => canChooseWeb(s.type) && !!s.web_server && s.web_server !== 'nginx'

/** The website's process: its app, or (web) its own web server. */
function AppTab({ site, jobs, onJob, web = false, children }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void; web?: boolean; children?: ReactNode }) {
  const t = useT()
  const name = webServerName(site.web_server)
  const { can } = useAuth()
  const toast = useToast()
  const status = useApi<AppStatus>(`/sites/${site.id}/app`)
  const log = useApi<{ text: string }>(`/sites/${site.id}/log?log=app`)
  useLive(status.reload, { every: 5000, on: jobDone('site.') })
  useLive(log.reload, { every: 5000 })
  const [busy, setBusy] = useState('')
  const manage = can('sites.manage')
  const run = async (key: string, fn: () => Promise<Job>) => {
    setBusy(key)
    try {
      onJob(await fn())
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }
  const working = (key: string) => busy === key || (key === 'build' ? jobs.running('site.build') : jobs.running('site.app', { op: key }))
  const blocked = !!busy || jobs.running('site.app') || jobs.running('site.build') // one at a time
  const st = status.data
  const running = st?.state === 'active'
  const tone = running ? 'ok' : st?.state === 'failed' ? 'danger' : 'neutral'
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={web ? name : t('App process')}
          description={web ? t('Runs for this website only, on 127.0.0.1:{port} behind Nginx.', { port: site.web_port ?? '' }) : <>{t('Runs')} <code className="font-mono text-xs">{site.app_command}</code> {t('in')} <code className="font-mono text-xs">{sitePath(site)}</code> {t('as {user} on 127.0.0.1:{app_port}.', { user: site.sys_user, app_port: site.app_port })}</>}
          actions={
            <Button size="sm" variant="ghost" icon={<RefreshCw className="size-3.5" />} loading={status.loading} onClick={status.reload}>
              {t('Refresh')}
            </Button>
          }
        />
        <div className="flex flex-wrap items-center gap-x-8 gap-y-3 p-5 text-[13px]">
          <div>
            <div className="text-xs text-muted">{t('Status')}</div>
            <Badge tone={tone}>{st ? `${st.state ?? 'unknown'}${st.sub && st.sub !== st.state ? ` (${st.sub})` : ''}` : '…'}</Badge>
          </div>
          {!!st?.pid && (
            <div>
              <div className="text-xs text-muted">PID</div>
              <div className="font-mono">{st.pid}</div>
            </div>
          )}
          {st?.memory != null && (
            <div>
              <div className="text-xs text-muted">{t('Memory')}</div>
              <div>{bytes(st.memory)}</div>
            </div>
          )}
          {st?.restarts != null && (
            <div>
              <div className="text-xs text-muted">{t('Restarts')}</div>
              <div>{st.restarts}</div>
            </div>
          )}
          {manage && (
            <div className="ml-auto flex flex-wrap gap-2">
              {running ? (
                <Button size="sm" variant="secondary" icon={<Square className="size-3.5" />} loading={working('stop')} disabled={blocked} onClick={() => run('stop', () => api.post<Job>(`/sites/${site.id}/app`, { op: 'stop' }))}>
                  {t('Stop')}
                </Button>
              ) : (
                <Button size="sm" variant="secondary" icon={<Play className="size-3.5" />} loading={working('start')} disabled={blocked} onClick={() => run('start', () => api.post<Job>(`/sites/${site.id}/app`, { op: 'start' }))}>
                  {t('Start')}
                </Button>
              )}
              <Button size="sm" variant="secondary" icon={<RotateCw className="size-3.5" />} loading={working('restart')} disabled={blocked} onClick={() => run('restart', () => api.post<Job>(`/sites/${site.id}/app`, { op: 'restart' }))}>
                {t('Restart')}
              </Button>
              {!web && (
                <Button size="sm" icon={<Hammer className="size-3.5" />} disabled={!site.app_build || blocked} title={site.app_build ? undefined : t('Set a build command in Settings')} loading={working('build')} onClick={() => run('build', () => api.post<Job>(`/sites/${site.id}/build`, {}))}>
                  {t('Build')}
                </Button>
              )}
            </div>
          )}
        </div>
        {!web && site.app_build && (
          <p className="border-t border-border px-5 py-3 text-xs text-muted">
            {t('Build runs')} <code className="font-mono">{site.app_build}</code>{t(', then restart the app to load the new code.')}
          </p>
        )}
      </Card>
      {children}
      <Card>
        <CardHeader
          title={web ? t('{name} output', { name }) : t('App output')}
          description={web ? t('Start-up messages and errors. Visits are in the access log.') : t('Last 300 lines written by the app (stdout and stderr).')}
          actions={
            <Button size="sm" variant="secondary" icon={<RefreshCw className="size-3.5" />} loading={log.loading} onClick={log.reload}>
              {t('Refresh')}
            </Button>
          }
        />
        <div className="p-4">
          <pre className="h-[360px] overflow-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed whitespace-pre text-term-fg">{log.data?.text || (log.loading ? t('Loading…') : t('No output yet.'))}</pre>
        </div>
      </Card>
    </div>
  )
}

function ComposeTab({ site, jobs, onJob }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void }) {
  const t = useT()
  const { can } = useAuth()
  const toast = useToast()
  const status = useApi<AppStatus>(`/sites/${site.id}/app`)
  const log = useApi<{ text: string }>(`/sites/${site.id}/log?log=app`)
  useLive(status.reload, { every: 5000, on: jobDone('site.') })
  useLive(log.reload, { every: 5000 })
  const [busy, setBusy] = useState('')
  const manage = can('sites.manage') && can('docker.manage')
  const run = async (op: string) => {
    setBusy(op)
    try {
      onJob(await api.post<Job>(`/sites/${site.id}/app`, { op }))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }
  const working = (op: string) => busy === op || jobs.running('site.app', { op })
  const blocked = !!busy || jobs.running('site.app') // one at a time
  const st = status.data
  const containers = st?.containers ?? []
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={t('Containers')}
          description={
            <>
              {t('Docker Compose project in')} <code className="font-mono text-xs">/www/wwwroot/{site.domain}</code>
              {t('; Nginx forwards the domain to 127.0.0.1:{port}.', { port: site.app_port })}
            </>
          }
          actions={
            <Button size="sm" variant="ghost" icon={<RefreshCw className="size-3.5" />} loading={status.loading} onClick={status.reload}>
              {t('Refresh')}
            </Button>
          }
        />
        <div className="space-y-4 p-5 text-[13px]">
          <div className="flex flex-wrap items-center gap-3">
            <Badge tone={st?.state === 'active' ? 'ok' : 'neutral'}>{st ? (st.state === 'active' ? t('Running') : t('Stopped')) : '…'}</Badge>
            {manage && (
              <div className="ml-auto flex flex-wrap gap-2">
                <Button size="sm" icon={<Play className="size-3.5" />} loading={working('start')} disabled={blocked} onClick={() => run('start')}>
                  {t('Build & start')}
                </Button>
                <Button size="sm" variant="secondary" icon={<RotateCw className="size-3.5" />} disabled={!containers.length || blocked} loading={working('restart')} onClick={() => run('restart')}>
                  {t('Restart')}
                </Button>
                <Button size="sm" variant="secondary" icon={<Square className="size-3.5" />} disabled={!st?.running || blocked} loading={working('stop')} onClick={() => run('stop')}>
                  {t('Stop')}
                </Button>
              </div>
            )}
          </div>
          {containers.length > 0 ? (
            <ul className="divide-y divide-border rounded-lg border border-border">
              {containers.map((c) => (
                <li key={c.Name} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-3 py-2">
                  <span className="font-medium">{c.Service}</span>
                  <span className="font-mono text-xs text-muted">{c.Image}</span>
                  <span className={cx('ml-auto text-xs', c.State === 'running' ? 'text-ok-text' : 'text-muted')}>{c.Status || c.State}</span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-muted">{t('No containers yet. Upload compose.yaml (and your Dockerfile) to the website folder, then click Build & start.')}</p>
          )}
        </div>
        <p className="border-t border-border px-5 py-3 text-xs text-muted">
          {t('Build & start checks compose.yaml first: privileged containers, host networking, extra capabilities, devices and folders outside the website folder are refused, and ports must be published on 127.0.0.1.')}
        </p>
      </Card>
      <Card>
        <CardHeader
          title={t('Container output')}
          description={t('Last 300 lines of every container.')}
          actions={
            <Button size="sm" variant="secondary" icon={<RefreshCw className="size-3.5" />} loading={log.loading} onClick={log.reload}>
              {t('Refresh')}
            </Button>
          }
        />
        <div className="p-4">
          <pre className="h-[360px] overflow-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed whitespace-pre text-term-fg">{log.data?.text || (log.loading ? t('Loading…') : t('No output yet.'))}</pre>
        </div>
      </Card>
    </div>
  )
}

/** Folder holding the website's code. */
function sitePath(site: Site) {
  const base = `/www/wwwroot/${site.domain}`
  if (site.type === 'compose') return base
  if (isAppType(site.type)) return site.flat ? base : `${base}/app`
  const root = site.doc_root || 'public'
  return root === '.' ? base : `${base}/${root}`
}

function DangerTab({ site }: { site: Site }) {
  const t = useT()
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  return (
    <Card className="border-danger/40">
      <CardHeader title={t('Delete website')} description={t('Removes the Nginx site and PHP pool. Linked databases can be deleted with it.')} />
      <div className="p-5">
        <Button variant="danger" icon={<Trash2 className="size-4" />} onClick={() => setOpen(true)}>
          {t('Delete {domain}', { domain: site.domain })}
        </Button>
      </div>
      {open && <DeleteSiteModal site={site} onClose={() => setOpen(false)} onDeleted={() => navigate('/websites', { replace: true })} />}
    </Card>
  )
}

interface SiteStats {
  since: number
  bucket: number
  series: { t: number; requests: number; bytes: number; errors: number }[]
  requests: number
  bytes: number
  visitors: number
  status: number[]
  paths: Count[]
  ips: Count[]
  referers: Count[]
  codes: Count[]
  approx?: boolean
}

const ranges = [
  { value: '1', label: '1h' },
  { value: '24', label: '24h' },
  { value: '168', label: '7d' },
  { value: '720', label: '30d' },
]

/** Requests, bandwidth and errors from the website's Nginx access log. */
function MonitoringTab({ site, onSaved }: { site: Site; onSaved: () => void }) {
  const tr = useT()
  const [hours, setHours] = useState('24')
  const res = useApi<SiteStats>(`/sites/${site.id}/stats?hours=${hours}`)
  const updatedAt = useLive(res.reload, { every: Number(hours) > 24 ? 60_000 : 15_000 })
  const st = res.data
  const fmtX = (t: number) => chartTime(t, Number(hours))
  const pct = (n: number) => (st?.requests ? `${((n / st.requests) * 100).toFixed(1)}%` : '0%')
  const classes: Count[] = st ? [2, 3, 4, 5].map((d) => ({ key: `${d}xx`, count: st.status[d] ?? 0 })) : []
  const classLabel: Record<string, string> = { '2xx': '2xx · Success', '3xx': '3xx · Redirect', '4xx': '4xx · Client error', '5xx': '5xx · Server error' }
  return (
    <>
      <DiskCard site={site} onSaved={onSaved} />
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <Segmented label={tr('Time range')} value={hours} onChange={setHours} options={ranges} />
        <div className="flex items-center gap-3 text-xs text-muted">
          {st?.approx && <span>{tr('Very busy log: totals are approximate.')}</span>}
          {st && <LiveStamp at={updatedAt} />}
          <IconButton label={tr('Refresh')} onClick={res.reload}>
            <RefreshCw className={cx('size-4', res.loading && 'animate-spin')} />
          </IconButton>
        </div>
      </div>
      {res.error && <Alert>{res.error}</Alert>}
      {!st ? (
        !res.error && <Loading />
      ) : (
        <>
          <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
            <StatTile label={tr('Requests')} value={st.requests.toLocaleString()} sub={tt('{n} per minute', { n: (st.requests / (Number(hours) * 60)).toFixed(st.requests / (Number(hours) * 60) < 10 ? 1 : 0) })} />
            <StatTile label={tr('Visitors')} value={st.visitors.toLocaleString()} sub={tt("unique IP addresses")} />
            <StatTile label={tr('Bandwidth')} value={bytes(st.bytes)} sub={tt("sent to visitors")} />
            <StatTile label={tr('Server errors')} value={(st.status[5] ?? 0).toLocaleString()} sub={tr('{pct} of requests (5xx)', { pct: pct(st.status[5] ?? 0) })} />
          </div>
          <div className="mb-6 grid grid-cols-1 gap-6 xl:grid-cols-2">
            <Card className="p-5">
              <h2 className="mb-3 text-sm font-semibold">{tr('Requests')}</h2>
              <LineChart title={tr('Requests')} series={[{ name: 'Requests', color: 'var(--kp-series-1)' }]} points={st.series.map((b) => ({ t: b.t, v: [b.requests] }))} yFormat={(v) => Math.round(v).toLocaleString()} xFormat={fmtX} height={180} />
            </Card>
            <Card className="p-5">
              <h2 className="mb-3 text-sm font-semibold">{tr('Bandwidth')}</h2>
              <LineChart title={tr('Bandwidth')} series={[{ name: 'Bandwidth', color: 'var(--kp-series-1)' }]} points={st.series.map((b) => ({ t: b.t, v: [b.bytes] }))} yFormat={(v) => bytes(v)} xFormat={fmtX} height={180} />
            </Card>
          </div>
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-2 xl:grid-cols-3">
            <Card>
              <CardHeader title={tr('Top pages')} />
              <Ranked items={st.paths.slice(0, 10)} label={(c) => <span className="font-mono text-xs">{c.key}</span>} />
            </Card>
            <Card>
              <CardHeader title={tr('Top visitors')} />
              <Ranked items={st.ips.slice(0, 10)} label={(c) => <span className="font-mono text-xs">{c.key}</span>} />
            </Card>
            <Card>
              <CardHeader title={tr('Responses')} />
              <Ranked items={classes} label={(c) => `${tt(classLabel[c.key])} · ${pct(c.count)}`} />
            </Card>
            <Card>
              <CardHeader title={tr('Status codes')} />
              <Ranked items={st.codes.slice(0, 8)} label={(c) => <span className="font-mono text-xs">{c.key}</span>} />
            </Card>
            <Card className="lg:col-span-2 xl:col-span-2">
              <CardHeader title={tr('Referrers')} />
              <Ranked items={st.referers.slice(0, 8)} label={(c) => <span className="text-xs">{c.key}</span>} empty={tr('No referrers in this period.')} />
            </Card>
          </div>
          <p className="mt-4 text-xs text-subtle">{tr('From the Nginx access log of this website. Visitors are counted by IP address.')}</p>
        </>
      )}
    </>
  )
}

export default function SiteDetail() {
  const t = useT()
  const { id } = useParams()
  const { panelName } = useBranding()
  const { can } = useAuth()
  const site = useApi<Site>(`/sites/${id}`)
  const server = useApi<Server>('/server')
  // The open tab lives in the URL so a reload or a shared link opens the same tab.
  const [params, setParams] = useSearchParams()
  const setTab = (v: Tab) => setParams(v === 'settings' ? {} : { tab: v }, { replace: true })
  const [jobId, setJobId] = useState<string | null>(null)
  const jobs = useOpenJobs(id)
  const onJob = (j: Job) => {
    jobs.track(j)
    setJobId(j.id)
  }
  const [term, setTerm] = useState(false)
  const [cloning, setCloning] = useState(false)
  useDocumentTitle(site.data?.domain ?? t('Website'), panelName)
  const reload = site.reload
  // A finished delete is handled by DeleteSiteModal, which leaves this page.
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).site_id === id && (e.data as Job).action !== 'site.delete' && reload(), [id, reload]))
  usePollWhile(site.data?.status === 'pending', reload)

  // The data of the website opened before stays until the new one has loaded.
  if (site.data?.id !== id && site.loading) return <Loading />
  if (!site.data || site.data.id !== id) return <Alert>{site.error ?? t('Website not found')}</Alert>
  const s = site.data
  const url = `${s.ssl ? 'https' : 'http'}://${s.domain}`
  const tabs: { value: Tab; label: string }[] = [
    { value: 'settings', label: t('Settings') },
    { value: 'monitoring', label: t('Monitoring') },
    ...(runsApp(s.type) ? [{ value: 'app' as Tab, label: t('App') }] : []),
    ...(hasWeb(s) ? [{ value: 'web' as Tab, label: webServerName(s.web_server) }] : []),
    { value: 'ssl', label: 'SSL' },
    { value: 'extras', label: s.type === 'php' ? t('Access & PHP') : t('Access & redirects') },
    ...(s.type !== 'compose' ? [{ value: 'git' as Tab, label: 'Git' }] : []),
    { value: 'errors', label: t('Error pages') },
    ...(can('terminal') ? [{ value: 'nginx' as Tab, label: 'Nginx' }] : []),
    { value: 'logs', label: t('Logs') },
    { value: 'activity', label: t('Activity') },
    ...(can('sites.create') ? [{ value: 'danger' as Tab, label: t('Delete') }] : []),
  ]
  const tab = tabs.find((x) => x.value === params.get('tab'))?.value ?? 'settings'

  return (
    <>
      <Breadcrumbs items={[{ label: t('Websites'), to: '/websites' }, { label: s.domain }]} />
      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="truncate text-[22px] font-semibold tracking-tight">{s.domain}</h1>
            <SiteStatus site={s} />
          </div>
          <p className="mt-1 text-muted">
            {siteTypeLabel(s)}
            {s.aliases.length > 0 && ` · ${s.aliases.join(', ')}`}
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          {can('files') && (
            <Link
              to={`/files?${new URLSearchParams({ site: s.id })}`}
              title={t('Open /www/wwwroot/{domain} in Files', { domain: s.domain })}
              className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-surface px-4 text-sm font-medium hover:bg-surface-2"
            >
              <FolderOpen className="size-4" aria-hidden /> {t('Files')}
            </Link>
          )}
          {can('terminal') && (
            <button
              type="button"
              onClick={() => setTerm(true)}
              title={t('Open a shell in /www/wwwroot/{domain}', { domain: s.domain })}
              className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-surface px-4 text-sm font-medium hover:bg-surface-2"
            >
              <SquareTerminal className="size-4" aria-hidden /> {t('Terminal')}
            </button>
          )}
          {can('sites.create') && (s.type === 'php' || s.type === 'static') && (
            <button
              type="button"
              onClick={() => setCloning(true)}
              disabled={s.status === 'pending'}
              title={t('Copy this website to another domain (staging)')}
              className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-surface px-4 text-sm font-medium hover:bg-surface-2 disabled:opacity-50"
            >
              <Copy className="size-4" aria-hidden /> {t('Copy')}
            </button>
          )}
          <a href={url} target="_blank" rel="noopener noreferrer" className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-surface px-4 text-sm font-medium hover:bg-surface-2">
            {t('Visit')} <ExternalLink className="size-4" aria-hidden />
          </a>
        </div>
      </div>
      {s.status === 'error' && (
        <div className="mb-5">
          <Alert>{t('The last change failed and the previous configuration was kept. Open the Activity tab for the log.')}</Alert>
        </div>
      )}
      <div className="mb-6">
        <Tabs
          value={tab}
          onChange={setTab}
          tabs={tabs}
        />
      </div>
      {tab === 'settings' && s.nginx_custom && (
        <div className="mb-4">
          <Alert tone="warn">{t('This website uses its own nginx config: domain, document root, PHP and upload changes are saved but not applied to nginx. Switch back in the Nginx tab.')}</Alert>
        </div>
      )}
      {tab === 'settings' && <SettingsTab site={s} server={server.data ?? undefined} jobs={jobs} onJob={onJob} />}
      {tab === 'monitoring' && <MonitoringTab site={s} onSaved={site.reload} />}
      {tab === 'app' && (s.type === 'compose' ? <ComposeTab site={s} jobs={jobs} onJob={onJob} /> : <AppTab site={s} jobs={jobs} onJob={onJob} />)}
      {tab === 'web' && (
        <AppTab key={s.web_server} site={s} jobs={jobs} onJob={onJob} web>
          {can('sites.manage') && <ConfigEditor site={s} jobs={jobs} onJob={onJob} web />}
        </AppTab>
      )}
      {tab === 'ssl' && <SSLTab site={s} server={server.data ?? undefined} jobs={jobs} onJob={onJob} />}
      {tab === 'extras' && <ExtrasTab site={s} jobs={jobs} onJob={onJob} canEdit={can('sites.manage')} />}
      {tab === 'git' && <GitTab site={s} jobs={jobs} onJob={onJob} canEdit={can('sites.manage')} />}
      {tab === 'errors' && <ErrorPagesTab site={s} jobs={jobs} onJob={onJob} canEdit={can('sites.manage')} />}
      {tab === 'nginx' && (
        <div className="space-y-6">
          <SnippetEditor site={s} jobs={jobs} onJob={onJob} />
          <ConfigEditor site={s} jobs={jobs} onJob={onJob} />
        </div>
      )}
      {tab === 'logs' && <LogsTab site={s} />}
      {tab === 'activity' && (
        <Card>
          <JobsTable siteId={s.id} />
        </Card>
      )}
      {tab === 'danger' && <DangerTab site={s} />}
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
      {cloning && <CloneSiteModal site={s} onClose={() => setCloning(false)} />}
      {term && <TerminalModal query={new URLSearchParams({ site: s.id, as: 'site' }).toString()} folder={`/www/wwwroot/${s.domain}`} asRoot={false} onClose={() => setTerm(false)} />}
    </>
  )
}
