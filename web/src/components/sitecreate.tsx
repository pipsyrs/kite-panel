import { useState } from 'react'
import { api, ApiError, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { dbEngines, freeDbName, siteDbBase } from '../lib/dbname'
import { useApi } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { installError, installMissing, isInstallApp, newAdminUser } from '../lib/siteinstall'
import type { Database, Job, Server, Site } from '../lib/types'
import { Credentials } from './dbcredentials'
import { JobProgress } from './jobs'
import { emptySiteForm, formToBody, isAppType, SiteFields, type SiteFormValue } from './siteform'
import { AdminCredentials, InstallFields, type AdminLogin, type InstallValue } from './siteinstall'
import { Alert, Button, Checkbox, Field, Input, Modal, Select, useToast } from './ui'

type NewDb = { db: Database; password: string; port?: number }
type NewAdmin = { username: string; password: string }

function CreateSite({
  server,
  wordpress,
  onClose,
  onCreated,
}: {
  server?: Server
  /** Only WordPress, not another kind of website. */
  wordpress?: boolean
  onClose: () => void
  onCreated: (site: Site, job: Job, db?: NewDb, dbError?: string, admin?: NewAdmin) => void
}) {
  const t = useT()
  const toast = useToast()
  const { can, me } = useAuth()
  const [form, setForm] = useState<SiteFormValue>(() => (wordpress ? { ...emptySiteForm(server), type: 'php', preset: 'wordpress' } : emptySiteForm(server)))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const canDb = can('sites.manage') && dbEngines(server).length > 0
  const [inst, setInst] = useState<InstallValue>(() => ({ on: true, title: '', user: newAdminUser(), email: me?.user.email ?? '', ssl: true }))
  const app = form.type === 'php' && isInstallApp(form.preset) && can('sites.manage') ? form.preset : null
  const oldPHP = app === 'laravel' && (form.php_version === '8.0' || form.php_version === '8.1')
  const installing = !!app && inst.on && !oldPHP && installMissing(app, server).length === 0
  const engines = dbEngines(server).filter((e) => !(installing && app === 'wordpress') || e.engine === 'mysql')
  const [starter, setStarter] = useState(false)
  // The sample Compose project starts right away, which needs the Docker permission.
  const starterOK = isAppType(form.type) || (formToBody(form).doc_root === '.' && form.type !== 'proxy')
  const [db, setDb] = useState({ on: false, engine: engines[0]?.engine ?? 'mysql', name: '', edited: false })
  const engine = engines.some((e) => e.engine === db.engine) ? db.engine : (engines[0]?.engine ?? 'mysql')
  const withDb = canDb && (db.on || installing)
  const existing = useApi<{ databases: Database[] }>(canDb ? '/databases' : null)
  const taken = (existing.data?.databases ?? []).flatMap((d) => [d.name, d.username])
  const dbName = db.edited ? db.name : form.domain.trim() ? freeDbName(siteDbBase(form.domain.trim()), taken) : ''
  const dbTaken = taken.includes(dbName)
  const adminErr = app ? installError(app, inst) : { user: '', email: '' }
  const ready = form.domain.trim() !== '' && (!withDb || (dbName.length >= 2 && !dbTaken)) && (!installing || (!adminErr.user && !adminErr.email))
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      if (installing) {
        const r = await api.post<{ site: Site; job: Job; admin?: NewAdmin }>('/sites', {
          ...formToBody(form),
          install: {
            app,
            engine,
            db_name: dbName,
            title: inst.title.trim() || form.domain.trim(),
            admin_user: app === 'wordpress' ? inst.user : '',
            admin_email: app === 'wordpress' ? inst.email : '',
            ssl: inst.ssl && !!server?.apps.some((a) => a.id === 'certbot'),
          },
        })
        onCreated(r.site, r.job, undefined, undefined, r.admin)
        return
      }
      const r = await api.post<{ site: Site; job: Job }>('/sites', { ...formToBody(form), starter_page: starter && starterOK })
      let created: NewDb | undefined
      let dbError: string | undefined
      if (db.on && canDb) {
        try {
          const d = await api.post<{ database: Database; password: string }>('/databases', { engine, name: dbName, username: dbName, password: '', site_id: r.site.id, note: '' })
          created = { db: d.database, password: d.password, port: engines.find((e) => e.engine === engine)?.port }
        } catch (e) {
          dbError = errorMessage(e)
        }
      }
      onCreated(r.site, r.job, created, dbError)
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
      title={t(wordpress ? 'Add WordPress' : 'Add website')}
      description={t(wordpress ? 'Creates the website with its database and installs WordPress.' : 'Creates the Nginx site, an isolated Linux user and PHP-FPM pool, and /www/wwwroot/<domain>.')}
      size="lg"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!ready} onClick={submit}>
            {t('Create website')}
          </Button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (ready && !busy) submit()
        }}
        className="space-y-4"
      >
        {error && <Alert>{t(error)}</Alert>}
        <SiteFields value={form} onChange={setForm} server={server} isNew installing={installing} fixed={wordpress} />
        {app && <InstallFields app={app} value={inst} onChange={setInst} server={server} php={form.php_version} domain={form.domain.trim()} />}
        {starterOK && !installing && (
          <div className="rounded-lg border border-border p-3">
            <Checkbox
              label={isAppType(form.type) ? t('Create a sample app') : t('Create a starter page (index.html)')}
              description={t('Shows a "{domain} is ready" page so you can check the website works. Leave it off to start with an empty folder.', { domain: form.domain.trim() || 'domain' })}
              checked={starter}
              onChange={(e) => setStarter(e.target.checked)}
            />
          </div>
        )}
        {canDb && (
          <div className="space-y-3 rounded-lg border border-border p-3">
            {installing ? (
              <div className="text-[13px] font-medium">{t('Database')}</div>
            ) : (
              <Checkbox
                label={t('Also create a database')}
                description={t('A database and a user that can only access it, linked to this website. The password can be shown and copied later in Databases.')}
                checked={db.on}
                onChange={(e) => setDb({ ...db, on: e.target.checked })}
              />
            )}
            {withDb && (
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Field label={t('Engine')} htmlFor="site-db-engine">
                  <Select id="site-db-engine" value={engine} onChange={(e) => setDb({ ...db, engine: e.target.value as Database['engine'] })}>
                    {engines.map((e) => (
                      <option key={e.engine} value={e.engine}>
                        {e.engine === 'mysql' ? 'MariaDB / MySQL' : 'PostgreSQL'}
                      </option>
                    ))}
                  </Select>
                </Field>
                <Field
                  label={t('Database and user name')}
                  htmlFor="site-db-name"
                  hint={
                    <>
                      {dbTaken ? <span className="text-danger-text">{t('This name is already used.')}</span> : t('Lowercase letters, digits and _')}{' '}
                      <button type="button" className="font-medium text-primary-text hover:underline" onClick={() => setDb({ ...db, edited: true, name: freeDbName(siteDbBase(form.domain.trim() || 'db'), [...taken, dbName]) })}>
                        {t('Generate')}
                      </button>
                    </>
                  }
                >
                  <Input
                    id="site-db-name"
                    value={dbName}
                    autoComplete="off"
                    spellCheck={false}
                    placeholder="example_com"
                    onChange={(e) => setDb({ ...db, edited: true, name: e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, '_').slice(0, 32) })}
                  />
                </Field>
              </div>
            )}
          </div>
        )}
        <button type="submit" hidden />
      </form>
    </Modal>
  )
}

