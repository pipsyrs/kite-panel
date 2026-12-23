import { useMemo, useState } from 'react'
import { Plus, X } from 'lucide-react'
import { useT } from '../../lib/i18n'
import { useWafLive } from '../../lib/wafLive'
import { DataTable, wrapText, type Column } from '../datatable'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, Field, IconButton, Input, LiveStamp, Segmented, Select, Switch } from '../ui'
import { countryName, flag } from '../worldmap'
import { RuleActions, RuleModal, SitePicker, SitesCell, StatusSelect, digits, newId, statusLabel, useRules, useStats, type Cond, type CustomRule, type Limit, type RegionRule, type TabProps } from './common'

/** A rule in the editor; sites null = "only some", with none ticked yet. */
type Draft<T> = Omit<T, 'sites'> & { sites: string[] | null }

/** Blocked requests of the last 24 hours per rule id. */
function useHits() {
  const stats = useStats('24')
  const at = useWafLive(stats.reload)
  const hits = useMemo(() => new Map((stats.data?.custom ?? []).map((c) => [c.key, c.count])), [stats.data])
  return { hits: (id: string) => (stats.data ? (hits.get(id) ?? 0).toLocaleString() : '-'), at }
}

/* ---------- Region ---------- */

const common = ['CN', 'RU', 'KP', 'IR', 'BR', 'IN', 'VN', 'ID', 'US', 'NL', 'DE', 'SG', 'UA', 'PK', 'NG', 'TR', 'RO', 'KR', 'HK', 'TW']

function allCountries() {
  const codes: string[] = []
  for (let a = 65; a <= 90; a++) for (let b = 65; b <= 90; b++) codes.push(String.fromCharCode(a, b))
  return codes.filter((c) => countryName(c) !== c).sort((x, y) => countryName(x).localeCompare(countryName(y)))
}

function CountryPicker({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const t = useT()
  const [q, setQ] = useState('')
  const all = useMemo(allCountries, [])
  const shown = q ? all.filter((c) => countryName(c).toLowerCase().includes(q.toLowerCase()) || c === q.toUpperCase()) : common
  const toggle = (c: string) => onChange(value.includes(c) ? value.filter((x) => x !== c) : [...value, c])
  return (
    <div className="space-y-3">
      {value.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {value.map((c) => (
            <button key={c} type="button" onClick={() => toggle(c)} className="inline-flex items-center gap-1 rounded-md bg-surface-2 px-2 py-1 text-xs hover:opacity-80" aria-label={t('Remove {name}', { name: countryName(c) })}>
              {flag(c)} {countryName(c)} <span aria-hidden>×</span>
            </button>
          ))}
        </div>
      )}
      <Input type="search" aria-label={t('Search countries')} placeholder={t('Search countries')} value={q} onChange={(e) => setQ(e.target.value)} className="sm:w-72" />
      <div className="grid max-h-52 grid-cols-1 gap-1 overflow-y-auto sm:grid-cols-2">
        {shown.map((c) => (
          <Checkbox key={c} label={`${flag(c)} ${countryName(c)}`} checked={value.includes(c)} onChange={() => toggle(c)} />
        ))}
      </div>
      {!q && <p className="text-xs text-muted">{t('Showing common sources of attacks. Search to find any country.')}</p>}
    </div>
  )
}

const names = (codes: string[]) => codes.map((c) => `${flag(c)} ${countryName(c)}`).join(', ')

