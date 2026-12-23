import { useRef, useState } from 'react'
import { Download, Plus, Trash2, Upload } from 'lucide-react'
import { useT } from '../../lib/i18n'
import { mergeEntries, parseEntries } from '../../lib/waf'
import { DataTable, Pager, downloadCSV, type Column } from '../datatable'
import { Button, Card, CardHeader, Field, IconButton, Input, Modal, Segmented, Textarea, useConfirm, useToast } from '../ui'
import type { TabProps } from './common'

type Kind = 'black' | 'white'
type What = 'ip' | 'ua' | 'url'
type Name = 'blacklist' | 'whitelist' | 'ua_black' | 'ua_white' | 'url_black' | 'url_white'
const names: Record<Kind, Record<What, Name>> = { black: { ip: 'blacklist', ua: 'ua_black', url: 'url_black' }, white: { ip: 'whitelist', ua: 'ua_white', url: 'url_white' } }
const examples: Record<What, string> = { ip: '203.0.113.7, 198.51.100.0/24, 192.0.2.1-192.0.2.50, 2001:db8::/32', ua: 'EvilBot', url: '/private/*' }
const perPage = 50

export function Lists({ data, jobs: { run, running } }: TabProps) {
  const t = useT()
  const [kind, setKind] = useState<Kind>('black')
  const [what, setWhat] = useState<What>('ip')
  const name = names[kind][what]
  const hints: Record<Name, string> = {
    blacklist: t('These addresses are always refused, on every protected website.'),
    whitelist: t('Never blocked or rate-limited: your office, monitoring, payment webhooks.'),
    ua_black: t('Visitors whose user agent contains one of these texts are refused.'),
    ua_white: t('These user agents skip only the user agent checks. Anyone can copy a user agent, so all other rules still apply.'),
    url_black: t('Addresses that start with one of these are refused.'),
    url_white: t('Addresses that start with one of these skip every rule except the IP block list and rate limits.'),
  }
  return (
    <>
      <div className="mb-4 flex flex-wrap gap-3">
        <Segmented<Kind>
          label={t('List')}
          value={kind}
          onChange={setKind}
          options={[
            { value: 'black', label: t('Block list') },
            { value: 'white', label: t('Allow list') },
          ]}
        />
        <Segmented<What>
          label={t('Kind')}
          value={what}
          onChange={setWhat}
          options={[
            { value: 'ip', label: t('IP addresses') },
            { value: 'ua', label: t('User agents') },
            { value: 'url', label: t('Addresses (URL)') },
          ]}
        />
      </div>
      <List
        key={name}
        name={name}
        title={`${kind === 'black' ? t('Block list') : t('Allow list')} · ${{ ip: t('IP addresses'), ua: t('User agents'), url: t('Addresses (URL)') }[what]}`}
        hint={hints[name]}
        example={examples[what]}
        values={data[name]}
        notes={data.notes}
        busy={running('waf.sync')}
        save={(values, notes) => run('put', '/waf/global', { [name]: values, notes })}
      />
    </>
  )
}

