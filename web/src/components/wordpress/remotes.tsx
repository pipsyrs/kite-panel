import { useCallback, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'
import { ArrowUpCircle, Download, ExternalLink, LogIn, Plus, RefreshCw, Search, ServerCog, Settings2, Unplug } from 'lucide-react'
import { api, errorMessage } from '../../lib/api'
import { dateTime } from '../../lib/format'
import { useApi, usePollWhile } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import { useLive } from '../../lib/live'
import { useRealtimeEvent, type RtEvent } from '../../lib/realtime'
import type { Job } from '../../lib/types'
import type { WPRemote } from '../../lib/wordpress'
import { DataTable } from '../datatable'
import { JobProgress, useOpenJobs } from '../jobs'
import { ActionMenu, Alert, Button, buttonClass, Card, EmptyState, Field, Input, Loading, Modal, PageHeader, Segmented, Textarea, useConfirm, useToast } from '../ui'
import { useWPLogin } from './common'
import { UpdateCell } from './items'

const pluginFile = '/api/wp-remotes/plugin'

/** Asks, takes a website off the list and says when the website could not be told. */
export function useDisconnect() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  return async (s: Pick<WPRemote, 'id' | 'name'>) => {
    const message = t('It is only taken off this list. The website, its files and its data stay as they are, and the connector plugin there is turned off.')
    if (!(await confirm({ title: t('Disconnect {name}?', { name: s.name }), message, confirmLabel: t('Disconnect'), danger: true }))) return false
    try {
      const r = await api.del<{ told: boolean }>(`/wp-remotes/${s.id}`)
      if (r.told) toast('ok', t('{name} is disconnected.', { name: s.name }))
      else toast('info', t('{name} is off the list, but the website could not be reached: delete the KitePanel Connector plugin there yourself.', { name: s.name }))
      return true
    } catch (e) {
      toast('danger', errorMessage(e))
      return false
    }
  }
}

/** Asks before an update: another server's website is not backed up from here. */
export function useRemoteUpdate() {
  const t = useT()
  const confirm = useConfirm()
  return (names: string, title?: string) =>
    confirm({
      title: title ?? t('Update WordPress, plugins and themes?'),
      message: t('{sites}. No backup is made: these files are on another server. Make a backup there first if you may need to go back.', { sites: names }),
      confirmLabel: t('Update without backup'),
      danger: true,
    })
}

