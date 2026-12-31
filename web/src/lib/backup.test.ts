import { describe, expect, it } from 'vitest'
import { includeAll, includeFor, includeNone, isSiteBundle, type BackupFile } from './backup'

const site = { id: '1', label: 'a.com' }

describe('includeFor', () => {
  it('sends the extras that are ticked', () => {
    expect(includeFor(includeAll, site)).toEqual(includeAll)
    expect(includeFor({ ...includeNone, more: ['db'] }, site)?.more).toEqual(['db'])
  })
  it('means files alone when nothing shown is ticked', () => {
    expect(includeFor(includeNone, site)).toBeNull()
    // Ticked, but not shown for this website.
    expect(includeFor({ ...includeNone, ssl: true, volumes: true }, site)).toBeNull()
    expect(includeFor({ ...includeNone, ssl: true }, { ...site, ssl: true })).not.toBeNull()
  })
})

describe('isSiteBundle', () => {
  const b = (kind: BackupFile['kind'], file: string): BackupFile => ({ kind, file, name: 'a.com', size: 1, time: 1, target_id: '' })
  it('knows website backups with more than files', () => {
    expect(isSiteBundle(b('site', 'a.com_20260101-000000.tar'))).toBe(true)
    expect(isSiteBundle(b('site', 'a.com_20260101-000000.tar.gz'))).toBe(false)
    expect(isSiteBundle(b('full', 'server_20260101-000000.tar'))).toBe(false)
  })
})
