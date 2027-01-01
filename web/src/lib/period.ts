// Periods of the Monitoring charts, in the browser's time zone.

export type PeriodId = 'yesterday' | 'today' | 'week' | 'custom'
export interface Period {
  id: PeriodId
  /** Custom only: YYYY-MM-DD, both days included. */
  from?: string
  to?: string
}

const day = (d: Date, add = 0) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + add).getTime() / 1000

/** Local YYYY-MM-DD. */
export function isoDay(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

const parseDay = (s: string) => {
  const [y, m, d] = s.split('-').map(Number)
  return new Date(y, m - 1, d)
}

/** Unix seconds [from, to). A running period ends at the next full minute. */
export function periodBounds(p: Period, now = new Date()): [number, number] {
  const end = Math.floor(now.getTime() / 60_000) * 60 + 60
  switch (p.id) {
    case 'yesterday':
      return [day(now, -1), day(now)]
    case 'week':
      return [day(now, -6), end]
    case 'custom':
      if (p.from && p.to && p.from <= p.to) return [day(parseDay(p.from)), Math.min(end, day(parseDay(p.to), 1))]
  }
  return [day(now), end]
}

/** Moves item from one place to another in a copy of the list. */
export function moveItem<T>(list: T[], from: number, to: number): T[] {
  if (from < 0 || to < 0 || from >= list.length || to >= list.length) return list
  const out = [...list]
  out.splice(to, 0, ...out.splice(from, 1))
  return out
}

/** What a chart can look back on, in hours. */
export const timeRanges = [
  { value: '1', label: '1h' },
  { value: '24', label: '24h' },
  { value: '168', label: '7d' },
  { value: '720', label: '30d' },
]
