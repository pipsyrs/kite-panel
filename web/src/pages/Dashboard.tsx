import { useCallback, useState } from 'react'
import { Link } from 'react-router'
import { AlertTriangle, ArrowRight, CheckCircle2, Circle, ShieldAlert, Clock, Database as DbIcon, Globe, Package, Play, RotateCw, X } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useT } from '../lib/i18n'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { jobDone, useLive } from '../lib/live'
import { useRealtime, useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Catalog, Cron, Database, InstalledApp, MonitorSummary, Server, Site } from '../lib/types'
import { dateTime } from '../lib/format'
import { MetricCards, Monitoring } from '../components/monitoring'
import { AppLogo } from '../components/applogo'
import { SiteStatus, SSLBadge, siteTypeLabel } from './Websites'
import { Alert, Badge, buttonClass, Card, CardHeader, IconButton, Loading, PageHeader, StatusDot, useToast } from '../components/ui'

type ServerResp = Server | { enrolled: false }

const essentials: { title: string; desc: string; apps: string[]; app: string }[] = [
  { title: 'Web server', desc: 'Nginx serves your websites and handles SSL.', apps: ['nginx'], app: 'nginx' },
  { title: 'PHP', desc: 'For WordPress, Laravel and other PHP sites. Skip for static or Node.js sites.', apps: ['php'], app: 'php' },
  { title: 'Database', desc: 'MariaDB, MySQL or PostgreSQL for your applications.', apps: ['mariadb', 'mysql', 'postgresql'], app: 'mariadb' },
  { title: 'SSL (Certbot)', desc: "Free Let's Encrypt certificates for every website.", apps: ['certbot'], app: 'certbot' },
]

function GettingStarted({ server }: { server: Server }) {
  const t = useT()
  const [hidden, setHidden] = useState(() => localStorage.getItem('kp-onboarding') === 'hidden')
  const done = essentials.map((e) => e.apps.some((id) => server.apps.some((a) => a.id === id)))
  if (hidden || done.every(Boolean)) return null
  const next = done.indexOf(false)
  return (
    <Card className="mb-6">
      <div className="flex items-start justify-between gap-4 border-b border-border px-5 py-4">
        <div>
          <h2 className="text-[15px] font-semibold">{t('Set up your server')}</h2>
          <p className="mt-0.5 text-[13px] text-muted">
            {t('Nothing is pre-installed: pick what your websites need from the App Store. Each app comes from its official source and can be configured later.')}
          </p>
        </div>
        <IconButton
          label={t('Hide setup guide')}
          onClick={() => {
            localStorage.setItem('kp-onboarding', 'hidden')
            setHidden(true)
          }}
        >
          <X className="size-4" />
        </IconButton>
      </div>
      <ol className="grid grid-cols-1 divide-y divide-border sm:grid-cols-2 sm:divide-y-0 xl:grid-cols-4 xl:divide-x">
        {essentials.map((e, i) => (
          <li key={e.title} className="flex flex-col gap-2 p-5">
            <div className="flex items-center gap-2">
              {done[i] ? <CheckCircle2 className="size-5 text-ok-text" aria-label={t('Installed')} /> : <Circle className="size-5 text-subtle" aria-label={t('Not installed')} />}
              <span className="text-xs font-medium text-subtle">{t('Step {n}', { n: i + 1 })}</span>
            </div>
            <h3 className="font-semibold">{t(e.title)}</h3>
            <p className="flex-1 text-[13px] text-muted">{t(e.desc)}</p>
            {done[i] ? (
              <span className="text-[13px] font-medium text-ok-text">{t('Installed')}</span>
            ) : (
              <Link to={`/apps?install=${e.app}`} className={buttonClass(i === next ? 'primary' : 'secondary', 'sm', 'self-start')}>
                {t('Install')} <ArrowRight className="size-3.5" aria-hidden />
              </Link>
            )}
          </li>
        ))}
      </ol>
    </Card>
  )
}