/**
 * Adds a website from the dialog to the end: its log, then the logins that are shown once.
 * onDone gets the website when all of that is closed.
 */
export function AddSite({
  open,
  server,
  wordpress,
  onClose,
  onCreated,
  onDone,
}: {
  open: boolean
  server?: Server
  wordpress?: boolean
  onClose: () => void
  onCreated: () => void
  onDone: (siteId: string) => void
}) {
  const t = useT()
  const toast = useToast()
  const [job, setJob] = useState<{ id: string; site: Site; db?: NewDb; admin?: NewAdmin } | null>(null)
  const [admin, setAdmin] = useState<(AdminLogin & { site: string }) | null>(null)
  const [creds, setCreds] = useState<(NewDb & { site: string }) | null>(null)
  return (
    <>
      {open && (
        <CreateSite
          server={server}
          wordpress={wordpress}
          onClose={onClose}
          onCreated={(site, j, db, dbError, login) => {
            onClose()
            onCreated()
            setJob({ id: j.id, site, db, admin: login })
            if (dbError) toast('danger', t('The website was created, but not its database: {v0}', { v0: dbError }))
          }}
        />
      )}
      <JobProgress
        jobId={job?.id ?? null}
        onClose={async () => {
          if (!job) return
          const id = job.site.id
          setJob(null)
          if (job.admin) {
            // Nothing to sign in to when the installation failed; still running counts as not failed.
            const [j, s] = await Promise.all([api.get<Job>(`/jobs/${job.id}`).catch(() => null), api.get<Site>(`/sites/${id}`).catch(() => null)])
            if (j?.status !== 'failed' && j?.status !== 'stopped') {
              setAdmin({ ...job.admin, url: `${s?.ssl ? 'https' : 'http'}://${job.site.domain}/wp-login.php`, site: id })
              return
            }
          }
          // An installation that failed before it created anything leaves no website to open.
          const gone = await api.get<Site>(`/sites/${id}`).then(() => false, (e) => e instanceof ApiError && e.status === 404)
          if (gone) return onCreated()
          if (job.db) setCreds({ ...job.db, site: id })
          else onDone(id)
        }}
      />
      <AdminCredentials
        info={admin}
        onClose={() => {
          setAdmin(null)
          if (admin) onDone(admin.site)
        }}
      />
      <Credentials
        info={creds}
        onClose={() => {
          setCreds(null)
          if (creds) onDone(creds.site)
        }}
      />
    </>
  )
}
