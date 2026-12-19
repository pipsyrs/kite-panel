export interface Crumb {
  label: string
  /** Where it leads: a path inside the location, or one on the whole server when outside. */
  path: string
  /** Above the location's own folder: only reachable through the server location. */
  outside: boolean
}

/** One entry per folder from / down to the open folder; path is relative to root. */
export function crumbs(root: string, path: string): Crumb[] {
  const base = root.split('/').filter(Boolean)
  const inner = path.split('/').filter(Boolean)
  return ['/', ...base, ...inner].map((label, i) => ({
    label,
    path: '/' + (i < base.length ? base.slice(0, i) : inner.slice(0, i - base.length)).join('/'),
    outside: i < base.length,
  }))
}
