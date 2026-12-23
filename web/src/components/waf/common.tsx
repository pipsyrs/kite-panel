import { useCallback, useState, type ReactNode } from 'react'
import { Copy, Pencil, RefreshCw, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../../lib/api'
import { useApi } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../../lib/realtime'
import type { Job } from '../../lib/types'
import { useOpenJobs } from '../jobs'
import { Button, Checkbox, IconButton, LiveStamp, Modal, Segmented, Select, cx, useConfirm, useToast } from '../ui'
import { countryName, flag } from '../worldmap'

// Types and helpers shared by the WAF tabs.

export interface Protections {
  mode: 'block' | 'log'
  sqli: boolean
  xss: boolean
  traversal: boolean
  scanner: boolean
  rce: boolean
  bad_ua: boolean
  empty_ua: boolean
  fake_bot: boolean
  methods: boolean
  cdn: boolean
  cc: { enabled: boolean; rate: number; burst: number; status: number }
}
export interface SiteWAF extends Protections {
  id: string
  domain: string
  enabled: boolean
}
export interface RegionRule {
  id: string
  enabled: boolean
  mode: 'block' | 'allow'
  countries: string[]
  sites: string[]
  status: number
}
export interface Cond {
  field: string
  op: string
  value: string
}
export interface CustomRule {
  id: string
  name: string
  enabled: boolean
  action: 'block' | 'allow'
  status: number
  sites: string[]
  conds: Cond[]
}
export interface Limit {
  id: string
  name: string
  enabled: boolean
  path: string
  by: 'ip' | 'ip_ua'
  rate: number
  per: 's' | 'm'
  burst: number
  ban: number
  sites: string[]
}
export interface AutoBan {
  enabled: boolean
  threshold: number
  minutes: number
}
export type ListName = 'blacklist' | 'whitelist' | 'ua_black' | 'ua_white' | 'url_black' | 'url_white' | 'words' | 'cdn_ranges' | 'feeds'
export type WAFData = Record<ListName, string[]> & {
  enabled: boolean
  sites: SiteWAF[]
  defaults: Protections
  notes: Record<string, string>
  regions: RegionRule[]
  custom: CustomRule[]
  limits: Limit[]
  auto_ban: AutoBan
  geo: { present: boolean; updated?: number } | null
  feed_names: string[]
  ip: string
}
export interface Count {
  key: string
  count: number
  country?: string
}
export interface WAFEvent {
  id: number
  time: number
  ip: string
  method?: string
  path?: string
  status?: number
  result?: string
  rule_id?: string
  ua?: string
  site: string
  country?: string
  hits?: number
}
export interface Bucket {
  t: number
  requests: number
  blocked: number
  bytes: number
  s2: number
  s3: number
  s4: number
  s5: number
  avg: number | null
}
export interface Stats {
  since: number
  bucket: number
  requests: number
  blocked: number
  prev: { requests: number; blocked: number }
  peak: number
  now: number
  series: Bucket[]
  rules: Count[]
  sites: Count[]
  ips: Count[]
  countries: Count[]
  custom: Count[]
  recent: WAFEvent[]
  geo: boolean
  approx: boolean
  bans: { ip: string; since?: number; until: number; hits: number; site: string }[]
}

/** What every tab gets. */
export interface TabProps {
  data: WAFData
  jobs: ReturnType<typeof useJob>
  actions: Actions
  hours: string
  setHours: (h: string) => void
}
export interface Actions {
  block: (ip: string) => void
  allow: (what: { ip?: string; url?: string }) => void
}

const ranges = [
  { value: '1', label: '1h' },
  { value: '24', label: '24h' },
  { value: '168', label: '7d' },
  { value: '720', label: '30d' },
  { value: '2160', label: '90d' },
  { value: '8760', label: '1y' },
] as const

// Long ranges read days of logs on the server: refresh them less often.
export const liveGaps = (hours: string, minGap: number) => (Number(hours) > 24 ? { minGap: Math.max(minGap, 15_000), every: 60_000 } : { minGap })

export function RangeBar({
  hours,
  setHours,
  stats,
  updatedAt,
}: {
  hours: string
  setHours: (h: string) => void
  stats: { data: { approx: boolean } | null; loading: boolean; reload: () => void }
  updatedAt?: number
}) {
  const t = useT()
  return (
    <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
      <Segmented label={t('Time range')} value={hours} onChange={setHours} options={ranges.map((r) => ({ value: r.value, label: r.label }))} />
      <div className="flex items-center gap-3 text-xs text-muted">
        {stats.data?.approx && <span>{t('Over 10,000 matches: the newest 10,000 are listed. Narrow the time range or filter for older ones.')}</span>}
        {updatedAt !== undefined && <LiveStamp at={updatedAt} />}
        <IconButton label={t('Refresh')} onClick={stats.reload}>
          <RefreshCw className={cx('size-4', stats.loading && 'animate-spin')} />
        </IconButton>
      </div>
    </div>
  )
}

export function useJob(onDone: () => void) {
  const t = useT()
  const toast = useToast()
  const [ids] = useState(() => new Set<string>())
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type !== 'job.done') return
        const j = e.data as Job
        if (!ids.delete(j.id)) return
        toast(j.status === 'success' ? 'ok' : 'danger', j.status === 'success' ? t('WAF updated') : j.error || t('The WAF update failed. See Activity.'))
        onDone()
      },
      [ids, onDone, toast, t],
    ),
  )
  const jobs = useOpenJobs()
  const run = async (method: 'post' | 'put', url: string, body: object = {}) => {
    try {
      const j = method === 'post' ? await api.post<Job>(url, body) : await api.put<Job>(url, body)
      ids.add(j.id)
      jobs.track(j)
      return true
    } catch (e) {
      toast('danger', errorMessage(e))
      return false
    }
  }
  return { run, running: jobs.running }
}

