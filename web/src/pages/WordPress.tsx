import { useCallback, useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { ArchiveRestore, ArrowUpCircle, ChartLine, Copy, FolderOpen, Globe, HardDriveDownload, Layers, LogIn, Newspaper, Plus, RefreshCw, Settings2, Trash2, X } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { includeAll } from '../lib/backup'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, usePollWhile } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useLive } from '../lib/live'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job, Server } from '../lib/types'
import type { WPRow } from '../lib/wordpress'
import { useBackupLock } from '../components/backuplock'
import { DataTable } from '../components/datatable'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { AddSite } from '../components/sitecreate'
import { DeleteSiteModal } from '../components/sitedelete'
import { useWPLogin } from '../components/wordpress/common'
import { UpdateCell } from '../components/wordpress/items'
import { CopyModal } from '../components/wordpress/copy'
import { RemoteSites } from '../components/wordpress/remotes'
import { SiteBackups } from '../components/wordpress/restore'
import { InstallSet, SetsModal } from '../components/wordpress/sets'
import { StatsModal } from '../components/wordpress/stats'
import { ActionMenu, Alert, Button, Card, EmptyState, IconButton, Loading, PageHeader, Tabs, useConfirm, useToast, SearchInput } from '../components/ui'
import { SiteStatus, SSLBadge, TrafficCell, type Traffic } from './Websites'

type Dialog = { kind: 'add' | 'sets' | 'stats' } | { kind: 'copy'; from?: string } | { kind: 'install'; sites: WPRow[] } | { kind: 'restore' | 'delete'; site: WPRow }

export default function WordPress() {
  const { panelName } = useBranding()
  useDocumentTitle('WordPress', panelName)
  const { can } = useAuth()
  const [params, setParams] = useSearchParams()
  const remote = params.get('tab') === 'remote' && can('sites.create')
  const tabs = can('sites.create') && (
    <div className="mb-5">
      <TabBar remote={remote} onChange={(v) => setParams(v ? { tab: 'remote' } : {}, { replace: true })} />
    </div>
  )
  return remote ? <RemoteSites tabs={tabs} /> : <LocalSites tabs={tabs} />
}

function TabBar({ remote, onChange }: { remote: boolean; onChange: (remote: boolean) => void }) {
  const t = useT()
  return (
    <Tabs
      value={remote ? 'remote' : 'local'}
      onChange={(v) => onChange(v === 'remote')}
      tabs={[
        { value: 'local', label: t('This server') },
        { value: 'remote', label: t('Other servers') },
      ]}
    />
  )
}

// Without a WordPress there is nothing to manage but the website itself.
const pageOf = (s: WPRow) => `/wordpress/${s.id}${s.missing ? '/settings' : ''}`

