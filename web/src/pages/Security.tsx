import { useCallback, useState } from 'react'
import { useSearchParams } from 'react-router'
import { CheckCircle2, Info, Plus, Trash2, TriangleAlert } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle, useSavedForm } from '../lib/hooks'
import { jobDone, useLive } from '../lib/live'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job } from '../lib/types'
import { useOpenJobs } from '../components/jobs'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, ConfirmModal, Field, IconButton, Input, LiveStamp, Loading, Modal, PageHeader, Select, Tabs, cx, useToast } from '../components/ui'
import { DataTable, type Column } from '../components/datatable'
import { tt, useT } from '../lib/i18n'

interface UFWRule {
  number: number
  to: string
  action: string
  from: string
  comment?: string
  v6: boolean
  text: string
}
interface SSH {
  port: number
  permit_root_login: 'no' | 'prohibit-password' | 'yes'
  password_auth: boolean
  max_auth_tries: number
  pubkey_auth: boolean
  socket: boolean
  managed: boolean
}
interface JailCfg {
  enabled: boolean
  max_retry: number
  find_time: number
  ban_time: number
}
interface Jail {
  name: string
  current_failed: number
  total_failed: number
  current_banned: number
  total_banned: number
  banned: string[]
}
interface Listener {
  proto: string
  address: string
  port: number
  process: string
  public: boolean
}
interface Overview {
  panel_port: number
  status: {
    ufw: { installed: boolean; active: boolean; incoming: string; outgoing: string; rules: UFWRule[] }
    ssh: SSH
    fail2ban: { installed: boolean; running: boolean; no_block?: boolean; jails: Jail[]; ssh_jail?: JailCfg }
    listeners: Listener[]
    pending_updates: number
    unattended: boolean
    reboot_required: boolean
  }
}

type Tab = 'overview' | 'firewall' | 'ssh' | 'fail2ban'

// Ports that should never be reachable from the internet.
const privatePorts: Record<number, string> = { 3306: 'MySQL/MariaDB', 5432: 'PostgreSQL', 6379: 'Redis', 11211: 'Memcached', 27017: 'MongoDB', 9000: 'PHP-FPM' }

interface Check {
  ok: boolean
  level: 'high' | 'medium' | 'low'
  title: string
  hint: string
  tab?: Tab
}

function checks(o: Overview['status']): Check[] {
  const exposed = o.listeners.filter((l) => l.public && privatePorts[l.port])
  const sshJail = o.fail2ban.jails.some((j) => j.name === 'sshd')
  return [
    { ok: o.ufw.active, level: 'high', title: tt('Firewall is on'), hint: o.ufw.installed ? tt('Turn on UFW so only the ports you allow are reachable.') : tt('Install UFW from the App Store, then turn it on.'), tab: 'firewall' },
    { ok: !o.ufw.active || o.ufw.incoming !== 'allow', level: 'high', title: tt('Incoming traffic is denied by default'), hint: tt('Set the default incoming policy to deny.'), tab: 'firewall' },
    { ok: exposed.length === 0 || o.ufw.active, level: 'high', title: tt('Databases are not exposed'), hint: tt('{list} listen on a public address. Bind them to 127.0.0.1 or block them in the firewall.', { list: exposed.map((l) => `${privatePorts[l.port]} (:${l.port})`).join(', ') }) },
    { ok: o.ssh.permit_root_login !== 'yes', level: 'high', title: tt('Root cannot log in with a password'), hint: tt('Set root login to “keys only” or “no”.'), tab: 'ssh' },
    { ok: !o.ssh.password_auth, level: 'medium', title: tt('SSH uses keys, not passwords'), hint: tt('Add an SSH key, then turn off password logins.'), tab: 'ssh' },
    { ok: o.fail2ban.running && sshJail && !o.fail2ban.no_block, level: 'medium', title: tt('Brute-force protection is active'), hint: o.fail2ban.no_block ? tt(noBlockHint) : o.fail2ban.installed ? tt('Enable the Fail2ban SSH jail.') : tt('Install Fail2ban from the App Store.'), tab: 'fail2ban' },
    { ok: o.ssh.max_auth_tries <= 4, level: 'low', title: tt('Few SSH attempts per connection'), hint: tt('Lower “max auth tries” to 3 or 4.'), tab: 'ssh' },
    { ok: o.unattended, level: 'medium', title: tt('Security updates install automatically'), hint: tt('Install the unattended-upgrades package.') },
    { ok: o.pending_updates === 0, level: 'low', title: tt('Packages are up to date'), hint: tt(o.pending_updates === 1 ? '1 package update waiting. Run apt upgrade in the Terminal.' : '{n} package updates waiting. Run apt upgrade in the Terminal.', { n: o.pending_updates }) },
    { ok: !o.reboot_required, level: 'low', title: tt('No reboot pending'), hint: tt('Updates are waiting for a reboot (usually a new kernel).') },
  ]
}

