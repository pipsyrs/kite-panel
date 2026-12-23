import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { FlaskConical, Globe2, Pencil, ScrollText } from 'lucide-react'
import { api, errorMessage } from '../../lib/api'
import { tt, useT } from '../../lib/i18n'
import { ruleLabels } from '../../lib/waf'
import { useWafLive } from '../../lib/wafLive'
import { DataTable, type Column } from '../datatable'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, EmptyState, Field, IconButton, Input, LiveStamp, Loading, Modal, Segmented, Select, Switch } from '../ui'
import { digits, useStats, type Protections, type SiteWAF, type TabProps } from './common'

type Flag = 'sqli' | 'xss' | 'traversal' | 'scanner' | 'rce' | 'bad_ua' | 'empty_ua' | 'fake_bot' | 'methods'

export const protections: { key: Flag; label: string; hint: string }[] = [
  { key: 'sqli', label: 'SQL injection', hint: 'UNION SELECT, sleep(), always-true conditions' },
  { key: 'xss', label: 'Cross-site scripting', hint: '<script>, javascript:, inline event handlers' },
  { key: 'traversal', label: 'Path traversal', hint: '../ sequences, /etc/passwd, /proc/self' },
  { key: 'rce', label: 'Command execution', hint: 'Shell commands, PHP functions and Log4Shell in the URL' },
  { key: 'scanner', label: 'Scanner probes', hint: '/.env, /.git, phpunit, actuator' },
  { key: 'bad_ua', label: 'Malicious bots', hint: 'sqlmap, nikto, nuclei, masscan and similar' },
  { key: 'fake_bot', label: 'Fake search engines', hint: 'Says it is Googlebot or Bingbot, but comes from another address' },
  { key: 'empty_ua', label: 'No user agent', hint: 'Can also stop simple scripts and payment callbacks' },
  { key: 'methods', label: 'Unusual HTTP methods', hint: 'Turn off for WebDAV, such as Nextcloud' },
]

/** The switches of one website, or of the defaults. */
export function ProtectionFields({ value: v, onChange }: { value: Protections; onChange: (p: Partial<Protections>) => void }) {
  const t = useT()
  return (
    <>
      <fieldset className="grid grid-cols-1 gap-1 sm:grid-cols-2">
        <legend className="mb-1 text-[13px] font-medium">{t('Protections')}</legend>
        {protections.map((p) => (
          <Checkbox key={p.key} label={tt(p.label)} description={tt(p.hint)} checked={v[p.key]} onChange={(e) => onChange({ [p.key]: e.target.checked })} />
        ))}
      </fieldset>
      <fieldset className="rounded-lg border border-border p-3">
        <legend className="px-1 text-[13px] font-medium">{t('Rate limit (CC protection)')}</legend>
        <Checkbox label={t('Limit requests per IP')} description={t('Allowed IPs and verified search engines are never limited.')} checked={v.cc.enabled} onChange={(e) => onChange({ cc: { ...v.cc, enabled: e.target.checked } })} />
        <div className="mt-2 grid grid-cols-1 gap-4 sm:grid-cols-3 sm:pl-7">
          {v.cc.enabled && (
            <>
              <Field label={t('Requests / second')} htmlFor="cc-rate">
                <Input id="cc-rate" inputMode="numeric" value={String(v.cc.rate)} onChange={(e) => onChange({ cc: { ...v.cc, rate: digits(e.target.value) } })} />
              </Field>
              <Field label={t('Burst')} htmlFor="cc-burst" hint={t('Extra requests allowed at once')}>
                <Input id="cc-burst" inputMode="numeric" value={String(v.cc.burst)} onChange={(e) => onChange({ cc: { ...v.cc, burst: digits(e.target.value) } })} />
              </Field>
            </>
          )}
          <Field label={t('Answer over a limit')} htmlFor="cc-status" hint={t('Also for the Traffic limit tab')}>
            <Select id="cc-status" value={String(v.cc.status || 429)} onChange={(e) => onChange({ cc: { ...v.cc, status: Number(e.target.value) } })}>
              <option value="429">429 Too Many Requests</option>
              <option value="503">503 Service Unavailable</option>
              <option value="502">502 Bad Gateway</option>
              <option value="444">{t('444 close without an answer')}</option>
            </Select>
          </Field>
        </div>
      </fieldset>
    </>
  )
}

