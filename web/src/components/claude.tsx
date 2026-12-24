import { useState } from 'react'
import { Bot, Copy, Download, ExternalLink, Globe, Loader2, Plus, Trash2, Unplug } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { claudeCommand, claudeInstallLink, claudeStatus, connectionState, suggestDomain, type AgentCall, type ClaudeState } from '../lib/claude'
import { ago, dateTime } from '../lib/format'
import { useApi, usePollWhile } from '../lib/hooks'
import { tt, useT } from '../lib/i18n'
import { AgentFrame, AgentHistory, useAgent } from './agent'
import type { ApiKey } from './apikeys'
import { Alert, Badge, Button, buttonClass, ConfirmModal, CopyField, cx, Field, IconButton, Input, Modal, Segmented, Select, useCopy, useToast } from './ui'

interface McpInfo {
  connections: ApiKey[]
  path: string
  self_signed: boolean
  /** The website that passes /mcp on for claude.ai. */
  public: { domain: string; url: string; state: 'preparing' | 'ready' | 'failed' | 'removing'; error: string; own: boolean; ssl_expires_at: number | null } | null
  activity: AgentCall[]
  /** The server's clock, in milliseconds. */
  now: number
}

/** What it takes to cut a connection off. */
type Connection = Pick<ApiKey, 'id' | 'name'>

type App = 'code' | 'web'

/** Where Claude connects: the website set up for it, else the panel itself. */
const endpoint = (info: McpInfo) =>
  info.public?.state === 'ready' ? { url: info.public.url, host: info.public.domain, trusted: true } : { url: location.origin + info.path, host: location.hostname, trusted: !info.self_signed }
/** The name stays that of the panel, so a new address does not look like another server. */
const command = (info: McpInfo, token: string) => claudeCommand(endpoint(info).url, token, location.hostname)
const installLink = (info: McpInfo) => claudeInstallLink(endpoint(info).url, endpoint(info).host)
/** claude.ai connects from the internet: port 443 and a trusted certificate. */
const webReady = (info: McpInfo) => info.public?.state === 'ready' || (location.protocol === 'https:' && location.port === '' && !info.self_signed)

const states: Record<ClaudeState, { label: string; dot: string; tone: 'ok' | 'warn' | 'danger' | 'neutral' }> = {
  none: { label: 'Not connected', dot: 'bg-subtle', tone: 'neutral' },
  waiting: { label: 'Waiting for Claude', dot: 'bg-warn', tone: 'warn' },
  connected: { label: 'Connected', dot: 'bg-ok', tone: 'ok' },
  expired: { label: 'Expired', dot: 'bg-danger', tone: 'danger' },
}

const levels: Record<string, { label: string; hint: string }> = {
  read: { label: 'Read only', hint: 'Claude sees status, logs, websites and files, and changes nothing.' },
  manage: { label: 'Manage', hint: 'Claude also creates and changes websites, databases, cron jobs, files, software and backups. It cannot use the delete tools.' },
  full: { label: 'Full access', hint: 'Claude can also delete websites, databases, files and software. Deleted data is only in your backups.' },
}

/** Top bar button: whether Claude is connected, and the dialog to connect it (MCP). */
export function ClaudeMenu() {
  const { can } = useAuth()
  return can('apikeys.manage') ? <ClaudeButton /> : null
}

function ClaudeButton() {
  const t = useT()
  const info = useApi<McpInfo>('/mcp')
  const [open, setOpen] = useState(false)
  const state = claudeStatus(info.data?.connections ?? [], Date.now() / 1000)
  const agent = useAgent(info.data?.activity, info.data?.now, info.reload)
  const [remove, setRemove] = useState<Connection | null>(null)
  usePollWhile(true, info.reload, open ? 3000 : agent.work ? 10_000 : 60_000)
  const label = t('Claude: {status}', { status: info.data ? t(states[state].label) : '…' })
  return (
    <>
      <IconButton label={label} aria-haspopup="dialog" onClick={() => setOpen(true)} className="relative">
        <Bot className={cx('size-5', agent.work && 'animate-pulse text-primary-text')} />
        <span className={cx('absolute right-1.5 bottom-1.5 size-2.5 rounded-full border-2 border-surface', states[state].dot)} aria-hidden />
      </IconButton>
      {open && <ClaudeDialog info={info.data} error={info.error} reload={info.reload} agent={agent} onRemove={setRemove} onClose={() => setOpen(false)} />}
      {agent.work && <AgentFrame work={agent.work} onStop={() => setRemove({ id: agent.work!.key_id, name: agent.work!.connection })} />}
      <DisconnectModal connection={remove} reload={info.reload} onClose={() => setRemove(null)} />
    </>
  )
}

