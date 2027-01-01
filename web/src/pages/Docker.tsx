import { useTasks } from '../components/jobs'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { Box, Eraser, RefreshCw, ScrollText, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { jobDone, useLive } from '../lib/live'
import { bytes, ago } from '../lib/format'
import type { Job } from '../lib/types'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, ConfirmModal, EmptyState, IconButton, LiveStamp, Loading, Modal, PageHeader, Tabs, cx, useToast, LogBox } from '../components/ui'
import { DataTable, type Column } from '../components/datatable'
import { tt, useT } from '../lib/i18n'

interface Info {
  installed: boolean
  running?: boolean
  version?: string
  containers?: number
  running_containers?: number
  stopped?: number
  images?: number
  cpus?: number
  memory?: number
}
interface Container {
  id: string
  name: string
  image: string
  state: string
  status: string
  created: number
  ports: string[]
  project?: string
}
interface Image {
  id: string
  tags: string[]
  size: number
  created: number
  used: number
}
interface Volume {
  name: string
  driver: string
  project?: string
  used: number
}
interface Network {
  id: string
  name: string
  driver: string
  subnet: string
  builtin: boolean
  used: number
}
interface Project {
  name: string
  running: number
  containers: number
  managed: boolean
  modified?: number
}

type Tab = 'containers' | 'compose' | 'images' | 'volumes' | 'networks'

const stateTone = (s: string) => (s === 'running' ? 'ok' : s === 'paused' || s === 'restarting' ? 'warn' : s === 'dead' ? 'danger' : 'neutral')

/** Docker tasks: a toast when they start and end. */
function useJobs(onDone: () => void) {
  const t = useT()
  const toast = useToast()
  const { start, running } = useTasks(onDone, { done: t('Done'), failed: t('The job failed. See Activity.') })
  const queue = async (url: string, body: object = {}) => {
    await start(api.post<Job>(url, body))
    toast('ok', t('Started. Follow it in Activity.'))
  }
  return { queue, running }
}

function useAction(reload: () => void) {
  const toast = useToast()
  return async (fn: () => Promise<unknown>, ok?: string) => {
    try {
      await fn()
      if (ok) toast('ok', tt(ok))
    } catch (e) {
      toast('danger', errorMessage(e))
    }
    reload()
  }
}

function LogsModal({ id, onClose }: { id: string; onClose: () => void }) {
  const tr = useT()
  const [tail, setTail] = useState(300)
  const res = useApi<{ output: string }>(`/docker/containers/${encodeURIComponent(id)}/logs?tail=${tail}`)
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={tr('Logs · {id}', { id })}
      footer={
        <>
          <Button variant="secondary" onClick={() => setTail((t) => Math.min(t * 4, 5000))} disabled={tail >= 5000}>
            {tr('Show more')}
          </Button>
          <Button variant="secondary" icon={<RefreshCw className="size-3.5" />} loading={res.loading} onClick={res.reload}>
            {tr('Refresh')}
          </Button>
          <Button onClick={onClose}>{tr('Close')}</Button>
        </>
      }
    >
      {res.error && <Alert>{res.error}</Alert>}
      <LogBox wrap className="h-[60vh]">
        {res.data?.output || tt(res.loading ? 'Loading…' : 'No output.')}
      </LogBox>
    </Modal>
  )
}

function Containers() {
  const t = useT()
  const list = useApi<Container[]>('/docker/containers')
  useLive(list.reload, { every: 5000, on: jobDone('docker.') })
  const act = useAction(list.reload)
  const [logs, setLogs] = useState<string | null>(null)
  const [remove, setRemove] = useState<Container | null>(null)
  const cols: Column<Container>[] = [
    {
      key: 'name',
      header: 'Name',
      primary: true,
      cell: (c) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate font-medium">{c.name}</span>
          <span className="truncate font-mono text-xs text-subtle">{c.id}</span>
        </span>
      ),
    },
    { key: 'state', header: 'State', cell: (c) => <Badge tone={stateTone(c.state)}>{c.status}</Badge> },
    { key: 'image', header: 'Image', className: 'max-w-64 truncate', cell: (c) => <span className="font-mono text-xs" title={c.image}>{c.image}</span> },
    { key: 'ports', header: 'Ports', className: 'max-w-56', cell: (c) => <span className="font-mono text-xs text-muted">{c.ports.length ? c.ports.join(', ') : '-'}</span> },
    { key: 'project', header: 'Project', hideMobile: true, cell: (c) => <span className="text-muted">{c.project || '-'}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (c) => (
        <span className="inline-flex gap-0.5">
          <IconButton label={t('Logs of {name}', { name: c.name })} onClick={() => setLogs(c.id)}>
            <ScrollText className="size-4" />
          </IconButton>
          <IconButton label={t('Remove {name}', { name: c.name })} onClick={() => setRemove(c)}>
            <Trash2 className="size-4" />
          </IconButton>
        </span>
      ),
    },
  ]
  return (
    <Card>
      <CardHeader
        title={t('Containers')}
        description={t('Monitor containers, read their logs and remove them.')}
        actions={
          <IconButton label={t('Refresh')} onClick={list.reload}>
            <RefreshCw className={cx('size-4', list.loading && 'animate-spin')} />
          </IconButton>
        }
      />
      {list.error && <div className="p-4"><Alert>{list.error}</Alert></div>}
      <DataTable rows={list.data ?? []} columns={cols} rowKey={(c) => c.id} onRowClick={(c) => setLogs(c.id)} loading={list.loading} empty={t('No containers yet.')} />
      {logs && <LogsModal id={logs} onClose={() => setLogs(null)} />}
      <ConfirmModal
        open={!!remove}
        title={t('Remove {name}?', { name: remove?.name })}
        message={t('The container is stopped and deleted. Named volumes are kept.')}
        confirmLabel={t('Remove')}
        danger
        onClose={() => setRemove(null)}
        onConfirm={() => (remove ? act(() => api.post(`/docker/containers/${encodeURIComponent(remove.id)}/remove`), 'Removed') : undefined)}
      />
    </Card>
  )
}

