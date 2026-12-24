import { useState } from 'react'
import { KeyRound, Plus, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { ago, dateTime } from '../lib/format'
import type { Site } from '../lib/types'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, ConfirmModal, CopyField, EmptyState, Field, IconButton, Input, Modal, Select, useToast } from './ui'
import { DataTable, type Column } from './datatable'
import { tt, useT } from '../lib/i18n'

export interface ApiKey {
  id: string
  user_id: string
  username: string
  name: string
  prefix: string
  scopes: string[]
  site_ids: string[] | null
  allowed_ips: string
  expires_at: number | null
  created_at: number
  last_used_at: number | null
  last_used_ip: string
}

const scopeInfo: { value: string; label: string; hint: string; perm?: string }[] = [
  { value: 'logs.sites', label: 'Website logs', hint: 'Access, error, app and WAF logs of the chosen websites' },
  { value: 'logs.panel', label: 'Panel activity', hint: 'Who did what in KitePanel', perm: 'audit.view' },
  { value: 'logs.ssh', label: 'SSH logins', hint: 'Successful and failed SSH logins', perm: 'logs.server' },
  { value: 'logs.system', label: 'System audit', hint: 'Journal, syslog, auth, kernel, packages, firewall', perm: 'logs.server' },
  { value: 'logs.software', label: 'Software logs', hint: 'Nginx, PHP, databases, Redis and other apps', perm: 'logs.server' },
]