interface DialogProps {
  info: McpInfo | null
  error: string | null
  reload: () => void
  agent: ReturnType<typeof useAgent>
  onRemove: (c: Connection) => void
  onClose: () => void
}

function ClaudeDialog({ info, error, reload, agent, onRemove, onClose }: DialogProps) {
  const t = useT()
  const [adding, setAdding] = useState(false)
  const [created, setCreated] = useState<{ id: string; token: string; app: App } | null>(null)
  const list = info?.connections ?? []
  const now = Date.now() / 1000
  const form = !!info && !created && (adding || list.length === 0)
  const fresh = list.find((c) => c.id === created?.id)

  return (
    <>
      <Modal
        open
        onClose={onClose}
        size="lg"
        title={t('Connect to Claude')}
        description={t('Claude can then manage this server for you: ask it in your own words.')}
        footer={
          created ? (
            <Button
              onClick={() => {
                setCreated(null)
                setAdding(false)
              }}
            >
              {t('Done')}
            </Button>
          ) : undefined
        }
      >
        {error && <Alert>{error}</Alert>}
        {created && info ? (
          <Steps info={info} reload={reload} token={created.token} start={created.app} connected={!!fresh?.last_used_at} />
        ) : form ? (
          <ConnectForm
            info={info}
            reload={reload}
            onCancel={list.length > 0 ? () => setAdding(false) : undefined}
            onCreated={(c) => {
              setCreated(c)
              reload()
            }}
          />
        ) : (
          list.length > 0 && (
            <div className="space-y-4">
              <ul className="divide-y divide-border rounded-lg border border-border">
                {list.map((c) => {
                  const s = states[connectionState(c, now)]
                  return (
                    <li key={c.id} className="flex items-center gap-3 p-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-medium break-all">{c.name}</span>
                          <Badge tone={s.tone}>{t(s.label)}</Badge>
                          <Badge>{t(levels[c.scopes[0].replace('mcp.', '')]?.label ?? '')}</Badge>
                        </div>
                        <p className="mt-1 text-xs text-muted">
                          {c.last_used_at ? t('Last used {when} from {ip}', { when: ago(c.last_used_at), ip: c.last_used_ip }) : t('Not used yet')}
                          {c.expires_at && ` · ${t('Expires {when}', { when: dateTime(c.expires_at) })}`}
                        </p>
                      </div>
                      <IconButton label={t('Disconnect {name}', { name: c.name })} onClick={() => onRemove(c)}>
                        <Unplug className="size-4" />
                      </IconButton>
                    </li>
                  )
                })}
              </ul>
              <Button variant="secondary" size="sm" icon={<Plus className="size-4" />} onClick={() => setAdding(true)}>
                {t('Add connection')}
              </Button>
              <PublicSetup info={info!} reload={reload} />
              <AgentHistory calls={agent.calls} skew={agent.skew} />
            </div>
          )
        )}
      </Modal>
    </>
  )
}

function DisconnectModal({ connection, reload, onClose }: { connection: Connection | null; reload: () => void; onClose: () => void }) {
  const t = useT()
  const toast = useToast()
  return (
    <ConfirmModal
      open={!!connection}
      title={t('Disconnect {name}?', { name: connection?.name })}
      message={t('Claude loses access to this server immediately. Tasks already running on the server are finished. You can connect it again at any time with a new key.')}
      confirmLabel={t('Disconnect')}
      danger
      onClose={onClose}
      onConfirm={async () => {
        try {
          await api.del(`/apikeys/${connection!.id}`)
          reload()
          toast('ok', tt('Claude disconnected'))
        } catch (e) {
          toast('danger', errorMessage(e))
        }
      }}
    />
  )
}