function Compose() {
  const t = useT()
  const list = useApi<Project[]>('/docker/projects')
  useLive(list.reload, { every: 10_000, on: jobDone('docker.') })
  const { queue, running } = useJobs(list.reload)
  const act = useAction(list.reload)
  const [del, setDel] = useState<Project | null>(null)
  const [delVolumes, setDelVolumes] = useState(false)
  const remove = (p: string, body: object) => act(() => queue(`/docker/projects/${p}/delete`, body))
  const cols: Column<Project>[] = [
    {
      key: 'name',
      header: 'Project',
      primary: true,
      cell: (p) => (
        <span className="flex items-center gap-2">
          <span className="font-medium">{p.name}</span>
          {!p.managed && <Badge>{t('external')}</Badge>}
        </span>
      ),
    },
    {
      key: 'state',
      header: 'Containers',
      cell: (p) => (p.containers ? <Badge tone={p.running === p.containers ? 'ok' : p.running ? 'warn' : 'neutral'}>{t('{n}/{total} running', { n: p.running, total: p.containers })}</Badge> : <span className="text-muted">{t('Not started')}</span>),
    },
    { key: 'modified', header: 'Edited', cell: (p) => <span className="text-muted">{p.modified ? ago(p.modified) : '-'}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (p) =>
        p.managed ? (
          <IconButton label={t('Delete {name}', { name: p.name })} loading={running('docker.job', { op: 'compose_delete', target: p.name })} onClick={() => setDel(p)}>
            <Trash2 className="size-4" />
          </IconButton>
        ) : (
          <span className="text-xs text-subtle">{p.name.startsWith('kp_') ? t('Website (see its App tab)') : t('Managed outside the panel')}</span>
        ),
    },
  ]
  return (
    <Card>
      <CardHeader
        title={t('Compose projects')}
        description={t('Compose projects on this server, grouped by project name.')}
      />
      {list.error && <div className="p-4"><Alert>{list.error}</Alert></div>}
      {list.data && list.data.length === 0 ? (
        <EmptyState icon={<Box className="size-5" />} title={t('No projects yet')} description={t('Projects started with docker compose appear here.')} />
      ) : (
        <DataTable rows={list.data ?? []} columns={cols} rowKey={(p) => p.name} loading={list.loading} />
      )}
      <ConfirmModal
        open={!!del}
        title={t('Delete project {name}?', { name: del?.name })}
        message={
          <div className="space-y-3">
            <p>{t('Its containers are stopped and removed, and the project folder is deleted.')}</p>
            <Checkbox label={t('Also delete its volumes (data is lost)')} checked={delVolumes} onChange={(e) => setDelVolumes(e.target.checked)} />
          </div>
        }
        confirmLabel={t('Delete project')}
        danger
        onClose={() => {
          setDel(null)
          setDelVolumes(false)
        }}
        onConfirm={() => (del ? remove(del.name, { volumes: delVolumes }) : undefined)}
      />
    </Card>
  )
}