function SiteEditor({ site, onClose, save }: { site: SiteWAF; onClose: () => void; save: (s: SiteWAF) => Promise<boolean> }) {
  const t = useT()
  const [v, setV] = useState<SiteWAF>(site)
  const [busy, setBusy] = useState(false)
  const set = (p: Partial<SiteWAF>) => setV({ ...v, ...p })
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={t('WAF · {domain}', { domain: site.domain })}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            loading={busy}
            onClick={async () => {
              setBusy(true)
              if (await save(v)) onClose()
              setBusy(false)
            }}
          >
            {t('Save & apply')}
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        <div className="flex flex-wrap items-center gap-4">
          <Checkbox label={t('Protect this website')} checked={v.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
          <Segmented
            label={t('Mode')}
            value={v.mode}
            onChange={(mode) => set({ mode })}
            options={[
              { value: 'block', label: t('Block') },
              { value: 'log', label: t('Log only') },
            ]}
          />
        </div>
        {v.mode === 'log' && <Alert tone="info">{t('Log only: matches are recorded but not blocked. Use it to check for false positives first.')}</Alert>}
        <Checkbox
          label={t('Behind a CDN')}
          description={t('Takes the visitor address from the CDN. Cloudflare is known; add the addresses of other CDNs in the Global tab.')}
          checked={v.cdn}
          onChange={(e) => set({ cdn: e.target.checked })}
        />
        <ProtectionFields value={v} onChange={set} />
        <p className="text-xs text-subtle">{t('Request bodies (POST data) are not inspected; this WAF checks the URL, user agent, IP and request rate.')}</p>
      </div>
    </Modal>
  )
}

interface TestResult {
  rule: string
  status: number
  blocked: boolean
}

