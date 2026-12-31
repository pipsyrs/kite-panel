import { useEffect, useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { ServerCog } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { bytes } from '../lib/format'
import { useApi } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { DataTable } from './datatable'
import { ImportResults, manualLabel, type ImportResult } from './plesk'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, EmptyState, Field, Input, Loading, Segmented, Textarea, useConfirm, useToast } from './ui'

interface Account {
  user: string
  domain: string
  disk?: string
  suspended?: boolean
}
interface Domain {
  name: string
  kind: 'main' | 'addon' | 'sub'
  dir: string
  www_root?: string
  php?: string
  bytes?: number
  databases?: { name: string; bytes?: number; loose?: boolean }[]
}
interface ScanReply {
  scan: { account: string; domains: Domain[]; manual?: Record<string, number>; warnings?: string[] }
  existing: string[]
  php: string
  mysql: boolean
}
interface Connection {
  session: string
  accounts: Account[]
}

const kindLabel = { main: 'Main domain', addon: 'Addon domain', sub: 'Subdomain' } as const

/** Move websites and databases from a cPanel server: connect, choose an account, check, import. */
export function CpanelTab() {
  const [conn, setConn] = useState<Connection | null>(null)
  const [account, setAccount] = useState('')
  const session = conn?.session
  // The panel holds the login in memory only as long as it is needed.
  useEffect(() => (session ? () => void api.del(`/cpanel/${session}`).catch(() => {}) : undefined), [session])
  if (!conn) return <Connect onDone={(c) => (setConn(c), setAccount(c.accounts.length === 1 ? c.accounts[0].user : ''))} />
  if (!account) return <Accounts list={conn.accounts} onPick={setAccount} onLeave={() => setConn(null)} />
  return <AccountImport session={conn.session} account={account} onBack={() => (conn.accounts.length > 1 ? setAccount('') : setConn(null))} onLeave={() => setConn(null)} />
}

function Connect({ onDone }: { onDone: (c: Connection) => void }) {
  const t = useT()
  const confirm = useConfirm()
  const [f, setF] = useState({ host: '', port: '22', user: 'root', password: '', key: '' })
  const [way, setWay] = useState<'password' | 'key'>('password')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const set = (x: Partial<typeof f>) => setF((o) => ({ ...o, ...x }))
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    const body = { ...f, port: Number(f.port) || 0, key: way === 'key' ? f.key : '' }
    try {
      const { host_key } = await api.post<{ host_key: string }>('/cpanel', body)
      const ok = await confirm({
        title: t('Is this your cPanel server?'),
        message: (
          <>
            {t('It shows this SSH host key. The login is only sent after you agree.')}
            <code className="mt-2 block text-[13px] break-all text-fg">{host_key}</code>
            <span className="mt-2 block">{t('Compare it on that server with: ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub')}</span>
          </>
        ),
        confirmLabel: t('Trust and connect'),
      })
      if (ok) onDone(await api.post<Connection>('/cpanel', { ...body, host_key }))
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Card>
      <CardHeader title={t('Import from cPanel')} description={t('Copies websites with their files and MySQL databases over SSH. Nothing is changed on the cPanel server. Mail, DNS, cron jobs and FTP accounts are listed for you to set up again.')} />
      <form className="max-w-2xl space-y-4 p-5" onSubmit={submit}>
        {error && <Alert>{error}</Alert>}
        <div className="grid gap-4 sm:grid-cols-[1fr_7rem]">
          <Field label={t('Server address')} htmlFor="cp-host">
            <Input id="cp-host" required maxLength={254} className="font-mono" placeholder="server.example.com" value={f.host} onChange={(e) => set({ host: e.target.value })} />
          </Field>
          <Field label={t('SSH port')} htmlFor="cp-port">
            <Input id="cp-port" required inputMode="numeric" pattern="[0-9]{1,5}" className="font-mono" value={f.port} onChange={(e) => set({ port: e.target.value })} />
          </Field>
        </div>
        <Field label={t('SSH user')} htmlFor="cp-user" hint={t('root for every account on the server, or one cPanel user name.')}>
          <Input id="cp-user" required maxLength={32} className="font-mono" autoComplete="off" value={f.user} onChange={(e) => set({ user: e.target.value })} />
        </Field>
        <Segmented
          label="Sign in with"
          value={way}
          onChange={setWay}
          options={[
            { value: 'password', label: 'Password' },
            { value: 'key', label: 'Private key' },
          ]}
        />
        {way === 'key' && (
          <Field label={t('Private key')} htmlFor="cp-key" hint={t('OpenSSH or PEM, without a passphrase.')}>
            <Textarea id="cp-key" required rows={5} className="font-mono text-[13px]" autoComplete="off" spellCheck={false} value={f.key} onChange={(e) => set({ key: e.target.value })} />
          </Field>
        )}
        {(way === 'password' || f.user !== 'root') && (
          <Field label={t(way === 'key' ? 'cPanel password' : 'Password')} htmlFor="cp-pass" hint={way === 'key' ? t('Needed to copy the databases. Leave it empty to copy only files.') : undefined}>
            <Input id="cp-pass" type="password" required={way === 'password'} maxLength={1000} autoComplete="new-password" value={f.password} onChange={(e) => set({ password: e.target.value })} />
          </Field>
        )}
        <p className="text-[13px] text-muted">{t('The login is not saved: the panel forgets it when you leave this page, or after an hour.')}</p>
        <Button type="submit" loading={busy}>
          {t('Connect')}
        </Button>
      </form>
    </Card>
  )
}