export const useStats = (hours: string) => useApi<Stats>(`/waf/stats?hours=${hours}`)

/** An id for a new rule; it stays when the rule is renamed. */
export function newId(): string {
  const abc = 'abcdefghijklmnopqrstuvwxyz0123456789'
  return Array.from(crypto.getRandomValues(new Uint8Array(12)), (n) => abc[n % 36]).join('')
}

export const digits = (v: string) => Number(v.replace(/\D/g, ''))

/** Names of the custom and region rules, by id. */
export function useRuleName(data: WAFData) {
  const t = useT()
  return (id: string) => {
    const rule = data.custom.find((r) => r.id === id)
    if (rule) return rule.name
    const region = data.regions.find((r) => r.id === id)
    if (region) return `${t('Region')}: ${region.countries.slice(0, 5).join(', ')}${region.countries.length > 5 ? '…' : ''}`
    return t('Deleted rule')
  }
}

export function Ip({ ip, country }: { ip: string; country?: string }) {
  return (
    <span className="font-mono text-xs">
      {country && <span title={countryName(country)}>{flag(country)} </span>}
      {ip}
    </span>
  )
}

/** Which websites a rule covers: all protected ones ([]), or those ticked (null = none ticked yet). */
export function SitePicker({ sites, value, onChange }: { sites: SiteWAF[]; value: string[] | null; onChange: (ids: string[] | null) => void }) {
  const t = useT()
  const some = value === null || value.length > 0
  const picked = value ?? []
  const toggle = (id: string) => {
    const next = picked.includes(id) ? picked.filter((x) => x !== id) : [...picked, id]
    onChange(next.length ? next : null) // an empty list would mean every website
  }
  return (
    <fieldset>
      <legend className="mb-1.5 text-[13px] font-medium">{t('Websites')}</legend>
      <Segmented
        label={t('Websites')}
        value={some ? 'some' : 'all'}
        onChange={(v) => onChange(v === 'some' ? null : [])}
        options={[
          { value: 'all', label: t('Every protected website') },
          { value: 'some', label: t('Only some') },
        ]}
      />
      {some && (
        <div className="mt-2 grid max-h-44 grid-cols-1 gap-1 overflow-y-auto rounded-lg border border-border p-3 sm:grid-cols-2">
          {sites.map((s) => (
            <Checkbox key={s.id} label={s.domain} checked={picked.includes(s.id)} onChange={() => toggle(s.id)} />
          ))}
        </div>
      )}
    </fieldset>
  )
}