export function Region({ data, jobs }: TabProps) {
  const t = useT()
  const [edit, setEdit] = useState<Draft<RegionRule> | null>(null)
  const { save, remove, busy } = useRules('regions', data.regions, jobs)
  const { hits, at } = useHits()
  const cols: Column<RegionRule>[] = [
    { key: 'on', header: 'Active', cell: (r) => <Switch label={`${t('Active')}: ${names(r.countries)}`} checked={r.enabled} disabled={busy} onChange={(enabled) => void save({ ...r, enabled })} /> },
    { key: 'countries', header: 'Countries', primary: true, className: wrapText, cell: (r) => names(r.countries) },
    { key: 'mode', header: 'Action', cell: (r) => <Badge tone={r.mode === 'block' ? 'danger' : 'ok'}>{r.mode === 'block' ? t('Block these') : t('Allow only these')}</Badge> },
    { key: 'sites', header: 'Websites', className: 'whitespace-normal', cell: (r) => <SitesCell sites={data.sites} ids={r.sites} /> },
    { key: 'status', header: 'Answer', cell: (r) => statusLabel(r.status, t) },
    { key: 'hits', header: 'Blocked (24h)', align: 'right', cell: (r) => <span className="tabular-nums">{hits(r.id)}</span> },
    { key: 'actions', header: <span className="sr-only">{t('Actions')}</span>, align: 'right', cell: (r) => <RuleActions name={names(r.countries)} disabled={busy} onEdit={() => setEdit(r)} onDelete={() => void remove(r, t('this region rule'))} /> },
  ]
  return (
    <>
      {data.geo && !data.geo.present && (
        <div className="mb-4">
          <Alert tone="info">{t('The country database is still being downloaded. Region rules start working when it is ready.')}</Alert>
        </div>
      )}
      <Card>
        <CardHeader
          title={t('Region rules')}
          description={t('Refuse visitors by country, for all websites or some of them.')}
          actions={
            <>
              <span className="hidden sm:inline">
                <LiveStamp at={at} />
              </span>
              <Button size="sm" icon={<Plus className="size-4" />} onClick={() => setEdit({ id: newId(), enabled: true, mode: 'block', countries: [], sites: [], status: 403 })}>
                {t('Add rule')}
              </Button>
            </>
          }
        />
        <DataTable rows={data.regions} columns={cols} rowKey={(r) => r.id} empty={t('No region rules yet.')} />
      </Card>
      {edit && (
        <RuleModal title={t('Region rule')} valid={edit.countries.length > 0 && edit.sites !== null} onClose={() => setEdit(null)} onSave={() => save({ ...edit, sites: edit.sites ?? [] })}>
          <Segmented
            label={t('Action')}
            value={edit.mode}
            onChange={(mode) => setEdit({ ...edit, mode })}
            options={[
              { value: 'block', label: t('Block these') },
              { value: 'allow', label: t('Allow only these') },
            ]}
          />
          {edit.mode === 'allow' && <Alert tone="warn">{t('Every other country is refused, including addresses whose country is unknown. Make sure your own country is chosen.')}</Alert>}
          <CountryPicker value={edit.countries} onChange={(countries) => setEdit({ ...edit, countries })} />
          <SitePicker sites={data.sites} value={edit.sites} onChange={(sites) => setEdit({ ...edit, sites })} />
          <Field label={t('Answer')} htmlFor="reg-status">
            <StatusSelect id="reg-status" value={edit.status} onChange={(status) => setEdit({ ...edit, status })} />
          </Field>
        </RuleModal>
      )}
    </>
  )
}

/* ---------- Traffic limit ---------- */