function Tile({ to, icon, label, value, sub }: { to: string; icon: React.ReactNode; label: string; value: React.ReactNode; sub?: string }) {
  return (
    <Link to={to} className="group rounded-xl border border-border bg-surface p-4 shadow-[0_1px_2px_rgb(0_0_0/0.04)] transition-colors hover:border-primary/40">
      <div className="flex items-center justify-between text-muted">
        <span className="text-xs font-medium">{label}</span>
        <span className="text-subtle group-hover:text-primary-text">{icon}</span>
      </div>
      <div className="mt-1 text-2xl font-semibold tabular-nums">{value}</div>
      {sub && <div className="truncate text-xs text-subtle">{sub}</div>}
    </Link>
  )
}

function CardLink({ to, children }: { to: string; children: React.ReactNode }) {
  return (
    <Link to={to} className="inline-flex items-center gap-1 text-[13px] font-medium text-primary-text hover:underline">
      {children} <ArrowRight className="size-3.5" aria-hidden />
    </Link>
  )
}

/** Installed services with their state and a one-click start/restart. */
function SoftwareCard({ server, manage }: { server: Server; manage: boolean }) {
  const toast = useToast()
  const t = useT()
  const catalog = useApi<Catalog>('/apps')
  const [busy, setBusy] = useState('')
  const name = (id: string) => catalog.data?.apps.find((a) => a.id === id)?.name ?? id
  const apps = [...server.apps].sort((a, b) => Number(!!b.status) - Number(!!a.status) || a.id.localeCompare(b.id))
  const act = async (a: InstalledApp, op: 'start' | 'restart') => {
    setBusy(a.id + a.version)
    try {
      await api.post('/apps/service', { app: a.id, version: a.version, op })
      toast('ok', `${t(op === 'start' ? 'Starting' : 'Restarting')} ${name(a.id)} ${a.version}`)
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy('')
    }
  }
  return (
    <Card className="flex flex-col">
      <CardHeader title={t('Software')} actions={<CardLink to="/apps">{t('App Store')}</CardLink>} />
      {apps.length === 0 ? (
        <p className="px-5 py-8 text-center text-[13px] text-muted">{t('Nothing installed yet.')}</p>
      ) : (
        <ul className="divide-y divide-border">
          {apps.slice(0, 8).map((a) => (
            <li key={a.id + a.version} className="flex items-center gap-3 px-5 py-2.5">
              <AppLogo id={a.id} name={name(a.id)} size="sm" />
              <div className="min-w-0 flex-1">
                <div className="truncate text-[13px] font-medium">
                  {name(a.id)} <span className="font-normal text-muted">{a.version}</span>
                </div>
              </div>
              {a.status ? (
                <Badge tone={a.status === 'active' ? 'ok' : a.status === 'failed' ? 'danger' : 'neutral'}>{a.status === 'active' ? t('Running') : a.status === 'inactive' ? t('Stopped') : t(a.status)}</Badge>
              ) : (
                <span className="text-xs text-subtle">{t('Installed')}</span>
              )}
              {manage && a.status && (
                <IconButton label={a.status === 'active' ? t('Restart {name}', { name: name(a.id) }) : t('Start {name}', { name: name(a.id) })} disabled={busy === a.id + a.version} onClick={() => act(a, a.status === 'active' ? 'restart' : 'start')}>
                  {a.status === 'active' ? <RotateCw className="size-4" /> : <Play className="size-4" />}
                </IconButton>
              )}
            </li>
          ))}
        </ul>
      )}
      {apps.length > 8 && <p className="mt-auto border-t border-border px-5 py-2.5 text-xs text-muted">{t('and {v1} more in the App Store', { v1: apps.length - 8 })}</p>}
    </Card>
  )
}

