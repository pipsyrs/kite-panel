import { useEffect, useSyncExternalStore } from 'react'
import type { Metrics } from './types'

// One WebSocket per tab. Keeps the latest metrics and a short history of the host
// for live charts, and lets components subscribe to other events (jobs, status).

export interface RtEvent {
  type: string
  data?: unknown
}

const HISTORY = 90 // samples (~3 min at 2s)
const HISTORY_SECONDS = 180

/** Adds samples to the live history: the new ones win where both have a time, and old ones drop out. */
export function addSamples(have: Metrics[], add: Metrics[]): Metrics[] {
  if (!add.length) return have
  const oldest = add[add.length - 1].ts - HISTORY_SECONDS
  return [...have.filter((m) => m.ts < add[0].ts && m.ts > oldest), ...add].slice(-HISTORY)
}

const CHECK_EVERY = 2000 // while the panel cannot be reached
const SILENCE = 6000 // metrics come every 2 s: longer without any message deserves a look

/** Whether the panel answers. A proxy answers 5xx for a panel that is down. */
async function reachable(again = true): Promise<boolean> {
  try {
    const r = await fetch('/api/health', { cache: 'no-store', signal: AbortSignal.timeout(4000) })
    return r.status < 500
  } catch (e) {
    if (!again || (e as Error).name === 'TimeoutError') return false
    // Leaving the page cancels requests too, and that is no lost connection: ask once more.
    await new Promise((r) => setTimeout(r, 250))
    return reachable(false)
  }
}

type Listener = () => void

class Realtime {
  private ws: WebSocket | null = null
  private retry = 1000
  private timer: ReturnType<typeof setTimeout> | undefined
  private stopped = true
  private listeners = new Set<Listener>()
  private handlers = new Set<(e: RtEvent) => void>()
  latest: Metrics | null = null
  history: Metrics[] = []
  online: boolean | null = null // null: unknown until the first event
  connected = false
  /** The panel itself does not answer. A closed socket alone is not enough: some proxies block WebSockets. */
  lost = false
  /** An update shows its own progress while the panel restarts. */
  quiet = false
  private checking = false
  private lastMessage = 0
  private lastCheck = 0
  private watch: AbortController | null = null
  version = 0
  /** Runs when the panel closes the socket because the session ended. */
  onExpired: (() => void) | null = null

  start() {
    if (!this.stopped) return
    this.stopped = false
    const watch = new AbortController()
    this.watch = watch
    const { signal } = watch
    window.addEventListener('offline', () => void this.check(), { signal })
    window.addEventListener('online', () => this.wake(), { signal })
    document.addEventListener('visibilitychange', () => !document.hidden && this.wake(), { signal })
    // A cut cable closes no socket: notice the silence.
    const id = setInterval(() => {
      if (this.connected && !document.hidden && Date.now() - Math.max(this.lastMessage, this.lastCheck) > SILENCE) void this.check()
    }, 2000)
    signal.addEventListener('abort', () => clearInterval(id))
    this.connect()
  }

  stop() {
    this.stopped = true
    this.watch?.abort()
    clearTimeout(this.timer) // or a quick sign-in would open two sockets
    this.lost = false
    this.drop()
    this.bump()
  }

  setQuiet(quiet: boolean) {
    this.quiet = quiet
    this.bump()
  }

  /** Asks the panel itself whether it can be reached; while it cannot, asks again until it can. */
  async check() {
    if (this.stopped || this.checking) return
    this.checking = true
    const ok = await reachable()
    this.checking = false
    this.lastCheck = Date.now()
    if (this.stopped) return
    if (!ok) {
      this.lost = true
      this.drop()
      this.bump()
      clearTimeout(this.timer)
      this.timer = setTimeout(() => void this.check(), CHECK_EVERY)
    } else if (this.lost) {
      this.lost = false
      this.retry = 1000
      this.connect()
      this.bump()
      this.onExpired?.() // the session may have ended meanwhile
      this.handle({ type: 'connection.restored' })
    } else if (this.connected && this.online && Date.now() - this.lastMessage > SILENCE) {
      this.drop() // the panel answers but this socket is dead, e.g. after changing networks
      this.connect()
      this.bump()
    }
  }

  /** Back online or back on this tab: do not sit out the waiting time. */
  private wake() {
    if (this.lost || this.connected) return void this.check()
    this.retry = 1000
    this.drop()
    this.connect()
  }

  private drop() {
    const ws = this.ws
    this.ws = null
    this.connected = false
    ws?.close()
  }

  private connect() {
    clearTimeout(this.timer)
    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    const ws = new WebSocket(`${proto}://${location.host}/api/ws`)
    this.ws = ws
    ws.onopen = () => {
      this.retry = 1000
      this.connected = true
      this.online = null // the agent may have come or gone meanwhile
      this.lastMessage = Date.now()
      this.bump()
    }
    ws.onmessage = (m) => {
      this.lastMessage = Date.now()
      let ev: RtEvent
      try {
        ev = JSON.parse(m.data)
      } catch {
        return
      }
      this.handle(ev)
    }
    ws.onclose = (e) => {
      if (this.ws !== ws) return // replaced by a newer socket
      this.connected = false
      this.bump()
      if (this.stopped) return
      if (e.code === 1008) this.onExpired?.()
      this.timer = setTimeout(() => !this.stopped && this.connect(), this.retry)
      this.retry = Math.min(this.retry * 2, 30000)
      void this.check()
    }
  }

  private handle(ev: RtEvent) {
    if (ev.type === 'metrics') {
      const m = ev.data as Metrics
      this.latest = m
      this.history = addSamples(this.history, [m])
      this.online = true
    } else if (ev.type === 'metrics.history') {
      // Sent once per connection: the charts go on where they were after a page refresh.
      this.history = addSamples(this.history, ev.data as Metrics[])
    } else if (ev.type === 'server.online') {
      this.online = true
    } else if (ev.type === 'server.offline') {
      this.online = false
      this.latest = null
    }
    this.handlers.forEach((fn) => fn(ev))
    if (ev.type.startsWith('metrics') || ev.type.startsWith('server.')) this.bump()
  }

  private bump() {
    this.version++
    this.listeners.forEach((l) => l())
  }

  subscribe = (l: Listener) => {
    this.listeners.add(l)
    return () => this.listeners.delete(l)
  }

  on(fn: (e: RtEvent) => void) {
    this.handlers.add(fn)
    return () => {
      this.handlers.delete(fn)
    }
  }
}

export const realtime = new Realtime()

/** Re-renders whenever metrics or server status change. */
export function useRealtime() {
  useSyncExternalStore(realtime.subscribe, () => realtime.version)
  return realtime
}

/** Calls fn for every realtime event (stable across renders when fn is memoised by caller). */
export function useRealtimeEvent(fn: (e: RtEvent) => void) {
  useEffect(() => realtime.on(fn), [fn])
}