function Images() {
  const t = useT()
  const list = useApi<Image[]>('/docker/images')
  useLive(list.reload, { every: 30_000, on: jobDone('docker.') })
  const { queue, running } = useJobs(list.reload)
  const act = useAction(list.reload)
  const [del, setDel] = useState<Image | null>(null)
  const [prune, setPrune] = useState(false)
  const [pruneVolumes, setPruneVolumes] = useState(false)
  const cols: Column<Image>[] = [
    {
      key: 'tags',
      header: 'Image',
      primary: true,
      cell: (i) => <span className="font-mono text-xs">{i.tags.length ? i.tags.join(', ') : <span className="text-subtle">{t('<untagged>')}</span>}</span>,
    },
    { key: 'id', header: 'ID', cell: (i) => <span className="font-mono text-xs text-muted">{i.id}</span> },
    { key: 'size', header: 'Size', align: 'right', cell: (i) => <span className="tabular-nums">{bytes(i.size)}</span> },
    { key: 'created', header: 'Created', cell: (i) => <span className="text-muted">{ago(i.created)}</span> },
    { key: 'used', header: 'In use', cell: (i) => (i.used ? <Badge tone="ok">{t('{used} container{v1}', { used: i.used, v1: i.used > 1 ? 's' : '' })}</Badge> : <span className="text-muted">{t('No')}</span>) },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (i) => (
        <IconButton label={t('Remove {v0}', { v0: i.tags[0] ?? i.id })} disabled={i.used > 0} onClick={() => setDel(i)}>
          <Trash2 className="size-4" />
        </IconButton>
      ),
    },
  ]
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={t('Images')}
          actions={
            <Button size="sm" variant="secondary" icon={<Eraser className="size-4" />} loading={running('docker.job', { op: 'prune' })} onClick={() => setPrune(true)}>
              {t('Clean up')}
            </Button>
          }
        />
        {list.error && <div className="p-4"><Alert>{list.error}</Alert></div>}
        <DataTable rows={list.data ?? []} columns={cols} rowKey={(i) => i.id} loading={list.loading} empty={t('No images.')} />
      </Card>
      <ConfirmModal
        open={!!del}
        title={t('Remove {v0}?', { v0: del?.tags[0] ?? del?.id })}
        message={t('The image is deleted from this server. It can be pulled again later.')}
        confirmLabel={t('Remove')}
        danger
        onClose={() => setDel(null)}
        onConfirm={() => (del ? act(() => api.del(`/docker/images/${encodeURIComponent(del.id)}`), 'Removed') : undefined)}
      />
      <ConfirmModal
        open={prune}
        title={t('Clean up Docker?')}
        message={
          <div className="space-y-3">
            <p>{t('Removes stopped containers, unused networks, dangling images and the build cache.')}</p>
            <Checkbox label={t('Also remove unused volumes (data is lost)')} checked={pruneVolumes} onChange={(e) => setPruneVolumes(e.target.checked)} />
          </div>
        }
        confirmLabel={t('Clean up')}
        danger
        onClose={() => {
          setPrune(false)
          setPruneVolumes(false)
        }}
        onConfirm={() => act(() => queue('/docker/prune', { volumes: pruneVolumes }))}
      />
    </div>
  )
}

function Volumes() {
  const t = useT()
  const list = useApi<Volume[]>('/docker/volumes')
  useLive(list.reload, { every: 30_000, on: jobDone('docker.') })
  const act = useAction(list.reload)
  const [del, setDel] = useState<Volume | null>(null)
  const cols: Column<Volume>[] = [
    { key: 'name', header: 'Volume', primary: true, className: 'max-w-96 truncate', cell: (v) => <span className="font-mono text-xs" title={v.name}>{v.name}</span> },
    { key: 'driver', header: 'Driver', cell: (v) => <span className="text-muted">{v.driver}</span> },
    { key: 'project', header: 'Project', cell: (v) => <span className="text-muted">{v.project || '-'}</span> },
    { key: 'used', header: 'In use', cell: (v) => (v.used ? <Badge tone="ok">{t('Yes')}</Badge> : <span className="text-muted">{t('No')}</span>) },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (v) => (
        <IconButton label={t('Remove {name}', { name: v.name })} disabled={v.used > 0} onClick={() => setDel(v)}>
          <Trash2 className="size-4" />
        </IconButton>
      ),
    },
  ]
  return (
    <Card>
      <CardHeader title={t('Volumes')} description={t('Persistent data of containers.')} />
      {list.error && <div className="p-4"><Alert>{list.error}</Alert></div>}
      <DataTable rows={list.data ?? []} columns={cols} rowKey={(v) => v.name} loading={list.loading} empty={t('No volumes.')} />
      <ConfirmModal
        open={!!del}
        title={t('Delete volume {name}?', { name: del?.name })}
        message={t('All data in this volume is lost. This cannot be undone.')}
        confirmLabel={t('Delete volume')}
        danger
        onClose={() => setDel(null)}
        onConfirm={() => (del ? act(() => api.del(`/docker/volumes/${encodeURIComponent(del.name)}`), 'Deleted') : undefined)}
      />
    </Card>
  )
}