function CreateKey({ onClose, onCreated }: { onClose: () => void; onCreated: (token: string) => void }) {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const sites = useApi<Site[]>('/sites')
  const [name, setName] = useState('')
  const [scopes, setScopes] = useState<string[]>(['logs.sites'])
  const [allSites, setAllSites] = useState(true)
  const [siteIds, setSiteIds] = useState<string[]>([])
  const [ips, setIps] = useState('')
  const [days, setDays] = useState('90')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const toggle = (v: string) => setScopes((s) => (s.includes(v) ? s.filter((x) => x !== v) : [...s, v]))
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await api.post<{ token: string }>('/apikeys', {
        name,
        scopes,
        site_ids: allSites ? null : siteIds,
        allowed_ips: ips,
        expires_days: Number(days),
      })
      onCreated(r.token)
      toast('ok', tt('API key created'))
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
      onClose={onClose}
      title={t('Create API key')}
      description={t('Read-only access to logs for SIEMs, monitoring and scripts. The key is shown once.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!name.trim() || scopes.length === 0} onClick={submit}>
            {t('Create key')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={t('Name')} htmlFor="key-name" hint={t('What uses this key, e.g. Grafana Loki or Wazuh.')}>
          <Input id="key-name" value={name} maxLength={64} onChange={(e) => setName(e.target.value)} />
        </Field>
        <fieldset className="space-y-2">
          <legend className="mb-1 text-[13px] font-medium">{t('Scopes')}</legend>
          {scopeInfo
            .filter((s) => !s.perm || can(s.perm))
            .map((s) => (
              <Checkbox key={s.value} label={tt(s.label)} description={tt(s.hint)} checked={scopes.includes(s.value)} onChange={() => toggle(s.value)} />
            ))}
        </fieldset>
        {scopes.includes('logs.sites') && (
          <fieldset className="space-y-2 rounded-lg border border-border p-3">
            <legend className="px-1 text-[13px] font-medium">{t('Websites')}</legend>
            <Checkbox label={t('All websites I can access')} description={t('Includes websites assigned to you later (admins: every website).')} checked={allSites} onChange={(e) => setAllSites(e.target.checked)} />
            {!allSites && (
              <div className="grid max-h-40 grid-cols-1 gap-1.5 overflow-y-auto pl-6 sm:grid-cols-2">
                {(sites.data ?? []).map((s) => (
                  <Checkbox key={s.id} label={s.domain} checked={siteIds.includes(s.id)} onChange={(e) => setSiteIds((ids) => (e.target.checked ? [...ids, s.id] : ids.filter((x) => x !== s.id)))} />
                ))}
              </div>
            )}
          </fieldset>
        )}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field label={t('Allowed IPs (optional)')} htmlFor="key-ips" hint={t('Comma-separated IPs or CIDRs.')}>
            <Input id="key-ips" className="font-mono text-[13px]" value={ips} placeholder="203.0.113.10, 10.0.0.0/8" onChange={(e) => setIps(e.target.value)} />
          </Field>
          <Field label={t('Expires')} htmlFor="key-exp">
            <Select id="key-exp" value={days} onChange={(e) => setDays(e.target.value)}>
              <option value="30">{t('In 30 days')}</option>
              <option value="90">{t('In 90 days')}</option>
              <option value="365">{t('In 1 year')}</option>
              <option value="0">{t('Never')}</option>
            </Select>
          </Field>
        </div>
      </div>
    </Modal>
  )
}

export function ApiKeys() {
  const tr = useT()
  const toast = useToast()
  const keys = useApi<ApiKey[]>('/apikeys')
  const tls = useApi<{ pin: string; self_signed: boolean }>('/apikeys/pin')
  const [creating, setCreating] = useState(false)
  const [token, setToken] = useState('')
  const [revoke, setRevoke] = useState<ApiKey | null>(null)
  const origin = location.origin
  const now = Date.now() / 1000
  const cols: Column<ApiKey>[] = [
    {
      key: 'name',
      header: 'Name',
      primary: true,
      cell: (k) => (
        <span>
          <span className="font-medium">{k.name}</span> <code className="ml-1 font-mono text-xs text-subtle">{k.prefix}…</code>
        </span>
      ),
    },
    { key: 'owner', header: 'Owner', cell: (k) => <span className="text-muted">{k.username}</span> },
    {
      key: 'scopes',
      header: 'Scopes',
      className: 'max-w-72',
      cell: (k) => (
        <span className="flex flex-wrap gap-1">
          {k.scopes.map((s) => (
            <Badge key={s}>{s.replace('logs.', '').replace('mcp.', 'Claude: ')}</Badge>
          ))}
          {k.scopes.includes('logs.sites') && <span className="text-xs text-subtle">{k.site_ids ? tr('{length} site{v1}', { length: k.site_ids.length, v1: k.site_ids.length === 1 ? '' : 's' }) : tr('all sites')}</span>}
        </span>
      ),
    },
    {
      key: 'expires',
      header: 'Expires',
      cell: (k) => (k.expires_at ? k.expires_at < now ? <Badge tone="danger">{tr('Expired')}</Badge> : <span className="text-muted">{dateTime(k.expires_at)}</span> : <span className="text-muted">{tr('Never')}</span>),
    },
    { key: 'used', header: 'Last used', cell: (k) => <span className="text-muted">{k.last_used_at ? `${ago(k.last_used_at)} · ${k.last_used_ip}` : tr('Never')}</span> },
    {
      key: 'actions',
      header: '',
      align: 'right',
      cell: (k) => (
        <IconButton label={tr('Revoke {name}', { name: k.name })} onClick={() => setRevoke(k)}>
          <Trash2 className="size-4" />
        </IconButton>
      ),
    },
  ]
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={tr('API keys')}
          description={tr('Keys only read logs. They follow their owner: if a user loses access to a website, their keys do too.')}
          actions={
            <Button size="sm" icon={<Plus className="size-4" />} onClick={() => setCreating(true)}>
              {tr('Create key')}
            </Button>
          }
        />
        {keys.error && <div className="p-4"><Alert>{keys.error}</Alert></div>}
        {keys.data && keys.data.length === 0 ? (
          <EmptyState icon={<KeyRound className="size-5" />} title={tr('No API keys yet')} description={tr('Create one to pull logs into another tool.')} />
        ) : (
          <DataTable rows={keys.data ?? []} columns={cols} rowKey={(k) => k.id} loading={keys.loading} />
        )}
      </Card>
      <Card>
        <CardHeader title={tr('Using the API')} description={tr('Send the key in the Authorization header. Responses are JSON, newest first; pass ?before= from the previous page to go back further.')} />
        <div className="space-y-4 p-5 text-[13px]">
          <pre className="overflow-x-auto rounded-lg bg-term p-3 font-mono text-xs leading-relaxed text-term-fg">{`curl ${tls.data?.self_signed && tls.data.pin ? `-k --pinnedpubkey "${tls.data.pin}" ` : ''}-H "Authorization: Bearer kpk_…" "${origin}/api/v1/logs/sites/example.com/access?status=5xx&limit=100"`}</pre>
          {tls.data?.self_signed && tls.data.pin && (
            <div className="space-y-2">
              <p className="text-muted">
                {tr('The panel uses its own (self-signed) certificate. --pinnedpubkey makes curl talk only to this panel; -k then only skips the certificate authority check. Never use -k without the pin: anyone between you and the panel could read the key.')}
              </p>
              <div>
                <div className="mb-1 text-xs font-medium text-muted">{tr('Certificate key pin')}</div>
                <CopyField value={tls.data.pin} />
              </div>
            </div>
          )}
          <div className="relative overflow-x-auto">
            <table className="w-full text-left text-[13px]">
              <thead className="text-xs text-muted uppercase">
                <tr>
                  <th className="py-2 pr-4 font-medium">{tr('Endpoint')}</th>
                  <th className="py-2 pr-4 font-medium">{tr('Scope')}</th>
                  <th className="py-2 font-medium">{tr('Filters')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {[
                  ['/api/v1/me', '-', 'Key name, scopes and websites'],
                  ['/api/v1/logs/sites', 'logs.sites', 'Websites and their logs'],
                  ['/api/v1/logs/sites/{domain}/{access|error|app|waf}', 'logs.sites', 'q, ip, status, method, since, before, limit'],
                  ['/api/v1/logs/panel', 'logs.panel', 'q, user, action, since, until, page, limit'],
                  ['/api/v1/logs/ssh', 'logs.ssh', 'status=success|failed, ip, since, before, limit'],
                  ['/api/v1/logs/system[/{source}]', 'logs.system', 'q, level, before, limit'],
                  ['/api/v1/logs/software[/{app}/{version}[/{source}]]', 'logs.software', 'q, level, before, limit'],
                ].map(([e, s, f]) => (
                  <tr key={e}>
                    <td className="py-2 pr-4 font-mono text-xs whitespace-nowrap">GET {e}</td>
                    <td className="py-2 pr-4 whitespace-nowrap text-muted">{s}</td>
                    <td className="py-2 text-muted">{tt(f)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="text-muted">{tr('Limit: 120 requests per minute per key. Repeated invalid keys from one IP are blocked for 15 minutes.')}</p>
        </div>
      </Card>
      {creating && (
        <CreateKey
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false)
            setToken(t)
            keys.reload()
          }}
        />
      )}
      <Modal
        open={!!token}
        onClose={() => setToken('')}
        title={tr('Copy your API key')}
        description={tr('It will not be shown again. Store it in your tool\'s secret store.')}
        footer={<Button onClick={() => setToken('')}>{tr('Done')}</Button>}
      >
        <CopyField value={token} />
      </Modal>
      <ConfirmModal
        open={!!revoke}
        title={tr('Revoke {name}?', { name: revoke?.name })}
        message={tr('Anything using this key stops working immediately.')}
        confirmLabel={tr('Revoke key')}
        danger
        onClose={() => setRevoke(null)}
        onConfirm={async () => {
          try {
            await api.del(`/apikeys/${revoke!.id}`)
            keys.reload()
            toast('ok', tr('API key revoked'))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
    </div>
  )
}