export function Limits({ data, jobs }: TabProps) {
  const t = useT()
  const [edit, setEdit] = useState<Draft<Limit> | null>(null)
  const { save, remove, busy } = useRules('limits', data.limits, jobs)
  const per = (l: { per: string }) => (l.per === 's' ? t('second') : t('minute'))
  const cols: Column<Limit>[] = [
    { key: 'on', header: 'Active', cell: (l) => <Switch label={`${t('Active')}: ${l.name}`} checked={l.enabled} disabled={busy} onChange={(enabled) => void save({ ...l, enabled })} /> },
    { key: 'name', header: 'Name', primary: true, className: 'whitespace-normal wrap-anywhere', cell: (l) => <span className="font-medium">{l.name}</span> },
    { key: 'path', header: 'Address', className: 'whitespace-normal wrap-anywhere', cell: (l) => <span className="font-mono text-xs">{l.path}</span> },
    { key: 'rate', header: 'Limit',
      className: 'whitespace-normal', cell: (l) => (
        <span>
          {t('{rate} per {per}, burst {burst}', { rate: l.rate, per: per(l), burst: l.burst })}
          <span className="block text-xs text-muted">{t('Counted per')} {l.by === 'ip' ? 'IP' : t('IP and user agent')}</span>
        </span>
      ),
    },
    { key: 'ban', header: 'Then', cell: (l) => (l.ban ? t('Block the IP for {n} min', { n: l.ban }) : t('Refuse')) },
    { key: 'sites', header: 'Websites', className: 'whitespace-normal', cell: (l) => <SitesCell sites={data.sites} ids={l.sites} /> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (l) => <RuleActions name={l.name} disabled={busy} onEdit={() => setEdit(l)} onCopy={() => setEdit({ ...l, id: newId(), name: t('{name} (copy)', { name: l.name }).slice(0, 100) })} onDelete={() => void remove(l, l.name)} />,
    },
  ]
  const set = (p: Partial<Draft<Limit>>) => setEdit((e) => e && { ...e, ...p })
  const template = (name: string, path: string, rate: number, ban: number) => setEdit({ id: newId(), name, enabled: true, path, by: 'ip', rate, per: 'm', burst: 5, ban, sites: [] })
  return (
    <>
      <Card>
        <CardHeader
          title={t('Traffic limits')}
          description={t('How often one visitor may open addresses, for example a login page. The limit for a whole website is under Websites.')}
          actions={
            <Button size="sm" icon={<Plus className="size-4" />} onClick={() => template('', '/', 60, 0)}>
              {t('Add limit')}
            </Button>
          }
        />
        <div className="flex flex-wrap items-center gap-2 border-b border-border px-5 py-3 text-[13px] text-muted">
          {t('Start from:')}
          <Button size="sm" variant="secondary" onClick={() => template(t('WordPress login'), '/wp-login.php', 10, 30)}>
            {t('WordPress login')}
          </Button>
          <Button size="sm" variant="secondary" onClick={() => template(t('Login page'), '/login', 10, 30)}>
            {t('Login page')}
          </Button>
          <Button size="sm" variant="secondary" onClick={() => template('API', '/api/', 300, 0)}>
            API
          </Button>
        </div>
        <DataTable rows={data.limits} columns={cols} rowKey={(l) => l.id} empty={t('No traffic limits yet.')} />
      </Card>
      {edit && (
        <RuleModal title={t('Traffic limit')} valid={!!edit.name.trim() && edit.path.startsWith('/') && edit.rate > 0 && edit.sites !== null} onClose={() => setEdit(null)} onSave={() => save({ ...edit, name: edit.name.trim(), sites: edit.sites ?? [] })}>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label={t('Name')} htmlFor="lim-name">
              <Input id="lim-name" maxLength={100} value={edit.name} onChange={(e) => set({ name: e.target.value })} />
            </Field>
            <Field label={t('Address starts with')} htmlFor="lim-path" hint={t('/ covers the whole website')}>
              <Input id="lim-path" spellCheck={false} className="font-mono text-xs" value={edit.path} onChange={(e) => set({ path: e.target.value })} />
            </Field>
            <Field label={t('Requests')} htmlFor="lim-rate">
              <Input id="lim-rate" inputMode="numeric" value={String(edit.rate)} onChange={(e) => set({ rate: digits(e.target.value) })} />
            </Field>
            <Field label={t('Per')} htmlFor="lim-per">
              <Select id="lim-per" value={edit.per} onChange={(e) => set({ per: e.target.value as Limit['per'] })}>
                <option value="s">{t('second')}</option>
                <option value="m">{t('minute')}</option>
              </Select>
            </Field>
            <Field label={t('Burst')} htmlFor="lim-burst" hint={t('Extra requests allowed at once')}>
              <Input id="lim-burst" inputMode="numeric" value={String(edit.burst)} onChange={(e) => set({ burst: digits(e.target.value) })} />
            </Field>
            <Field label={t('Counted per')} htmlFor="lim-by" hint={edit.by === 'ip_ua' ? t('Fairer for offices sharing one address, but a visitor can get around it by changing the user agent.') : undefined}>
              <Select id="lim-by" value={edit.by} onChange={(e) => set({ by: e.target.value as Limit['by'] })}>
                <option value="ip">IP</option>
                <option value="ip_ua">{t('IP and user agent')}</option>
              </Select>
            </Field>
          </div>
          <Field label={t('Block the IP for (minutes)')} htmlFor="lim-ban" hint={t('0 only refuses the extra requests. Otherwise the address is blocked everywhere after its first refused request.')}>
            <Input id="lim-ban" inputMode="numeric" className="sm:w-40" value={String(edit.ban)} onChange={(e) => set({ ban: digits(e.target.value) })} />
          </Field>
          <SitePicker sites={data.sites} value={edit.sites} onChange={(sites) => set({ sites })} />
        </RuleModal>
      )}
    </>
  )
}