function Networks() {
  const t = useT()
  const list = useApi<Network[]>('/docker/networks')
  useLive(list.reload, { every: 30_000, on: jobDone('docker.') })
  const act = useAction(list.reload)
  const [del, setDel] = useState<Network | null>(null)
  const cols: Column<Network>[] = [
    { key: 'name', header: 'Network', primary: true, cell: (n) => <span className="font-medium">{n.name}</span> },
    { key: 'driver', header: 'Driver', cell: (n) => <span className="text-muted">{n.driver}</span> },
    { key: 'subnet', header: 'Subnet', cell: (n) => <span className="font-mono text-xs text-muted">{n.subnet || '-'}</span> },
    { key: 'used', header: 'Containers', cell: (n) => <span className="tabular-nums">{n.used}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (n) =>
        n.builtin ? (
          <span className="text-xs text-subtle">{t('Built-in')}</span>
        ) : (
          <IconButton label={t('Remove {name}', { name: n.name })} disabled={n.used > 0} onClick={() => setDel(n)}>
            <Trash2 className="size-4" />
          </IconButton>
        ),
    },
  ]
  return (
    <Card>
      <CardHeader title={t('Networks')} />
      {list.error && <div className="p-4"><Alert>{list.error}</Alert></div>}
      <DataTable rows={list.data ?? []} columns={cols} rowKey={(n) => n.id} loading={list.loading} empty={t('No networks.')} />
      <ConfirmModal
        open={!!del}
        title={t('Remove network {name}?', { name: del?.name })}
        message={t('Containers can no longer join it.')}
        confirmLabel={t('Remove')}
        danger
        onClose={() => setDel(null)}
        onConfirm={() => (del ? act(() => api.del(`/docker/networks/${encodeURIComponent(del.id)}`), 'Removed') : undefined)}
      />
    </Card>
  )
}

function Stat({ label, value }: { label: string; value: string | number }) {
  return (
    <Card className="p-4">
      <div className="text-[13px] text-muted">{label}</div>
      <div className="mt-1 text-2xl font-semibold tabular-nums">{value}</div>
    </Card>
  )
}

export default function Docker() {
  const tr = useT()
  const { panelName } = useBranding()
  useDocumentTitle(tr('Docker'), panelName)
  const [params, setParams] = useSearchParams()
  const info = useApi<Info>('/docker/info')
  const updatedAt = useLive(info.reload, { every: 10_000, on: jobDone('docker.') })
  const tabs: { value: Tab; label: string }[] = [
    { value: 'containers', label: tr('Containers') },
    { value: 'compose', label: tr('Compose') },
    { value: 'images', label: tr('Images') },
    { value: 'volumes', label: tr('Volumes') },
    { value: 'networks', label: tr('Networks') },
  ]
  const asked = params.get('tab') as Tab | null
  const tab = tabs.some((t) => t.value === asked) ? (asked as Tab) : 'containers'
  const i = info.data
  return (
    <>
      <PageHeader
        title={tr('Docker')}
        description={i?.version ? tr('Docker Engine {version}', { version: i.version }) : tr('Containers, Compose projects, images, volumes and networks.')}
        actions={i?.running && <LiveStamp at={updatedAt} />}
      />
      {info.loading && !i ? (
        <Loading />
      ) : info.error ? (
        <Alert>{info.error}</Alert>
      ) : !i?.installed ? (
        <Card>
          <EmptyState
            icon={<Box className="size-5" />}
            title={tr('Docker is not installed')}
            description={tr('Install Docker Engine from the App Store, then come back here.')}
            action={
              <Link to="/apps">
                <Button>{tr('Open App Store')}</Button>
              </Link>
            }
          />
        </Card>
      ) : !i.running ? (
        <Alert tone="warn">{tr('Docker is installed but not running. Start the docker service from the App Store.')}</Alert>
      ) : (
        <>
          <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
            <Stat label={tr('Running')} value={i.running_containers ?? 0} />
            <Stat label={tr('Stopped')} value={i.stopped ?? 0} />
            <Stat label={tr('Images')} value={i.images ?? 0} />
            <Stat label={tr('Host')} value={`${i.cpus ?? 0} CPU · ${bytes(i.memory ?? 0, 0)}`} />
          </div>
          <div className="mb-6">
            <Tabs value={tab} onChange={(t) => setParams({ tab: t }, { replace: true })} tabs={tabs} />
          </div>
          {tab === 'containers' && <Containers />}
          {tab === 'compose' && <Compose />}
          {tab === 'images' && <Images />}
          {tab === 'volumes' && <Volumes />}
          {tab === 'networks' && <Networks />}
        </>
      )}
    </>
  )
}
