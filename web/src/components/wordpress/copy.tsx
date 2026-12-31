import { useState } from 'react'
import { api, errorMessage } from '../../lib/api'
import { useApi } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import { bytes } from '../../lib/format'
import type { Job } from '../../lib/types'
import { accountTables, pluginFolders, type WPInfo, type WPRow } from '../../lib/wordpress'
import { Alert, Button, Checkbox, Field, Loading, Modal, Select } from '../ui'

interface Choice {
  name: string
  label: string
  hint?: string
}

function Choices({ title, items, value, onChange }: { title: string; items: Choice[]; value: string[]; onChange: (v: string[]) => void }) {
  const t = useT()
  if (!items.length) return null
  const all = value.length === items.length
  return (
    <fieldset className="rounded-lg border border-border">
      <legend className="sr-only">{title}</legend>
      <div className="flex items-center justify-between border-b border-border px-3 py-1.5">
        <span className="text-[13px] font-medium">
          {title} <span className="font-normal text-subtle tabular-nums">{t('{n} of {all}', { n: value.length, all: items.length })}</span>
        </span>
        <Button size="sm" variant="ghost" onClick={() => onChange(all ? [] : items.map((i) => i.name))}>
          {t(all ? 'Select none' : 'Select all')}
        </Button>
      </div>
      <div className="grid max-h-44 grid-cols-1 overflow-y-auto p-1.5 sm:grid-cols-2">
        {items.map((i) => (
          <Checkbox key={i.name} label={<span className="wrap-anywhere">{i.label}</span>} description={i.hint} checked={value.includes(i.name)} onChange={(e) => onChange(e.target.checked ? [...value, i.name] : value.filter((x) => x !== i.name))} />
        ))}
      </div>
    </fieldset>
  )
}

/** Data Copy: plugins, themes and tables of one WordPress into another. */
export function CopyModal({ sites, from: initial, onClose, onStarted }: { sites: WPRow[]; from?: string; onClose: () => void; onStarted: (j: Job) => void }) {
  const t = useT()
  const [from, setFrom] = useState(initial ?? sites[0]?.id ?? '')
  const others = sites.filter((s) => s.id !== from)
  const [target, setTarget] = useState('')
  const to = others.find((s) => s.id === target) ?? others[0]
  const info = useApi<WPInfo>(from ? `/wordpress/${from}` : null)
  const [plugins, setPlugins] = useState<string[]>([])
  const [themes, setThemes] = useState<string[]>([])
  const [tables, setTables] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const src = info.stale ? null : info.data
  const count = plugins.length + themes.length + tables.length
  const accounts = tables.some((x) => accountTables.includes(x))
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      onStarted(await api.post<Job>('/wordpress/copy', { from, to: to.id, plugins, themes, tables }))
      onClose()
    } catch (e) {
      setError(errorMessage(e))
      setBusy(false)
    }
  }
  const pick = (id: string, label: string, value: string, list: WPRow[], onChange: (v: string) => void) => (
    <Field label={label} htmlFor={id}>
      <Select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
        {list.map((s) => (
          <option key={s.id} value={s.id}>
            {s.domain}
          </option>
        ))}
      </Select>
    </Field>
  )
  return (
    <Modal
      open
      onClose={busy ? () => {} : onClose}
      title={t('Data copy')}
      description={t('Copies plugins, themes and database tables from one WordPress website to another.')}
      size="lg"
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button variant="danger" loading={busy} disabled={!to || !count} onClick={submit}>
            {t('Copy and replace')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {pick('copy-from', t('Copy from'), from, sites, (v) => {
            setFrom(v)
            setPlugins([])
            setThemes([])
            setTables([])
          })}
          {pick('copy-to', t('Copy to'), to?.id ?? '', others, setTarget)}
        </div>
        {info.error && <Alert>{info.error}</Alert>}
        {!src && !info.error && <Loading />}
        {src && (
          <>
            <Choices title={t('Plugins')} items={pluginFolders(src.plugins).map((p) => ({ name: p.name, label: p.title }))} value={plugins} onChange={setPlugins} />
            <Choices title={t('Themes')} items={src.themes.map((x) => ({ name: x.name, label: x.title }))} value={themes} onChange={setThemes} />
            <Choices title={t('Database tables')} items={src.tables.map((x) => ({ name: x.name, label: x.name, hint: t('about {n} rows · {size}', { n: x.rows.toLocaleString(), size: bytes(x.bytes) }) }))} value={tables} onChange={setTables} />
          </>
        )}
        {accounts && <Alert tone="warn">{t('The accounts of {domain} are replaced too: afterwards people sign in there with the logins of the original.', { domain: to?.domain })}</Alert>}
        <Alert tone="info">
          {t('What {domain} has under the same name is replaced. A backup of it is always made first, and addresses in the tables are changed to its own.', { domain: to?.domain ?? '' })}
        </Alert>
      </div>
    </Modal>
  )
}
