import { useState } from 'react'
import { ArrowUpCircle, Power, Trash2, TriangleAlert } from 'lucide-react'
import { ago } from '../../lib/format'
import { useT } from '../../lib/i18n'
import { canUpdate, connectorFile, type WPInfo, type WPItem, type WPKind, type WPOp } from '../../lib/wordpress'
import { DataTable } from '../datatable'
import { Alert, Badge, Button, Checkbox, IconButton, Modal, Switch } from '../ui'
import { DirectorySearch } from './common'

/** What a list says about updates of one WordPress. */
export function UpdateCell({ s }: { s: { broken?: string; error?: string; checking?: boolean; checked_at: number; updates: number } }) {
  const t = useT()
  if (s.broken || s.error)
    return (
      <Badge tone="danger">
        <TriangleAlert className="size-3.5" aria-hidden /> <span title={s.broken || t(s.error ?? '')}>{t(s.broken ? 'Broken plugin or theme' : 'Check failed')}</span>
      </Badge>
    )
  if (s.checking) return <span className="text-muted">{t('Checking…')}</span>
  if (!s.checked_at) return <span className="text-subtle">-</span>
  return (
    <span title={t('Checked {when}', { when: ago(s.checked_at) })}>
      {s.updates ? <Badge tone="warn">{t(s.updates > 1 ? '{n} updates' : '{n} update', { n: s.updates })}</Badge> : <Badge tone="ok">{t('Up to date')}</Badge>}
    </span>
  )
}

/** Without ops everything is updated; name is what the question calls it. */
type OnUpdate = (ops?: WPOp[], name?: string) => void

export function UpdatesBanner({ info: i, busy, onUpdate }: { info: WPInfo; busy: boolean; onUpdate: OnUpdate }) {
  const t = useT()
  const due = [...i.plugins, ...i.themes].filter(canUpdate).length + (i.new ? 1 : 0)
  if (!due) return null
  return (
    <Alert tone="info">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span>
          {t(due > 1 ? '{n} updates available.' : '{n} update available.', { n: due })} {i.new && t('WordPress {old} → {new}.', { old: i.version, new: i.new })}
        </span>
        <span className="flex flex-wrap gap-2">
          {i.new && (
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => onUpdate([{ do: 'update', kind: 'core' }], 'WordPress')}>
              {t('Update WordPress only')}
            </Button>
          )}
          <Button size="sm" loading={busy} icon={<ArrowUpCircle className="size-4" />} onClick={() => onUpdate()}>
            {t('Update everything')}
          </Button>
        </span>
      </div>
    </Alert>
  )
}

/** The plugins or themes of one WordPress. */
export function ItemsTable({ kind, items, busy, onRun, onUpdate, onRemove }: { kind: WPKind; items: WPItem[]; busy: boolean; onRun: (body: { ops: WPOp[] }) => void; onUpdate: OnUpdate; onRemove: (x: WPItem) => void }) {
  const t = useT()
  return (
    <DataTable
      rows={items}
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
            x.name === connectorFile ? (
              <Badge tone="ok">{t('Connected')}</Badge>
            ) : kind === 'plugin' ? (
              <Switch checked={!!x.active} disabled={busy} label={t(x.active ? 'Turn off {name}' : 'Turn on {name}', { name: x.title })} onChange={(on) => onRun({ ops: [{ do: on ? 'activate' : 'deactivate', kind, name: x.name }] })} />
            ) : x.active ? (
              <Badge tone="ok">{t('Active')}</Badge>
            ) : x.parent ? (
              <Badge>{t('Parent of the active theme')}</Badge>
            ) : (
              <Button size="sm" variant="secondary" disabled={busy} icon={<Power className="size-4" />} onClick={() => onRun({ ops: [{ do: 'activate', kind, name: x.name }] })}>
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
                <Button size="sm" variant="secondary" disabled={busy} icon={<ArrowUpCircle className="size-4" />} onClick={() => onUpdate([{ do: 'update', kind, name: x.name }], x.title)}>
                  {t('Update')}
                </Button>
              )}
              {x.name !== connectorFile && (
                <IconButton label={t('Delete {name}', { name: x.title })} className="hover:bg-danger-soft hover:text-danger-text" disabled={busy || (kind === 'theme' && (x.active || x.parent))} onClick={() => onRemove(x)}>
                  <Trash2 className="size-4" />
                </IconButton>
              )}
            </div>
          ),
        },
      ]}
    />
  )
}

export function AddExtension({ kind, have, onClose, onInstall }: { kind: WPKind; have: WPItem[]; onClose: () => void; onInstall: (op: WPOp) => void }) {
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