function LocalSites({ tabs }: { tabs: ReactNode }) {
  const t = useT()
  const { can } = useAuth()
  const navigate = useNavigate()
  const toast = useToast()
  const confirm = useConfirm()
  const { startBackup } = useBackupLock()
  const list = useApi<{ sites: WPRow[] }>('/wordpress')
  const server = useApi<Server>('/server')
  const traffic = useApi<Record<string, Traffic>>(list.data?.sites.length ? '/sites/traffic' : null)
  const jobs = useOpenJobs()
  const wp = useWPLogin()
  const [q, setQ] = useState('')
  const [picked, setPicked] = useState<string[]>([])
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const close = () => setDialog(null)
  const reload = list.reload
  useLive(reload, { every: 30_000 })
  useLive(traffic.reload, { enabled: !!list.data?.sites.length, every: 60_000 })
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).site_id && reload(), [reload]))
  usePollWhile(!!list.data?.sites.some((s) => s.checking || s.status === 'pending' || s.status === 'deleting'), reload, 2500)

  const all = useMemo(() => list.data?.sites ?? [], [list.data])
  const rows = useMemo(() => all.filter((s) => !q || s.domain.includes(q.toLowerCase()) || s.title?.toLowerCase().includes(q.toLowerCase())), [all, q])
  const ready = useMemo(() => all.filter((s) => !s.missing), [all])
  const chosen = rows.filter((s) => !s.missing && picked.includes(s.id))

  if (!list.data) return <>{tabs}{list.error ? <Alert>{list.error}</Alert> : <Loading />}</>

  const hasNginx = !!server.data?.apps?.some((a) => a.id === 'nginx')
  const canAdd = can('sites.create') && hasNginx && !!server.data?.apps.some((a) => a.id === 'php')
  const working = (id: string) => jobs.open.some((j) => j.site_id === id && (j.action === 'wp.change' || j.action === 'wp.copy'))
  const started = (l: Job[]) => {
    l.forEach(jobs.track)
    if (l.length === 1) setJobId(l[0].id) // several run one after another: see Activity
    else if (l.length) toast('info', t('{n} tasks started. Follow them in Activity.', { n: l.length }))
  }
  // One task per website; what cannot start does not stop the others.
  const forEach = async (sites: WPRow[], run: (s: WPRow) => Promise<Job | null>) => {
    setBusy(true)
    const done: Job[] = []
    for (const s of sites) {
      try {
        const j = await run(s)
        if (j) done.push(j)
      } catch (e) {
        toast('danger', `${s.domain}: ${errorMessage(e)}`)
      }
    }
    setBusy(false)
    started(done)
  }
  const update = async (sites: WPRow[]) => {
    const due = sites.filter((s) => s.updates > 0)
    if (!due.length) return toast('info', t('Everything is up to date.'))
    if (!(await confirm({ title: t('Update WordPress, plugins and themes?'), message: t('{sites}. Each website is backed up first; without a good backup nothing is changed.', { sites: due.map((s) => s.domain).join(', ') }), confirmLabel: t('Back up and update') }))) return
    await forEach(due, (s) => api.post<Job>(`/wordpress/${s.id}/change`, { update_all: true }))
  }
  const check = async (ids: string[]) => {
    try {
      await api.post('/wordpress/check', { ids })
      reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const backup = (sites: WPRow[]) => forEach(sites, async (s) => {
      await startBackup({ kind: 'site', target_id: s.id, format: '', include: includeAll })
      return null // its own dialog shows the progress
    })
  const toggle = (id: string, on: boolean) => setPicked((l) => (on ? [...l, id] : l.filter((x) => x !== id)))

  return (
    <>
      <PageHeader
        title="WordPress"
        description={t('Updates, plugins, themes and sign-in for your WordPress websites.')}
        actions={
          <>
            <Button variant="secondary" icon={<ChartLine className="size-4" />} disabled={!ready.length} onClick={() => setDialog({ kind: 'stats' })}>
              {t('Statistics')}
            </Button>
            <Button variant="secondary" icon={<Copy className="size-4" />} disabled={ready.length < 2} title={ready.length < 2 ? t('Needs two WordPress websites') : undefined} onClick={() => setDialog({ kind: 'copy' })}>
              {t('Data copy')}
            </Button>
            <Button variant="secondary" icon={<Layers className="size-4" />} onClick={() => setDialog({ kind: 'sets' })}>
              {t('WP Sets')}
            </Button>
            {can('sites.create') && (
              <Button icon={<Plus className="size-4" />} disabled={!canAdd} title={canAdd ? undefined : t('Install Nginx and PHP from the App Store first')} onClick={() => setDialog({ kind: 'add' })}>
                {t('Add WordPress')}
              </Button>
            )}
          </>
        }
      />
      {tabs}
      {all.length > 0 && (
        <div className="mb-4 flex min-h-9 flex-wrap items-center gap-2">
          <SearchInput label={t('Search websites')} className="w-full sm:w-72" value={q} onChange={setQ} />
          {chosen.length > 0 ? (
            <div className="flex flex-wrap items-center gap-2" role="group" aria-label={t('With the selected websites')}>
              <span className="text-[13px] text-muted tabular-nums">{t('{n} selected', { n: chosen.length })}</span>
              <Button size="sm" variant="secondary" loading={busy} icon={<ArrowUpCircle className="size-4" />} onClick={() => update(chosen)}>
                {t('Update')}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy} icon={<Layers className="size-4" />} onClick={() => setDialog({ kind: 'install', sites: chosen })}>
                {t('Install set')}
              </Button>
              {can('backups.manage') && (
                <Button size="sm" variant="secondary" disabled={busy} icon={<HardDriveDownload className="size-4" />} onClick={() => backup(chosen)}>
                  {t('Back up')}
                </Button>
              )}
              <Button size="sm" variant="secondary" disabled={busy} icon={<RefreshCw className="size-4" />} onClick={() => check(chosen.map((s) => s.id))}>
                {t('Check')}
              </Button>
              <IconButton label={t('Clear selection')} onClick={() => setPicked([])}>
                <X className="size-4" />
              </IconButton>
            </div>
          ) : (
            <>
              <Button size="sm" variant="ghost" onClick={() => setPicked(rows.filter((s) => !s.missing).map((s) => s.id))}>
                {t('Select all')}
              </Button>
              <Button size="sm" variant="ghost" icon={<RefreshCw className="size-4" />} disabled={all.some((s) => s.checking)} onClick={() => check([])}>
                {t('Check for updates')}
              </Button>
            </>
          )}
        </div>
      )}
      <Card>
        {rows.length === 0 ? (
          <EmptyState
            icon={<Newspaper className="size-6" />}
            title={t(all.length ? 'No websites match' : 'No WordPress websites yet')}
            description={t(all.length ? 'Try another search.' : 'WordPress websites on this server appear here by themselves, also ones you uploaded.')}
          />
        ) : (
          <DataTable
            rows={rows}
            rowKey={(s) => s.id}
            onRowClick={(s) => navigate(pageOf(s))}
            columns={[
              {
                key: 'domain',
                header: 'Website',
                primary: true,
                cell: (s) => (
                  <div className="flex items-center gap-3">
                    <input type="checkbox" className="size-4 shrink-0 accent-[var(--kp-primary)]" aria-label={t('Select {name}', { name: s.domain })} disabled={s.missing} checked={!s.missing && picked.includes(s.id)} onChange={(e) => toggle(s.id, e.target.checked)} />
                    <div className="min-w-0">
                      <Link to={pageOf(s)} className="font-medium hover:text-primary-text">
                        {s.domain}
                      </Link>
                      {s.title && <div className="max-w-56 truncate text-xs font-normal text-subtle">{s.title}</div>}
                    </div>
                  </div>
                ),
              },
              {
                key: 'version',
                header: 'Version',
                cell: (s) => s.missing ? <span className="text-subtle">{t(s.status === 'pending' ? 'Being set up' : 'No WordPress found')}</span> : (
                  <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1 tabular-nums">
                    <span>
                      {s.version}
                      {s.new && <span className="text-warn-text"> → {s.new}</span>}
                    </span>
                    <UpdateCell s={s} />
                  </span>
                ),
              },
              { key: 'status', header: 'Status', cell: (s) => <SiteStatus site={s} /> },
              { key: 'ssl', header: 'SSL', cell: (s) => <SSLBadge site={s} /> },
              { key: 'traffic', header: 'Requests · 24h', cell: (s) => <TrafficCell t={traffic.data?.[s.id]} loading={traffic.loading && !traffic.data} /> },
              {
                key: 'actions',
                header: 'Actions',
                align: 'right',
                cell: (s) => (
                  <div className="inline-flex items-center gap-1">
                    <Button size="sm" variant="secondary" loading={wp.busy(s.id)} disabled={!s.enabled || !!s.broken || s.missing} icon={<LogIn className="size-4" />} onClick={() => wp.login(s.id)}>
                      {t('Log in')}
                    </Button>
                    <ActionMenu
                      label={t('Actions for {name}', { name: s.domain })}
                      items={[
                        { label: t('Manage'), icon: <Settings2 />, onClick: () => navigate(`/wordpress/${s.id}`), hidden: s.missing },
                        { label: t('Website settings'), icon: <Globe />, onClick: () => navigate(`/wordpress/${s.id}/settings`) },
                        { label: t('Files'), icon: <FolderOpen />, onClick: () => navigate(`/files?site=${s.id}`), hidden: !can('files') },
                        { label: t('Update everything'), icon: <ArrowUpCircle />, onClick: () => update([s]), hidden: !s.updates, loading: working(s.id) },
                        { label: t('Install a WP Set'), icon: <Layers />, onClick: () => setDialog({ kind: 'install', sites: [s] }), hidden: s.missing, loading: working(s.id) },
                        { label: t('Copy data from here'), icon: <Copy />, onClick: () => setDialog({ kind: 'copy', from: s.id }), hidden: s.missing || ready.length < 2 },
                        { label: t('Back up'), icon: <HardDriveDownload />, onClick: () => backup([s]), hidden: s.missing || !can('backups.manage') },
                        { label: t('Restore'), icon: <ArchiveRestore />, onClick: () => setDialog({ kind: 'restore', site: s }), hidden: !can('backups.manage') },
                        { label: t('Check for updates'), icon: <RefreshCw />, onClick: () => check([s.id]), hidden: s.missing, loading: s.checking },
                        { label: t('Delete'), icon: <Trash2 />, onClick: () => setDialog({ kind: 'delete', site: s }), danger: true, hidden: !can('sites.create') || s.status === 'deleting' },
                      ]}
                    />
                  </div>
                ),
              },
            ]}
          />
        )}
      </Card>
      <AddSite open={dialog?.kind === 'add'} wordpress server={server.data ?? undefined} onClose={close} onCreated={reload} onDone={reload} />
      {dialog?.kind === 'sets' && <SetsModal onClose={close} />}
      {dialog?.kind === 'stats' && <StatsModal onClose={close} />}
      {dialog?.kind === 'copy' && <CopyModal sites={ready} from={dialog.from} onClose={close} onStarted={(j) => started([j])} />}
      {dialog?.kind === 'install' && <InstallSet sites={dialog.sites} onClose={close} onStarted={started} />}
      {dialog?.kind === 'restore' && <SiteBackups site={dialog.site} onClose={close} />}
      {dialog?.kind === 'delete' && (
        <DeleteSiteModal
          site={dialog.site}
          onClose={close}
          onDeleted={() => {
            close()
            reload()
          }}
        />
      )}
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}
