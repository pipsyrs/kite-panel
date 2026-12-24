import { useState } from 'react'
import { Bot, Copy, Download, ExternalLink, Plus, Unplug } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { claudeCommand, claudeInstallLink, claudeStatus, connectionState, type ClaudeState } from '../lib/claude'
import { ago, dateTime } from '../lib/format'
import { useApi, usePollWhile } from '../lib/hooks'
import { tt, useT } from '../lib/i18n'
import type { ApiKey } from './apikeys'
import { Alert, Badge, Button, buttonClass, ConfirmModal, CopyField, cx, Field, IconButton, Input, Modal, Segmented, Select, useCopy, useToast } from './ui'

interface McpInfo {
  connections: ApiKey[]
  path: string
  self_signed: boolean
}

type App = 'code' | 'web'

const mcpUrl = (info: McpInfo) => location.origin + info.path
const command = (info: McpInfo, token: string) => claudeCommand(mcpUrl(info), token, location.hostname)
const installLink = (info: McpInfo) => claudeInstallLink(mcpUrl(info), location.hostname)
/** claude.ai connects from the internet: port 443 and a trusted certificate. */
const webReady = (info: McpInfo) => location.protocol === 'https:' && location.port === '' && !info.self_signed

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
  usePollWhile(true, info.reload, open ? 3000 : 60_000)
  const label = t('Claude: {status}', { status: info.data ? t(states[state].label) : '…' })
  return (
    <>
      <IconButton label={label} aria-haspopup="dialog" onClick={() => setOpen(true)} className="relative">
        <Bot className="size-5" />
        <span className={cx('absolute right-1.5 bottom-1.5 size-2.5 rounded-full border-2 border-surface', states[state].dot)} aria-hidden />
      </IconButton>
      {open && <ClaudeDialog info={info.data} error={info.error} reload={info.reload} onClose={() => setOpen(false)} />}
    </>
  )
}

function ClaudeDialog({ info, error, reload, onClose }: { info: McpInfo | null; error: string | null; reload: () => void; onClose: () => void }) {
  const t = useT()
  const toast = useToast()
  const [adding, setAdding] = useState(false)
  const [created, setCreated] = useState<{ id: string; token: string; app: App } | null>(null)
  const [remove, setRemove] = useState<ApiKey | null>(null)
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
          <Steps info={info} token={created.token} start={created.app} connected={!!fresh?.last_used_at} />
        ) : form ? (
          <ConnectForm
            info={info}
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
                      <IconButton label={t('Disconnect {name}', { name: c.name })} onClick={() => setRemove(c)}>
                        <Unplug className="size-4" />
                      </IconButton>
                    </li>
                  )
                })}
              </ul>
              <Button variant="secondary" size="sm" icon={<Plus className="size-4" />} onClick={() => setAdding(true)}>
                {t('Add connection')}
              </Button>
            </div>
          )
        )}
      </Modal>
      <ConfirmModal
        open={!!remove}
        title={t('Disconnect {name}?', { name: remove?.name })}
        message={t('Claude loses access to this server immediately. You can connect it again at any time.')}
        confirmLabel={t('Disconnect')}
        danger
        onClose={() => setRemove(null)}
        onConfirm={async () => {
          try {
            await api.del(`/apikeys/${remove!.id}`)
            reload()
            toast('ok', tt('Claude disconnected'))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
    </>
  )
}

function ConnectForm({ info, onCancel, onCreated }: { info: McpInfo; onCancel?: () => void; onCreated: (c: { id: string; token: string; app: App }) => void }) {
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
      {!web && <p className="text-xs text-muted">{t('claude.ai connects over the internet and needs the panel on port 443 with a trusted certificate (a domain name with SSL). This panel is not set up that way, so use Claude Code.')}</p>}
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
  )
}

function Steps({ info, token, start, connected }: { info: McpInfo; token: string; start: App; connected: boolean }) {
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
          {info.self_signed && (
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
      ) : (
        <>
          {!webReady(info) && <Alert tone="warn">{t('claude.ai connects over the internet and needs the panel on port 443 with a trusted certificate (a domain name with SSL). This panel is not set up that way, so use Claude Code.')}</Alert>}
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
