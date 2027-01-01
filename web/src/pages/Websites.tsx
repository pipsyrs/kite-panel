import { useCallback, useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { FolderOpen, Globe, Lock, LockOpen, Plus, Settings2, Trash2 } from 'lucide-react'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, usePollWhile } from '../lib/hooks'
import { useLive } from '../lib/live'
import { tt, useT } from '../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { bytes, dateTime } from '../lib/format'
import type { DiskUsage, Job, Server, Site, SiteDisk } from '../lib/types'
import { canChooseWeb, runtimeInfo, webServerName } from '../components/siteform'
import { AddSite } from '../components/sitecreate'
import { DeleteSiteModal } from '../components/sitedelete'
import { Sparkline } from '../components/charts'
import { Alert, Badge, Button, Card, cx, EmptyState, IconButton, LiveStamp, Loading, PageHeader, SearchInput } from '../components/ui'
import { DataTable } from '../components/datatable'

export function SiteStatus({ site }: { site: Pick<Site, 'enabled'> & { status: string } }) {
  const t = useT()
  if (site.status === 'pending') return <Badge tone="primary">{t('Applying…')}</Badge>
  if (site.status === 'deleting') return <Badge tone="warn">{t('Deleting…')}</Badge>
  if (site.status === 'error') return <Badge tone="danger">{t('Error')}</Badge>
  if (!site.enabled) return <Badge>{t('Disabled')}</Badge>
  return <Badge tone="ok">{t('Active')}</Badge>
}

export function SSLBadge({ site }: { site: Pick<Site, 'ssl' | 'ssl_expires_at'> }) {
  const t = useT()
  if (!site.ssl)
    return (
      <span className="inline-flex items-center gap-1 text-xs text-subtle">
        <LockOpen className="size-3.5" aria-hidden /> {t('No SSL')}
      </span>
    )
  const days = site.ssl_expires_at ? Math.floor((site.ssl_expires_at - Date.now() / 1000) / 86400) : null
  return (
    <span className={cx('inline-flex items-center gap-1 text-xs font-medium', days !== null && days < 14 ? (days < 0 ? 'text-danger-text' : 'text-warn-text') : 'text-ok-text')} title={site.ssl_expires_at ? t('Expires {date}', { date: dateTime(site.ssl_expires_at) }) : undefined}>
      <Lock className="size-3.5" aria-hidden /> {days === null ? 'SSL' : days < 0 ? t('Expired') : t('{n} days left', { n: days })}
    </span>
  )
}

export function siteTypeLabel(s: Site) {
  const web = canChooseWeb(s.type) && s.web_server && s.web_server !== 'nginx' ? ` · ${webServerName(s.web_server)}` : ''
  if (s.type === 'php') return `PHP ${s.php_version}${s.preset !== 'default' ? ` · ${s.preset === 'laravel' ? 'Laravel' : 'WordPress'}` : ''}${web}`
  if (s.type === 'proxy') return `Proxy → ${s.proxy_url.replace('http://', '')}`
  if (s.type === 'node' || s.type === 'python' || s.type === 'go') return `${runtimeInfo[s.type].name} ${s.runtime_version} · :${s.app_port}`
  if (s.type === 'compose') return `Docker Compose · :${s.app_port}`
  return tt('Static') + web
}