function Accounts({ list, onPick, onLeave }: { list: Account[]; onPick: (user: string) => void; onLeave: () => void }) {
  const t = useT()
  const [q, setQ] = useState('')
  const rows = list.filter((a) => `${a.user} ${a.domain}`.includes(q.trim().toLowerCase()))
  return (
    <Card>
      <CardHeader
        title={t('Choose an account')}
        actions={
          <Button size="sm" variant="secondary" onClick={onLeave}>
            {t('Disconnect')}
          </Button>
        }
      />
      {list.length > 8 && (
        <div className="px-5 pt-4">
          <Input aria-label={t('Search accounts')} placeholder={t('Search accounts')} className="sm:w-72" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
      )}
      {rows.length === 0 ? (
        <EmptyState icon={<ServerCog className="size-6" />} title={t('No accounts found')} />
      ) : (
        <DataTable
          rows={rows}
          rowKey={(a) => a.user}
          columns={[
            { key: 'domain', header: 'Domain', primary: true, cell: (a) => <span className="font-medium">{a.domain}</span> },
            { key: 'user', header: 'Account', cell: (a) => <span className="font-mono text-[13px]">{a.user}</span> },
            { key: 'disk', header: 'Size', cell: (a) => <span className="text-muted tabular-nums">{a.disk || '-'}</span> },
            { key: 'status', header: 'Status', cell: (a) => (a.suspended ? <Badge tone="warn">{t('Suspended')}</Badge> : <Badge tone="ok">{t('Active')}</Badge>) },
            {
              key: 'actions',
              header: 'Actions',
              align: 'right',
              cell: (a) => (
                <Button size="sm" variant="secondary" aria-label={t('Choose {name}', { name: a.domain })} onClick={() => onPick(a.user)}>
                  {t('Choose')}
                </Button>
              ),
            },
          ]}
        />
      )}
    </Card>
  )
}