const noBlockHint = 'Fail2ban counts failed logins but cannot block anyone: the firewall program it uses is missing. Save the SSH jail to install it.'

const weight = { high: 3, medium: 2, low: 1 }

function useSecurityJobs(onDone: () => void) {
  const t = useT()
  const toast = useToast()
  const [ids] = useState(() => new Set<string>())
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type !== 'job.done') return
        const j = e.data as Job
        if (!ids.delete(j.id)) return
        toast(j.status === 'success' ? 'ok' : 'danger', j.status === 'success' ? t('Applied') : j.error || t('The change failed. See Activity.'))
        onDone()
      },
      [ids, onDone, toast],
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

function OverviewTab({ o, go }: { o: Overview['status']; go: (t: Tab) => void }) {
  const tr = useT()
  const list = checks(o)
  const total = list.reduce((s, c) => s + weight[c.level], 0)
  const score = Math.round((list.reduce((s, c) => s + (c.ok ? weight[c.level] : 0), 0) / total) * 100)
  const tone = score >= 85 ? 'text-ok' : score >= 60 ? 'text-warn' : 'text-danger'
  const cols: Column<Listener>[] = [
    { key: 'port', header: 'Port', primary: true, cell: (l) => <span className="font-mono text-[13px]">{l.port}/{l.proto}</span> },
    { key: 'proc', header: 'Process', cell: (l) => <span>{l.process || '-'}</span> },
    { key: 'addr', header: 'Address', cell: (l) => <span className="font-mono text-xs text-muted">{l.address}</span> },
    {
      key: 'exp',
      header: 'Reachable',
      cell: (l) => (l.public ? <Badge tone={privatePorts[l.port] ? 'danger' : 'neutral'}>{privatePorts[l.port] ? tr('Public: should be private') : tr('Public')}</Badge> : <Badge tone="ok">{tr('Local only')}</Badge>),
    },
  ]
  return (
    <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <Card>
        <div className="flex items-center gap-5 border-b border-border p-5">
          <div className={cx('text-5xl font-semibold tabular-nums', tone)}>{score}</div>
          <div>
            <div className="font-medium">{tr('Security score')}</div>
            <p className="text-[13px] text-muted">
              {list.filter((c) => !c.ok).length === 0 ? tr('Everything we check looks good.') : tr('{length} thing{v1} to improve.', { length: list.filter((c) => !c.ok).length, v1: list.filter((c) => !c.ok).length === 1 ? '' : 's' })}
            </p>
          </div>
        </div>
        <ul className="divide-y divide-border">
          {[...list]
            .sort((a, b) => Number(a.ok) - Number(b.ok) || weight[b.level] - weight[a.level])
            .map((c) => (
              <li key={c.title} className="flex items-start gap-3 px-5 py-3">
                {c.ok ? (
                  <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-label={tr('Passed')} />
                ) : c.level === 'low' ? (
                  <Info className="mt-0.5 size-4 shrink-0 text-muted" aria-label={tr('Suggestion')} />
                ) : (
                  <TriangleAlert className={cx('mt-0.5 size-4 shrink-0', c.level === 'high' ? 'text-danger' : 'text-warn')} aria-label={c.level === 'high' ? tr('Important') : tr('Recommended')} />
                )}
                <div className="min-w-0 flex-1">
                  <div className="text-sm">{c.title}</div>
                  {!c.ok && <p className="text-[13px] text-muted">{c.hint}</p>}
                </div>
                {!c.ok && c.tab && (
                  <Button size="sm" variant="ghost" onClick={() => go(c.tab!)}>
                    {tr('Fix')}
                  </Button>
                )}
              </li>
            ))}
        </ul>
      </Card>
      <Card>
        <CardHeader title={tr('Listening ports')} description={tr('Services accepting connections on this server.')} />
        <DataTable rows={o.listeners} columns={cols} rowKey={(l) => `${l.proto}${l.port}${l.address}`} dense empty={tr('Could not read listening ports.')} />
      </Card>
    </div>
  )
}

