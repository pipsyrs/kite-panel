// WAF rule names and list helpers shared by the WAF pages.

export const ruleLabels: Record<string, string> = {
  sqli: 'SQL injection',
  xss: 'Cross-site scripting',
  traversal: 'Path traversal',
  rce: 'Command execution',
  scanner: 'Scanner probe',
  'bad-ua': 'Malicious bot',
  'fake-bot': 'Fake search engine',
  'empty-ua': 'No user agent',
  'ua-list': 'User agent block list',
  method: 'Unusual HTTP method',
  words: 'Forbidden word',
  cc: 'Rate limit (CC)',
  region: 'Blocked region',
  blacklist: 'Block list',
  'url-list': 'URL block list',
  feed: 'Public block list',
  custom: 'Custom rule',
}

// The attack map colours four groups, not every rule: few enough to tell apart.
export type RuleGroup = 'injection' | 'probe' | 'flood' | 'access'

export const ruleGroups: { key: RuleGroup; label: string; color: string; rules: string[] }[] = [
  { key: 'injection', label: 'Injection', color: 'var(--kp-attack-1)', rules: ['sqli', 'xss', 'traversal', 'rce'] },
  { key: 'probe', label: 'Scanners & bots', color: 'var(--kp-attack-2)', rules: ['scanner', 'bad-ua', 'fake-bot', 'empty-ua', 'method'] },
  { key: 'flood', label: 'Flood', color: 'var(--kp-attack-3)', rules: ['cc'] },
  { key: 'access', label: 'Access rules', color: 'var(--kp-attack-4)', rules: ['region', 'blacklist', 'custom', 'ua-list', 'url-list', 'words', 'feed'] },
]

export function ruleColor(rule: string): string {
  return (ruleGroups.find((g) => g.rules.includes(rule)) ?? ruleGroups[3]).color
}

export interface ListEntry {
  value: string
  note: string
}

const unquote = (s: string) => {
  const v = s.trim()
  const inner = v.length > 1 && v.startsWith('"') && v.endsWith('"') ? v.slice(1, -1).replace(/""/g, '"') : v
  return inner.replace(/^'(?=[=+\-@])/, '').trim() // the export's guard against spreadsheet formulas
}

/** Reads a pasted list or an exported CSV: one value per line, optionally with a note after a comma. */
export function parseEntries(text: string): ListEntry[] {
  const seen = new Map<string, ListEntry>()
  text.split(/\r?\n/).forEach((line, i) => {
    const l = line.trim()
    if (!l || l.startsWith('#')) return
    const m = /^("(?:[^"]|"")*"|[^,]*)(?:,(.*))?$/.exec(l)
    const value = unquote(m?.[1] ?? '')
    const note = unquote(m?.[2] ?? '').slice(0, 200)
    if (!value || (i === 0 && value === 'value' && note === 'note')) return
    seen.set(value, { value, note })
  })
  return [...seen.values()]
}

/** Adds entries to a list; the notes are keyed as the API wants them. */
export function mergeEntries(list: string, values: string[], entries: ListEntry[]) {
  const notes: Record<string, string> = {}
  for (const e of entries) if (e.note) notes[`${list}|${e.value}`] = e.note
  return { values: [...new Set([...values, ...entries.map((e) => e.value)])], notes }
}
