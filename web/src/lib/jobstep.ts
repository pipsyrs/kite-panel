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
