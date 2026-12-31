import { useCallback, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { ArrowUpCircle, Globe, KeyRound, LogIn, Plus, Power, RefreshCw, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job, Site } from '../lib/types'
import { canUpdate, type WPInfo, type WPItem, type WPKind, type WPOp } from '../lib/wordpress'
import { DataTable } from '../components/datatable'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { AdminCredentials, type AdminLogin } from '../components/siteinstall'
import { DirectorySearch, useWPLogin } from '../components/wordpress/common'
import { Alert, Badge, Breadcrumbs, Button, buttonClass, Card, Checkbox, IconButton, Loading, Modal, Switch, Tabs, useConfirm, useToast } from '../components/ui'

type Tab = 'plugins' | 'themes' | 'admins'

export default function WordPressSite() {
  const t = useT()
  const { id = '' } = useParams()
  const { panelName } = useBranding()
  const toast = useToast()
  const confirm = useConfirm()
  const site = useApi<Site>(`/sites/${id}`)
  const wp = useApi<WPInfo>(`/wordpress/${id}`)
  const jobs = useOpenJobs(id)
  const signIn = useWPLogin()
  const [params, setParams] = useSearchParams()
  const [jobId, setJobId] = useState<string | null>(null)
  const [checking, setChecking] = useState(false)
  const [starting, setStarting] = useState(false)
  const [adding, setAdding] = useState<WPKind | null>(null)
  const [login, setLogin] = useState<AdminLogin | null>(null)
  useDocumentTitle(site.data?.domain ?? 'WordPress', panelName)
  const reload = wp.reload
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).site_id === id && reload(), [id, reload]))

  const s = site.data?.id === id ? site.data : null
  const i = wp.stale ? null : wp.data
  if (!s && site.loading) return <Loading />
  if (!s) return <Alert>{site.error ?? t('Website not found')}</Alert>

  const busy = starting || jobs.open.some((j) => j.action === 'wp.change' || j.action === 'wp.copy')
  const run = async (body: { ops?: WPOp[]; update_all?: boolean; backup?: boolean }) => {
    setStarting(true)
    try {
      const j = await api.post<Job>(`/wordpress/${id}/change`, body)
      jobs.track(j)
      setJobId(j.id)
      return true
    } catch (e) {
      toast('danger', errorMessage(e))
      return false
    } finally {
      setStarting(false)
    }
  }
  const safe = t('The website is backed up first; without a good backup nothing is changed.')
  const update = async (ops?: WPOp[], name?: string) => {
    if (await confirm({ title: name ? t('Update {name}?', { name }) : t('Update WordPress, plugins and themes?'), message: safe, confirmLabel: t('Back up and update') })) run(ops ? { ops } : { update_all: true })
  }
  const remove = async (kind: WPKind, x: WPItem) => {
    if (await confirm({ title: t('Delete {name}?', { name: x.title }), message: `${t(kind === 'plugin' ? 'Its files are deleted, and its data too when the plugin does that itself.' : 'Its files are deleted.')} ${safe}`, confirmLabel: t('Back up and delete'), danger: true }))
      run({ ops: [{ do: 'delete', kind, name: x.name }] })
  }
  const check = async () => {
    setChecking(true)
    try {
      wp.setData(await api.post<WPInfo>(`/wordpress/${id}/check`))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setChecking(false)
    }
  }
  const newPassword = async (a: WPInfo['admins'][number]) => {
    if (!(await confirm({ title: t('Make a new password for {name}?', { name: a.login }), message: t('The old password stops working and the user is signed out everywhere.'), confirmLabel: t('New password'), danger: true }))) return
    try {
      setLogin(await api.post<AdminLogin>(`/wordpress/${id}/password`, { user: a.id }))
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }

  const due = i ? [...i.plugins, ...i.themes].filter(canUpdate).length + (i.new ? 1 : 0) : 0
  const tab = (['plugins', 'themes', 'admins'] as Tab[]).find((x) => x === params.get('tab')) ?? 'plugins'
  const kind: WPKind = tab === 'themes' ? 'theme' : 'plugin'
  const items = kind === 'theme' ? i?.themes : i?.plugins

  return (
    <>
      <Breadcrumbs items={[{ label: 'WP Toolkit', to: '/wordpress' }, { label: s.domain }]} />
      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="truncate text-[22px] font-semibold tracking-tight">{s.domain}</h1>
          <p className="mt-1 text-muted">
            {i ? `WordPress ${i.version} · PHP ${s.php_version}${i.title ? ` · ${i.title}` : ''}` : `PHP ${s.php_version}`}
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Link to={`/websites/${id}`} className={buttonClass('secondary')}>
            <Globe className="size-4" aria-hidden /> {t('Website settings')}
          </Link>
          <Button variant="secondary" loading={checking} disabled={busy} icon={<RefreshCw className="size-4" />} onClick={check}>
            {t('Check for updates')}
          </Button>
          <Button loading={signIn.busy(id)} disabled={!s.enabled || !!i?.broken} icon={<LogIn className="size-4" />} onClick={() => signIn.login(id)}>
            {t('Log in')}
          </Button>
        </div>
      </div>
      {wp.error && !i && <Alert>{wp.error}</Alert>}
      {!i && !wp.error && <Loading />}
      {i && (
        <div className="space-y-5">
          {i.broken && (
            <Alert>
              {t('A plugin or theme stops WordPress from loading. Turn off the one named here, or activate another theme:')} <span className="wrap-anywhere">{i.broken}</span>
            </Alert>
          )}
          {due > 0 && (
            <Alert tone="info">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <span>
                  {t(due > 1 ? '{n} updates available.' : '{n} update available.', { n: due })} {i.new && t('WordPress {old} → {new}.', { old: i.version, new: i.new })}
                </span>
                <span className="flex gap-2">
                  {i.new && (
                    <Button size="sm" variant="secondary" disabled={busy} onClick={() => update([{ do: 'update', kind: 'core' }], 'WordPress')}>
                      {t('Update WordPress only')}
                    </Button>
                  )}
                  <Button size="sm" loading={busy} icon={<ArrowUpCircle className="size-4" />} onClick={() => update()}>
                    {t('Update everything')}
                  </Button>
                </span>
              </div>
            </Alert>
          )}
          <div className="flex flex-wrap items-end justify-between gap-3">
            <Tabs
              value={tab}
              onChange={(v) => setParams(v === 'plugins' ? {} : { tab: v }, { replace: true })}
              tabs={[
                { value: 'plugins', label: `${t('Plugins')} (${i.plugins.length})` },
                { value: 'themes', label: `${t('Themes')} (${i.themes.length})` },
                { value: 'admins', label: `${t('Administrators')} (${i.admins.length})` },
              ]}
            />
            {tab !== 'admins' && (
              <Button variant="secondary" icon={<Plus className="size-4" />} disabled={busy} onClick={() => setAdding(kind)}>
                {t(kind === 'theme' ? 'Add theme' : 'Add plugin')}
              </Button>
            )}
          </div>
          <Card>
            {tab === 'admins' ? (
              <DataTable
                rows={i.admins}
                rowKey={(a) => a.id}
                columns={[
                  { key: 'login', header: 'Username', primary: true, cell: (a) => <span className="font-medium">{a.login}</span> },
                  {
                    key: 'actions',
                    header: 'Actions',
                    align: 'right',
                    cell: (a) => (
                      <div className="inline-flex gap-2">
                        <Button size="sm" variant="secondary" loading={signIn.busy(id, a.id)} disabled={!s.enabled || !!i.broken} icon={<LogIn className="size-4" />} onClick={() => signIn.login(id, a.id)}>
                          {t('Log in')}
                        </Button>
                        <Button size="sm" variant="secondary" icon={<KeyRound className="size-4" />} onClick={() => newPassword(a)}>
                          {t('New password')}
                        </Button>
                      </div>
                    ),
                  },
                ]}
              />
            ) : (
              <DataTable
                rows={items ?? []}
                rowKey={(x) => x.name}
                columns={[
                  {
                    key: 'title',
                    header: kind === 'theme' ? 'Theme' : 'Plugin',
                    primary: true,
                    className: 'whitespace-normal',
                    cell: (x) => (
                      <>
                        <span className="font-medium">{x.title || x.name}</span>
                        <div className="text-xs font-normal text-subtle wrap-anywhere">{x.name}</div>
                      </>
                    ),
                  },
                  {
                    key: 'version',
                    header: 'Version',
                    cell: (x) => (
                      <span className="tabular-nums">
                        {x.version || '-'}
                        {x.new && <span className="text-warn-text"> → {x.new}</span>}
                        {x.needs_php && <div className="text-xs text-subtle">{t('needs PHP {v}', { v: x.needs_php })}</div>}
                      </span>
                    ),
                  },
                  {
                    key: 'active',
                    header: 'Active',
                    cell: (x) =>
                      kind === 'plugin' ? (
                        <Switch checked={!!x.active} disabled={busy} label={t(x.active ? 'Turn off {name}' : 'Turn on {name}', { name: x.title })} onChange={(on) => run({ ops: [{ do: on ? 'activate' : 'deactivate', kind, name: x.name }] })} />
                      ) : x.active ? (
                        <Badge tone="ok">{t('Active')}</Badge>
                      ) : x.parent ? (
                        <Badge>{t('Parent of the active theme')}</Badge>
                      ) : (
                        <Button size="sm" variant="secondary" disabled={busy} icon={<Power className="size-4" />} onClick={() => run({ ops: [{ do: 'activate', kind, name: x.name }] })}>
                          {t('Activate')}
                        </Button>
                      ),
                  },
                  {
                    key: 'actions',
                    header: 'Actions',
                    align: 'right',
                    cell: (x) => (
                      <div className="inline-flex items-center gap-1">
                        {canUpdate(x) && (
                          <Button size="sm" variant="secondary" disabled={busy} icon={<ArrowUpCircle className="size-4" />} onClick={() => update([{ do: 'update', kind, name: x.name }], x.title)}>
                            {t('Update')}
                          </Button>
                        )}
                        <IconButton label={t('Delete {name}', { name: x.title })} className="hover:bg-danger-soft hover:text-danger-text" disabled={busy || (kind === 'theme' && (x.active || x.parent))} onClick={() => remove(kind, x)}>
                          <Trash2 className="size-4" />
                        </IconButton>
                      </div>
                    ),
                  },
                ]}
              />
            )}
          </Card>
        </div>
      )}
      {adding && i && <AddExtension kind={adding} have={adding === 'theme' ? i.themes : i.plugins} onClose={() => setAdding(null)} onInstall={async (op) => (await run({ ops: [op] })) && setAdding(null)} />}
      <AdminCredentials info={login} onClose={() => setLogin(null)} />
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}

function AddExtension({ kind, have, onClose, onInstall }: { kind: WPKind; have: WPItem[]; onClose: () => void; onInstall: (op: WPOp) => void }) {
  const t = useT()
  const [activate, setActivate] = useState(kind === 'plugin')
  const installed = (slug: string) => have.some((x) => x.name === slug || x.name === `${slug}.php` || x.name.startsWith(`${slug}/`))
  return (
    <Modal open onClose={onClose} title={t(kind === 'theme' ? 'Add theme' : 'Add plugin')} description={t('From the directory on wordpress.org.')} size="lg" footer={<Button variant="secondary" onClick={onClose}>{t('Close')}</Button>}>
      <div className="space-y-3">
        <Checkbox label={t('Activate after installing')} checked={activate} onChange={(e) => setActivate(e.target.checked)} />
        <DirectorySearch
          kind={kind}
          action={(x) => (
            <Button size="sm" variant="secondary" disabled={installed(x.slug)} onClick={() => onInstall({ do: 'install', kind, name: x.slug, activate })}>
              {t(installed(x.slug) ? 'Installed' : 'Install')}
            </Button>
          )}
        />
      </div>
    </Modal>
  )
}