function AccountImport({ session, account, onBack, onLeave }: { session: string; account: string; onBack: () => void; onLeave: () => void }) {
  const t = useT()
  const toast = useToast()
  const navigate = useNavigate()
  const path = `/cpanel/${session}/${account}`
  const res = useApi<ScanReply>(path)
  const [picked, setPicked] = useState<string[]>([])
  const [withDb, setWithDb] = useState(true)
  const [ssl, setSsl] = useState(false)
  const [busy, setBusy] = useState(false)
  const [results, setResults] = useState<ImportResult[] | null>(null)
  const header = (
    <div className="mb-4 flex items-center justify-between gap-3">
      <h2 className="font-mono text-sm">{account}</h2>
      <div className="flex gap-2">
        <Button size="sm" variant="secondary" onClick={onBack}>
          {t('Back')}
        </Button>
        <Button size="sm" variant="ghost" onClick={onLeave}>
          {t('Disconnect')}
        </Button>
      </div>
    </div>
  )
  if (!res.data)
    return (
      <>
        {header}
        {res.error ? (
          <Alert>{res.error}</Alert>
        ) : (
          <>
            <p className="mb-3 text-sm text-muted">{t('Reading the account. Large ones take a minute or two.')}</p>
            <Loading />
          </>
        )}
      </>
    )
  const { scan, php, mysql } = res.data
  const existing = new Set(res.data.existing)
  const open = scan.domains.filter((d) => !existing.has(d.name))
  const manual = Object.entries(scan.manual ?? {}).filter(([, n]) => n > 0)
  const chosen = scan.domains.filter((d) => picked.includes(d.name))
  const size = chosen.reduce((n, d) => n + (d.bytes ?? 0) + (withDb ? (d.databases ?? []).reduce((m, x) => m + (x.bytes ?? 0), 0) : 0), 0)
  const run = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ results: ImportResult[] }>(`${path}/import`, { domains: picked, ssl, databases: withDb })
      setResults(r.results)
      setPicked([])
      toast('ok', t("Import started: follow it on each website's Activity tab"))
      res.reload()
    } catch (e) {
      const data = (e as { data?: { results?: ImportResult[] } }).data
      if (data?.results) setResults(data.results)
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      {header}
      <div className="space-y-4">
        {scan.warnings?.map((w) => (
          <Alert key={w} tone="warn">
            {w}
          </Alert>
        ))}
        {!php && <Alert tone="warn">{t('PHP is not installed: websites are imported as static websites. Install PHP from the App Store first for PHP applications.')}</Alert>}
        {!mysql && scan.domains.some((d) => d.databases?.length) && <Alert tone="warn">{t('MySQL or MariaDB is not installed: databases are left out. Install one from the App Store first.')}</Alert>}
        {results && <ImportResults results={results} onOpen={(id) => navigate(`/websites/${id}?tab=activity`)} />}
        <Card>
          <DataTable
            rows={scan.domains}
            rowKey={(d) => d.name}
            columns={[
              {
                key: 'name',
                header: 'Domain',
                primary: true,
                cell: (d) => (
                  <label className="flex items-center gap-3">
                    <input type="checkbox" className="size-4 shrink-0 accent-[var(--kp-primary)]" disabled={existing.has(d.name)} checked={picked.includes(d.name)} onChange={(e) => setPicked((l) => (e.target.checked ? [...l, d.name] : l.filter((x) => x !== d.name)))} />
                    <span className="min-w-0">
                      <span className="font-medium wrap-anywhere">{d.name}</span>
                      <span className="block text-xs font-normal text-subtle">{existing.has(d.name) ? t('Website exists') : t(kindLabel[d.kind])}</span>
                    </span>
                  </label>
                ),
              },
              { key: 'dir', header: 'Folder', cell: (d) => <span className="font-mono text-[13px] wrap-anywhere">{d.dir}</span>, className: 'whitespace-normal' },
              { key: 'php', header: 'PHP', cell: (d) => <span className="tabular-nums">{d.php || '-'}</span> },
              { key: 'size', header: 'Size', cell: (d) => <span className="text-muted tabular-nums">{d.bytes ? bytes(d.bytes) : '-'}</span> },
              {
                key: 'databases',
                header: 'Databases',
                cell: (d) =>
                  d.databases?.length ? (
                    d.databases.map((x) => (
                      <div key={x.name} className="font-mono text-[13px]">
                        {x.name} {x.loose && <span className="font-sans text-xs text-subtle">({t('no website names it')})</span>}
                      </div>
                    ))
                  ) : (
                    <span className="text-subtle">-</span>
                  ),
              },
            ]}
          />
          <div className="flex flex-wrap items-center justify-between gap-4 border-t border-border p-5">
            <div className="space-y-2">
              <Checkbox label={t('Import the databases')} description={t('Each gets a new user and password; WordPress and Laravel are pointed at them.')} checked={withDb} onChange={(e) => setWithDb(e.target.checked)} />
              <Checkbox label={t('Request SSL certificates')} description={t('Only when the domains already point to this server.')} checked={ssl} onChange={(e) => setSsl(e.target.checked)} />
            </div>
            <div className="flex flex-wrap items-center gap-3">
              {size > 0 && <span className="text-[13px] text-muted tabular-nums">{bytes(size)}</span>}
              <Button variant="ghost" disabled={!open.length} onClick={() => setPicked(picked.length === open.length ? [] : open.map((d) => d.name))}>
                {t(picked.length === open.length && open.length ? 'Clear selection' : 'Select all')}
              </Button>
              <Button loading={busy} disabled={!picked.length} onClick={run}>
                {t('Import {n} websites', { n: picked.length })}
              </Button>
            </div>
          </div>
        </Card>
        {manual.length > 0 && (
          <Card>
            <CardHeader title={t('Set up again by hand')} description={t('These are not copied.')} />
            <ul className="grid gap-x-6 gap-y-1 p-5 text-sm sm:grid-cols-2">
              {manual.map(([k, n]) => (
                <li key={k} className="tabular-nums">{`${n} × ${t(manualLabel[k] ?? k)}`}</li>
              ))}
            </ul>
          </Card>
        )}
      </div>
    </>
  )
}
