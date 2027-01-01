export interface JobStep {
  n: number
  total: number
  title: string
  /** Of the whole task, 0–100. */
  pct: number
}

/** Reads a task's progress line, "[2/5] Website example.com · 40%" (see internal/agent/steps.go). */
export function parseStep(s: string | undefined): JobStep | null {
  const m = /^\[(\d+)\/(\d+)\] (.*?)(?: · (\d+)%)?$/.exec(s ?? '')
  if (!m) return null
  const n = Number(m[1])
  const total = Number(m[2])
  if (!total) return null
  return { n, total, title: m[3], pct: Math.min(100, ((n - 1 + Number(m[4] ?? 0) / 100) / total) * 100) }
}

/** The step that is further on: the log event and the polled list can each be ahead. */
export function laterStep(a: JobStep | null, b: JobStep | null): JobStep | null {
  if (!a || !b) return a ?? b
  return a.pct > b.pct || (a.pct === b.pct && a.n >= b.n) ? a : b
}

// App installs name their steps after what the agent runs ("apt_install nginx"): say what that is.
const ops: Record<string, string> = {
  apt_key: 'Adding the package source',
  apt_source: 'Adding the package source',
  apt_install: 'Installing packages',
  apt_upgrade: 'Updating packages',
  apt_remove: 'Removing packages',
  service: 'Setting up the service',
  download: 'Downloading',
  node_dist: 'Downloading',
  go_dist: 'Downloading',
  remove_dir: 'Cleaning up',
  remove_file: 'Cleaning up',
  exec: 'Finishing the setup',
  pgadmin: 'Finishing the setup',
  pureftpd: 'Finishing the setup',
  mailserver: 'Finishing the setup',
  roundcube: 'Finishing the setup',
}
const targets = ['Website', 'Database', 'Files of', 'Install plugin', 'Install theme', 'Update plugin', 'Update theme', 'Delete plugin', 'Delete theme', 'Activate plugin', 'Activate theme', 'Deactivate plugin']

/** A step's title for people; the agent names them in English, with what they work on at the end. */
export function stepTitle(s: string, t: (s: string) => string): string {
  const op = ops[s.split(' ', 1)[0]]
  if (op) return t(op)
  const p = targets.find((x) => s.startsWith(x + ' '))
  return p ? `${t(p)} ${s.slice(p.length + 1)}` : t(s)
}