export function SitesCell({ sites, ids }: { sites: SiteWAF[]; ids: string[] }) {
  const t = useT()
  return <span className="text-muted">{ids.length === 0 ? t('All') : ids.map((id) => sites.find((s) => s.id === id)?.domain ?? '?').join(', ')}</span>
}

/** The editor window of one rule. */
export function RuleModal({ title, valid, onClose, onSave, children }: { title: string; valid: boolean; onClose: () => void; onSave: () => Promise<boolean>; children: ReactNode }) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  return (
    <Modal
      open
      size="lg"
      onClose={onClose}
      title={title}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            loading={busy}
            disabled={!valid}
            onClick={async () => {
              setBusy(true)
              if (await onSave()) onClose()
              setBusy(false)
            }}
          >
            {t('Save & apply')}
          </Button>
        </>
      }
    >
      <div className="space-y-5">{children}</div>
    </Modal>
  )
}

export interface AnyRule {
  id: string
  enabled: boolean
  sites: string[]
}

/** Add, change, switch and delete rules of one kind; every change is applied right away. */
export function useRules<T extends AnyRule>(kind: 'regions' | 'custom' | 'limits', rules: T[], jobs: ReturnType<typeof useJob>) {
  const t = useT()
  const confirm = useConfirm()
  const put = (next: T[]) => jobs.run('put', '/waf/global', { [kind]: next })
  return {
    busy: jobs.running('waf.sync'),
    save: (r: T) => put(rules.some((x) => x.id === r.id) ? rules.map((x) => (x.id === r.id ? r : x)) : [...rules, r]),
    remove: async (r: T, name: string) => {
      if (await confirm({ title: t('Delete {name}?', { name }), message: t('The rule stops working at once.'), confirmLabel: t('Delete'), danger: true })) await put(rules.filter((x) => x.id !== r.id))
    },
  }
}

export function RuleActions({ name, onEdit, onCopy, onDelete, disabled }: { name: string; onEdit: () => void; onCopy?: () => void; onDelete: () => void; disabled?: boolean }) {
  const t = useT()
  return (
    <span className="inline-flex items-center gap-1">
      <IconButton label={t('Edit {name}', { name })} onClick={onEdit}>
        <Pencil className="size-4" />
      </IconButton>
      {onCopy && (
        <IconButton label={t('Duplicate {name}', { name })} onClick={onCopy}>
          <Copy className="size-4" />
        </IconButton>
      )}
      <IconButton label={t('Delete {name}', { name })} disabled={disabled} onClick={onDelete}>
        <Trash2 className="size-4" />
      </IconButton>
    </span>
  )
}

export function statusLabel(code: number, t: (s: string) => string) {
  return { 403: '403 Forbidden', 404: '404 Not Found', 503: '503 Service Unavailable', 444: t('444 close without an answer') }[code] ?? String(code)
}

export function StatusSelect({ id, value, onChange }: { id: string; value: number; onChange: (v: number) => void }) {
  const t = useT()
  return (
    <Select id={id} value={String(value)} onChange={(e) => onChange(Number(e.target.value))}>
      {[403, 404, 503, 444].map((c) => (
        <option key={c} value={c}>
          {statusLabel(c, t)}
        </option>
      ))}
    </Select>
  )
}
