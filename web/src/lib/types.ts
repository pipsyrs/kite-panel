export type Role = 'owner' | 'admin' | 'developer' | 'viewer'
export type ThemeMode = 'light' | 'dark' | 'system'

export interface User {
  id: string
  username: string
  email: string
  role: Role
  totp_enabled: boolean
  reauth_once?: boolean
  theme: ThemeMode
  disabled: boolean
  created_at: number
  last_login_at: number | null
  site_ids: string[] | null
}

export interface Me {
  user: User
  permissions: string[]
  csrf: string
  must_setup_2fa: boolean
  recovery_codes_left: number
  session_id: string
}

export interface SessionInfo {
  id: string
  ip: string
  user_agent: string
  created_at: number
  last_seen_at: number
  expires_at: number
  current: boolean
}

export interface Metrics {
  ts: number
  cpu: number
  load: [number, number, number]
  mem_total: number
  mem_used: number
  swap_total: number
  swap_used: number
  disk_total: number
  disk_used: number
  net_rx: number
  net_tx: number
  disk_read: number
  disk_write: number
  /** Missing from agents before 0.35. */
  disk_ops?: number
  disk_wait?: number
  net_rx_total?: number
  net_tx_total?: number
  nets?: { name: string; rx: number; tx: number }[]
  uptime: number
  procs: number
}

export interface InstalledApp {
  id: string
  version: string
  status?: string // systemd: active, inactive, failed…
  port?: number // TCP port the app listens on (databases, Redis)
}

/** The host this panel manages. `enrolled` is false before the agent ever connected. */
export interface Server {
  id: string
  name: string
  hostname: string
  os: string
  os_version: string
  arch: string
  agent_version: string
  ip: string
  cpus: number
  mem_total: number
  apps: InstalledApp[]
  last_seen_at: number | null
  created_at: number
  online: boolean
  enrolled: boolean
  dry_run: boolean
  metrics?: Metrics
}

export interface AppOption {
  id: string
  name: string
  default?: boolean
}

export interface CatalogApp {
  id: string
  name: string
  category: string
  description: string
  homepage: string
  source: string
  versions: string[]
  multi?: boolean
  /** Websites run their own instance of it; it has no service of its own. */
  per_site?: boolean
  conflicts?: string[]
  requires?: string[]
  service?: string
  options?: AppOption[]
  config?: { apply: string; fields: ConfigField[] }
  files?: { path: string; label: string }[]
  data?: string[] // deleted when the app is removed with its data; {version} is filled in
}

export interface ConfigField {
  key: string
  label: string
  help?: string
  type: 'size' | 'pgsize' | 'int' | 'enum' | 'timezone'
  default: string
  options?: string[]
  min?: number
  max?: number
}

export interface AppConfig {
  fields: ConfigField[]
  apply: string
  values: Record<string, string>
}

export interface Catalog {
  categories: { id: string; name: string }[]
  apps: CatalogApp[]
  upstream: Record<string, Record<string, { latest: string; eol: boolean }>>
  checked_at: number
}

export type JobStatus = 'queued' | 'running' | 'paused' | 'success' | 'failed' | 'stopped'

export interface Job {
  id: string
  server_id: string
  site_id: string | null
  user_id: string | null
  action: string
  params: string
  status: JobStatus
  output?: string
  error: string
  created_at: number
  finished_at: number | null
  /** Current "[i/n] step" of an open App Store job. */
  step?: string
}

export interface MetricPoint {
  ts: number
  cpu: number
  mem: number
  disk: number
  load1: number
  net_rx: number
  net_tx: number
  /** null: recorded before 0.35. */
  load5: number | null
  load15: number | null
  swap: number | null
  disk_read: number | null
  disk_write: number | null
  disk_ops: number | null
  disk_wait: number | null
}

export interface MetricsInfo {
  enabled: boolean
  days: number
  size: number
  first: number
  ifaces: string[]
}

export interface AuditEntry {
  id: string
  user_id: string | null
  username: string
  action: string
  target: string
  ip: string
  created_at: number
}

export type Settings = Record<string, string>

export type SiteType = 'php' | 'static' | 'proxy' | 'node' | 'python' | 'go' | 'compose'

export type WebServerID = 'nginx' | 'apache' | 'caddy'