function FirewallTab({ o, panelPort, jobs: { run, running } }: { o: Overview['status']; panelPort: number; jobs: ReturnType<typeof useSecurityJobs> }) {
  const t = useT()
  const ufw = o.ufw
  const [adding, setAdding] = useState(false)
  const [del, setDel] = useState<UFWRule | null>(null)
  const [toggle, setToggle] = useState(false)
  const applying = running('security.job')
  const cols: Column<UFWRule>[] = [
    { key: 'n', header: '#', cell: (r) => <span className="text-muted tabular-nums">{r.number}</span> },
    { key: 'to', header: 'Port', primary: true, cell: (r) => <span className="font-mono text-[13px]">{r.to}</span> },
    { key: 'action', header: 'Action', cell: (r) => <Badge tone={r.action.startsWith('ALLOW') ? 'ok' : r.action.startsWith('LIMIT') ? 'warn' : 'danger'}>{r.action}</Badge> },
    { key: 'from', header: 'From', cell: (r) => <span className="font-mono text-xs">{r.from}</span> },
    { key: 'comment', header: 'Note', cell: (r) => <span className="text-muted">{r.comment || '-'}</span> },
    {
      key: 'actions',
      header: <span className="sr-only">{t('Actions')}</span>,
      align: 'right',
      cell: (r) => (
        <IconButton label={t('Delete rule {number}', { number: r.number })} disabled={applying} onClick={() => setDel(r)}>
          <Trash2 className="size-4" />
        </IconButton>
      ),
    },
  ]
  if (!ufw.installed) return <Alert tone="warn">{t('UFW is not installed. Install it from the App Store.')}</Alert>
  return (
    <div className="space-y-6">
      <Card className="flex flex-wrap items-end gap-4 p-5">
        <div className="w-full min-w-0 lg:w-auto lg:flex-1">
          <div className="flex items-center gap-2 font-medium">
            {t('Firewall')} {ufw.active ? <Badge tone="ok">{t('On')}</Badge> : <Badge tone="danger">{t('Off')}</Badge>}
          </div>
          <p className="text-[13px] text-muted">
            {t('Ports {port} (SSH) and {panelPort} (panel) are always allowed before the firewall turns on, so you cannot lock yourself out.', { port: o.ssh.port, panelPort })}
          </p>
        </div>
        <Field label={t('Incoming by default')} htmlFor="fw-in">
          <Select id="fw-in" className="w-40" value={ufw.incoming || 'deny'} disabled={applying} onChange={(e) => run('put', '/security/firewall/default', { incoming: e.target.value })}>
            <option value="deny">{t('Deny')}</option>
            <option value="reject">{t('Reject')}</option>
            <option value="allow">{t('Allow')}</option>
          </Select>
        </Field>
        <Button variant={ufw.active ? 'secondary' : 'primary'} loading={running('security.job', { op: 'ufw_enable' }) || running('security.job', { op: 'ufw_disable' })} disabled={applying} onClick={() => setToggle(true)}>
          {ufw.active ? t('Turn off') : t('Turn on')}
        </Button>
      </Card>
      <Card>
        <CardHeader
          title={t('Rules')}
          description={t('Matched top to bottom; the first match wins.')}
          actions={
            <Button size="sm" icon={<Plus className="size-4" />} loading={running('security.job', { op: 'ufw_add' })} disabled={applying} onClick={() => setAdding(true)}>
              {t('Add rule')}
            </Button>
          }
        />
        <DataTable rows={ufw.rules} columns={cols} rowKey={(r) => r.number} dense empty={t('No rules yet.')} />
      </Card>
      {adding && <AddRule onClose={() => setAdding(false)} onAdd={async (r) => (await run('post', '/security/firewall/rules', r)) && setAdding(false)} />}
      <ConfirmModal
        open={!!del}
        title={t('Delete rule {number}?', { number: del?.number })}
        message={<code className="font-mono text-xs break-all">{del?.text}</code>}
        confirmLabel={t('Delete rule')}
        danger
        onClose={() => setDel(null)}
        onConfirm={() => (del ? run('post', '/security/firewall/rules/delete', { number: del.number, expect: del.text }).then(() => undefined) : undefined)}
      />
      <ConfirmModal
        open={toggle}
        title={ufw.active ? t('Turn off the firewall?') : t('Turn on the firewall?')}
        message={ufw.active ? t('Every port of every service becomes reachable from the internet.') : t('Only the rules below plus SSH ({port}) and the panel ({panelPort}) will be reachable.', { port: o.ssh.port, panelPort })}
        confirmLabel={ufw.active ? t('Turn off') : t('Turn on')}
        danger={ufw.active}
        onClose={() => setToggle(false)}
        onConfirm={() => run('post', `/security/firewall/${ufw.active ? 'disable' : 'enable'}`).then(() => undefined)}
      />
    </div>
  )
}

