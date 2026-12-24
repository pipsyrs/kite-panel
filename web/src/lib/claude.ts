/** State of the Claude (MCP) connections, and the command that adds one to Claude Code. */
export type ClaudeState = 'none' | 'waiting' | 'connected' | 'expired'

interface Connection {
  expires_at: number | null
  last_used_at: number | null
}

export function connectionState(c: Connection, now: number): ClaudeState {
  if (c.expires_at && c.expires_at <= now) return 'expired'
  return c.last_used_at ? 'connected' : 'waiting'
}

/** The best state of all connections: one that works is enough. */
export function claudeStatus(list: Connection[], now: number): ClaudeState {
  const all = list.map((c) => connectionState(c, now))
  return (['connected', 'waiting', 'expired'] as const).find((s) => all.includes(s)) ?? 'none'
}

/** Opens claude.ai with the custom connector dialog filled in. The key is never part of the link. */
export function claudeInstallLink(url: string, host: string) {
  const q = new URLSearchParams({ modal: 'add-custom-connector', connectorName: `KitePanel ${host}`, connectorUrl: url })
  return `https://claude.ai/customize/connectors?${q.toString().replaceAll('+', '%20')}`
}

/** One name per panel, so that several servers can be connected side by side. */
export function claudeCommand(url: string, token: string, host: string) {
  const name = `kitepanel-${host.replace(/[^a-zA-Z0-9]+/g, '-').replace(/^-|-$/g, '')}`
  return `claude mcp add --transport http --scope user ${name} ${url} --header "Authorization: Bearer ${token}"`
}