export default function Websites() {
  const { panelName } = useBranding()
  const t = useT()
  useDocumentTitle(t('Websites'), panelName)
  const { can } = useAuth()
  const navigate = useNavigate()
  const sites = useApi<Site[]>('/sites')
  // WordPress websites are managed in their own menu, by those who have it.
  const wp = useApi<{ sites: { id: string }[] }>(can('sites.manage') ? '/wordpress' : null)
  const server = useApi<Server>('/server')
  const [q, setQ] = useState('')
  const [creating, setCreating] = useState(false)
  const [deleting, setDeleting] = useState<Site | null>(null)
  const reload = sites.reload
  const traffic = useApi<Record<string, Traffic>>(sites.data?.length ? '/sites/traffic' : null)
  // Traffic follows the access logs; the list catches status, SSL and other admins' changes.
  const updatedAt = useLive(traffic.reload, { enabled: !!sites.data?.length, every: 15_000 })
  // Counted in the background on the server; a new count is at most a few minutes old.
  const disk = useApi<DiskUsage>(sites.data?.length ? '/sites/disk' : null)
  useLive(disk.reload, { enabled: !!sites.data?.length, every: 120_000 })
  const reloadWP = wp.reload
  const reloadAll = useCallback(() => Promise.all([reload(), reloadWP()]), [reload, reloadWP])
  useLive(reloadAll, { every: 30_000 })
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).site_id && reloadAll(), [reloadAll]))
  usePollWhile(!!sites.data?.some((s) => s.status === 'pending' || s.status === 'deleting'), reload)

  const own = useMemo(() => {
    const elsewhere = new Set(wp.data?.sites.map((s) => s.id))
    return (sites.data ?? []).filter((s) => !elsewhere.has(s.id))
  }, [sites.data, wp.data])
  const moved = (sites.data?.length ?? 0) - own.length
  const list = useMemo(
    () =>
      own.filter((s) => !q || s.domain.includes(q.toLowerCase()) || s.aliases.some((a) => a.includes(q.toLowerCase()))),
    [own, q],
  )

  // Without an answer (agent offline) every website is listed here.
  if ((sites.loading && !sites.data) || (wp.loading && !wp.data)) return <Loading />
  if (sites.error && !sites.data) return <Alert>{sites.error}</Alert>
  const hasNginx = server.data?.apps?.some((a) => a.id === 'nginx')
  const create = can('sites.create')

  return (
    <>
      <PageHeader
        title={t('Websites')}
        description={t('Every website gets its own Linux user, PHP-FPM pool and folder under /www/wwwroot.')}
        actions={
          <div className="flex flex-wrap items-center gap-3">
            {list.length > 0 && <LiveStamp at={updatedAt} />}
            {create && (
            <Button icon={<Plus className="size-4" />} disabled={!hasNginx} title={hasNginx ? undefined : t('Install Nginx first')} onClick={() => setCreating(true)}>
              {t('Add website')}
            </Button>
            )}
          </div>
        }
      />
      {server.data && !hasNginx && (
        <div className="mb-5">
          <Alert tone="info">
            {t('Websites need a web server.')}{' '}
            {can('apps.manage') ? (
              <Link to="/apps?install=nginx" className="font-medium underline">
                {t('Install Nginx from the App Store')}
              </Link>
            ) : (
              t('Ask an administrator to install Nginx from the App Store.')
            )}
          </Alert>
        </div>
      )}
      {(own.length > 0 || moved > 0) && (
        <div className="mb-4 flex flex-wrap items-center gap-3">
          {own.length > 0 && <SearchInput label={t('Search domains')} className="w-full sm:w-72" value={q} onChange={setQ} />}
          {moved > 0 && (
            <Link to="/wordpress" className="text-[13px] text-primary-text hover:underline">
              {t(moved > 1 ? '{n} WordPress websites are in the WordPress menu' : '{n} WordPress website is in the WordPress menu', { n: moved })}
            </Link>
          )}
        </div>
      )}
      <Card>
        {list.length === 0 ? (
          <EmptyState
            icon={<Globe className="size-6" />}
            title={t(own.length ? 'No websites match' : 'No websites yet')}
            description={t(own.length ? 'Try another search.' : moved > 0 && !create ? 'Yours are WordPress websites: manage them in the WordPress menu.' : create ? 'Add a domain to create its web root, PHP pool and Nginx configuration.' : 'An administrator has not assigned any website to you yet.')}
            action={
              !own.length && create && hasNginx ? (
                <Button icon={<Plus className="size-4" />} onClick={() => setCreating(true)}>
                  {t('Add website')}
                </Button>
              ) : undefined
            }
          />
        ) : (
          <DataTable
            rows={list}
            rowKey={(s) => s.id}
            onRowClick={(s) => navigate(`/websites/${s.id}`)}
            columns={[
              {
                key: 'domain',
                header: 'Domain',
                primary: true,
                cell: (s) => (
                  <>
                    <Link to={`/websites/${s.id}`} className="font-medium hover:text-primary-text">
                      {s.domain}
                    </Link>
                    {s.aliases.length > 0 && <div className="text-xs font-normal text-subtle">{t(s.aliases.length > 1 ? '+{n} aliases' : '+{n} alias', { n: s.aliases.length })}</div>}
                  </>
                ),
              },
              { key: 'type', header: 'Type', cell: (s) => <span className="text-muted">{siteTypeLabel(s)}</span> },
              { key: 'ssl', header: 'SSL', cell: (s) => <SSLBadge site={s} /> },
              { key: 'status', header: 'Status', cell: (s) => <SiteStatus site={s} /> },
              { key: 'traffic', header: 'Requests · 24h', cell: (s) => <TrafficCell t={traffic.data?.[s.id]} loading={traffic.loading && !traffic.data} /> },
              { key: 'disk', header: 'Disk', cell: (s) => <DiskCell d={disk.data?.sites[s.id]} loading={disk.loading && !disk.data} /> },
              {
                key: 'actions',
                header: 'Actions',
                align: 'right',
                cell: (s) => (
                  <div className="inline-flex items-center gap-0.5">
                    <Link to={`/websites/${s.id}`} aria-label={t('Manage {domain}', { domain: s.domain })} title={t('Manage')} className="inline-flex size-8 items-center justify-center rounded-lg text-muted hover:bg-surface-2 hover:text-fg">
                      <Settings2 className="size-4" aria-hidden />
                    </Link>
                    {can('files') && (
                      <Link to={`/files?site=${s.id}`} aria-label={t('Files of {domain}', { domain: s.domain })} title={t('Files')} className="inline-flex size-8 items-center justify-center rounded-lg text-muted hover:bg-surface-2 hover:text-fg">
                        <FolderOpen className="size-4" aria-hidden />
                      </Link>
                    )}
                    {create && (
                      <IconButton label={t('Delete {domain}', { domain: s.domain })} className="size-8 hover:bg-danger-soft hover:text-danger-text" disabled={s.status === 'deleting'} onClick={() => setDeleting(s)}>
                        <Trash2 className="size-4" />
                      </IconButton>
                    )}
                  </div>
                ),
              },
            ]}
          />
        )}
      </Card>
      <AddSite open={creating} server={server.data ?? undefined} onClose={() => setCreating(false)} onCreated={reload} onDone={(id) => navigate(`/websites/${id}`)} />
      {deleting && (
        <DeleteSiteModal
          key={deleting.id}
          site={deleting}
          onClose={() => {
            setDeleting(null)
            reload()
          }}
          onDeleted={() => {
            setDeleting(null)
            reload()
          }}
        />
      )}
    </>
  )
}