function AddRule({ onClose, onAdd }: { onClose: () => void; onAdd: (r: object) => void }) {
  const t = useT()
  const [r, setR] = useState({ action: 'allow', port: '', proto: 'tcp', from: '', comment: '' })
  const presets = [
    ['HTTP + HTTPS', '80,443'],
    ['MySQL', '3306'],
    ['PostgreSQL', '5432'],
  ]
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Add firewall rule')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            disabled={!r.port.trim()}
            onClick={() => {
              const ports = r.port.split(',').map((p) => p.trim()).filter(Boolean)
              ports.forEach((port) => onAdd({ ...r, port, from: r.from.trim(), comment: r.comment.trim() }))
            }}
          >
            {t('Add')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="flex flex-wrap gap-2">
          {presets.map(([label, port]) => (
            <Button key={label} size="sm" variant="secondary" onClick={() => setR({ ...r, port })}>
              {label}
            </Button>
          ))}
        </div>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <Field label={t('Action')} htmlFor="r-act">
            <Select id="r-act" value={r.action} onChange={(e) => setR({ ...r, action: e.target.value })}>
              <option value="allow">{t('Allow')}</option>
              <option value="deny">{t('Deny')}</option>
              <option value="limit">{t('Limit (rate-limit)')}</option>
            </Select>
          </Field>
          <Field label={t('Port')} htmlFor="r-port" hint={t('80, 80,443 or 8000:8100')}>
            <Input id="r-port" className="font-mono text-[13px]" value={r.port} onChange={(e) => setR({ ...r, port: e.target.value })} />
          </Field>
          <Field label={t('Protocol')} htmlFor="r-proto">
            <Select id="r-proto" value={r.proto} onChange={(e) => setR({ ...r, proto: e.target.value })}>
              <option value="tcp">TCP</option>
              <option value="udp">UDP</option>
              <option value="any">{t('Both')}</option>
            </Select>
          </Field>
        </div>
        <Field label={t('From (optional)')} htmlFor="r-from" hint={t('An IP or CIDR. Empty means anywhere.')}>
          <Input id="r-from" className="font-mono text-[13px]" value={r.from} placeholder="203.0.113.10" onChange={(e) => setR({ ...r, from: e.target.value })} />
        </Field>
        <Field label={t('Note (optional)')} htmlFor="r-c">
          <Input id="r-c" maxLength={64} value={r.comment} onChange={(e) => setR({ ...r, comment: e.target.value })} />
        </Field>
      </div>
    </Modal>
  )
}

