import { describe, expect, it } from 'vitest'
import { canUpdate, perDay, pluginFolders, topSites, type WPDay } from './wordpress'

const day = (date: string, requests: number): WPDay => ({ date, requests, bytes: requests * 10, ips: 1, visitors: 1, views: 1 })
const sites = [
  { id: '1', domain: 'b.com', days: [day('2026-12-30', 5), day('2026-12-31', 7)] },
  { id: '2', domain: 'a.com', days: [day('2026-12-30', 1), day('2026-12-31', 7)] },
  { id: '3', domain: 'c.com', days: [] },
]

describe('statistics', () => {
  it('adds the websites up per day', () => {
    expect(perDay(sites, 'requests')).toEqual([
      { date: '2026-12-30', value: 6 },
      { date: '2026-12-31', value: 14 },
    ])
    expect(perDay(sites, 'bytes')[1].value).toBe(140)
    expect(perDay([], 'views')).toEqual([])
  })
  it('ranks by the last day, then by name', () => {
    expect(topSites(sites, 'requests').map((s) => s.domain)).toEqual(['a.com', 'b.com', 'c.com'])
    expect(topSites(sites, 'requests', false, 1)[0].domain).toBe('c.com')
  })
})

describe('plugins', () => {
  it('copies folders, not single files of them', () => {
    const p = (name: string, title: string) => ({ name, title, version: '1' })
    expect(pluginFolders([p('x/a.php', 'A'), p('x/b.php', 'B'), p('hello.php', 'Hello')])).toEqual([
      { name: 'x', title: 'A, B' },
      { name: 'hello.php', title: 'Hello' },
    ])
  })
  it('skips updates that need a newer PHP', () => {
    expect(canUpdate({ name: 'a', title: 'A', version: '1', new: '2' })).toBe(true)
    expect(canUpdate({ name: 'a', title: 'A', version: '1', new: '2', needs_php: '9.0' })).toBe(false)
    expect(canUpdate({ name: 'a', title: 'A', version: '1' })).toBe(false)
  })
})
