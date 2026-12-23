// Server security state, risks, malware findings and website weaknesses.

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

export type SecurityTab = 'overview' | 'risks' | 'malware' | 'sites' | 'firewall' | 'ssh' | 'fail2ban'

// Ports that should never be reachable from the internet.
export const privatePorts: Record<number, string> = { 3306: 'MySQL/MariaDB', 5432: 'PostgreSQL', 6379: 'Redis', 11211: 'Memcached', 27017: 'MongoDB', 9200: 'Elasticsearch', 2375: 'Docker API' }

export const noBlockHint = 'Fail2ban counts failed logins but cannot block anyone: the firewall program it uses is missing. Save the SSH jail to install it.'

export type Level = 'high' | 'medium' | 'low'

export interface Risk {
  id: string
  area: string
  level: Level
  ok: boolean
  title: string
  risk: string
  hint: string
  detail?: string
  fix?: 'auto' | 'confirm'
  link?: string
  ignored?: { note: string; by: string; at: number }
}
export interface Risks {
  at: number
  score: number
  high: number
  medium: number
  low: number
  checks: Risk[]
  history: { day: string; score: number; high: number; medium: number; low: number }[]
}

export interface Scan {
  id: string
  started_at: number
  finished_at: number
  status: 'running' | 'done' | 'stopped' | 'failed'
  quick: boolean
  auto: boolean
  files: number
  checked: number
  bytes: number
  findings: number
  clamav: string
  error: string
}
export interface ScanProgress {
  files: number
  checked: number
  bytes: number
  dir: string
  step: string
  findings: number
}
export interface MalwareStatus {
  progress: ScanProgress | null
  scans: Scan[]
  high: number
  medium: number
  ignored: number
  quarantined: number
  clamav: boolean
  mem_total: number
  mem_free: number
  swap_free: number
  clam_lacks: '' | 'memory' | 'swap' | 'disk'
}
export interface Finding {
  id: string
  kind: 'file' | 'process' | 'system'
  path: string
  rule: string
  name: string
  level: Level
  detail: string
  sha256: string
  size: number
  mtime: number
  owner: string
  movable: boolean
  first_seen: number
}
export interface Quarantined {
  id: string
  path: string
  rule: string
  name: string
  level: Level
  detail: string
  sha256: string
  size: number
  owner: string
  at: number
  by: string
}
export interface SecuritySettings {
  schedule: 'off' | 'daily' | 'weekly'
  weekday: number
  hour: number
  quick: boolean
  clamav: boolean
  online: boolean
}

export interface SiteIssue {
  key: string
  kind: 'vulnerable' | 'outdated' | 'debug' | 'writable' | 'exposed' | 'phpinfo' | 'adminer'
  level: Level
  name?: string
  version?: string
  fixed?: string
  ref?: string
  url?: string
  text?: string
  path?: string
  ignored: boolean
}
export interface SiteRisk {
  site_id: string
  domain: string
  checked_at: number
  software: { kind: string; name: string; version: string }[]
  packages: number
  issues: SiteIssue[]
  partial: boolean
  online: boolean
  failed: boolean
}
export interface SiteRisks {
  sites: SiteRisk[]
  running: boolean
  done: number
  total: number
  online: boolean
}

export const levelLabels: Record<Level, string> = { high: 'High', medium: 'Medium', low: 'Low' }
export const levelTone = { high: 'danger', medium: 'warn', low: 'neutral' } as const

export const areaLabels: Record<string, string> = { network: 'Network', ssh: 'SSH', system: 'System', updates: 'Updates', access: 'Accounts', malware: 'Malware', sites: 'Websites' }

export const issueLabels: Record<SiteIssue['kind'], string> = {
  vulnerable: 'Known vulnerability',
  outdated: 'Old version',
  debug: 'Debug mode is on: errors show passwords and paths to visitors',
  writable: 'Other users can change the configuration',
  exposed: 'Backup or copy that anyone can download',
  phpinfo: 'phpinfo() page that anyone can open',
  adminer: 'Database tool that anyone can open',
}

export const scoreTone = (score: number) => (score >= 85 ? 'text-ok-text' : score >= 60 ? 'text-warn-text' : 'text-danger-text')
export const scoreLabel = (score: number) => (score >= 85 ? 'Good' : score >= 60 ? 'Needs attention' : 'At risk')

/** Days as chart points, at noon so a time zone never moves one to another day. */
export const trend = (history: Risks['history']) => history.map((d) => ({ t: Date.parse(`${d.day}T12:00:00Z`) / 1000, v: [d.score] }))