function List({
  name,
  title,
  hint,
  example,
  values,
  notes,
  busy,
  save,
}: {
  name: Name
  title: string
  hint: string
  example: string
  values: string[]
  notes: Record<string, string>
  busy: boolean
  save: (values: string[], notes: Record<string, string>) => Promise<boolean>
}) {
  const t = useT()
  const confirm = useConfirm()
  const [value, setValue] = useState('')
  const [note, setNote] = useState('')
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [importing, setImporting] = useState(false)
  const noteOf = (v: string) => notes[`${name}|${v}`] ?? ''
  const found = values.filter((v) => !q || `${v} ${noteOf(v)}`.toLowerCase().includes(q.toLowerCase()))
  const last = Math.max(1, Math.ceil(found.length / perPage))
  const at = Math.min(page, last)
  const add = async () => {
    const v = value.trim()
    if (await save([...values.filter((x) => x !== v), v], { [`${name}|${v}`]: note.trim() })) {
      setValue('')
      setNote('')
    }
  }
  const remove = async (v: string) => {
    if (await confirm({ title: t('Delete {name}?', { name: v }), confirmLabel: t('Delete'), danger: true, message: hint })) await save(values.filter((x) => x !== v), {})
  }
  const cols: Column<string>[] = [
    { key: 'value', header: 'Value', primary: true, className: 'whitespace-normal wrap-anywhere', cell: (v) => <span className="font-mono text-xs">{v}</span> },
    { key: 'note', header: 'Note', className: 'whitespace-normal wrap-anywhere', cell: (v) => <span className="text-muted">{noteOf(v) || '–'}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (v) => (
        <IconButton label={t('Delete {name}', { name: v })} disabled={busy} onClick={() => void remove(v)}>
          <Trash2 className="size-4" />
        </IconButton>
      ),
    },
  ]
  return (
    <Card>
      <CardHeader
        title={title}
        description={hint}
        actions={
          <>
            <Button size="sm" variant="ghost" icon={<Upload className="size-3.5" />} onClick={() => setImporting(true)}>
              {t('Import')}
            </Button>
            <Button size="sm" variant="ghost" icon={<Download className="size-3.5" />} disabled={!values.length} onClick={() => downloadCSV(`waf-${name}.csv`, ['value', 'note'], values.map((v) => [v, noteOf(v)]))}>
              {t('Export')}
            </Button>
          </>
        }
      />
      <form
        className="grid grid-cols-1 items-start gap-4 border-b border-border p-5 sm:grid-cols-[2fr_1fr_auto]"
        onSubmit={(e) => {
          e.preventDefault()
          void add()
        }}
      >
        <Field label={t('Value')} htmlFor="wl-value" hint={t('Example: {example}', { example })}>
          <Input id="wl-value" spellCheck={false} className="font-mono text-xs" value={value} onChange={(e) => setValue(e.target.value)} />
        </Field>
        <Field label={t('Note')} htmlFor="wl-note">
          <Input id="wl-note" maxLength={200} value={note} onChange={(e) => setNote(e.target.value)} />
        </Field>
        <Button type="submit" className="sm:mt-6" icon={<Plus className="size-4" />} loading={busy} disabled={!value.trim()}>
          {t('Add')}
        </Button>
      </form>
      {values.length > 10 && (
        <div className="border-b border-border p-4">
          <Input type="search" aria-label={t('Search')} placeholder={t('Search')} className="sm:w-64" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
      )}
      <DataTable rows={found.slice((at - 1) * perPage, at * perPage)} columns={cols} rowKey={(v) => v} dense empty={t('This list is empty.')} />
      <Pager page={at} total={found.length} perPage={perPage} onPage={setPage} />
      {importing && <ImportModal name={name} values={values} save={save} onClose={() => setImporting(false)} />}
    </Card>
  )
}

function ImportModal({ name, values, save, onClose }: { name: Name; values: string[]; save: (values: string[], notes: Record<string, string>) => Promise<boolean>; onClose: () => void }) {
  const t = useT()
  const toast = useToast()
  const file = useRef<HTMLInputElement>(null)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const entries = parseEntries(text)
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Import')}
      description={t('One entry per line, optionally followed by a comma and a note. Existing entries stay.')}
      footer={
        <>
          <Button variant="secondary" onClick={() => file.current?.click()}>
            {t('Choose file')}
          </Button>
          <Button
            loading={busy}
            disabled={!entries.length}
            onClick={async () => {
              setBusy(true)
              const merged = mergeEntries(name, values, entries)
              if (await save(merged.values, merged.notes)) {
                toast('ok', t('{n} entries added', { n: merged.values.length - values.length }))
                onClose()
              }
              setBusy(false)
            }}
          >
            {t('Import {n} entries', { n: entries.length })}
          </Button>
        </>
      }
    >
      <input
        ref={file}
        type="file"
        accept=".csv,.txt,text/plain,text/csv"
        className="hidden"
        aria-label={t('Choose file')}
        onChange={async (e) => {
          const f = e.target.files?.[0]
          if (f && f.size <= 2 << 20) setText(await f.text())
          else if (f) toast('danger', t('The file is too large.'))
          e.target.value = ''
        }}
      />
      <Textarea aria-label={t('Entries')} spellCheck={false} className="h-56 font-mono text-xs" value={text} onChange={(e) => setText(e.target.value)} />
    </Modal>
  )
}
