import { useState } from 'react'
import { Layers, Pencil, Plus, Trash2, X } from 'lucide-react'
import { api, errorMessage } from '../../lib/api'
import { useAuth } from '../../lib/auth'
import { useApi } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import type { Job } from '../../lib/types'
import type { WPKind, WPSet, WPSetItem } from '../../lib/wordpress'
import { Alert, Badge, Button, Checkbox, EmptyState, Field, IconButton, Input, Loading, Modal, Select, useConfirm, useToast } from '../ui'
import { DirectorySearch } from './common'

const maxItems = 50

/** The WP Sets of the server: named collections of plugins and themes. */
export function SetsModal({ onClose }: { onClose: () => void }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const { can } = useAuth()
  const { data, error, reload } = useApi<WPSet[]>('/wordpress/sets')
  const [editing, setEditing] = useState<WPSet | 'new' | null>(null)
  const edit = can('sites.create')
  if (editing)
    return (
      <SetForm
        set={editing === 'new' ? undefined : editing}
        onClose={() => setEditing(null)}
        onSaved={() => {
          setEditing(null)
          reload()
        }}
      />
    )
  const remove = async (s: WPSet) => {
    if (!(await confirm({ title: t('Delete the set {name}?', { name: s.name }), message: t('Websites keep the plugins and themes installed from it.'), confirmLabel: t('Delete'), danger: true }))) return
    try {
      await api.del(`/wordpress/sets/${s.id}`)
      reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t('WP Sets')}
      description={t('Plugins and themes you use together, installed on a website in one go.')}
      size="lg"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Close')}
          </Button>
          {edit && (
            <Button icon={<Plus className="size-4" />} onClick={() => setEditing('new')}>
              {t('Create set')}
            </Button>
          )}
        </>
      }
    >
      {error && <Alert>{error}</Alert>}
      {!data ? (
        !error && <Loading />
      ) : data.length === 0 ? (
        <EmptyState icon={<Layers className="size-6" />} title={t('No sets yet')} description={t(edit ? 'Create one, then install it from the list of websites.' : 'An administrator can create sets for everyone.')} />
      ) : (
        <ul className="divide-y divide-border rounded-lg border border-border">
          {data.map((s) => (
            <li key={s.id} className="flex items-start gap-3 px-4 py-3">
              <div className="min-w-0 flex-1">
                <div className="font-medium wrap-anywhere">{s.name}</div>
                <div className="mt-1 flex flex-wrap gap-1">
                  {s.items.map((i) => (
                    <Badge key={i.kind + i.slug} tone={i.kind === 'theme' ? 'primary' : 'neutral'}>
                      {i.title || i.slug}
                    </Badge>
                  ))}
                </div>
              </div>
              {edit && (
                <div className="flex shrink-0">
                  <IconButton label={t('Edit {name}', { name: s.name })} onClick={() => setEditing(s)}>
                    <Pencil className="size-4" />
                  </IconButton>
                  <IconButton label={t('Delete {name}', { name: s.name })} className="hover:bg-danger-soft hover:text-danger-text" onClick={() => remove(s)}>
                    <Trash2 className="size-4" />
                  </IconButton>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </Modal>
  )
}

function SetForm({ set, onClose, onSaved }: { set?: WPSet; onClose: () => void; onSaved: () => void }) {
  const t = useT()
  const [name, setName] = useState(set?.name ?? '')
  const [items, setItems] = useState<WPSetItem[]>(set?.items ?? [])
  const [kind, setKind] = useState<WPKind>('plugin')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const has = (k: WPKind, slug: string) => items.some((i) => i.kind === k && i.slug === slug)
  // One theme can be the active one: turning a theme on turns the others off.
  const activate = (n: number, on: boolean) => setItems(items.map((x, i) => (i === n ? { ...x, activate: on } : on && items[n].kind === 'theme' && x.kind === 'theme' ? { ...x, activate: false } : x)))
  const save = async () => {
    setBusy(true)
    setError('')
    try {
      const body = { name: name.trim(), items }
      await (set ? api.put(`/wordpress/sets/${set.id}`, body) : api.post('/wordpress/sets', body))
      onSaved()
    } catch (e) {
      setError(errorMessage(e))
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t(set ? 'Edit set' : 'Create set')}
      size="lg"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!name.trim() || !items.length} onClick={save}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{t(error)}</Alert>}
        <Field label={t('Name')} htmlFor="set-name">
          <Input id="set-name" value={name} maxLength={60} autoComplete="off" placeholder={t('e.g. Online shop')} onChange={(e) => setName(e.target.value)} />
        </Field>
        {items.length > 0 && (
          <ul className="divide-y divide-border rounded-lg border border-border">
            {items.map((x, n) => (
              <li key={x.kind + x.slug} className="flex items-center gap-3 px-3 py-1.5">
                <div className="min-w-0 flex-1">
                  <div className="truncate text-sm">{x.title || x.slug}</div>
                  <div className="text-xs text-subtle">{t(x.kind === 'theme' ? 'Theme' : 'Plugin')}</div>
                </div>
                <Checkbox label={t('Activate')} checked={x.activate} onChange={(e) => activate(n, e.target.checked)} />
                <IconButton label={t('Remove {name}', { name: x.title || x.slug })} onClick={() => setItems(items.filter((_, i) => i !== n))}>
                  <X className="size-4" />
                </IconButton>
              </li>
            ))}
          </ul>
        )}
        <DirectorySearch
          kind={kind}
          onKind={setKind}
          action={(x) => (
            <Button size="sm" variant="secondary" disabled={has(kind, x.slug) || items.length >= maxItems} onClick={() => setItems([...items, { kind, slug: x.slug, title: x.title, activate: kind === 'plugin' }])}>
              {t(has(kind, x.slug) ? 'Added' : 'Add')}
            </Button>
          )}
        />
      </div>
    </Modal>
  )
}

/** Installs a set on the chosen websites, one task each. */
export function InstallSet({ sites, onClose, onStarted }: { sites: { id: string; domain: string }[]; onClose: () => void; onStarted: (j: Job[]) => void }) {
  const t = useT()
  const { data, error } = useApi<WPSet[]>('/wordpress/sets')
  const [id, setId] = useState('')
  const [backup, setBackup] = useState(true)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState<string[]>([])
  const chosen = data?.find((s) => s.id === id) ?? data?.[0]
  const theme = chosen?.items.find((i) => i.kind === 'theme' && i.activate)
  const submit = async () => {
    if (!chosen) return
    setBusy(true)
    const jobs: Job[] = []
    const errors: string[] = []
    for (const s of sites) {
      try {
        jobs.push(await api.post<Job>(`/wordpress/${s.id}/change`, { set_id: chosen.id, backup }))
      } catch (e) {
        errors.push(`${s.domain}: ${errorMessage(e)}`)
      }
    }
    setBusy(false)
    if (jobs.length) onStarted(jobs)
    if (errors.length) setFailed(errors)
    else onClose()
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Install a WP Set')}
      description={sites.map((s) => s.domain).join(', ')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t(failed.length ? 'Close' : 'Cancel')}
          </Button>
          <Button loading={busy} disabled={!chosen || failed.length > 0} onClick={submit}>
            {t('Install')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        {failed.length > 0 && <Alert>{failed.join(' · ')}</Alert>}
        {data?.length === 0 && <Alert tone="info">{t('No sets yet. Create one with the WP Sets button above the list.')}</Alert>}
        {chosen && (
          <>
            <Field label={t('Set')} htmlFor="install-set">
              <Select id="install-set" value={chosen.id} onChange={(e) => setId(e.target.value)}>
                {data?.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name}
                  </option>
                ))}
              </Select>
            </Field>
            <p className="text-[13px] text-muted">{chosen.items.map((i) => i.title || i.slug).join(', ')}</p>
            {theme && <Alert tone="warn">{t('The website switches to the theme {name}.', { name: theme.title || theme.slug })}</Alert>}
            <Checkbox label={t('Back up the website first')} checked={backup} onChange={(e) => setBackup(e.target.checked)} />
          </>
        )}
      </div>
    </Modal>
  )
}
