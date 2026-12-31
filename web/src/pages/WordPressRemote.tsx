import { useCallback, useState } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { ExternalLink, LogIn, Plus, RefreshCw, Unplug } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, usePollWhile } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job } from '../lib/types'
import type { WPItem, WPKind, WPOp, WPRemoteDetail } from '../lib/wordpress'
import { DataTable } from '../components/datatable'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { useWPLogin } from '../components/wordpress/common'
import { AddExtension, ItemsTable, UpdatesBanner } from '../components/wordpress/items'
import { useDisconnect, useRemoteUpdate } from '../components/wordpress/remotes'
import { Alert, Breadcrumbs, Button, buttonClass, Card, Loading, Tabs, useConfirm, useToast } from '../components/ui'

type Tab = 'plugins' | 'themes' | 'admins'

/** A WordPress on another server. */
export default function WordPressRemote() {
  const t = useT()
  const { id = '' } = useParams()
  const { panelName } = useBranding()
  const navigate = useNavigate()
  const toast = useToast()
  const confirm = useConfirm()
  const res = useApi<WPRemoteDetail>(`/wp-remotes/${id}`)
  const jobs = useOpenJobs()
  const signIn = useWPLogin('/wp-remotes')
  const disconnect = useDisconnect()
  const mayUpdate = useRemoteUpdate()
  const [params, setParams] = useSearchParams()
  const [jobId, setJobId] = useState<string | null>(null)
  const [checking, setChecking] = useState(false)
  const [starting, setStarting] = useState(false)
  const [adding, setAdding] = useState<WPKind | null>(null)
  const s = res.data?.id === id ? res.data : null
  useDocumentTitle(s?.name ?? 'WordPress', panelName)
  const reload = res.reload
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).action === 'wp.remote' && reload(), [reload]))
  usePollWhile(!!s?.checking, reload, 2500)
  if (!s) return res.error ? <Alert>{res.error}</Alert> : <Loading />

  const i = s.info
  const busy = starting || jobs.running('wp.remote', { id })
  const run = async (body: { ops?: WPOp[]; update_all?: boolean }) => {
    setStarting(true)
    try {
      const j = await api.post<Job>(`/wp-remotes/${id}/change`, body)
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
  const update = async (ops?: WPOp[], name?: string) => {
    if (await mayUpdate(s.name, name && t('Update {name}?', { name }))) run(ops ? { ops } : { update_all: true })
  }
  const remove = async (kind: WPKind, x: WPItem) => {
    const message = `${t(kind === 'plugin' ? 'Its files are deleted, and its data too when the plugin does that itself.' : 'Its files are deleted.')} ${t('No backup is made: the website is on another server.')}`
    if (await confirm({ title: t('Delete {name}?', { name: x.title }), message, confirmLabel: t('Delete'), danger: true })) run({ ops: [{ do: 'delete', kind, name: x.name }] })
  }
  const check = async () => {
    setChecking(true)
    try {
      res.setData(await api.post<WPRemoteDetail>(`/wp-remotes/${id}/check`))
    } catch (e) {
      toast('danger', errorMessage(e))
      reload()
    } finally {
      setChecking(false)
    }
  }

  const tab = (['plugins', 'themes', 'admins'] as Tab[]).find((x) => x === params.get('tab')) ?? 'plugins'
  const kind: WPKind = tab === 'themes' ? 'theme' : 'plugin'

  return (
    <>
      <Breadcrumbs items={[{ label: 'WP Toolkit', to: '/wordpress' }, { label: t('Other servers'), to: '/wordpress?tab=remote' }, { label: s.name }]} />
      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="truncate text-[22px] font-semibold tracking-tight">{s.name}</h1>
          <p className="mt-1 text-muted">{i ? `WordPress ${i.version} · PHP ${s.php_version ?? '-'}${i.title ? ` · ${i.title}` : ''}` : t('Not checked yet')}</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <a href={s.url} target="_blank" rel="noopener noreferrer" className={buttonClass('secondary')}>
            <ExternalLink className="size-4" aria-hidden /> {t('Open website')}
          </a>
          <Button variant="secondary" icon={<Unplug className="size-4" />} disabled={busy} onClick={async () => (await disconnect(s)) && navigate('/wordpress?tab=remote')}>
            {t('Disconnect')}
          </Button>
          <Button variant="secondary" loading={checking || s.checking} disabled={busy} icon={<RefreshCw className="size-4" />} onClick={check}>
            {t('Check for updates')}
          </Button>
          <Button loading={signIn.busy(id)} icon={<LogIn className="size-4" />} onClick={() => signIn.login(id)}>
            {t('Log in')}
          </Button>
        </div>
      </div>
      <div className="space-y-5">
        {s.error && (
          <Alert>
            {t('The last check failed:')} <span className="wrap-anywhere">{t(s.error)}</span>
          </Alert>
        )}
        {i && (
          <>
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
                        <Button size="sm" variant="secondary" loading={signIn.busy(id, a.id)} icon={<LogIn className="size-4" />} onClick={() => signIn.login(id, a.id)}>
                          {t('Log in')}
                        </Button>
                      ),
                    },
                  ]}
                />
              ) : (
                <ItemsTable kind={kind} items={kind === 'theme' ? i.themes : i.plugins} busy={busy} onRun={run} onUpdate={update} onRemove={(x) => remove(kind, x)} />
              )}
            </Card>
          </>
        )}
      </div>
      {adding && i && <AddExtension kind={adding} have={adding === 'theme' ? i.themes : i.plugins} onClose={() => setAdding(null)} onInstall={async (op) => (await run({ ops: [op] })) && setAdding(null)} />}
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}