function ConnectForm({ info, reload, onCancel, onCreated }: { info: McpInfo; reload: () => void; onCancel?: () => void; onCreated: (c: { id: string; token: string; app: App }) => void }) {
  const t = useT()
  const { copy } = useCopy()
  const [name, setName] = useState('Claude')
  const [access, setAccess] = useState('manage')
  const [ips, setIps] = useState('')
  const [days, setDays] = useState('90')
  const [busy, setBusy] = useState<App | null>(null)
  const [error, setError] = useState('')
  const web = webReady(info)
  // One click: the connection, its key on the clipboard, and Claude open with the address filled in.
  const connect = async (app: App) => {
    setBusy(app)
    setError('')
    try {
      const r = await api.post<{ connection: ApiKey; token: string }>('/mcp/connections', { name, access, allowed_ips: ips, expires_days: Number(days) })
      onCreated({ id: r.connection.id, token: r.token, app })
      await copy(app === 'web' ? r.token : command(info, r.token))
      if (app === 'web') {
        const w = window.open(installLink(info), '_blank') // blocked: the steps have the same link
        if (w) w.opener = null
      }
    } catch (e) {
      setError(errorMessage(e))
      setBusy(null)
    }
  }
  return (
    <div className="space-y-5">
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          void connect(web ? 'web' : 'code')
        }}
      >
        {error && <Alert>{error}</Alert>}
        <div>
          <div className="mb-1.5 text-[13px] font-medium">{t('What Claude may do')}</div>
          <Segmented label="What Claude may do" value={access} onChange={setAccess} options={Object.entries(levels).map(([value, l]) => ({ value, label: l.label }))} />
          <p className="mt-1.5 text-xs text-muted">{t(levels[access].hint)}</p>
          <p className="mt-1 text-xs text-muted">{t('Never more than your own role allows. Users, panel settings, the terminal and restoring backups stay in the panel.')}</p>
        </div>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field label={t('Name')} htmlFor="claude-name" hint={t('Shown in the activity log.')}>
            <Input id="claude-name" value={name} maxLength={64} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label={t('Expires')} htmlFor="claude-exp">
            <Select id="claude-exp" value={days} onChange={(e) => setDays(e.target.value)}>
              <option value="30">{t('In 30 days')}</option>
              <option value="90">{t('In 90 days')}</option>
              <option value="365">{t('In 1 year')}</option>
              <option value="0">{t('Never')}</option>
            </Select>
          </Field>
        </div>
        <Field label={t('Allowed IPs (optional)')} htmlFor="claude-ips" hint={t('For Claude Code: the address of your computer. Leave empty for claude.ai, which connects from Anthropic.')}>
          <Input id="claude-ips" className="font-mono text-[13px]" value={ips} placeholder="203.0.113.10, 10.0.0.0/8" onChange={(e) => setIps(e.target.value)} />
        </Field>
        <div className="flex flex-wrap justify-end gap-2">
          {onCancel && (
            <Button type="button" variant="secondary" onClick={onCancel}>
              {t('Cancel')}
            </Button>
          )}
          <Button type={web ? 'button' : 'submit'} variant={web ? 'secondary' : 'primary'} icon={<Copy className="size-4" />} loading={busy === 'code'} disabled={!name.trim() || !!busy} onClick={web ? () => void connect('code') : undefined}>
            {t('Connect Claude Code')}
          </Button>
          {web && (
            <Button type="submit" icon={<ExternalLink className="size-4" />} loading={busy === 'web'} disabled={!name.trim() || !!busy}>
              {t('Connect claude.ai')}
            </Button>
          )}
        </div>
      </form>
      <PublicSetup info={info} reload={reload} />
    </div>
  )
}