function SSHTab({ o, jobs: { run, running } }: { o: Overview['status']; jobs: ReturnType<typeof useSecurityJobs> }) {
  const t = useT()
  const s = o.ssh
  const [v, setV] = useState({ port: String(s.port), permit_root_login: s.permit_root_login, password_auth: s.password_auth, max_auth_tries: String(s.max_auth_tries) })
  const [confirm, setConfirm] = useState(false)
  // The page reloads by itself every few seconds: keep what is being edited.
  useSavedForm(s, (d) => setV({ port: String(d.port), permit_root_login: d.permit_root_login, password_auth: d.password_auth, max_auth_tries: String(d.max_auth_tries) }))
  const portChanged = Number(v.port) !== s.port
  const risky = portChanged || (!v.password_auth && s.password_auth)
  const body = { port: Number(v.port), permit_root_login: v.permit_root_login, password_auth: v.password_auth, max_auth_tries: Number(v.max_auth_tries) }
  return (
    <Card>
      <CardHeader title={t('SSH server')} description={t('Written to /etc/ssh/sshd_config.d/00-kitepanel.conf and checked with sshd -t before reloading. Open sessions stay connected.')} />
      <div className="grid grid-cols-1 gap-4 p-5 sm:grid-cols-2">
        <Field label={t('Port')} htmlFor="ssh-port" hint={t('Allowed in the firewall automatically.')}>
          <Input id="ssh-port" inputMode="numeric" className="font-mono" value={v.port} onChange={(e) => setV({ ...v, port: e.target.value.replace(/\D/g, '') })} />
        </Field>
        <Field label={t('Root login')} htmlFor="ssh-root">
          <Select id="ssh-root" value={v.permit_root_login} onChange={(e) => setV({ ...v, permit_root_login: e.target.value as SSH['permit_root_login'] })}>
            <option value="no">{t('Not allowed')}</option>
            <option value="prohibit-password">{t('Keys only')}</option>
            <option value="yes">{t('Keys and password (not recommended)')}</option>
          </Select>
        </Field>
        <Field label={t('Max auth tries')} htmlFor="ssh-tries">
          <Select id="ssh-tries" value={v.max_auth_tries} onChange={(e) => setV({ ...v, max_auth_tries: e.target.value })}>
            {[2, 3, 4, 5, 6, 10].map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </Select>
        </Field>
        <div className="self-end">
          <Checkbox label={t('Allow password logins')} description={t('Turn off once your SSH key works. The agent refuses if no key is installed.')} checked={v.password_auth} onChange={(e) => setV({ ...v, password_auth: e.target.checked })} />
        </div>
      </div>
      <div className="flex flex-wrap items-center justify-end gap-3 border-t border-border px-5 py-3">
        {s.socket && <span className="mr-auto text-xs text-muted">{t('This server starts SSH through ssh.socket; the socket is restarted for port changes.')}</span>}
        <Button loading={running('security.job', { op: 'ssh' })} onClick={() => (risky ? setConfirm(true) : run('put', '/security/ssh', body))}>{t('Save')}</Button>
      </div>
      <ConfirmModal
        open={confirm}
        title={t('Apply SSH changes?')}
        message={
          <ul className="list-disc space-y-1 pl-5">
            {portChanged && <li>{t('SSH moves to port {port}. Connect with ssh -p {port3}. Check your provider’s firewall too.', { port: v.port, port3: v.port })}</li>}
            {!v.password_auth && s.password_auth && <li>{t('Password logins stop working. Make sure your key works first.')}</li>}
            <li>{t('Keep this session open until you have tested a new login.')}</li>
          </ul>
        }
        confirmLabel={t('Apply')}
        onClose={() => setConfirm(false)}
        onConfirm={() => run('put', '/security/ssh', body).then(() => undefined)}
      />
    </Card>
  )
}

const durations = [
  ['600', '10 minutes'],
  ['3600', '1 hour'],
  ['86400', '1 day'],
  ['604800', '1 week'],
  ['-1', 'Forever'],
]

function Fail2banTab({ o, jobs: { run, running }, reload }: { o: Overview['status']; jobs: ReturnType<typeof useSecurityJobs>; reload: () => void }) {
  const t = useT()
  const toast = useToast()
  const f = o.fail2ban
  const cfg = f.ssh_jail ?? { enabled: true, max_retry: 5, find_time: 600, ban_time: 3600 }
  const [v, setV] = useState(cfg)
  const [ip, setIP] = useState('')
  const [jail, setJail] = useState(f.jails[0]?.name ?? 'sshd')
  const ban = async (j: string, addr: string, op: 'ban' | 'unban') => {
    try {
      await api.post(`/security/fail2ban/${encodeURIComponent(j)}/${op}`, { ip: addr })
      toast('ok', op === 'ban' ? t('Banned {addr}', { addr }) : t('Unbanned {addr}', { addr }))
      setIP('')
    } catch (e) {
      toast('danger', errorMessage(e))
    }
    reload()
  }
  if (!f.installed) return <Alert tone="warn">{t('Fail2ban is not installed. Install it from the App Store.')}</Alert>
  return (
    <div className="space-y-6">
      {!f.running && <Alert tone="warn">{t('Fail2ban is installed but not running.')}</Alert>}
      {f.no_block && <Alert tone="danger">{t(noBlockHint)}</Alert>}
      <Card>
        <CardHeader title={t('SSH jail')} description={t('Bans an IP after repeated failed SSH logins.')} />
        <div className="grid grid-cols-1 gap-4 p-5 sm:grid-cols-3">
          <Field label={t('Failures before a ban')} htmlFor="j-retry">
            <Input id="j-retry" inputMode="numeric" value={String(v.max_retry)} onChange={(e) => setV({ ...v, max_retry: Number(e.target.value.replace(/\D/g, '')) })} />
          </Field>
          <Field label={t('Within')} htmlFor="j-find">
            <Select id="j-find" value={String(v.find_time)} onChange={(e) => setV({ ...v, find_time: Number(e.target.value) })}>
              {durations.slice(0, 4).map(([s, l]) => (
                <option key={s} value={s}>
                  {t(l)}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('Ban for')} htmlFor="j-ban">
            <Select id="j-ban" value={String(v.ban_time)} onChange={(e) => setV({ ...v, ban_time: Number(e.target.value) })}>
              {durations.map(([s, l]) => (
                <option key={s} value={s}>
                  {t(l)}
                </option>
              ))}
            </Select>
          </Field>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3">
          <Checkbox label={t('Enabled')} checked={v.enabled} onChange={(e) => setV({ ...v, enabled: e.target.checked })} />
          <Button loading={running('security.job', { op: 'jail' })} onClick={() => run('put', '/security/fail2ban/sshd', v)}>{t('Save')}</Button>
        </div>
      </Card>
      <Card>
        <CardHeader title={t('Jails & banned IPs')} />
        <form
          className="flex flex-wrap items-end gap-2 border-b border-border p-4"
          onSubmit={(e) => {
            e.preventDefault()
            if (ip.trim()) ban(jail, ip.trim(), 'ban')
          }}
        >
          <Select aria-label={t('Jail')} className="w-full sm:w-40" value={jail} onChange={(e) => setJail(e.target.value)}>
            {f.jails.map((j) => (
              <option key={j.name} value={j.name}>
                {j.name}
              </option>
            ))}
          </Select>
          <Input aria-label={t('IP address to ban')} className="w-full font-mono text-[13px] sm:w-56" placeholder={t('IP address')} value={ip} onChange={(e) => setIP(e.target.value)} />
          <Button type="submit" variant="secondary" disabled={!ip.trim() || !f.jails.length}>
            {t('Ban IP')}
          </Button>
        </form>
        {f.jails.length === 0 && <p className="px-5 py-8 text-center text-[13px] text-muted">{t('No active jails.')}</p>}
        <ul className="divide-y divide-border">
          {f.jails.map((j) => (
            <li key={j.name} className="px-5 py-4">
              <div className="flex flex-wrap items-center gap-x-5 gap-y-1 text-[13px]">
                <span className="font-medium">{j.name}</span>
                <span className="text-muted">
                  {t('Failed now')} <span className="text-fg tabular-nums">{j.current_failed}</span> {t('· total')} <span className="text-fg tabular-nums">{j.total_failed}</span>
                </span>
                <span className="text-muted">
                  {t('Banned now')} <span className="text-fg tabular-nums">{j.current_banned}</span> {t('· total')} <span className="text-fg tabular-nums">{j.total_banned}</span>
                </span>
              </div>
              {j.banned.length > 0 && (
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {j.banned.map((b) => (
                    <span key={b} className="inline-flex items-center gap-1 rounded-md bg-surface-2 py-0.5 pr-0.5 pl-2 font-mono text-xs">
                      {b}
                      <button type="button" aria-label={t('Unban {b}', { b })} title={t('Unban')} className="rounded px-1 text-muted hover:bg-danger-soft hover:text-danger" onClick={() => ban(j.name, b, 'unban')}>
                        ×
                      </button>
                    </span>
                  ))}
                </div>
              )}
            </li>
          ))}
        </ul>
      </Card>
    </div>
  )
}

export default function Security() {
  const tr = useT()
  const { panelName } = useBranding()
  useDocumentTitle(tr('Security'), panelName)
  const [params, setParams] = useSearchParams()
  const res = useApi<Overview>('/security')
  const jobs = useSecurityJobs(res.reload)
  // Banned IPs, firewall and SSH state change on the server by themselves.
  const updatedAt = useLive(res.reload, { every: 15_000, on: jobDone('security.') })
  const tabs: { value: Tab; label: string }[] = [
    { value: 'overview', label: tr('Overview') },
    { value: 'firewall', label: tr('Firewall') },
    { value: 'ssh', label: 'SSH' },
    { value: 'fail2ban', label: tr('Fail2ban') },
  ]
  const asked = params.get('tab') as Tab | null
  const tab = tabs.some((t) => t.value === asked) ? (asked as Tab) : 'overview'
  const go = (t: Tab) => setParams({ tab: t }, { replace: true })
  const o = res.data?.status
  return (
    <>
      <PageHeader title={tr('Security')} description={tr('Firewall, SSH hardening and brute-force protection for this server.')} actions={o && <LiveStamp at={updatedAt} />} />
      <div className="mb-6">
        <Tabs value={tab} onChange={go} tabs={tabs} />
      </div>
      {res.error && <Alert>{res.error}</Alert>}
      {!o ? (
        res.loading && <Loading />
      ) : (
        <>
          {tab === 'overview' && <OverviewTab o={o} go={go} />}
          {tab === 'firewall' && <FirewallTab o={o} panelPort={res.data!.panel_port} jobs={jobs} />}
          {tab === 'ssh' && <SSHTab o={o} jobs={jobs} />}
          {tab === 'fail2ban' && <Fail2banTab key={JSON.stringify(o.fail2ban.ssh_jail)} o={o} jobs={jobs} reload={res.reload} />}
        </>
      )}
    </>
  )
}