/** Sends harmless attack requests to a website and shows which were stopped. */
export function TestModal({ site, onClose }: { site: SiteWAF; onClose: () => void }) {
  const t = useT()
  const [res, setRes] = useState<TestResult[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const flags: Record<string, Flag> = { sqli: 'sqli', xss: 'xss', traversal: 'traversal', scanner: 'scanner', rce: 'rce', 'bad-ua': 'bad_ua', 'empty-ua': 'empty_ua', 'fake-bot': 'fake_bot', method: 'methods' }
  const run = async () => {
    setBusy(true)
    setError('')
    try {
      setRes((await api.post<{ results: TestResult[] }>('/waf/test', { id: site.id })).results)
    } catch (e) {
      setError(errorMessage(e))
    }
    setBusy(false)
  }
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={t('Simulated attack · {domain}', { domain: site.domain })}
      description={t('This server sends typical attack requests to the website. They change nothing and appear in the records with the address 127.0.0.1.')}
      footer={
        <Button loading={busy} icon={<FlaskConical className="size-4" />} onClick={run}>
          {res ? t('Test again') : t('Start test')}
        </Button>
      }
    >
      {error && <Alert>{error}</Alert>}
      {site.mode === 'log' && <Alert tone="info">{t('This website is in Log only mode, so nothing is stopped.')}</Alert>}
      {busy && !res && <Loading rows={3} />}
      {res && (
        <ul className="divide-y divide-border">
          {res.map((r) => {
            const off = r.rule !== '' && !site[flags[r.rule]]
            const good = r.rule === '' ? !r.blocked : r.blocked
            return (
              <li key={r.rule} className="flex items-center justify-between gap-3 py-2.5 text-[13px]">
                <span>{r.rule === '' ? t('Ordinary visit') : tt(ruleLabels[r.rule])}</span>
                <span className="flex items-center gap-2">
                  <span className="text-xs text-subtle">HTTP {r.status}</span>
                  <Badge tone={good ? 'ok' : off ? 'neutral' : 'danger'}>{r.blocked ? t('Blocked') : off ? t('Protection off') : t('Let through')}</Badge>
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </Modal>
  )
}

export function Sites({ data, jobs: { run, running } }: TabProps) {
  const t = useT()
  const [edit, setEdit] = useState<SiteWAF | null>(null)
  const [test, setTest] = useState<SiteWAF | null>(null)
  const applying = running('waf.sync')
  const stats = useStats('24')
  const updatedAt = useWafLive(stats.reload)
  const blocked = useMemo(() => new Map((stats.data?.sites ?? []).map((c) => [c.key, c.count])), [stats.data])
  const save = (s: SiteWAF) => {
    const { id, domain: _d, ...body } = s
    return run('put', `/waf/sites/${id}`, body)
  }
  const toggle = (s: SiteWAF, label: string, on: boolean, change: Partial<SiteWAF>, needs = true) => (
    <Switch label={`${label}: ${s.domain}`} checked={on} disabled={applying || (needs && !s.enabled)} onChange={() => void save({ ...s, ...change })} />
  )
  const cols: Column<SiteWAF>[] = [
    { key: 'domain', header: 'Website', primary: true, cell: (s) => <span className="font-medium">{s.domain}</span> },
    { key: 'state', header: 'WAF', cell: (s) => toggle(s, 'WAF', s.enabled, { enabled: !s.enabled }, false) },
    { key: 'mode', header: 'Mode', cell: (s) => (s.enabled ? <Badge tone={s.mode === 'block' ? 'ok' : 'warn'}>{s.mode === 'block' ? t('Blocking') : t('Log only')} · {protections.filter((p) => s[p.key]).length}/{protections.length}</Badge> : <Badge>{t('Off')}</Badge>) },
    { key: 'bots', header: 'Fake bots', cell: (s) => toggle(s, t('Fake search engines'), s.fake_bot, { fake_bot: !s.fake_bot }) },
    { key: 'cdn', header: 'CDN', cell: (s) => toggle(s, 'CDN', s.cdn, { cdn: !s.cdn }) },
    { key: 'cc', header: 'Rate limit', cell: (s) => toggle(s, t('Rate limit'), s.cc.enabled, { cc: { ...s.cc, enabled: !s.cc.enabled } }) },
    { key: 'blocked', header: 'Blocked (24h)', align: 'right', cell: (s) => <span className="font-medium tabular-nums">{stats.data ? (blocked.get(s.domain) ?? 0).toLocaleString() : '-'}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (s) => (
        <span className="inline-flex items-center gap-1">
          <IconButton label={t('Simulated attack · {domain}', { domain: s.domain })} disabled={!s.enabled || !data.enabled} onClick={() => setTest(s)}>
            <FlaskConical className="size-4" />
          </IconButton>
          <Link to={`/waf?tab=blockade&site=${s.domain}`} aria-label={t('Blocked requests of {domain}', { domain: s.domain })} title={t('Log')} className="inline-flex size-9 items-center justify-center rounded-lg text-muted hover:bg-surface-2 hover:text-fg">
            <ScrollText className="size-4" />
          </Link>
          <IconButton label={t('Configure {domain}', { domain: s.domain })} onClick={() => setEdit(s)}>
            <Pencil className="size-4" />
          </IconButton>
        </span>
      ),
    },
  ]
  return (
    <Card>
      <CardHeader title={t('Websites')} description={t('Turn the WAF on per website. New protections start in the mode you choose; try Log only first on busy sites.')} actions={<LiveStamp at={updatedAt} />} />
      {data.sites.length === 0 ? <EmptyState icon={<Globe2 className="size-5" />} title={t('No websites yet')} /> : <DataTable rows={data.sites} columns={cols} rowKey={(s) => s.id} onRowClick={setEdit} />}
      {edit && <SiteEditor site={edit} onClose={() => setEdit(null)} save={save} />}
      {test && <TestModal site={test} onClose={() => setTest(null)} />}
    </Card>
  )
}