function WebsitesCard({ sites }: { sites: Site[] }) {
  const t = useT()
  return (
    <Card className="flex flex-col">
      <CardHeader title={t('Websites')} actions={<CardLink to="/websites">{t('All websites')}</CardLink>} />
      {sites.length === 0 ? (
        <p className="px-5 py-8 text-center text-[13px] text-muted">
          {t('No websites yet.')}{' '}
          <Link to="/websites" className="font-medium text-primary-text underline">
            {t('Create one')}
          </Link>
        </p>
      ) : (
        <ul className="divide-y divide-border">
          {sites.slice(0, 8).map((x) => (
            <li key={x.id}>
              <Link to={`/websites/${x.id}`} className="flex items-center gap-3 px-5 py-2.5 hover:bg-surface-2/60">
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[13px] font-medium">{x.domain}</div>
                  <div className="truncate text-xs text-subtle">{siteTypeLabel(x)}</div>
                </div>
                <SSLBadge site={x} />
                <SiteStatus site={x} />
              </Link>
            </li>
          ))}
        </ul>
      )}
      {sites.length > 8 && <p className="mt-auto border-t border-border px-5 py-2.5 text-xs text-muted">{t('and {n} more', { n: sites.length - 8 })}</p>}
    </Card>
  )
}

/** Open alerts, website uptime and certificates that expire soon. */
function OverviewCard() {
  const t = useT()
  const { data, reload } = useApi<MonitorSummary>('/monitor/summary')
  useLive(reload, { every: 60_000, on: (e) => e.type === 'alert' || e.type === 'uptime', minGap: 5000 })
  if (!data) return null
  const clear = data.alerts_total === 0
  return (
    <Card className="mb-6">
      <CardHeader
        title={t('Overview')}
        description={clear ? t('No open alerts.') : t('Open alerts that need attention: {n}.', { n: data.alerts_total })}
        actions={
          <Link to="/monitoring" className={buttonClass('secondary', 'sm')}>
            {t('Monitoring')} <ArrowRight className="size-4" />
          </Link>
        }
      />
      <div className="grid grid-cols-1 gap-4 p-5 md:grid-cols-[1fr_14rem]">
        <div className="min-w-0 space-y-2">
          {clear ? (
            <div className="flex items-center gap-2 text-sm text-ok-text">
              <CheckCircle2 className="size-4" aria-hidden /> {t('All clear')}
            </div>
          ) : (
            data.alerts.slice(0, 4).map((a) => (
              <Link key={a.id} to="/monitoring" className="flex items-start gap-2 rounded-lg px-2 py-1.5 text-sm hover:bg-surface-2">
                <AlertTriangle className={a.level === 'critical' ? 'mt-0.5 size-4 shrink-0 text-danger-text' : 'mt-0.5 size-4 shrink-0 text-warn-text'} aria-hidden />
                <span className="min-w-0">
                  <span className="font-medium">{a.title}</span>
                  <span className="block truncate text-[13px] text-muted">{a.message}</span>
                </span>
              </Link>
            ))
          )}
          {data.certs.map((c) => (
            <Link key={c.site_id} to={`/websites/${c.site_id}`} className="flex items-center gap-2 rounded-lg px-2 py-1 text-[13px] text-muted hover:bg-surface-2">
              <ShieldAlert className="size-4 shrink-0 text-warn-text" aria-hidden />
              {t('Certificate of {domain} expires {when}', { domain: c.domain, when: dateTime(c.expires_at) })}
            </Link>
          ))}
        </div>
        <Link to="/monitoring?tab=uptime" className="rounded-lg border border-border p-3 hover:bg-surface-2">
          <div className="text-xs font-medium text-muted uppercase">{t('Uptime checks')}</div>
          {data.uptime.total ? (
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-2xl font-semibold">{data.uptime.up}</span>
              <span className="text-[13px] text-muted">{t('of {n} up', { n: data.uptime.total })}</span>
              {data.uptime.down > 0 && <Badge tone="danger">{t('{n} down', { n: data.uptime.down })}</Badge>}
            </div>
          ) : (
            <div className="mt-1 text-[13px] text-muted">{t('Add a check to watch your websites.')}</div>
          )}
        </Link>
      </div>
    </Card>
  )
}

