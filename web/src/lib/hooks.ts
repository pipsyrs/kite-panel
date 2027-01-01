import { useCallback, useEffect, useRef, useState } from 'react'
import { api, ApiError, errorMessage } from './api'

/**
 * Loads a GET endpoint; `reload` refetches without clearing current data and resolves false when it failed.
 * A failed reload keeps the data next to the error, so pages show the error alone only without data.
 * After path changed, data is still that of the old path (stale) until the new one has loaded.
 */
export function useApi<T>(path: string | null) {
  const [data, setData] = useState<T | null>(null)
  const [from, setFrom] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(!!path)
  const seq = useRef(0)

  const reload = useCallback(async () => {
    if (!path) return false
    const n = ++seq.current
    setLoading(true)
    try {
      const d = await api.get<T>(path)
      if (n === seq.current) {
        setData(d)
        setFrom(path)
        setError(null)
      }
      return true
    } catch (e) {
      if (n === seq.current) {
        setError(errorMessage(e))
        if (e instanceof ApiError && e.status === 404) setData(null) // gone, not just unreachable
      }
      return false
    } finally {
      if (n === seq.current) setLoading(false)
    }
  }, [path])

  useEffect(() => {
    reload()
  }, [reload])

  return { data, setData, error, loading, reload, stale: from !== path }
}

export function useDocumentTitle(title: string, panelName = 'KitePanel') {
  useEffect(() => {
    document.title = title ? `${title} · ${panelName}` : panelName
  }, [title, panelName])
}

/**
 * Fills a form from loaded data: at first, and again only when the saved values changed, so a
 * background reload keeps what is being typed. Call the result after a save to take over the next load.
 */
export function useSavedForm<T>(data: T | null, fill: (d: T) => void) {
  const last = useRef<string | null>(null)
  const cb = useRef(fill)
  cb.current = fill
  useEffect(() => {
    if (data === null) return
    const json = JSON.stringify(data)
    if (json === last.current) return
    last.current = json
    cb.current(data)
  }, [data])
  return useCallback(() => {
    last.current = null
  }, [])
}

/** Calls reload every ms while busy is true (a fallback for missed realtime events). */
export function usePollWhile(busy: boolean, reload: () => void, ms = 4000) {
  useEffect(() => {
    if (!busy) return
    const id = setInterval(() => document.visibilityState === 'visible' && reload(), ms)
    return () => clearInterval(id)
  }, [busy, reload, ms])
}

/** The time in seconds, moving on every second while active. */
export function useNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now() / 1000)
  useEffect(() => {
    if (!active) return
    const id = setInterval(() => setNow(Date.now() / 1000), 1000)
    return () => clearInterval(id)
  }, [active])
  return now
}

/** A menu under its button: closes on a click outside of ref and on Escape. */
export function usePopover<T extends HTMLElement>() {
  const ref = useRef<T>(null)
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => !ref.current?.contains(e.target as Node) && setOpen(false)
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])
  return { ref, open, setOpen }
}

/** Shows a field's error only once the user has left the field, not while typing. */
export function useTouched() {
  const [left, setLeft] = useState<ReadonlySet<string>>(new Set())
  return {
    show: (key: string, error: string) => (left.has(key) ? error : ''),
    blur: (key: string) => () => setLeft((s) => (s.has(key) ? s : new Set(s).add(key))),
  }
}