export interface Site {
  id: string
  domain: string
  aliases: string[]
  type: SiteType
  preset: 'default' | 'laravel' | 'wordpress'
  php_version: string
  proxy_url: string
  runtime_version: string
  app_port: number
  app_command: string
  app_build: string
  env: Record<string, string> | null
  ssl: boolean
  force_https: boolean
  enabled: boolean
  upload_mb: number
  note: string
  status: 'pending' | 'active' | 'error' | 'deleting'
  ssl_expires_at: number | null
  wildcard?: boolean
  ssl_dns?: string
  error_pages?: 'panel' | 'custom' | 'off'
  doc_root?: string
  nginx_custom?: boolean
  /** Files live in the website folder itself; the panel's data is in .kp/. */
  flat?: boolean
  docker_access?: boolean
  /** Linux user the website runs as. */
  sys_user: string
  /** nginx itself, or a web server of its own behind it on 127.0.0.1:web_port. */
  web_server: WebServerID
  web_port?: number
  web_custom?: boolean
  /** Nginx directives are added to its generated server blocks. */
  nginx_snippet?: boolean
  /** Disk quota in MB; 0 = none. Exceeding it raises an alert. */
  disk_quota_mb?: number
  created_at: number
}

export interface Database {
  id: string
  engine: 'mysql' | 'postgresql'
  name: string
  username: string
  site_id: string | null
  note: string
  status: 'pending' | 'active' | 'error' | 'deleting'
  created_at: number
  has_password: boolean
}

export interface Cron {
  id: string
  site_id: string | null
  site_domain: string
  name: string
  schedule: string
  command: string
  enabled: boolean
  created_at: number
}

export interface AppStatus {
  state?: string
  sub?: string
  pid?: number
  memory?: number
  restarts?: number
  dry_run?: boolean
  /** Compose websites: their containers. */
  running?: number
  containers?: { Name: string; Service: string; State: string; Status: string; Image: string }[]
}

export type AlertLevel = 'info' | 'warning' | 'critical'

export interface PanelAlert {
  id: string
  rule: string
  key: string
  level: AlertLevel
  title: string
  message: string
  site_id: string | null
  status: 'firing' | 'resolved' | 'event'
  created_at: number
  resolved_at: number | null
}

export interface UptimeCheck {
  id: string
  site_id: string
  domain: string
  path: string
  https: boolean
  expect_status: number
  keyword: string
  interval_sec: number
  enabled: boolean
  up: boolean | null
  last_code: number
  last_ms: number
  last_error: string
  last_checked_at: number | null
  created_at: number
  uptime_24h: number | null
}

export interface UptimePoint {
  ts: number
  up: boolean
  code: number
  ms: number
}

export type ChannelKind = 'email' | 'telegram' | 'webhook'

export interface NotifyChannel {
  id: string
  name: string
  kind: ChannelKind
  enabled: boolean
  last_error: string
  last_sent_at: number | null
  created_at: number
  config: Record<string, string | number | boolean>
}

export interface Threshold {
  on: boolean
  value: number
  minutes: number
}

export interface AlertRules {
  cpu: Threshold
  memory: Threshold
  disk: Threshold
  load: Threshold
  service: boolean
  agent: boolean
  ssl_days: number
  uptime: boolean
  backup: boolean
  login_new_ip: boolean
  login_failed: number
  waf_spike: number
  update: boolean
  quota: boolean
  malware: boolean
  risks: boolean
  repeat: number
}

/** Disk usage of one website: files, logs/data and its databases (bytes). */
export interface SiteDisk {
  files: number
  data: number
  databases: number
  total: number
  quota_mb: number
  /** Unix time of the count; 0 = not counted yet. */
  at: number
}

export interface DiskUsage {
  sites: Record<string, SiteDisk>
  counting: boolean
  disk_total: number
}

export interface ProcInfo {
  pid: number
  ppid: number
  user: string
  name: string
  command: string
  state: string
  cpu: number
  mem_rss: number
  mem_pct: number
  threads: number
  start: number
  kernel: boolean
}

export interface SiteExtras {
  redirects: { from: string; to: string; code: number; prefix: boolean }[]
  protect: { enabled: boolean; path: string; users: { name: string; password?: string }[] }
  maintenance: { enabled: boolean; allow_ips: string[] }
  php: {
    memory_mb: number
    max_execution: number
    max_input_vars: number
    display_errors: boolean
    disable_exec: boolean
    max_children: number
    opcache_disable: boolean
  }
}