export function RemoteSites({ tabs }: { tabs: ReactNode }) {
  const t = useT()
  const toast = useToast()
  const navigate = useNavigate()
  const list = useApi<{ sites: WPRemote[] }>('/wp-remotes')
  const jobs = useOpenJobs()
  const wp = useWPLogin('/wp-remotes')
  const disconnect = useDisconnect()
  const mayUpdate = useRemoteUpdate()
  const [q, setQ] = useState('')
  const [adding, setAdding] = useState(false)
  const [jobId, setJobId] = useState<string | null>(null)
  const reload = list.reload
  useLive(reload, { every: 30_000 })
  useRealtimeEvent(useCallback((e: RtEvent) => e.type === 'job.done' && (e.data as Job).action === 'wp.remote' && reload(), [reload]))
  usePollWhile(!!list.data?.sites.some((s) => s.checking), reload, 2500)
  const all = useMemo(() => list.data?.sites ?? [], [list.data])
  const rows = useMemo(() => all.filter((s) => !q || `${s.name} ${s.title ?? ''}`.toLowerCase().includes(q.trim().toLowerCase())), [all, q])
  const working = (id: string) => jobs.running('wp.remote', { id })

  const check = async (ids: string[]) => {
    try {
      await api.post('/wp-remotes/check', { ids })
      reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const update = async (s: WPRemote) => {
    if (!(await mayUpdate(s.name))) return
    try {
      const j = await api.post<Job>(`/wp-remotes/${s.id}/change`, { update_all: true })
      jobs.track(j)
      setJobId(j.id)
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }

  return (
    <>
      <PageHeader
        title="WP Toolkit"
        description={t('Updates, plugins, themes and sign-in for your WordPress websites.')}
        actions={
          <Button icon={<Plus className="size-4" />} onClick={() => setAdding(true)}>
            {t('Connect website')}
          </Button>
        }
      />
      {tabs}
      {all.length > 0 && (
        <div className="mb-4 flex min-h-9 flex-wrap items-center gap-2">
          <div className="relative w-full sm:w-72">
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" aria-hidden />
            <Input aria-label={t('Search websites')} className="pl-9" placeholder={t('Search websites')} value={q} onChange={(e) => setQ(e.target.value)} />
          </div>
          <Button size="sm" variant="ghost" icon={<RefreshCw className="size-4" />} disabled={all.some((s) => s.checking)} onClick={() => check([])}>
            {t('Check for updates')}
          </Button>
        </div>
      )}
      {!list.data ? (
        list.error ? <Alert>{list.error}</Alert> : <Loading />
      ) : (
        <Card>
          {rows.length === 0 ? (
            <EmptyState
              icon={<ServerCog className="size-6" />}
              title={t(all.length ? 'No websites match' : 'No websites on other servers yet')}
              description={t(all.length ? 'Try another search.' : 'Connect a WordPress website that runs on another server to update it and sign in from here.')}
            />
          ) : (
            <DataTable
              rows={rows}
              rowKey={(s) => s.id}
              onRowClick={(s) => navigate(`/wordpress/remote/${s.id}`)}
              columns={[
                {
                  key: 'name',
                  header: 'Website',
                  primary: true,
                  cell: (s) => (
                    <div className="min-w-0">
                      <Link to={`/wordpress/remote/${s.id}`} className="font-medium hover:text-primary-text">
                        {s.name}
                      </Link>
                      {s.title && <div className="max-w-56 truncate text-xs font-normal text-subtle">{s.title}</div>}
                    </div>
                  ),
                },
                {
                  key: 'version',
                  header: 'Version',
                  cell: (s) => (
                    <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1 tabular-nums">
                      {s.version && (
                        <span>
                          {s.version}
                          {s.new && <span className="text-warn-text"> → {s.new}</span>}
                        </span>
                      )}
                      <UpdateCell s={s} />
                    </span>
                  ),
                },
                { key: 'connector', header: 'Connector', cell: (s) => <span className="tabular-nums">{s.connector ?? '-'}</span> },
                { key: 'php', header: 'PHP', cell: (s) => <span className="tabular-nums">{s.php_version ?? '-'}</span> },
                { key: 'added', header: 'Added', cell: (s) => <span className="text-muted">{dateTime(s.created_at)}</span> },
                {
                  key: 'actions',
                  header: 'Actions',
                  align: 'right',
                  cell: (s) => (
                    <div className="inline-flex items-center gap-1">
                      <Button size="sm" variant="secondary" loading={wp.busy(s.id)} icon={<LogIn className="size-4" />} onClick={() => wp.login(s.id)}>
                        {t('Log in')}
                      </Button>
                      <ActionMenu
                        label={t('Actions for {name}', { name: s.name })}
                        items={[
                          { label: t('Manage'), icon: <Settings2 />, onClick: () => navigate(`/wordpress/remote/${s.id}`) },
                          { label: t('Open website'), icon: <ExternalLink />, onClick: () => window.open(s.url, '_blank', 'noopener') },
                          { label: t('Update everything'), icon: <ArrowUpCircle />, onClick: () => update(s), hidden: !s.updates, loading: working(s.id) },
                          { label: t('Check for updates'), icon: <RefreshCw />, onClick: () => check([s.id]), loading: s.checking },
                          { label: t('Disconnect'), icon: <Unplug />, danger: true, onClick: async () => (await disconnect(s)) && reload() },
                        ]}
                      />
                    </div>
                  ),
                },
              ]}
            />
          )}
        </Card>
      )}
      {adding && <ConnectModal onClose={() => setAdding(false)} onDone={() => (setAdding(false), reload())} />}
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}

function ConnectModal({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const t = useT()
  const toast = useToast()
  const [way, setWay] = useState<'code' | 'login'>('code')
  const [url, setUrl] = useState('')
  const [code, setCode] = useState('')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const s = await api.post<WPRemote>('/wp-remotes', way === 'code' ? { url, code } : { url, username, password })
      toast('ok', t('{name} is connected.', { name: s.name }))
      onDone()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setPassword('')
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={busy ? () => {} : onClose}
      title={t('Connect website')}
      description={t('A WordPress website on another server. It needs HTTPS.')}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button type="submit" form="wp-connect" loading={busy}>
            {t('Connect')}
          </Button>
        </>
      }
    >
      <form id="wp-connect" className="space-y-4" onSubmit={submit}>
        <Segmented
          label="How to connect"
          value={way}
          onChange={(v) => (setWay(v), setError(''))}
          options={[
            { value: 'code', label: 'Connection code' },
            { value: 'login', label: 'Sign in' },
          ]}
        />
        {error && <Alert>{error}</Alert>}
        {way === 'code' && (
          <ol className="list-decimal space-y-2 pl-5 text-sm">
            <li>
              <a href={pluginFile} download className={buttonClass('secondary', 'sm')}>
                <Download className="size-4" aria-hidden /> {t('Download the plugin')}
              </a>
            </li>
            <li>{t('In WordPress open Plugins → Add New → Upload Plugin, install the file and activate it.')}</li>
            <li>{t('Open Settings → KitePanel, press Create connection code and copy the code.')}</li>
          </ol>
        )}
        <Field label={t(way === 'code' ? 'Website address' : 'Website or sign-in address')} htmlFor="wp-url">
          <Input id="wp-url" type="url" required maxLength={300} placeholder={way === 'code' ? 'https://example.com' : 'https://example.com/wp-login.php'} value={url} onChange={(e) => setUrl(e.target.value)} />
        </Field>
        {way === 'code' ? (
          <Field label={t('Connection code')} htmlFor="wp-code" hint={t('It works once, for 30 minutes.')}>
            <Textarea id="wp-code" required rows={3} className="font-mono text-[13px]" autoComplete="off" spellCheck={false} placeholder="kp1_…" value={code} onChange={(e) => setCode(e.target.value)} />
          </Field>
        ) : (
          <>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('Username')} htmlFor="wp-user">
                <Input id="wp-user" required maxLength={200} autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} />
              </Field>
              <Field label={t('Password')} htmlFor="wp-pass">
                <Input id="wp-pass" type="password" required maxLength={1000} autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
              </Field>
            </div>
            <p className="text-[13px] text-muted">{t('The panel signs in once to install the plugin, and does not keep the password. With two-step sign-in or a captcha, use the connection code.')}</p>
          </>
        )}
      </form>
    </Modal>
  )
}
