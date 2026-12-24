import { useCallback, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { Bot, Check, Loader2, Square, X } from 'lucide-react'
import { AGENT_LINGER, agentWork, withCall, type AgentCall } from '../lib/claude'
import { ago } from '../lib/format'
import { useT } from '../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'

// The panel's own sign that an AI agent is working in it: a frame around every page, what the
// agent does and a button to cut it off.

/** Follows the agent's calls. `loaded` and `now` (the server's clock) come from GET /mcp. */
export function useAgent(loaded: AgentCall[] | undefined, now: number | undefined, reload: () => void) {
  const [calls, setCalls] = useState<AgentCall[]>([])
  const [skew, setSkew] = useState(0) // this computer's clock minus the server's
  const [, tick] = useState(0)
  useEffect(() => {
    if (!loaded || !now) return
    setCalls(loaded)
    setSkew(Date.now() - now)
  }, [loaded, now])
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type === 'mcp.call') setCalls((list) => withCall(list, e.data as AgentCall))
        else if (e.type === 'mcp.stopped' || e.type === 'connection.restored') reload()
      },
      [reload],
    ),
  )
  const work = agentWork(calls, Date.now() - skew)
  const until = work?.ended_at ? work.ended_at + skew + AGENT_LINGER : 0
  useEffect(() => {
    if (!until) return
    const id = setTimeout(() => tick((n) => n + 1), Math.max(until - Date.now(), 0) + 50)
    return () => clearTimeout(id)
  }, [until])
  return { calls, work, skew }
}

export function AgentFrame({ work, onStop }: { work: AgentCall; onStop: () => void }) {
  const t = useT()
  return createPortal(
    <>
      <div className="kp-agent-frame pointer-events-none fixed inset-0 z-[55]" aria-hidden />
      <div className="pointer-events-none fixed inset-x-0 bottom-3 z-40 flex justify-center px-3 sm:top-16 sm:bottom-auto">
        <div className="pointer-events-auto flex max-w-full items-center gap-3 rounded-xl bg-primary py-2 pr-2 pl-3.5 text-on-primary shadow-lg sm:max-w-lg sm:rounded-t-none">
          <Bot className="size-5 shrink-0 animate-pulse" aria-hidden />
          <div className="min-w-0 text-[13px] leading-snug">
            <div className="font-medium" role="status">
              {t('An AI agent is working here')}
            </div>
            <div className="truncate text-xs opacity-90">
              {t(work.title)}
              {work.detail && `: ${work.detail}`}
            </div>
          </div>
          <button type="button" onClick={onStop} className="flex shrink-0 cursor-pointer items-center gap-1.5 rounded-lg bg-on-primary/15 px-2.5 py-1.5 text-xs font-medium hover:bg-on-primary/25 focus-visible:outline-on-primary">
            <Square className="size-3 fill-current" aria-hidden />
            {t('Stop')}
          </button>
        </div>
      </div>
    </>,
    document.body,
  )
}

/** The latest calls, reads included. */
export function AgentHistory({ calls, skew }: { calls: AgentCall[]; skew: number }) {
  const t = useT()
  if (!calls.length) return null
  return (
    <section aria-label={t('Recent AI activity')}>
      <h3 className="mb-1.5 text-[13px] font-medium">{t('Recent AI activity')}</h3>
      <ul className="max-h-56 divide-y divide-border overflow-y-auto rounded-lg border border-border text-[13px]" tabIndex={0}>
        {calls.map((c) => (
          <li key={c.id} className="flex items-center gap-2.5 px-3 py-2">
            {!c.ended_at ? (
              <Loader2 className="size-4 shrink-0 animate-spin text-primary-text" aria-label={t('Running')} />
            ) : c.ok ? (
              <Check className="size-4 shrink-0 text-ok" aria-label={t('Done')} />
            ) : (
              <X className="size-4 shrink-0 text-danger" aria-label={t('Failed')} />
            )}
            <span className="min-w-0 flex-1 truncate" title={c.detail}>
              {t(c.title)}
              {c.detail && <span className="text-muted">: {c.detail}</span>}
            </span>
            <span className="shrink-0 text-xs text-muted">
              {c.connection} · {ago((c.started_at + skew) / 1000)}
            </span>
          </li>
        ))}
      </ul>
      <p className="mt-1.5 text-xs text-muted">{t('The latest 50 actions since the panel started. Changes also stay in the activity log.')}</p>
    </section>
  )
}
