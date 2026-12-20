import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type HTMLAttributes, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { useAuth } from '../lib/auth'
import {
  ArrowUp,
  Archive,
  ChevronRight,
  Copy,
  Download,
  File as FileIcon,
  FilePlus,
  Folder,
  FolderInput,
  FolderPlus,
  KeyRound,
  Link2,
  PackageOpen,
  Pencil,
  RefreshCw,
  Trash2,
  Upload,
  UserCog,
  SquareTerminal,
  Plus,
  X,
} from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { crumbs } from '../lib/crumbs'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import { bytes, dateTime } from '../lib/format'
import type { Job } from '../lib/types'
import { useOpenJobs } from '../components/jobs'
import { ActionMenu, Alert, Button, Card, Checkbox, CodeArea, ConfirmModal, EmptyState, Field, IconButton, Input, Modal, PageHeader, Select, cx, useConfirmDiscard, useToast } from '../components/ui'
import { DataTable, type Column } from '../components/datatable'
import { tt, useT } from '../lib/i18n'
import { useFileTabs } from '../lib/filetabs'
import { holdPage } from '../lib/page'
import { flipBit, hasBit, modeOK, shortMode } from '../lib/mode'
import { TerminalModal } from '../components/terminalview'

interface FileEntry {
  name: string
  type: 'dir' | 'file' | 'link' | 'other'
  size: number
  mode: string
  mtime: number
  owner: string
  group: string
  target?: string
}

/** Bytes in a folder; partial: the server ran out of time, so it holds at least this much. */
interface FolderSize {
  size: number
  partial?: boolean
}

interface Scope {
  site: string
  label: string
  root: string
  server?: boolean
}

const join = (dir: string, name: string) => (dir === '/' ? '/' : dir + '/') + name
const parent = (p: string) => (p === '/' ? '/' : p.slice(0, p.lastIndexOf('/')) || '/')
const isHidden = (n: string) => n.startsWith('.')
const isArchive = (n: string) => /\.(zip|tar|tar\.gz|tgz)$/i.test(n)
const CHUNK = 2 * 1024 * 1024

type Dialog =
  | { kind: 'new-file' | 'new-folder' }
  | { kind: 'rename' | 'copy' | 'chmod' | 'chown'; entry: FileEntry }
  | { kind: 'compress'; names: string[] }
  | { kind: 'delete'; names: string[] }
  | { kind: 'move'; names: string[] }
  | null

/** Drop handlers for a folder that accepts moved items or uploaded files. */
type DropProps = (dir: string) => HTMLAttributes<HTMLElement>

/** The open folder, one button per folder. onServer is missing without access to the whole server. */
function Breadcrumbs({ scope, path, onGo, onServer, drop, dropOn }: { scope: Scope; path: string; onGo: (p: string) => void; onServer?: (p: string) => void; drop: DropProps; dropOn: string | null }) {
  const t = useT()
  const list = crumbs(scope.root, path)
  return (
    <nav aria-label={t('Folder')} className="flex min-w-0 flex-wrap items-center gap-0.5 font-mono text-[13px]">
      {list.map((c, i) => {
        const last = i === list.length - 1
        const open = c.outside ? onServer : onGo
        return (
          <span key={i} className="flex min-w-0 items-center gap-0.5">
            {i > 0 && <ChevronRight className="size-3.5 shrink-0 text-subtle" aria-hidden />}
            {open ? (
              <button
                type="button"
                title={c.label}
                aria-current={last ? 'location' : undefined}
                {...(c.outside ? {} : drop(c.path))}
                className={cx('max-w-64 truncate rounded px-1 py-0.5 hover:bg-surface-2', last ? 'font-medium text-fg' : 'text-primary-text', !c.outside && dropOn === c.path && 'bg-primary-soft outline-2 outline-primary')}
                onClick={() => open(c.path)}
              >
                {c.label}
              </button>
            ) : (
              <span className="px-1 py-0.5 text-subtle">{c.label}</span>
            )}
          </span>
        )
      })}
    </nav>
  )
}

