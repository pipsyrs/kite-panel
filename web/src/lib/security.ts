import { tt } from './i18n'

// Server security state and the checks behind the score.

export interface UFWRule {
  number: number
  to: string
  action: string
  from: string
  comment?: string
  v6: boolean
  text: string
}
export interface SSH {
  port: number
  permit_root_login: 'no' | 'prohibit-password' | 'yes'
  password_auth: boolean
  max_auth_tries: number
  pubkey_auth: boolean
  socket: boolean
  managed: boolean
}
export interface JailCfg {
  enabled: boolean
  max_retry: number
  find_time: number
  ban_time: number
}
export interface Jail {
  name: string
  current_failed: number
  total_failed: number
  current_banned: number
  total_banned: number
  banned: string[]
}
export interface Listener {
  proto: string
  address: string
  port: number
  process: string
  public: boolean
}
export interface Overview {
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

export type SecurityTab = 'overview' | 'firewall' | 'ssh' | 'fail2ban'

// Ports that should never be reachable from the internet.
export const privatePorts: Record<number, string> = { 3306: 'MySQL/MariaDB', 5432: 'PostgreSQL', 6379: 'Redis', 11211: 'Memcached', 27017: 'MongoDB', 9000: 'PHP-FPM' }

export interface Check {
  ok: boolean
  level: 'high' | 'medium' | 'low'
  title: string
  hint: string
  tab?: SecurityTab
}

export function checks(o: Overview['status']): Check[] {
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

export const noBlockHint = 'Fail2ban counts failed logins but cannot block anyone: the firewall program it uses is missing. Save the SSH jail to install it.'
