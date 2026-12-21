import { useCallback, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { Check, Copy, Database as DbIcon, ExternalLink, Eye, EyeOff, KeyRound, Plus, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, useTouched } from '../lib/hooks'
import { dbNameError, systemPasswordError } from '../lib/validate'
import { useLive } from '../lib/live'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { ago } from '../lib/format'
import type { Database, Job, Site } from '../lib/types'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { AppLogo } from '../components/applogo'
import { Alert, Badge, Button, Card, ConfirmModal, EmptyState, Field, IconButton, Input, Loading, Modal, PageHeader, Select, Table, useCopy, useToast } from '../components/ui'
import { useT } from '../lib/i18n'
import { freeDbName, siteDbBase } from '../lib/dbname'
import { Credentials } from '../components/dbcredentials'

interface DbList {
  databases: Database[]
  engines: Record<string, boolean>
  ports?: Record<string, number>
}

type ToolId = 'phpmyadmin' | 'pgadmin'
interface ToolState {
  installed: boolean
  ready: boolean
  path?: string
}
interface DbTools {
  port: number
  nginx: boolean
  php: boolean
  pg_login: boolean
  phpmyadmin: ToolState
  pgadmin: ToolState
  webmail?: ToolState
}
const toolName: Record<ToolId, string> = { phpmyadmin: 'phpMyAdmin', pgadmin: 'pgAdmin' }
const toolFor = (engine: string): ToolId => (engine === 'postgresql' ? 'pgadmin' : 'phpmyadmin')
const toolURL = (t: DbTools, id: ToolId) => `https://${location.hostname}:${t.port}${t[id].path}`

/** Publishes phpMyAdmin / pgAdmin on their own HTTPS port (admins only). */
function ToolsSetup({ tools, onClose, onJob }: { tools: DbTools; onClose: () => void; onJob: (id: string) => void }) {
  const tr = useT()
  const toast = useToast()
  const [port, setPort] = useState(String(tools.port || 888))
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const needLogin = tools.pgadmin.installed && !tools.pg_login
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const j = await api.post<{ id: string }>('/dbtools', { port: Number(port), pg_email: email, pg_password: password })
      onJob(j.id)
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  const names = (['phpmyadmin', 'pgadmin'] as ToolId[]).filter((t) => tools[t].installed).map((t) => toolName[t])
  return (
    <Modal
      open
      onClose={onClose}
      title={tr('Set up web access')}
      description={tr('{v0} will be served by Nginx on a separate HTTPS port, under a random secret path.', { v0: names.join(' and ') })}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {tr('Cancel')}
          </Button>
          <Button loading={busy} disabled={!port || (needLogin && (!email || password.length < 8))} onClick={submit}>
            {tr('Set up')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={tr('Port')} htmlFor="tools-port" hint={tr('Default 888. KitePanel opens it in UFW when the firewall is on; open it in your cloud provider\'s firewall too.')}>
          <Input id="tools-port" type="number" min={1} max={65535} value={port} onChange={(e) => setPort(e.target.value)} />
        </Field>
        {needLogin && (
          <fieldset className="space-y-3 rounded-lg border border-border p-4">
            <legend className="px-1 text-[13px] font-medium">{tr('First pgAdmin login')}</legend>
            <Field label={tr('Email')} htmlFor="pga-email">
              <Input id="pga-email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} />
            </Field>
            <Field label={tr('Password')} htmlFor="pga-pass" hint={tr('At least 8 characters. Not stored by KitePanel.')}>
              <Input id="pga-pass" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
            </Field>
          </fieldset>
        )}
        <p className="text-xs text-muted">{tr('The port uses a self-signed certificate, so your browser asks you to accept it the first time. Sign in with a database user (phpMyAdmin) or the login above (pgAdmin).')}</p>
      </div>
    </Modal>
  )
}

const engineName = { mysql: 'MariaDB / MySQL', postgresql: 'PostgreSQL' }

function CreateDb({
  engines,
  sites,
  taken,
  onClose,
  onCreated,
}: {
  engines: Record<string, boolean>
  sites: Site[]
  taken: Database[]
  onClose: () => void
  onCreated: (db: Database, password: string, job: Job) => void
}) {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const admin = can('sites.create')
  const first = (Object.keys(engines) as Database['engine'][]).find((e) => engines[e]) ?? 'mysql'
  const [f, setF] = useState({ engine: first, name: '', username: '', password: '', site_id: admin ? '' : String(sites[0]?.id ?? ''), note: '' })
  const touched = useTouched()
  const errs = { name: dbNameError(f.name), username: dbNameError(f.username), password: systemPasswordError(f.password) }
  const [userTouched, setUserTouched] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await api.post<{ database: Database; password: string; job: Job }>('/databases', { ...f, site_id: f.site_id || null })
      onCreated(r.database, r.password, r.job)
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  const ident = (v: string) => v.toLowerCase().replace(/[^a-z0-9_]/g, '_').slice(0, 32)
  const nameTaken = taken.some((d) => d.name === f.name)
  const userTaken = taken.some((d) => d.username === f.username)
  const generate = () => {
    const site = sites.find((s) => s.id === f.site_id)
    const name = freeDbName(site ? siteDbBase(site.domain) : 'db', [...taken.map((d) => d.name), ...taken.map((d) => d.username)])
    setUserTouched(false)
    setF({ ...f, name, username: name })
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Create database')}
      description={t('Creates the database and a user that can only access it, from this server (localhost).')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!f.name || !f.username || !engines[f.engine] || nameTaken || userTaken || Object.values(errs).some(Boolean)} onClick={submit}>
            {t('Create')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={t('Engine')} htmlFor="db-engine">
          <Select id="db-engine" value={f.engine} onChange={(e) => setF({ ...f, engine: e.target.value as Database['engine'] })}>
            {(['mysql', 'postgresql'] as const).map((e) => (
              <option key={e} value={e} disabled={!engines[e]}>
                {engineName[e]}
                {engines[e] ? '' : t(' (not installed)')}
              </option>
            ))}
          </Select>
        </Field>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field
            label={t('Database name')}
            htmlFor="db-name"
            error={touched.show('name', errs.name)}
            hint={
              <>
                {nameTaken ? <span className="text-danger-text">{t('This name is already used.')}</span> : t('Lowercase letters, digits and _')}{' '}
                <button type="button" className="font-medium text-primary-text hover:underline" onClick={generate}>
                  {t('Generate')}
                </button>
              </>
            }
          >
            <Input
              id="db-name"
              onBlur={touched.blur('name')}
              value={f.name}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setF({ ...f, name: ident(e.target.value), username: userTouched ? f.username : ident(e.target.value) })}
            />
          </Field>
          <Field label={t('Username')} htmlFor="db-user" error={touched.show('username', errs.username)} hint={userTaken ? <span className="text-danger-text">{t('This user is already used.')}</span> : undefined}>
            <Input
              id="db-user"
              onBlur={touched.blur('username')}
              value={f.username}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => {
                setUserTouched(true)
                setF({ ...f, username: ident(e.target.value) })
              }}
            />
          </Field>
        </div>
        <Field label={t('Password')} htmlFor="db-pass" error={touched.show('password', errs.password)} hint={t('Leave empty to generate a strong one (shown after creation).')}>
          <Input id="db-pass" type="password" onBlur={touched.blur('password')} value={f.password} autoComplete="new-password" onChange={(e) => setF({ ...f, password: e.target.value })} />
        </Field>
        <Field label={t('Website')} htmlFor="db-site" hint={admin ? t('Links the database so that the website’s developers can manage it.') : undefined}>
          <Select id="db-site" value={f.site_id} onChange={(e) => setF({ ...f, site_id: e.target.value })}>
            {admin && <option value="">{t('None')}</option>}
            {sites.map((s) => (
              <option key={s.id} value={s.id}>
                {s.domain}
              </option>
            ))}
          </Select>
        </Field>
      </div>
    </Modal>
  )
}

export default function Databases() {
  const tr = useT()
  const { panelName } = useBranding()
  useDocumentTitle(tr('Databases'), panelName)
  const { can } = useAuth()
  const toast = useToast()
  const list = useApi<DbList>('/databases')
  const sites = useApi<Site[]>('/sites')
  const [creating, setCreating] = useState(false)
  const [creds, setCreds] = useState<{ db: Database; password: string; port?: number } | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const jobs = useOpenJobs()
  const [deleting, setDeleting] = useState<Database | null>(null)
  const [resetting, setResetting] = useState<Database | null>(null)
  const [pwReset, setPwReset] = useState(0) // a shown password is the old one after a reset
  const [setup, setSetup] = useState(false)
  const tools = useApi<DbTools>(can('sites.manage') ? '/dbtools' : null)
  const navigate = useNavigate()
  const reload = list.reload
  const reloadTools = tools.reload
  useRealtimeEvent(useCallback((e: RtEvent) => (e.type === 'server.apps' || (e.type === 'job.done' && (e.data as Job).action === 'dbtools.sync')) && reloadTools(), [reloadTools]))
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).action.startsWith('db.') && reload(), [reload]))
  useLive(reload, { every: 60_000 }) // databases made outside this tab or by another admin

  if (list.loading && !list.data) return <Loading />
  if (!list.data) return <Alert>{list.error ?? tr('Could not load databases')}</Alert>
  const { databases, engines } = list.data
  const anyEngine = Object.values(engines).some(Boolean)
  const manage = can('sites.manage') && (can('sites.create') || (sites.data?.length ?? 0) > 0)
  const siteName = new Map((sites.data ?? []).map((s) => [s.id, s.domain]))
  const admin = can('apps.manage')
  const openTool = (id: ToolId) => {
    const t = tools.data
    if (!t) return
    if (t[id].ready) window.open(toolURL(t, id), '_blank', 'noopener,noreferrer')
    else if (!admin) toast('info', tr('{v0} is not set up yet. Ask an administrator.', { v0: toolName[id] }))
    else if (!t[id].installed) navigate(`/apps?install=${id}`)
    else setSetup(true)
  }
  // phpMyAdmin opens signed in as the database's own user (one-time link from the panel).
  const signOn = async (d: Database) => {
    const win = window.open('about:blank', '_blank') // opened on the click, or popup blockers stop it
    try {
      const r = await api.post<{ port: number; path: string }>(`/databases/${d.id}/phpmyadmin`)
      if (!win) return toast('info', tr('Allow pop-ups for the panel to open phpMyAdmin.'))
      win.opener = null
      win.location.href = `https://${location.hostname}:${r.port}${r.path}`
    } catch (e) {
      win?.close()
      toast('danger', errorMessage(e))
    }
  }
  const toolButtons = (['phpmyadmin', 'pgadmin'] as ToolId[]).filter((id) => can('sites.manage') && engines[id === 'pgadmin' ? 'postgresql' : 'mysql'])

  return (
    <>
      <PageHeader
        title={tr('Databases')}
        description={tr('MariaDB/MySQL and PostgreSQL databases with their own users. Passwords are kept encrypted; show or copy them from the list.')}
        actions={
          <div className="flex flex-wrap gap-2">
            {toolButtons.map((id) => (
              <Button
                key={id}
                variant="secondary"
                icon={<AppLogo id={id} name={toolName[id]} size="xs" />}
                loading={!tools.data?.[id].ready && jobs.running('dbtools.sync')}
                disabled={!tools.data || (!admin && !tools.data[id].ready)}
                title={tools.data?.[id].ready ? tr('Open {v0} in a new tab', { v0: toolName[id] }) : tools.data?.[id].installed ? tr('Set up web access') : tr('Install {v0} from the App Store', { v0: toolName[id] })}
                onClick={() => openTool(id)}
              >
                {toolName[id]}
                {tools.data?.[id].ready ? <ExternalLink className="size-3.5 text-subtle" aria-hidden /> : null}
              </Button>
            ))}
            {manage && (
              <Button icon={<Plus className="size-4" />} disabled={!anyEngine} onClick={() => setCreating(true)}>
                {tr('Create database')}
              </Button>
            )}
          </div>
        }
      />
      {!anyEngine && (
        <div className="mb-5">
          <Alert tone="info">
            {tr('No database server is installed.')}{' '}
            {can('apps.manage') ? (
              <Link to="/apps?install=mariadb" className="font-medium underline">
                {tr('Install MariaDB, MySQL or PostgreSQL from the App Store')}
              </Link>
            ) : (
              tr('Ask an administrator to install one from the App Store.')
            )}
          </Alert>
        </div>
      )}
      <Card>
        {databases.length === 0 ? (
          <EmptyState icon={<DbIcon className="size-6" />} title={tr('No databases yet')} description={tr('Create a database and user for each application.')} />
        ) : (
          <Table>
            <thead>
              <tr>
                <th>{tr('Database')}</th>
                <th>{tr('User')}</th>
                {manage && <th>{tr('Password')}</th>}
                <th>{tr('Engine')}</th>
                <th className="hidden md:table-cell">{tr('Website')}</th>
                <th className="hidden 2xl:table-cell">{tr('Created')}</th>
                {manage && <th className="w-px" aria-label={tr('Actions')} />}
              </tr>
            </thead>
            <tbody>
              {databases.map((d) => (
                <tr key={d.id}>
                  <td>
                    <span className="font-medium">{d.name}</span>
                    {d.status !== 'active' && (
                      <Badge className="ml-2" tone={d.status === 'error' ? 'danger' : 'primary'}>
                        {d.status === 'pending' ? tr('Creating…') : d.status === 'deleting' ? tr('Deleting…') : tr('Error')}
                      </Badge>
                    )}
                  </td>
                  <td className="font-mono text-[13px]">{d.username}</td>
                  {manage && (
                    <td>
                      <PasswordCell key={pwReset} db={d} />
                    </td>
                  )}
                  <td className="text-muted">{engineName[d.engine]}</td>
                  <td className="hidden text-muted md:table-cell">{d.site_id ? (siteName.get(d.site_id) ?? '-') : '-'}</td>
                  <td className="hidden text-muted 2xl:table-cell">{ago(d.created_at)}</td>
                  {manage && (
                    <td>
                      <div className="flex justify-end gap-2">
                        {tools.data?.[toolFor(d.engine)].ready && (
                          <Button
                            size="sm"
                            variant="ghost"
                            icon={<ExternalLink className="size-3.5" />}
                            disabled={d.status !== 'active'}
                            title={d.engine === 'mysql' && d.has_password ? tr('Signed in as {user}', { user: d.username }) : undefined}
                            onClick={() => (d.engine === 'mysql' && d.has_password ? signOn(d) : openTool(toolFor(d.engine)))}
                            aria-label={tr('Open {name} in {v1}', { name: d.name, v1: toolName[toolFor(d.engine)] })}
                          >
                            {toolName[toolFor(d.engine)]}
                          </Button>
                        )}
                        <Button size="sm" variant="secondary" icon={<KeyRound className="size-3.5" />} loading={jobs.running('db.password', { id: d.id })} disabled={d.status !== 'active'} onClick={() => setResetting(d)}>
                          {tr('Password')}
                        </Button>
                        <Button size="sm" variant="ghost" className="hover:text-danger-text" icon={<Trash2 className="size-3.5" />} loading={d.status === 'deleting'} onClick={() => setDeleting(d)}>
                          {tr('Delete')}
                        </Button>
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
        <CreateDb
          engines={engines}
          sites={sites.data ?? []}
          taken={databases}
          onClose={() => setCreating(false)}
          onCreated={(db, password) => {
            setCreating(false)
            setCreds({ db, password, port: list.data?.ports?.[db.engine] })
            reload()
          }}
        />
      )}
      <Credentials info={creds} onClose={() => setCreds(null)} />
      {setup && tools.data && (
        <ToolsSetup
          tools={tools.data}
          onClose={() => setSetup(false)}
          onJob={(id) => {
            setSetup(false)
            setJobId(id)
          }}
        />
      )}
      <ConfirmModal
        open={!!resetting}
        title={tr('Reset password of {username}?', { username: resetting?.username })}
        message={tr('A new strong password is generated. Update your application\'s configuration right after.')}
        confirmLabel={tr('Reset password')}
        onClose={() => setResetting(null)}
        onConfirm={async () => {
          try {
            const r = await api.post<{ password: string }>(`/databases/${resetting!.id}/password`, { password: '' })
            setCreds({ db: resetting!, password: r.password, port: list.data?.ports?.[resetting!.engine] })
            setPwReset((n) => n + 1)
            toast('ok', tr('Password reset'))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <ConfirmModal
        open={!!deleting}
        danger
        title={tr('Delete database {name}?', { name: deleting?.name })}
        message={tr('The database, all its data and its user are permanently deleted.')}
        confirmLabel={tr('Delete database')}
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            const j = await api.del<Job>(`/databases/${deleting!.id}`)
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

/** Masked password: fetched only to show or copy it, never kept in the page. */
function PasswordCell({ db }: { db: Database }) {
  const tr = useT()
  const toast = useToast()
  const [shown, setShown] = useState<string | null>(null)
  const { copied, copy: copyText } = useCopy()
  const [busy, setBusy] = useState(false)
  if (!db.has_password) {
    return (
      <span className="text-subtle" title={tr('Not saved by the panel. Reset the password to save it.')}>
        —
      </span>
    )
  }
  const fetchPw = async () => {
    setBusy(true)
    try {
      return (await api.get<{ password: string }>(`/databases/${db.id}/password`)).password
    } catch (e) {
      toast('danger', errorMessage(e))
      return null
    } finally {
      setBusy(false)
    }
  }
  const toggle = async () => {
    if (shown !== null) return setShown(null)
    setShown(await fetchPw())
  }
  const copy = async () => {
    const pw = shown ?? (await fetchPw())
    if (pw !== null) await copyText(pw)
  }
  return (
    <div className="flex items-center gap-0.5 whitespace-nowrap">
      <code className="max-w-40 truncate font-mono text-[13px]">{shown ?? '••••••••'}</code>
      <IconButton label={shown !== null ? tr('Hide password') : tr('Show password')} onClick={toggle} disabled={busy} className="size-7!">
        {shown !== null ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
      </IconButton>
      <IconButton label={copied ? tr('Copied') : tr('Copy password')} onClick={copy} disabled={busy} className="size-7!">
        {copied ? <Check className="size-3.5 text-ok-text" /> : <Copy className="size-3.5" />}
      </IconButton>
    </div>
  )
}
