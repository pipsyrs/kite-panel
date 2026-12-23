import { useEffect, useRef, useState } from 'react'
import { Loader2, Power, RotateCw, Server } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useT } from '../lib/i18n'
import { realtime } from '../lib/realtime'
import { Alert, Button, ConfirmModal, IconButton, Modal, useToast } from './ui'

type Target = 'panel' | 'server'

const LATE = 5 * 60_000

const started = async () => (await api.get<{ started: number }>('/system/info')).started

/** Top-bar button: restart the panel or the whole server, after a confirmation. */
export function RestartMenu() {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const [open, setOpen] = useState(false)
  const [asking, setAsking] = useState<Target | null>(null)
  const [waiting, setWaiting] = useState<{ target: Target; since: number } | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const close = (e: MouseEvent) => ref.current && !ref.current.contains(e.target as Node) && setOpen(false)
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', close)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])
  if (!can('system.restart')) return null
  const items: { target: Target; icon: typeof Server; label: string; hint: string }[] = [
    { target: 'panel', icon: RotateCw, label: t('Restart panel'), hint: t('Websites stay online') },
    { target: 'server', icon: Server, label: t('Restart server'), hint: t('Everything goes offline for a moment') },
  ]
  return (
    <div className="relative" ref={ref}>
      <IconButton label={t('Restart')} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <Power className="size-[18px]" />
      </IconButton>
      {open && (
        <div role="menu" className="absolute right-0 z-40 mt-1 w-64 rounded-xl border border-border bg-surface p-1 shadow-lg">
          {items.map(({ target, icon: Icon, label, hint }) => (
            <button
              key={target}
              role="menuitem"
              type="button"
              onClick={() => {
                setOpen(false)
                setAsking(target)
              }}
              className="flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left hover:bg-surface-2"
            >
              <Icon className="size-4 shrink-0 text-muted" aria-hidden />
              <span>
                <span className="block text-sm">{label}</span>
                <span className="block text-xs text-subtle">{hint}</span>
              </span>
            </button>
          ))}
        </div>
      )}
      <ConfirmModal
        open={!!asking}
        danger={asking === 'server'}
        title={asking === 'server' ? t('Restart the whole server?') : t('Restart the panel?')}
        message={
          asking === 'server'
            ? t('Every website, database, mail and terminal session on this server goes offline until it has started again, usually one to three minutes.')
            : t('The panel is away for a few seconds and open terminals are closed. Websites and databases keep running.')
        }
        confirmLabel={asking === 'server' ? t('Restart server') : t('Restart panel')}
        onClose={() => setAsking(null)}
        onConfirm={async () => {
          const target = asking!
          const since = await started()
          const r = await api.post<{ dry_run?: boolean }>('/system/restart', { target })
          if (r.dry_run) return toast('info', t('Dry-run agent: the server was not restarted.'))
          realtime.setQuiet(true) // this dialog replaces "Connection lost"
          setWaiting({ target, since })
        }}
      />
      {waiting && <Restarting {...waiting} onGiveUp={() => setWaiting(null)} />}
    </div>
  )
}

/** Covers the page until a newly started panel answers, then reloads it. */
function Restarting({ target, since, onGiveUp }: { target: Target; since: number; onGiveUp: () => void }) {
  const t = useT()
  const [late, setLate] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    let stop = false
    const begun = Date.now()
    const poll = async () => {
      if (stop) return
      try {
        if ((await started()) !== since) return window.location.reload()
        setError('')
      } catch (e) {
        setError(errorMessage(e)) // expected while it is down
      }
      if (Date.now() - begun > LATE) setLate(true)
      timer = setTimeout(poll, 2000)
    }
    let timer = setTimeout(poll, 2000)
    return () => {
      stop = true
      clearTimeout(timer)
      realtime.setQuiet(false)
    }
  }, [since])
  return (
    <Modal
      open
      size="sm"
      title={target === 'server' ? t('Restarting the server') : t('Restarting the panel')}
      footer={
        late && (
          <Button variant="secondary" onClick={onGiveUp}>
            {t('Close')}
          </Button>
        )
      }
    >
      <p className="flex items-center gap-2 text-sm font-medium" role="status">
        <Loader2 className="size-4 animate-spin text-primary" aria-hidden /> {t('Waiting for the panel to come back…')}
      </p>
      <p className="mt-3 text-[13px] text-muted">{t('Keep this page open: it reloads by itself.')}</p>
      {late && (
        <div className="mt-4">
          <Alert tone="warn">
            {t('This takes longer than usual. Check the server at your hosting provider.')} {error}
          </Alert>
        </div>
      )}
    </Modal>
  )
}
