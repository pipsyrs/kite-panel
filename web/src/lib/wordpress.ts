export interface WPRow {
  id: string
  domain: string
  php_version: string
  status: string
  enabled: boolean
  ssl: boolean
  ssl_expires_at: number | null
  dir: string
  version: string
  new?: string
  title?: string
  plugins: number
  themes: number
  updates: number
  /** Why WordPress only loads without its plugins and theme. */
  broken?: string
  multisite?: boolean
  /** 0: not looked at yet. */
  checked_at: number
  checking?: boolean
  error?: string
  /** Set up for WordPress, but none was found: being installed, failed or emptied. */
  missing?: boolean
}

export interface WPItem {
  name: string
  title: string
  version: string
  new?: string
  needs_php?: string
  active?: boolean
  parent?: boolean
}

export interface WPInfo {
  dir: string
  version: string
  new?: string
  url: string
  title: string
  prefix: string
  db: string
  multisite?: boolean
  broken?: string
  plugins: WPItem[]
  themes: WPItem[]
  admins: { id: number; login: string }[]
  tables: { name: string; rows: number; bytes: number }[]
}

/** A WordPress on another server, reached through the connector plugin. */
export interface WPRemote {
  id: string
  url: string
  /** The address without https://. */
  name: string
  title?: string
  version?: string
  new?: string
  php_version?: string
  /** Version of the connector plugin there. */
  connector?: string
  updates: number
  created_at: number
  /** 0: not looked at yet. */
  checked_at: number
  checking?: boolean
  error?: string
}

export interface WPRemoteDetail extends WPRemote {
  /** null: the website never answered. */
  info: WPInfo | null
}

export const connectorFile = 'kitepanel-connector/kitepanel-connector.php'

export type WPKind = 'plugin' | 'theme'

export interface WPOp {
  do: 'update' | 'install' | 'activate' | 'deactivate' | 'delete'
  kind: 'core' | WPKind
  name?: string
  activate?: boolean
}

export interface WPSetItem {
  kind: WPKind
  slug: string
  title: string
  activate: boolean
}

export interface WPSet {
  id: string
  name: string
  items: WPSetItem[]
}

/** A plugin or theme on wordpress.org. */
export interface WPExtension {
  slug: string
  title: string
  version: string
  installs: number
  text: string
}

export interface WPDay {
  date: string
  requests: number
  bytes: number
  ips: number
  visitors: number
  views: number
}

export interface WPStats {
  sites: { id: string; domain: string; days: WPDay[] }[]
  partial: boolean
}

export type WPMetric = 'bytes' | 'requests' | 'ips' | 'visitors' | 'views'

/** One metric of all websites per day, oldest first. */
export function perDay(sites: WPStats['sites'], m: WPMetric): { date: string; value: number }[] {
  const by = new Map<string, number>()
  for (const s of sites) for (const d of s.days) by.set(d.date, (by.get(d.date) ?? 0) + d[m])
  return [...by].map(([date, value]) => ({ date, value })).sort((a, b) => a.date.localeCompare(b.date))
}

/** The websites with the most (or least) of a metric on the last day. */
export function topSites(sites: WPStats['sites'], m: WPMetric, desc = true, n = 5): { id: string; domain: string; value: number }[] {
  return sites
    .map((s) => ({ id: s.id, domain: s.domain, value: s.days.at(-1)?.[m] ?? 0 }))
    .sort((a, b) => (desc ? b.value - a.value : a.value - b.value) || a.domain.localeCompare(b.domain))
    .slice(0, n)
}

/** Noon of a day, so a chart shows the same date in every time zone nearby. */
export const dayTime = (date: string) => new Date(`${date}T12:00:00`).getTime() / 1000

/** What is copied by its folder in the plugins folder: a plugin's file names that folder. */
export const pluginFolder = (file: string) => file.split('/')[0]

/** The folders of a list of plugins; one folder can hold several. */
export function pluginFolders(plugins: WPItem[]): { name: string; title: string }[] {
  const by = new Map<string, string>()
  for (const p of plugins) {
    const f = pluginFolder(p.name)
    by.set(f, by.has(f) ? `${by.get(f)}, ${p.title}` : p.title)
  }
  return [...by].map(([name, title]) => ({ name, title }))
}

/** Tables with the accounts: copying them replaces who can sign in. */
export const accountTables = ['users', 'usermeta']

export const canUpdate = (i: WPItem) => !!i.new && !i.needs_php
