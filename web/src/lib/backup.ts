export type Kind = 'full' | 'site' | 'database' | 'panel'

/** Kinds that back up a fixed thing, with no website or database to pick. */
export const noTarget = (k: Kind) => k === 'panel' || k === 'full'

export interface BackupFile {
  kind: Kind
  name: string
  file: string
  path?: string
  size: number
  time: number
  target_id: string
  uploaded?: boolean
  /** Website backups that hold more than files. */
  contents?: { databases: string[]; settings: boolean; ssl: boolean; volumes: boolean }
}

/** What a website backup holds besides the files. */
export interface Include {
  databases: boolean
  more?: string[]
  settings: boolean
  ssl: boolean
  volumes: boolean
}

export interface Schedule {
  id: string
  kind: Kind
  target_id: string
  frequency: 'daily' | 'weekly'
  hour: number
  weekday: number
  keep: number
  format: '' | 'zip'
  enabled: boolean
  last_run: number | null
  include?: Include | null
}

export interface Target {
  id: string
  label: string
  /** Databases: the panel holds the password a restore signs in with. */
  login?: boolean
  engine?: string
  site_id?: string
  ssl?: boolean
  docker?: boolean
}

export interface BackupData {
  backups: BackupFile[]
  schedules: Schedule[]
  sites: Target[]
  databases: Target[]
  agent: boolean
  root: string
}

export const includeAll: Include = { databases: true, more: [], settings: true, ssl: true, volumes: true }
export const includeNone: Include = { databases: false, more: [], settings: false, ssl: false, volumes: false }

/** What is sent for a website: null (files alone) when nothing the form shows for it is ticked. */
export function includeFor(i: Include, site?: Target): Include | null {
  const any = i.databases || i.settings || !!i.more?.length || (i.ssl && !!site?.ssl) || (i.volumes && !!site?.docker)
  return any ? i : null
}

/** The website archives that hold more than files; the server restores each part of them. */
export const isSiteBundle = (b: BackupFile) => b.kind === 'site' && b.file.endsWith('.tar')