export default function Dashboard() {
  const { panelName } = useBranding()
  const t = useT()
  useDocumentTitle(t('Dashboard'), panelName)
  const { can } = useAuth()
  const rt = useRealtime()
  const server = useApi<ServerResp>('/server')
  const sites = useApi<Site[]>('/sites')
  const dbs = useApi<{ databases: Database[] }>('/databases')
  const crons = useApi<Cron[]>('/crons')
  const reload = server.reload
  useRealtimeEvent(useCallback((e: RtEvent) => (e.type === 'server.apps' || e.type === 'server.online') && reload(), [reload]))
  // CPU, memory and disk come live over the socket; the counts follow tasks and other admins.
  const reloadCounts = () => Promise.all([sites.reload(), dbs.reload(), crons.reload()])
  useLive(reloadCounts, { every: 60_000, on: jobDone('site.', 'db.', 'cron.') })
  useLive(reload, { every: 60_000 })

  if (server.loading && !server.data) return <Loading />
  if (server.error && !server.data) return <Alert>{server.error}</Alert>
  const s = server.data
  if (!s || !('id' in s)) {
    return (
      <>
        <PageHeader title={t('Dashboard')} />
        <Alert tone="warn">
          {t('The server agent is not connected yet. It is set up by the installer; on a development machine run')} <code>make dev-agent</code>.
        </Alert>
      </>
    )
  }
  const online = rt.online ?? s.online
  const services = s.apps.filter((a) => a.status)
  const running = services.filter((a) => a.status === 'active').length
  const sslSoon = (sites.data ?? []).filter((x) => x.ssl && x.ssl_expires_at && x.ssl_expires_at - Date.now() / 1000 < 14 * 86400).length

  return (
    <>
      <PageHeader
        title={s.hostname || t('Dashboard')}
        description={[s.ip, s.os && `${s.os} ${s.os_version}`, s.arch, s.cpus && `${s.cpus} CPU`].filter(Boolean).join(' · ')}
        actions={
          <div className="flex items-center gap-2">
            {s.dry_run && <Badge tone="warn">{t('Dry-run agent')}</Badge>}
            <StatusDot online={online} label={t(online ? 'Agent online' : 'Agent offline')} />
          </div>
        }
      />
      <div className="mb-6">
        <MetricCards server={s} />
      </div>
      <div className="mb-6 grid grid-cols-2 gap-4 xl:grid-cols-4">
        <Tile to="/websites" icon={<Globe className="size-4" />} label={t('Websites')} value={sites.data?.length ?? '–'} sub={sslSoon ? t('{n} certificate(s) expiring soon', { n: sslSoon }) : t('{n} with SSL', { n: (sites.data ?? []).filter((x) => x.ssl).length })} />
        <Tile to="/databases" icon={<DbIcon className="size-4" />} label={t('Databases')} value={dbs.data?.databases.length ?? '–'} />
        <Tile to="/cron" icon={<Clock className="size-4" />} label={t('Cron jobs')} value={crons.data?.length ?? '–'} sub={t('{n} enabled', { n: (crons.data ?? []).filter((c) => c.enabled).length })} />
        <Tile to="/apps" icon={<Package className="size-4" />} label={t('Services running')} value={services.length ? `${running}/${services.length}` : '–'} sub={t('{n} apps installed', { n: s.apps.length })} />
      </div>
      <OverviewCard />
      {can('apps.manage') && <GettingStarted server={s} />}
      <Monitoring />
      <div className="mt-6 grid grid-cols-1 gap-4 xl:grid-cols-2">
        <SoftwareCard server={s} manage={can('apps.manage')} />
        <WebsitesCard sites={sites.data ?? []} />
      </div>
    </>
  )
}
