import { useCallback, useEffect, useRef, useState } from 'react'
import { useRealtimeEvent, type RtEvent } from './realtime'

export interface LiveOptions {
  /** Realtime events that mean the data changed (reloaded at most once per minGap). */
  on?: (e: RtEvent) => boolean
  /** Fallback reload interval in ms (0 = none): for what no event announces. */
  every?: number
  minGap?: number
  enabled?: boolean
}

/**
 * Keeps a view live: reloads on matching realtime events and every `every` ms, never while
 * the browser tab is hidden, and once more when it shows again. Returns when data last arrived.
 */
export function useLive(reload: () => unknown, { on, every = 15_000, minGap = 2000, enabled = true }: LiveOptions = {}) {
  const [updatedAt, setUpdatedAt] = useState(() => Date.now())
  const last = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const fn = useRef(reload)
  fn.current = reload
  const match = useRef(on)
  match.current = on

  const run = useCallback(() => {
    clearTimeout(timer.current)
    timer.current = undefined
    last.current = Date.now()
    Promise.resolve(fn.current()).then((ok) => ok !== false && setUpdatedAt(Date.now()))
  }, [])

  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        const restored = e.type === 'connection.restored' // events were missed meanwhile
        if (!enabled || !(restored || match.current?.(e)) || document.hidden || timer.current) return
        timer.current = setTimeout(run, Math.max(0, last.current + minGap - Date.now()))
      },
      [enabled, minGap, run],
    ),
  )

  useEffect(() => {
    if (!enabled) return
    const id = every > 0 ? setInterval(() => !document.hidden && run(), every) : undefined
    const onShow = () => !document.hidden && run()
    document.addEventListener('visibilitychange', onShow)
    return () => {
      clearInterval(id)
      clearTimeout(timer.current)
      timer.current = undefined
      document.removeEventListener('visibilitychange', onShow)
    }
  }, [enabled, every, run])

  return updatedAt
}

/** A finished background task, optionally only of these action prefixes. */
export const jobDone =
  (...prefixes: string[]) =>
  (e: RtEvent) =>
    e.type === 'job.done' && (!prefixes.length || prefixes.some((p) => String((e.data as { action?: string })?.action ?? '').startsWith(p)))