export interface Traffic {
  requests: number
  errors: number
  series: number[]
  approx?: boolean
}

const compact = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 })

/** Total disk use, with a bar against the quota when one is set. */
export function DiskCell({ d, loading }: { d?: SiteDisk; loading: boolean }) {
  const tr = useT()
  if (!d || !d.at) return <span className="text-subtle">{loading || d ? '…' : '-'}</span>
  const quota = d.quota_mb * 1024 * 1024
  const pct = quota ? Math.min(100, (d.total / quota) * 100) : 0
  const label = tr('Files {files}, logs and data {data}, databases {dbs}', { files: bytes(d.files), data: bytes(d.data), dbs: bytes(d.databases) }) +
    (quota ? tr(' · quota {q}', { q: bytes(quota) }) : '')
  return (
    <div className="min-w-[5.5rem] leading-tight tabular-nums" title={label}>
      <div className={cx('font-medium', quota && d.total >= quota ? 'text-danger-text' : 'text-fg')}>{bytes(d.total)}</div>
      {quota > 0 && (
        <div className="mt-1 h-1 w-20 overflow-hidden rounded-full bg-surface-2" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)} aria-label={label}>
          <div className={cx('h-full rounded-full', pct >= 100 ? 'bg-danger' : pct >= 90 ? 'bg-warn' : 'bg-primary')} style={{ width: `${pct}%` }} />
        </div>
      )}
    </div>
  )
}

/** Requests in the last 24 hours: total, 5xx count and an hourly trend line. */
export function TrafficCell({ t, loading }: { t?: Traffic; loading: boolean }) {
  const tr = useT()
  if (!t) return <span className="text-subtle">{loading ? '…' : '-'}</span>
  // The current hour is still filling up; leaving it out avoids a false drop at the end.
  const line = t.series.length > 2 ? t.series.slice(0, -1) : t.series
  const peak = Math.max(1, ...t.series)
  const label = tr('{n} requests in 24 hours', { n: t.requests.toLocaleString() }) +
    (t.errors ? tr(', {n} server errors', { n: t.errors.toLocaleString() }) : '') +
    tr(', peak {n} per hour', { n: peak.toLocaleString() })
  return (
    <div className="flex items-center gap-3" title={label} aria-label={label} role="img">
      <div className="w-24 shrink-0 lg:w-32">
        <Sparkline values={line} max={Math.max(1, ...line)} height={28} />
      </div>
      <div className="min-w-[3.5rem] text-right leading-tight tabular-nums">
        <div className="font-medium text-fg">
          {t.approx ? '≥' : ''}
          {compact.format(t.requests)}
        </div>
        {t.errors > 0 && <div className="text-xs text-danger-text">{compact.format(t.errors)} 5xx</div>}
      </div>
    </div>
  )
}
