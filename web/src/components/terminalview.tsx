import { useEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { FolderOpen, RotateCcw, ShieldAlert } from 'lucide-react'
import { Badge, Button, cx, Modal, useConfirm } from './ui'
import { tt, useT } from '../lib/i18n'
import { ensureSudo } from '../lib/api'

export type TermState = 'connecting' | 'open' | 'closed'

const bg = '#000000'

/**
 * An xterm.js shell over /api/terminal. query selects the folder and user (site, as, sub, path);
 * changing query or session opens a new session.
 */
export function TerminalView({ query, session = 0, onState, className }: { query: string; session?: number; onState?: (s: TermState) => void; className?: string }) {
  const t = useT()
  const confirm = useConfirm()
  const box = useRef<HTMLDivElement>(null)
  const stateRef = useRef(onState)
  stateRef.current = onState
  // xterm's default asks with the browser's confirm(): ask with the panel's dialog instead.
  const openLink = useRef<(url: string) => void>(() => {})
  openLink.current = async (url: string) => {
    let u: URL
    try {
      u = new URL(url)
    } catch {
      return
    }
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return // never javascript: or file: from terminal output
    const ok = await confirm({ title: t('Open this link?'), message: <span className="font-mono break-all">{u.href}</span>, confirmLabel: t('Open') })
    if (ok) window.open(u.href, '_blank', 'noopener,noreferrer')
  }

  useEffect(() => {
    const el = box.current
    if (!el) return
    const setState = (s: TermState) => stateRef.current?.(s)
    const term = new XTerm({
      cursorBlink: true,
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      fontSize: 13,
      scrollback: 5000,
      theme: { background: bg, foreground: '#d6d7ec', cursor: '#a5a6f6', selectionBackground: '#3b3d6b' },
      linkHandler: { activate: (_e, text) => openLink.current(text) },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(el)
    fit.fit()
    setState('connecting')

    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    let ws: WebSocket | null = null
    let dead = false
    const enc = new TextEncoder()
    const sendSize = () => ws?.readyState === WebSocket.OPEN && ws.send(`${term.cols},${term.rows}`)
    // A root shell needs a recently confirmed session (sudo mode).
    ensureSudo()
      .catch(() => false)
      .then((ok) => {
        if (dead) return
        if (!ok) {
          setState('closed')
          term.write(`\r\n\x1b[33m[${tt('confirmation required')}]\x1b[0m\r\n`)
          return
        }
        const sock = new WebSocket(`${proto}://${location.host}/api/terminal${query ? `?${query}` : ''}`)
        ws = sock
        sock.binaryType = 'arraybuffer'
        // dead: a closed session must not touch the state or screen of the next one.
        sock.onopen = () => {
          if (dead) return
          setState('open')
          sendSize()
          term.focus()
        }
        sock.onmessage = (m) => !dead && term.write(new Uint8Array(m.data as ArrayBuffer))
        sock.onclose = (e) => {
          if (dead) return
          setState('closed')
          term.write(`\r\n\x1b[33m[${tt('session closed')}${e.reason ? `: ${tt(e.reason)}` : ''}]\x1b[0m\r\n`)
        }
      })
    const input = term.onData((d) => ws?.readyState === WebSocket.OPEN && ws.send(enc.encode(d)))
    const resize = term.onResize(sendSize)
    const ro = new ResizeObserver(() => {
      try {
        fit.fit()
      } catch {
        /* element hidden */
      }
    })
    ro.observe(el)
    return () => {
      ro.disconnect()
      input.dispose()
      resize.dispose()
      dead = true
      ws?.close()
      term.dispose()
    }
  }, [session, query])

  // The padding sits on the wrapper: FitAddon sizes the terminal from the inner box.
  return (
    <div className={cx('rounded-lg px-4 py-3', className)} style={{ background: bg }}>
      <div ref={box} className="h-full w-full" aria-label={t('Terminal')} />
    </div>
  )
}

export function TermBadge({ state }: { state: TermState }) {
  const t = useT()
  return <Badge tone={state === 'open' ? 'ok' : state === 'connecting' ? 'primary' : 'neutral'}>{state === 'open' ? t('Connected') : state === 'connecting' ? t('Connecting…') : t('Closed')}</Badge>
}

/** A terminal in a dialog, so the current page (e.g. Files) stays where it is. */
export function TerminalModal({ query, folder, asRoot, onClose }: { query: string; folder: string; asRoot: boolean; onClose: () => void }) {
  const t = useT()
  const [state, setState] = useState<TermState>('connecting')
  const [session, setSession] = useState(0)
  return (
    <Modal
      open
      size="xl"
      keyboard={false}
      onClose={onClose}
      title={t('Terminal')}
      description={
        <span className="flex min-w-0 items-center gap-1.5">
          <FolderOpen className="size-4 shrink-0" aria-hidden />
          <span className="truncate font-mono">{folder}</span>
        </span>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-3 text-[13px]">
          <TermBadge state={state} />
          {asRoot ? (
            <span className="flex items-center gap-2 text-warn-text">
              <ShieldAlert className="size-4 shrink-0" aria-hidden /> {t('Commands run as root: double-check before pressing Enter.')}
            </span>
          ) : (
            <span className="text-muted">{t('Files you create belong to the website, and other websites are out of reach.')}</span>
          )}
          <Button size="sm" variant="secondary" className="ml-auto" icon={<RotateCcw className="size-3.5" />} onClick={() => setSession((n) => n + 1)}>
            {t('New session')}
          </Button>
        </div>
        <TerminalView query={query} session={session} onState={setState} className="h-[55vh] min-h-[280px]" />
      </div>
    </Modal>
  )
}