function Editor({ scope, path, onClose, onSaved }: { scope: Scope; path: string; onClose: () => void; onSaved: () => void }) {
  const tr = useT()
  const toast = useToast()
  const confirmDiscard = useConfirmDiscard()
  const res = useApi<{ content?: string; binary?: boolean; too_large?: boolean; size: number }>(`/files/read?${new URLSearchParams({ site: String(scope.site), path })}`)
  const [text, setText] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const value = text ?? res.data?.content ?? ''
  const dirty = text !== null && text !== res.data?.content
  const save = useCallback(async () => {
    setBusy(true)
    try {
      await api.put('/files/write', { site: scope.site, path, content: value })
      toast('ok', tr('Saved'))
      res.setData((d) => (d ? { ...d, content: value } : d))
      setText(null)
      onSaved()
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }, [scope.site, path, value, toast, res, onSaved])
  const readable = res.data && !res.data.binary && !res.data.too_large
  const close = async () => {
    if (await confirmDiscard(dirty)) onClose()
  }
  return (
    <Modal
      open
      size="lg"
      onClose={close}
      title={path.split('/').pop() ?? path}
      description={<span className="font-mono">{path}</span>}
      footer={
        <>
          <Button variant="secondary" onClick={close}>
            {tr('Close')}
          </Button>
          {readable && (
            <Button loading={busy} disabled={!dirty} onClick={save}>
              {tr('Save')}
            </Button>
          )}
        </>
      }
    >
      {res.error && <Alert>{res.error}</Alert>}
      {res.data?.binary && <Alert tone="info">{tr('This is a binary file. Download it instead.')}</Alert>}
      {res.data?.too_large && <Alert tone="info">{tr('This file is {n1}; the editor opens files up to 5 MB. Download it instead.', { n1: bytes(res.data.size) })}</Alert>}
      {readable && (
        <CodeArea
          aria-label={tr('File contents')}
          className="h-[60vh]"
          language={path}
          autoFocus
          value={value}
          onChange={setText}
          onSave={() => dirty && save()}
        />
      )}
      {res.loading && !res.data && <div className="h-40" />}
    </Modal>
  )
}

/** One small form dialog for name / mode / owner prompts. */
function PromptDialog({
  title,
  description,
  fields,
  submitLabel,
  onClose,
  onSubmit,
  extra,
  valid,
  success,
}: {
  title: string
  description?: ReactNode
  fields: { key: string; label: string; initial: string; mono?: boolean; hint?: string }[]
  submitLabel: string
  onClose: () => void
  onSubmit: (v: Record<string, string>) => Promise<void>
  /** More controls; they may read and change the fields. */
  extra?: ReactNode | ((v: Record<string, string>, set: (key: string, value: string) => void) => ReactNode)
  /** False disables the submit button. */
  valid?: (v: Record<string, string>) => boolean
  /** Toast shown when onSubmit resolves. */
  success?: string
}) {
  const t = useT()
  const toast = useToast()
  const [v, setV] = useState(() => Object.fromEntries(fields.map((f) => [f.key, f.initial])))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const blocked = fields.some((f) => !v[f.key]?.trim() && f.key !== 'group') || !(valid?.(v) ?? true)
  const submit = async () => {
    if (blocked || busy) return // Enter in a field submits too
    setBusy(true)
    setError('')
    try {
      await onSubmit(v)
      if (success) toast('ok', success)
      onClose()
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
      size="sm"
      onClose={onClose}
      title={title}
      description={description}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={blocked} onClick={submit}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {error && <Alert>{error}</Alert>}
        {fields.map((f, i) => (
          <Field key={f.key} label={tt(f.label)} htmlFor={`pd-${f.key}`} hint={f.hint && tt(f.hint)}>
            <Input id={`pd-${f.key}`} autoFocus={i === 0} className={cx(f.mono && 'font-mono text-[13px]')} value={v[f.key]} onChange={(e) => setV({ ...v, [f.key]: e.target.value })} />
          </Field>
        ))}
        {typeof extra === 'function' ? extra(v, (key, value) => setV((x) => ({ ...x, [key]: value }))) : extra}
        <button type="submit" hidden />
      </form>
    </Modal>
  )
}

function ModeDialog({ entry, onClose, onSubmit }: { entry: FileEntry; onClose: () => void; onSubmit: (mode: string, recursive: boolean) => Promise<void> }) {
  const t = useT()
  const [rec, setRec] = useState(false)
  return (
    <PromptDialog
      title={t('Permissions of {name}', { name: entry.name })}
      fields={[{ key: 'mode', label: t('Mode (octal)'), initial: shortMode(entry.mode), mono: true, hint: t('3 or 4 digits from 0 to 7, for example 644.') }]}
      valid={(v) => modeOK(v.mode.trim())}
      submitLabel={t('Apply')}
      onClose={onClose}
      onSubmit={(v) => onSubmit(v.mode.trim(), rec)}
      success={t('Permissions changed')}
      extra={(v, set) => (
        <>
          <table className="w-full text-center text-[13px]">
            <thead className="text-xs text-muted">
              <tr>
                <th />
                <th className="font-medium">{t('Read')}</th>
                <th className="font-medium">{t('Write')}</th>
                <th className="font-medium">{t('Execute')}</th>
              </tr>
            </thead>
            <tbody>
              {['Owner', 'Group', 'Others'].map((who, w) => (
                <tr key={who}>
                  <td className="py-1 text-left text-muted">{tt(who)}</td>
                  {[4, 2, 1].map((b) => (
                    <td key={b}>
                      <input type="checkbox" aria-label={`${tt(who)}: ${t(b === 4 ? 'Read' : b === 2 ? 'Write' : 'Execute')}`} className="size-4 accent-[var(--kp-primary)]" checked={hasBit(v.mode.trim(), w, b)} onChange={() => set('mode', flipBit(v.mode.trim(), w, b))} />
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
          {entry.type === 'dir' && <Checkbox label={t('Apply to everything inside')} checked={rec} onChange={(e) => setRec(e.target.checked)} />}
        </>
      )}
    />
  )
}

/** Browser-like tabs of open folders; they stay when leaving Files. */
function FolderTabs({
  scopes,
  tabs,
  active,
  activate,
  add,
  close,
}: {
  scopes: Scope[]
  tabs: { site: string; path: string }[]
  active: number
  activate: (i: number) => void
  add: () => void
  close: (i: number) => void
}) {
  const t = useT()
  if (!tabs.length) return null
  const label = (tab: { site: string; path: string }) => {
    const sc = scopes.find((s) => String(s.site) === tab.site) ?? scopes[0]
    const name = tab.path === '/' ? (sc?.server ? '/' : sc?.label ?? '/') : tab.path.slice(tab.path.lastIndexOf('/') + 1)
    const full = sc?.server ? tab.path : `${sc?.label ?? ''}${tab.path === '/' ? '' : tab.path}`
    return { name, full }
  }
  return (
    <div role="tablist" aria-label={t('Open folders')} className="flex items-end gap-1 overflow-x-auto border-b border-border bg-surface-2/60 px-2 pt-2">
      {tabs.map((tab, i) => {
        const { name, full } = label(tab)
        const on = i === active
        return (
          <div
            key={`${i}-${tab.site}-${tab.path}`}
            className={cx(
              'group flex max-w-52 shrink-0 items-center rounded-t-lg border border-b-0 text-[13px]',
              on ? 'border-border bg-surface font-medium text-fg' : 'border-transparent text-muted hover:bg-surface/70',
            )}
          >
            <button type="button" role="tab" aria-selected={on} title={full} className="flex min-w-0 items-center gap-1.5 py-1.5 pl-3 pr-1 focus-visible:outline-2 focus-visible:outline-primary" onClick={() => activate(i)}>
              <Folder className={cx('size-3.5 shrink-0', on ? 'text-primary' : 'text-subtle')} aria-hidden />
              <span className="truncate">{name}</span>
            </button>
            {tabs.length > 1 && (
              <button type="button" aria-label={t('Close tab {name}', { name })} className="mr-1 rounded p-0.5 text-subtle opacity-60 hover:bg-surface-2 hover:text-fg hover:opacity-100 focus-visible:opacity-100" onClick={() => close(i)}>
                <X className="size-3.5" aria-hidden />
              </button>
            )}
          </div>
        )
      })}
      <IconButton label={t('New tab')} className="mb-1 size-7" onClick={add}>
        <Plus className="size-3.5" />
      </IconButton>
    </div>
  )
}

export default function Files() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle(t('Files'), panelName)
  const toast = useToast()
  const { can } = useAuth()
  const [params, setParams] = useSearchParams()
  const fileTabs = useFileTabs()
  const [term, setTerm] = useState<{ query: string; folder: string; asRoot: boolean } | null>(null)
  const scopes = useApi<Scope[]>('/files/scopes')
  const scope = scopes.data?.find((s) => String(s.site) === (params.get('site') ?? '')) ?? scopes.data?.[0]
  const path = params.get('path') || '/'
  const [filter, setFilter] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [dialog, setDialog] = useState<Dialog>(null)
  const [editing, setEditing] = useState<string | null>(null)
  const [uploads, setUploads] = useState<{ name: string; pct: number }[]>([])
  const [dragged, setDragged] = useState<string[] | null>(null)
  const [dropOn, setDropOn] = useState<string | null>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const jobs = useRef(new Set<string>())
  const openJobs = useOpenJobs()
  const listing = useApi<{ path: string; entries: FileEntry[]; truncated: boolean }>(scope ? `/files?${new URLSearchParams({ site: String(scope.site), path })}` : null)
  // Until the new folder has loaded, the old one's files must not show (or be deleted) under its path.
  const current = listing.stale ? null : listing.data
  // Folder sizes take longer than the list, so they follow it.
  const sizesKey = `${scope?.site ?? ''}:${path}`
  const [sizes, setSizes] = useState<{ key: string; of: Record<string, FolderSize> }>({ key: '', of: {} })
  useEffect(() => {
    if (!scope || !current?.entries.some((e) => e.type === 'dir')) return
    let live = true
    api.get<{ sizes: Record<string, FolderSize> }>(`/files/sizes?${new URLSearchParams({ site: String(scope.site), path })}`).then(
      (d) => live && setSizes({ key: sizesKey, of: d.sizes }),
      () => {}, // the column keeps its dash
    )
    return () => {
      live = false
    }
    // A new list means another folder or a change in this one.
  }, [current])
  const reload = listing.reload
  const prune = fileTabs.prune
  useEffect(() => {
    if (scopes.data) prune((site) => site === '' || scopes.data!.some((s) => String(s.site) === site))
  }, [scopes.data, prune])

  const go = useCallback(
    (p: string, site = scope?.site) => {
      const n = new URLSearchParams()
      if (site) n.set('site', String(site))
      if (p !== '/') n.set('path', p)
      setParams(n)
      setSelected([])
      setFilter('')
    },
    [scope?.site, setParams],
  )

  // Folders above a website are only open to those who may see the whole server.
  const server = scopes.data?.find((s) => s.server)
  const goServer = scope && !scope.server && server ? (p: string) => go(p, server.site) : undefined

  // Tabs and the back button change the folder without go(): names ticked in the last folder
  // must not be deleted or moved in this one.
  useEffect(() => {
    setSelected([])
    setFilter('')
  }, [scope?.site, path])

  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type !== 'job.done') return
        const j = e.data as Job
        if (!jobs.current.delete(j.id)) return
        toast(j.status === 'success' ? 'ok' : 'danger', j.status === 'success' ? t('Done') : j.error || t('The job failed. See Activity for details.'))
        reload()
      },
      [reload, toast],
    ),
  )

  const body = (extra: object) => ({ site: scope?.site ?? '', ...extra })
  const run = async (fn: () => Promise<unknown>, ok?: string) => {
    try {
      await fn()
      if (ok) toast('ok', ok)
      reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const queue = async (url: string, b: object) => {
    const j = await api.post<Job>(url, body(b))
    jobs.current.add(j.id)
    openJobs.track(j)
    toast('ok', t('Started; this may take a moment'))
  }

  const uploadFiles = async (files: FileList | File[], dir = path) => {
    if (!scope) return
    const release = holdPage()
    for (const f of Array.from(files)) {
      const target = join(dir, f.name)
      setUploads((u) => [...u, { name: f.name, pct: 0 }])
      try {
        let off = 0
        do {
          const end = Math.min(off + CHUNK, f.size)
          const q = new URLSearchParams({ site: String(scope.site), path: target, offset: String(off) })
          if (end >= f.size) q.set('done', '1')
          await api.upload(`/files/upload?${q}`, f.slice(off, end))
          off = end
          setUploads((u) => u.map((x) => (x.name === f.name ? { ...x, pct: f.size ? Math.round((off / f.size) * 100) : 100 } : x)))
        } while (off < f.size)
      } catch (e) {
        toast('danger', `${f.name}: ${errorMessage(e)}`)
      } finally {
        setUploads((u) => u.filter((x) => x.name !== f.name))
      }
    }
    release()
    reload()
  }

  const download = (name: string) => {
    if (!scope) return
    const a = document.createElement('a')
    a.href = `/api/files/download?${new URLSearchParams({ site: String(scope.site), path: join(path, name) })}`
    a.download = name
    a.click()
  }

  /** Moves items of this folder into dest, one by one, and reports the outcome. */
  const moveTo = async (dest: string, names: string[]) => {
    const items = names.filter((n) => dest !== path && dest !== join(path, n) && !dest.startsWith(join(path, n) + '/'))
    if (!items.length) return
    const failed: string[] = []
    for (const n of items) {
      try {
        await api.post('/files/rename', body({ path: join(path, n), to: join(dest, n) }))
      } catch (e) {
        failed.push(`${n}: ${errorMessage(e)}`)
      }
    }
    const moved = items.length - failed.length
    if (moved) toast('ok', t('Moved {n} item(s) to {dest}', { n: moved, dest }))
    if (failed.length) toast('danger', t('Could not move {v0}', { v0: failed.join('; ') }))
    setSelected((sel) => sel.filter((x) => !items.includes(x) || failed.some((f) => f.startsWith(x + ':'))))
    reload()
  }

  const endDrag = () => {
    setDragged(null)
    setDropOn(null)
  }
  const drop: DropProps = (dir) => ({
    onDragOver: (e: DragEvent) => {
      const files = !dragged && e.dataTransfer.types.includes('Files')
      if (!files && (!dragged || dir === path)) return
      e.preventDefault()
      e.stopPropagation()
      e.dataTransfer.dropEffect = files ? 'copy' : 'move'
      setDropOn(dir)
    },
    onDragLeave: (e: DragEvent) => {
      if (!e.currentTarget.contains(e.relatedTarget as Node)) setDropOn((d) => (d === dir ? null : d))
    },
    onDrop: (e: DragEvent) => {
      const names = dragged
      if (!names && !e.dataTransfer.files.length) return
      e.preventDefault()
      e.stopPropagation()
      endDrag()
      if (names) moveTo(dir, names)
      else uploadFiles(e.dataTransfer.files, dir)
    },
  })
  const rowAttrs = (e: FileEntry): HTMLAttributes<HTMLElement> => {
    const p = join(path, e.name)
    return {
      draggable: true,
      onDragStart: (ev: DragEvent) => {
        const names = selected.includes(e.name) ? selected : [e.name]
        ev.dataTransfer.effectAllowed = 'move'
        ev.dataTransfer.setData('application/x-kitepanel-files', JSON.stringify(names))
        setDragged(names)
      },
      onDragEnd: endDrag,
      ...(e.type === 'dir' && !dragged?.includes(e.name) ? drop(p) : {}),
      className: cx(isHidden(e.name) && 'bg-surface-2/50', dropOn === p && 'bg-primary-soft outline-2 -outline-offset-2 outline-primary', dragged?.includes(e.name) && 'opacity-50'),
    }
  }

  const entries = useMemo(() => {
    const f = filter.toLowerCase()
    return (current?.entries ?? []).filter((e) => !f || e.name.toLowerCase().includes(f))
  }, [current, filter])

  const toggle = (n: string) => setSelected((s) => (s.includes(n) ? s.filter((x) => x !== n) : [...s, n]))
  const open = (e: FileEntry) => (e.type === 'dir' ? go(join(path, e.name)) : e.type === 'file' ? setEditing(join(path, e.name)) : undefined)

  const folderSize = (name: string) => {
    const s = sizes.key === sizesKey ? sizes.of[name] : undefined
    if (!s) return '-'
    return s.partial ? <span title={t('Very large folder: at least this much')}>&gt; {bytes(s.size)}</span> : bytes(s.size)
  }

  const cols: Column<FileEntry>[] = [
    {
      key: 'sel',
      header: (
        <input
          type="checkbox"
          aria-label={t('Select all')}
          className="size-4 align-middle accent-[var(--kp-primary)]"
          checked={entries.length > 0 && selected.length === entries.length}
          onChange={(e) => setSelected(e.target.checked ? entries.map((x) => x.name) : [])}
        />
      ),
      hideMobile: true,
      className: 'w-10',
      cell: (e) => <input type="checkbox" aria-label={t('Select {name}', { name: e.name })} className="size-4 align-middle accent-[var(--kp-primary)]" checked={selected.includes(e.name)} onChange={() => toggle(e.name)} onClick={(ev) => ev.stopPropagation()} />,
    },
    {
      key: 'name',
      header: 'Name',
      primary: true,
      className: 'max-w-[26rem]',
      cell: (e) => (
        <button type="button" className={cx('flex max-w-full min-w-0 items-center gap-2.5 text-left hover:text-primary-text', isHidden(e.name) && 'text-subtle')} onClick={() => open(e)}>
          {e.type === 'dir' ? <Folder className={cx('size-4 shrink-0', isHidden(e.name) ? 'fill-surface-2 text-subtle' : 'fill-primary-soft text-primary')} aria-hidden /> : e.type === 'link' ? <Link2 className="size-4 shrink-0 text-muted" aria-hidden /> : <FileIcon className="size-4 shrink-0 text-muted" aria-hidden />}
          <span className="truncate">{e.name}</span>
          {e.target && <span className="truncate font-mono text-xs text-subtle">{e.target.startsWith('→') ? e.target : `→ ${e.target}`}</span>}
        </button>
      ),
    },
    { key: 'size', header: 'Size', align: 'right', cell: (e) => <span className="text-muted tabular-nums">{e.type === 'dir' ? folderSize(e.name) : bytes(e.size)}</span> },
    { key: 'mode', header: 'Mode', cell: (e) => <span className="font-mono text-xs text-muted">{e.mode}</span> },
    { key: 'owner', header: 'Owner', hideMobile: true, cell: (e) => <span className="text-muted">{e.owner}:{e.group}</span> },
    { key: 'mtime', header: 'Modified', hideMobile: true, cell: (e) => <span className="text-muted tabular-nums">{dateTime(e.mtime)}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (e) => (
        <ActionMenu
          items={[
            { label: t('Edit'), icon: <Pencil />, onClick: () => open(e), hidden: e.type !== 'file' },
            { label: t('Download'), icon: <Download />, onClick: () => download(e.name), hidden: e.type !== 'file' },
            { label: t('Extract here'), icon: <PackageOpen />, loading: openJobs.running('files.extract', { path: join(path, e.name) }), onClick: () => run(() => queue('/files/extract', { path, name: e.name })), hidden: e.type !== 'file' || !isArchive(e.name) },
            { label: t('Rename'), icon: <Pencil />, onClick: () => setDialog({ kind: 'rename', entry: e }) },
            { label: t('Move'), icon: <FolderInput />, onClick: () => setDialog({ kind: 'move', names: [e.name] }) },
            { label: t('Copy'), icon: <Copy />, onClick: () => setDialog({ kind: 'copy', entry: e }) },
            { label: t('Compress'), icon: <Archive />, onClick: () => setDialog({ kind: 'compress', names: [e.name] }) },
            { label: t('Permissions'), icon: <KeyRound />, onClick: () => setDialog({ kind: 'chmod', entry: e }) },
            { label: t('Owner'), icon: <UserCog />, onClick: () => setDialog({ kind: 'chown', entry: e }), hidden: !scope?.server },
            { label: t('Delete'), icon: <Trash2 />, danger: true, onClick: () => setDialog({ kind: 'delete', names: [e.name] }) },
          ]}
        />
      ),
    },
  ]

  if (scopes.loading && !scopes.data) return null
  if (!scope)
    return (
      <>
        <PageHeader title={t('Files')} />
        <Card>
          <EmptyState icon={<Folder className="size-5" />} title={t('No folders to show')} description={t('You have no websites assigned yet.')} />
        </Card>
      </>
    )

  return (
    <>
      <PageHeader
        title={t('Files')}
        description={scope.server ? t('Browse and edit the whole server as root. System folders are protected from deletion.') : t('Files of {label}. Changes are made as the website\'s own user.', { label: scope.label })}
      />
      <Card
        className="relative"
        onDragOver={(e) => e.preventDefault()}
        onDrop={(e) => {
          e.preventDefault()
          if (e.dataTransfer.files.length) uploadFiles(e.dataTransfer.files)
        }}
      >
        <FolderTabs scopes={scopes.data!} {...fileTabs} />
        <div className="flex flex-col gap-3 border-b border-border p-4">
          <div className="flex flex-wrap items-center gap-2">
            {/* Without access to the whole server this is the only way to another website. */}
            {!server && scopes.data!.length > 1 && (
              <Select aria-label={t('Website')} className="w-full sm:w-60" value={String(scope.site)} onChange={(e) => go('/', e.target.value)}>
                {scopes.data!.map((s) => (
                  <option key={s.site} value={s.site}>
                    {s.label}
                  </option>
                ))}
              </Select>
            )}
            <div className="flex flex-wrap gap-2 sm:ml-auto">
              <Button size="sm" variant="secondary" icon={<Upload className="size-3.5" />} onClick={() => fileInput.current?.click()}>
                {t('Upload')}
              </Button>
              <Button size="sm" variant="secondary" icon={<FilePlus className="size-3.5" />} onClick={() => setDialog({ kind: 'new-file' })}>
                {t('New file')}
              </Button>
              <Button size="sm" variant="secondary" icon={<FolderPlus className="size-3.5" />} onClick={() => setDialog({ kind: 'new-folder' })}>
                {t('New folder')}
              </Button>
              {can('terminal') && (
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<SquareTerminal className="size-3.5" />}
                  title={t('Open a terminal in this folder')}
                  onClick={() =>
                    setTerm(
                      scope.server
                        ? { query: new URLSearchParams({ path }).toString(), folder: path, asRoot: true }
                        : { query: new URLSearchParams({ site: String(scope.site), as: 'site', sub: path }).toString(), folder: scope.root.replace(/\/+$/, '') + (path === '/' ? '' : path), asRoot: false },
                    )
                  }
                >
                  {t('Terminal')}
                </Button>
              )}
            </div>
            <input ref={fileInput} type="file" multiple hidden onChange={(e) => e.target.files && uploadFiles(e.target.files).finally(() => (e.target.value = ''))} />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <IconButton label={t('Up one folder')} disabled={path === '/' && !goServer} {...(path === '/' ? {} : drop(parent(path)))} className={cx(dropOn === parent(path) && path !== '/' && 'bg-primary-soft outline-2 outline-primary')} onClick={() => (path === '/' ? goServer?.(parent(scope.root)) : go(parent(path)))}>
              <ArrowUp className="size-4" />
            </IconButton>
            <div className="min-w-0 flex-1">
              <Breadcrumbs scope={scope} path={path} onGo={go} onServer={goServer} drop={drop} dropOn={dropOn} />
            </div>
            <IconButton label={t('Refresh')} onClick={reload}>
              <RefreshCw className={cx('size-4', listing.loading && 'animate-spin')} />
            </IconButton>
            <Input aria-label={t('Filter this folder')} className="h-8 w-full text-[13px] sm:w-48" placeholder={t('Filter')} value={filter} onChange={(e) => setFilter(e.target.value)} />
          </div>
        </div>
        {selected.length > 0 && (
          <div className="flex flex-wrap items-center gap-2 border-b border-border bg-primary-soft/40 px-5 py-2 text-[13px]">
            <span className="font-medium">{t('{n} selected', { n: selected.length })}</span>
            <Button size="sm" variant="secondary" icon={<FolderInput className="size-3.5" />} onClick={() => setDialog({ kind: 'move', names: selected })}>
              {t('Move')}
            </Button>
            <Button size="sm" variant="secondary" icon={<Archive className="size-3.5" />} onClick={() => setDialog({ kind: 'compress', names: selected })}>
              {t('Compress')}
            </Button>
            <Button size="sm" variant="danger" icon={<Trash2 className="size-3.5" />} onClick={() => setDialog({ kind: 'delete', names: selected })}>
              {t('Delete')}
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setSelected([])}>
              {t('Clear')}
            </Button>
            <span className="hidden text-xs text-muted sm:inline">{t('Tip: drag items onto a folder to move them.')}</span>
          </div>
        )}
        {uploads.map((u) => (
          <div key={u.name} className="flex items-center gap-3 border-b border-border px-5 py-2 text-[13px]">
            <Upload className="size-4 text-primary" aria-hidden />
            <span className="min-w-0 flex-1 truncate">{u.name}</span>
            <div className="h-1.5 w-32 overflow-hidden rounded-full bg-surface-2" role="progressbar" aria-valuenow={u.pct} aria-valuemin={0} aria-valuemax={100} aria-label={t('Uploading {name}', { name: u.name })}>
              <div className="h-full bg-primary transition-[width]" style={{ width: `${u.pct}%` }} />
            </div>
            <span className="w-10 text-right text-muted tabular-nums">{u.pct}%</span>
          </div>
        ))}
        {listing.error && (
          <div className="p-4">
            <Alert>{listing.error}</Alert>
          </div>
        )}
        {(current || !listing.error) && (
          <DataTable rows={entries} columns={cols} rowKey={(e) => e.name} rowAttrs={rowAttrs} onRowClick={open} loading={listing.loading} dense empty={filter ? t('Nothing matches the filter.') : t('This folder is empty. Drop files here to upload.')} />
        )}
        {current?.truncated && <p className="border-t border-border px-5 py-2 text-xs text-muted">{t('Showing the first 5,000 entries.')}</p>}
      </Card>

      {term && <TerminalModal {...term} onClose={() => setTerm(null)} />}
      {editing && <Editor scope={scope} path={editing} onClose={() => setEditing(null)} onSaved={reload} />}
      {dialog?.kind === 'new-file' && (
        <PromptDialog
          title={t('New file')}
          fields={[{ key: 'name', label: t('File name'), initial: '' }]}
          submitLabel={t('Create')}
          success={t('File created')}
          onClose={() => setDialog(null)}
          onSubmit={async (v) => {
            const p = join(path, v.name.trim())
            await api.put('/files/write', body({ path: p, content: '', create_new: true }))
            reload()
            setEditing(p)
          }}
        />
      )}
      {dialog?.kind === 'new-folder' && (
        <PromptDialog
          title={t('New folder')}
          fields={[{ key: 'name', label: t('Folder name'), initial: '' }]}
          submitLabel={t('Create')}
          success={t('Folder created')}
          onClose={() => setDialog(null)}
          onSubmit={async (v) => {
            await api.post('/files/mkdir', body({ path: join(path, v.name.trim()) }))
            reload()
          }}
        />
      )}
      {(dialog?.kind === 'rename' || dialog?.kind === 'copy') && (
        <PromptDialog
          title={dialog.kind === 'rename' ? t('Rename {name}', { name: dialog.entry.name }) : t('Copy {name}', { name: dialog.entry.name })}
          description={dialog.kind === 'copy' ? t('Give a name, or a path starting with / to copy into another folder.') : undefined}
          fields={[{ key: 'to', label: dialog.kind === 'rename' ? t('New name') : t('Copy to'), initial: dialog.kind === 'rename' ? dialog.entry.name : `${dialog.entry.name} copy` }]}
          submitLabel={dialog.kind === 'rename' ? t('Rename') : t('Copy')}
          success={dialog.kind === 'rename' ? t('Renamed') : t('Copied')}
          onClose={() => setDialog(null)}
          onSubmit={async (v) => {
            const to = v.to.trim().startsWith('/') ? v.to.trim() : join(path, v.to.trim())
            await api.post(`/files/${dialog.kind}`, body({ path: join(path, dialog.entry.name), to }))
            reload()
          }}
        />
      )}
      {dialog?.kind === 'chmod' && (
        <ModeDialog
          entry={dialog.entry}
          onClose={() => setDialog(null)}
          onSubmit={async (mode, recursive) => {
            await api.post('/files/chmod', body({ path: join(path, dialog.entry.name), mode, recursive }))
            reload()
          }}
        />
      )}
      {dialog?.kind === 'chown' && (
        <PromptDialog
          title={t('Owner of {name}', { name: dialog.entry.name })}
          fields={[
            { key: 'owner', label: t('User'), initial: dialog.entry.owner, mono: true },
            { key: 'group', label: t('Group'), initial: dialog.entry.group, mono: true, hint: t('Leave empty for the user’s own group.') },
          ]}
          submitLabel={t('Apply')}
          success={t('Owner changed')}
          onClose={() => setDialog(null)}
          onSubmit={async (v) => {
            await api.post('/files/chown', body({ path: join(path, dialog.entry.name), owner: v.owner.trim(), group: v.group.trim() }))
            reload()
          }}
        />
      )}
      {dialog?.kind === 'move' && (
        <PromptDialog
          title={t('Move {v0}', { v0: dialog.names.length === 1 ? dialog.names[0] : t('{n} items', { n: dialog.names.length }) })}
          description={t('A folder path inside this location, starting with /. You can also drag items onto a folder.')}
          fields={[{ key: 'to', label: t('Move to folder'), initial: path, mono: true }]}
          submitLabel={t('Move')}
          onClose={() => setDialog(null)}
          onSubmit={async (v) => {
            const raw = v.to.trim()
            const dest = raw.startsWith('/') ? raw.replace(/\/+$/, '') || '/' : join(path, raw)
            if (dest === path) throw new Error(t('Choose another folder.'))
            await moveTo(dest, dialog.names)
          }}
        />
      )}
      {dialog?.kind === 'compress' && (
        <PromptDialog
          title={t('Compress {v0}', { v0: dialog.names.length === 1 ? dialog.names[0] : t('{n} items', { n: dialog.names.length }) })}
          fields={[{ key: 'name', label: t('Archive name'), initial: `${dialog.names.length === 1 ? dialog.names[0] : 'archive'}.zip`, hint: t('Ends in .zip or .tar.gz') }]}
          submitLabel={t('Compress')}
          onClose={() => setDialog(null)}
          onSubmit={async (v) => {
            const name = v.name.trim()
            await queue('/files/compress', { path, paths: dialog.names, name, format: name.endsWith('.tar.gz') || name.endsWith('.tgz') ? 'tar.gz' : 'zip' })
            setSelected([])
          }}
        />
      )}
      <ConfirmModal
        open={dialog?.kind === 'delete'}
        title={dialog?.kind === 'delete' ? t('Delete {v0}?', { v0: dialog.names.length === 1 ? dialog.names[0] : t('{n} items', { n: dialog.names.length }) }) : ''}
        message={t('Folders are deleted with everything inside. This cannot be undone.')}
        confirmLabel={t('Delete')}
        danger
        success={t('Deleted')}
        onClose={() => setDialog(null)}
        onConfirm={async () => {
          if (dialog?.kind !== 'delete') return
          await api.post('/files/delete', body({ paths: dialog.names.map((n) => join(path, n)) }))
          setSelected([])
          reload()
        }}
      />
    </>
  )
}