/* ---------- Custom rules ---------- */

const fieldLabels: Record<string, string> = { url: 'Address (URL)', query: 'Query string', ua: 'User agent', referer: 'Referer', cookie: 'Cookie', method: 'Method', ip: 'IP address', country: 'Country' }
const opLabels: Record<string, string> = { contains: 'contains', not_contains: 'does not contain', equals: 'is', not_equals: 'is not', starts: 'starts with', ends: 'ends with' }
const listFields = ['method', 'ip', 'country'] // only "is" and "is not"
const placeholders: Record<string, string> = { url: '/xmlrpc.php', query: 'debug=1', ua: 'curl', referer: 'spam.example', cookie: 'beta=1', method: 'POST', ip: '203.0.113.0/24, 198.51.100.7', country: 'CN, RU' }

export function Custom({ data, jobs }: TabProps) {
  const t = useT()
  const [edit, setEdit] = useState<Draft<CustomRule> | null>(null)
  const { save, remove, busy } = useRules('custom', data.custom, jobs)
  const { hits, at } = useHits()
  const text = (c: Cond) => `${t(fieldLabels[c.field] ?? c.field)} ${t(opLabels[c.op] ?? c.op)} "${c.value}"`
  const cols: Column<CustomRule>[] = [
    { key: 'on', header: 'Active', cell: (r) => <Switch label={`${t('Active')}: ${r.name}`} checked={r.enabled} disabled={busy} onChange={(enabled) => void save({ ...r, enabled })} /> },
    { key: 'name', header: 'Name', primary: true, className: wrapText, cell: (r) => <span className="font-medium">{r.name}</span> },
    { key: 'conds', header: 'When', className: wrapText, cell: (r) => <span className="text-muted">{r.conds.map(text).join(` ${t('and')} `)}</span> },
    { key: 'action', header: 'Action', cell: (r) => (r.action === 'block' ? <Badge tone="danger">{t('Block')} · {r.status}</Badge> : <Badge tone="ok">{t('Allow')}</Badge>) },
    { key: 'sites', header: 'Websites', className: 'whitespace-normal', cell: (r) => <SitesCell sites={data.sites} ids={r.sites} /> },
    { key: 'hits', header: 'Blocked (24h)', align: 'right', cell: (r) => <span className="tabular-nums">{r.action === 'block' ? hits(r.id) : '–'}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (r) => <RuleActions name={r.name} disabled={busy} onEdit={() => setEdit(r)} onCopy={() => setEdit({ ...r, id: newId(), name: t('{name} (copy)', { name: r.name }).slice(0, 100) })} onDelete={() => void remove(r, r.name)} />,
    },
  ]
  const set = (p: Partial<Draft<CustomRule>>) => setEdit((e) => e && { ...e, ...p })
  const setCond = (i: number, p: Partial<Cond>) => edit && set({ conds: edit.conds.map((c, k) => (k === i ? { ...c, ...p } : c)) })
  return (
    <>
      <Card>
        <CardHeader
          title={t('Custom rules')}
          description={t('Your own rules from one or more conditions. All conditions must match.')}
          actions={
            <>
              <span className="hidden sm:inline">
                <LiveStamp at={at} />
              </span>
              <Button size="sm" icon={<Plus className="size-4" />} onClick={() => setEdit({ id: newId(), name: '', enabled: true, action: 'block', status: 403, sites: [], conds: [{ field: 'url', op: 'contains', value: '' }] })}>
                {t('Add rule')}
              </Button>
            </>
          }
        />
        <DataTable rows={data.custom} columns={cols} rowKey={(r) => r.id} empty={t('No custom rules yet.')} />
      </Card>
      {edit && (
        <RuleModal title={t('Custom rule')} valid={!!edit.name.trim() && edit.conds.every((c) => c.value.trim()) && edit.sites !== null} onClose={() => setEdit(null)} onSave={() => save({ ...edit, name: edit.name.trim(), sites: edit.sites ?? [] })}>
          <Field label={t('Name')} htmlFor="cr-name">
            <Input id="cr-name" maxLength={100} value={edit.name} onChange={(e) => set({ name: e.target.value })} />
          </Field>
          <fieldset className="space-y-2">
            <legend className="mb-1.5 text-[13px] font-medium">{t('When all of these match')}</legend>
            {edit.conds.map((c, i) => (
              <div key={i} className="grid grid-cols-[1fr_1fr_auto] items-center gap-2 rounded-lg border border-border p-2 sm:grid-cols-[10rem_9rem_1fr_auto] sm:border-0 sm:p-0">
                <Select aria-label={t('Field')} value={c.field} onChange={(e) => setCond(i, { field: e.target.value, ...(listFields.includes(e.target.value) && c.op !== 'not_equals' && { op: 'equals' }) })}>
                  {Object.entries(fieldLabels).map(([k, v]) => (
                    <option key={k} value={k}>
                      {t(v)}
                    </option>
                  ))}
                </Select>
                <Select aria-label={t('Comparison')} value={c.op} onChange={(e) => setCond(i, { op: e.target.value })}>
                  {Object.entries(opLabels)
                    .filter(([k]) => !listFields.includes(c.field) || k === 'equals' || k === 'not_equals')
                    .map(([k, v]) => (
                      <option key={k} value={k}>
                        {t(v)}
                      </option>
                    ))}
                </Select>
                <Input aria-label={t('Value')} spellCheck={false} className="col-span-2 font-mono text-xs sm:col-span-1" placeholder={placeholders[c.field]} value={c.value} onChange={(e) => setCond(i, { value: ['method', 'country'].includes(c.field) ? e.target.value.toUpperCase() : e.target.value })} />
                <IconButton label={t('Remove condition')} disabled={edit.conds.length === 1} onClick={() => set({ conds: edit.conds.filter((_, k) => k !== i) })}>
                  <X className="size-4" />
                </IconButton>
              </div>
            ))}
            {edit.conds.length < 8 && (
              <Button size="sm" variant="ghost" icon={<Plus className="size-3.5" />} onClick={() => set({ conds: [...edit.conds, { field: 'ua', op: 'contains', value: '' }] })}>
                {t('Add condition')}
              </Button>
            )}
          </fieldset>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label={t('Action')} htmlFor="cr-action">
              <Select id="cr-action" value={edit.action} onChange={(e) => set({ action: e.target.value as CustomRule['action'] })}>
                <option value="block">{t('Block')}</option>
                <option value="allow">{t('Allow')}</option>
              </Select>
            </Field>
            {edit.action === 'block' && (
              <Field label={t('Answer')} htmlFor="cr-status">
                <StatusSelect id="cr-status" value={edit.status} onChange={(status) => set({ status })} />
              </Field>
            )}
          </div>
          {edit.action === 'allow' && <Alert tone="info">{t('A matching request skips every rule except the IP block list and rate limits. Do not build this on something a visitor can guess or copy, such as a user agent alone.')}</Alert>}
          <SitePicker sites={data.sites} value={edit.sites} onChange={(sites) => set({ sites })} />
        </RuleModal>
      )}
    </>
  )
}
