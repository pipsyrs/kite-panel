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

/**
 * A name for this server that claude.ai can use, "" when the user has to choose one. sslip.io turns
 * an IP address into a name. The panel's own name does not fit while it has its own certificate.
 */
export function suggestDomain(host: string, selfSigned: boolean) {
  const ip = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(host)
  if (ip) {
    const [a, b] = [Number(ip[1]), Number(ip[2])]
    const local = a === 0 || a === 10 || a === 127 || a >= 224 || (a === 100 && b >= 64 && b < 128) || (a === 169 && b === 254) || (a === 172 && b >= 16 && b < 32) || (a === 192 && b === 168)
    return local ? '' : `${host.replaceAll('.', '-')}.sslip.io`
  }
  return selfSigned || !host.includes('.') || host.includes(':') ? '' : host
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

/** A tool call of the AI agent; times in milliseconds of the server's clock. */
export interface AgentCall {
  id: number
  key_id: string
  connection: string
  title: string
  detail: string
  started_at: number
  /** 0 while it runs. */
  ended_at: number
  ok: boolean
  /** The connection was cut off. */
  stopped: boolean
}

/** The agent thinks between two calls, which the panel cannot see: the indicator stays this long. */
export const AGENT_LINGER = 8000

/** What the agent is doing now, undefined when it is not working. Calls are newest first. */
export function agentWork(calls: AgentCall[], now: number) {
  const live = calls.filter((c) => !c.stopped)
  return live.find((c) => !c.ended_at) ?? live.find((c) => now - c.ended_at < AGENT_LINGER)
}

/** Adds a call or replaces an earlier state of it. */
export function withCall(calls: AgentCall[], c: AgentCall) {
  return [c, ...calls.filter((x) => x.id !== c.id)].sort((a, b) => b.id - a.id).slice(0, 50)
}
