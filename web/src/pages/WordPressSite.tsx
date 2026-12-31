import { useCallback, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { Globe, KeyRound, LogIn, Plus, RefreshCw } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job, Site } from '../lib/types'
import type { WPInfo, WPItem, WPKind, WPOp } from '../lib/wordpress'
import { DataTable } from '../components/datatable'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { AdminCredentials, type AdminLogin } from '../components/siteinstall'
import { useWPLogin } from '../components/wordpress/common'
import { AddExtension, ItemsTable, UpdatesBanner } from '../components/wordpress/items'
import { Alert, Breadcrumbs, Button, buttonClass, Card, Loading, Tabs, useConfirm, useToast } from '../components/ui'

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
          <UpdatesBanner info={i} busy={busy} onUpdate={update} />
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
              <ItemsTable kind={kind} items={items ?? []} busy={busy} onRun={run} onUpdate={update} onRemove={(x) => remove(kind, x)} />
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
