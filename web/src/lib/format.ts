import { tt } from './i18n'

const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

export function bytes(n: number, digits = 1): string {
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  const i = Math.min(units.length - 1, Math.max(0, Math.floor(Math.log(n) / Math.log(1024)))) // 0 below 1 byte (chart ticks)
  const v = n / 1024 ** i
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(digits)} ${units[i]}`
}

export const rate = (n: number) => `${bytes(n)}/s`

export function pct(used: number, total: number): number {
  return total > 0 ? Math.min(100, (used / total) * 100) : 0
}

export const fmtPct = (n: number) => `${n.toFixed(n < 10 ? 1 : 0)}%`

export function duration(sec: number): string {
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}

// Dates follow the UI language (set on <html lang>).
const locale = () => document.documentElement.lang || undefined
const rtfs = new Map<string, Intl.RelativeTimeFormat>()
function rtf() {
  const l = locale() ?? ''
  if (!rtfs.has(l)) rtfs.set(l, new Intl.RelativeTimeFormat(l || undefined, { numeric: 'auto' }))
  return rtfs.get(l)!
}

export function ago(unix: number | null | undefined): string {
  if (!unix) return tt('never')
  const diff = unix - Date.now() / 1000
  const abs = Math.abs(diff)
  if (abs < 45) return tt('just now')
  if (abs < 3600) return rtf().format(Math.round(diff / 60), 'minute')
  if (abs < 86400) return rtf().format(Math.round(diff / 3600), 'hour')
  return rtf().format(Math.round(diff / 86400), 'day')
}

export function dateTime(unix: number | null | undefined): string {
  if (!unix) return '-'
  return new Date(unix * 1000).toLocaleString(locale(), { dateStyle: 'medium', timeStyle: 'short' })
}

/** Time of day with seconds, from a millisecond timestamp. */
export function timeOnly(ms: number): string {
  return new Date(ms).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

/** Chart axis label: the time of day for a range up to a day, the date for a longer one. */
export function chartTime(unix: number, hours: number): string {
  return hours <= 24 ? clock(unix) : new Date(unix * 1000).toLocaleDateString(locale(), { month: 'short', day: 'numeric' })
}

export function clock(unix: number): string {
  return new Date(unix * 1000).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' })
}