/** Makes the panel reachable for claude.ai: a name, its certificate and the way to /mcp. */
function PublicSetup({ info, reload }: { info: McpInfo; reload: () => void }) {
  const t = useT()
  const { can } = useAuth()
  const [domain, setDomain] = useState(info.public?.domain ?? suggestDomain(location.hostname, info.self_signed))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [removing, setRemoving] = useState(false)
  const preparing = info.public?.state === 'preparing'
  const problem = error || (info.public?.state === 'failed' ? info.public.error : '')
  const setup = async () => {
    setBusy(true)
    setError('')
    try {
      await api.post('/mcp/domain', { domain })
      reload()
    } catch (e) {
      setError(errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  if (!info.public && webReady(info)) return null // the panel itself can be reached
  return (
    <section className="space-y-3 rounded-lg border border-border p-4" aria-label={t('Set up for claude.ai')}>
      <div>
        <h3 className="text-[13px] font-medium">{t('claude.ai, desktop and mobile')}</h3>
        <p className="mt-1 text-xs text-muted">{t('claude.ai only connects to port 443 with a trusted certificate. KitePanel can set that up: a small website that passes on nothing but the connection to Claude.')}</p>
      </div>
      {info.public?.state === 'ready' ? (
        <div className="flex flex-wrap items-center gap-2 text-[13px]">
          <Badge tone="ok">{t('Ready')}</Badge>
          <span className="min-w-0 font-mono break-all">{info.public.domain}</span>
          {info.public.ssl_expires_at && <span className="text-xs text-muted">{t('Certificate until {when}, renews by itself', { when: dateTime(info.public.ssl_expires_at) })}</span>}
        </div>
      ) : info.public?.state === 'removing' ? (
        <p className="flex items-center gap-2 text-[13px]" role="status">
          <Loader2 className="size-4 animate-spin text-primary" aria-hidden /> {t('Removing {domain}…', { domain: info.public.domain })}
        </p>
      ) : !can('terminal') ? (
        <p className="text-xs text-muted">{t('Ask an administrator to set this up.')}</p>
      ) : preparing ? (
        <p className="flex items-center gap-2 text-[13px]" role="status">
          <Loader2 className="size-4 animate-spin text-primary" aria-hidden /> {t('Setting up {domain}. This takes about a minute.', { domain: info.public!.domain })}
        </p>
      ) : (
        <>
          {problem && <Alert>{tt(problem)}</Alert>}
          <form
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault()
              void setup()
            }}
          >
            <Field label={t('Domain')} htmlFor="claude-domain" hint={t('It must point to this server, and ports 80 and 443 must be open. Your own subdomain is the safest choice.')}>
              <Input id="claude-domain" className="font-mono text-[13px]" value={domain} placeholder="claude.example.com" spellCheck={false} autoCapitalize="none" onChange={(e) => setDomain(e.target.value.trim())} />
            </Field>
            {domain.endsWith('.sslip.io') && <p className="text-xs text-muted">{t('sslip.io is a free service of others that turns your IP address into a name. Whoever runs it decides where the name points, and your access key is sent there.')}</p>}
            <Button type="submit" variant="secondary" icon={<Globe className="size-4" />} loading={busy} disabled={!domain}>
              {t('Set up for claude.ai')}
            </Button>
          </form>
        </>
      )}
      {error && info.public?.state === 'ready' && <Alert>{tt(error)}</Alert>}
      {can('terminal') && info.public && (info.public.state === 'ready' || info.public.state === 'failed') && (
        <Button variant="secondary" size="sm" icon={<Trash2 className="size-4" />} onClick={() => setRemoving(true)}>
          {t('Remove address')}
        </Button>
      )}
      <ConfirmModal
        open={removing}
        title={t('Remove {domain}?', { domain: info.public?.domain })}
        message={
          info.public?.own
            ? t('claude.ai can no longer connect through this address. Its certificate and its folder on the server are deleted.')
            : t('claude.ai can no longer connect through this address. The website itself stays as it is.')
        }
        confirmLabel={t('Remove')}
        danger
        onClose={() => setRemoving(false)}
        onConfirm={async () => {
          setError('')
          try {
            await api.del('/mcp/domain')
            reload()
          } catch (e) {
            setError(errorMessage(e))
          }
        }}
      />
    </section>
  )
}

function Steps({ info, reload, token, start, connected }: { info: McpInfo; reload: () => void; token: string; start: App; connected: boolean }) {
  const t = useT()
  const [app, setApp] = useState<App>(start)
  return (
    <div className="space-y-4">
      <div role="status">
        {connected ? <Alert tone="ok">{t('Claude is connected. Ask it, for example: "Check the health of my server."')}</Alert> : <Alert tone="info">{t('Waiting for Claude. Follow the steps below; the access key in them is shown only now.')}</Alert>}
      </div>
      <Segmented
        label="Claude app"
        value={app}
        onChange={setApp}
        options={[
          { value: 'code', label: 'Claude Code' },
          { value: 'web', label: 'claude.ai, desktop and mobile' },
        ]}
      />
      {app === 'code' ? (
        <ol className="list-decimal space-y-4 pl-5 text-[13px]">
          {!endpoint(info).trusted && (
            <li className="space-y-2">
              <p>{t("This panel uses its own certificate. Download it and tell Claude Code to trust it (add the line to your shell profile to keep it):")}</p>
              <a href="/api/mcp/certificate" download className={buttonClass('secondary', 'sm')}>
                <Download className="size-4" />
                {t('Download certificate')}
              </a>
              <CopyField value={'export NODE_EXTRA_CA_CERTS="$HOME/Downloads/kitepanel.crt"'} multiline />
            </li>
          )}
          <li className="space-y-2">
            <p>{t('Paste this in the terminal of your computer and press Enter:')}</p>
            <CopyField value={command(info, token)} multiline />
          </li>
          <li>{t('Start Claude Code and ask it something about your server.')}</li>
        </ol>
      ) : !webReady(info) ? (
        <PublicSetup info={info} reload={reload} />
      ) : (
        <>
          <ol className="list-decimal space-y-4 pl-5 text-[13px]">
            <li className="space-y-2">
              <p>{t('Open Claude. The name and address of this panel are already filled in: check them and continue.')}</p>
              <a href={installLink(info)} target="_blank" rel="noreferrer" className={buttonClass('secondary', 'sm')}>
                <ExternalLink className="size-4" />
                {t('Open Claude')}
              </a>
            </li>
            <li className="space-y-2">
              <p>{t('Choose API key as the sign-in, sent as Authorization: Bearer, and paste this key:')}</p>
              <CopyField value={token} />
            </li>
          </ol>
          <p className="text-xs text-muted">{t('On Team and Enterprise plans everyone who may use the connector shares this key.')}</p>
        </>
      )}
    </div>
  )
}
