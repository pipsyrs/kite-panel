/** Modals, confirmations and toasts. */
import { createContext, useCallback, useContext, useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { errorMessage } from '../lib/api'
import { tt, useT } from '../lib/i18n'
import { createPortal } from 'react-dom'
import { CheckCircle2, Info, X, XCircle } from 'lucide-react'
import { cx, Button, IconButton } from './ui-core'

/* ---------- Modal ---------- */

// Open modals, newest last: only the top one takes keys, so a confirm over a modal works.
const modalStack: object[] = []

/** What Tab reaches inside root: enabled and visible. */
const focusable = (root: HTMLElement) =>
  [...root.querySelectorAll<HTMLElement>(':is(button, input, select, textarea):not(:disabled, [tabindex="-1"]), [href], [tabindex]:not([tabindex="-1"])')].filter((e) => e.getClientRects().length > 0)

export function Modal({
  open,
  onClose,
  title,
  description,
  children,
  footer,
  size = 'md',
  keyboard = true,
}: {
  open: boolean
  /** Left out: the dialog cannot be closed by the user. */
  onClose?: () => void
  title: string
  description?: ReactNode
  children: ReactNode
  footer?: ReactNode
  size?: 'sm' | 'md' | 'lg' | 'xl'
  /** false: Escape, Tab and backdrop clicks are left alone (a terminal needs them). */
  keyboard?: boolean
}) {
  const keyboardRef = useRef(keyboard)
  keyboardRef.current = keyboard
  const ref = useRef<HTMLDivElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const titleId = useId()
  const t = useT()
  useEffect(() => {
    if (!open) return
    const prev = document.activeElement as HTMLElement | null
    const token = {}
    modalStack.push(token)
    const onKey = (e: KeyboardEvent) => {
      if (!keyboardRef.current || modalStack[modalStack.length - 1] !== token) return
      if (e.key === 'Escape') closeRef.current?.()
      if (e.key === 'Tab' && ref.current) {
        const f = focusable(ref.current)
        if (!f.length) {
          ref.current.focus()
          return e.preventDefault()
        }
        const first = f[0]
        const last = f[f.length - 1]
        // The focus is nowhere after the focused button was disabled or removed.
        const lost = document.activeElement === document.body || document.activeElement === ref.current
        if (e.shiftKey && (lost || document.activeElement === first)) {
          last.focus()
          e.preventDefault()
        } else if (!e.shiftKey && (lost || document.activeElement === last)) {
          first.focus()
          e.preventDefault()
        }
      }
    }
    document.addEventListener('keydown', onKey)
    document.body.style.overflow = 'hidden'
    setTimeout(() => ref.current && (focusable(ref.current).find((e) => e.matches('input, select, textarea, button:not([data-close])')) ?? ref.current).focus(), 0)
    return () => {
      document.removeEventListener('keydown', onKey)
      modalStack.splice(modalStack.indexOf(token), 1)
      if (!modalStack.length) document.body.style.overflow = ''
      prev?.focus()
    }
  }, [open])
  if (!open) return null
  const width = { sm: 'max-w-md', md: 'max-w-lg', lg: 'max-w-2xl', xl: 'max-w-6xl' }[size]
  // m-auto centers both ways, and unlike items-center keeps the top reachable when it is taller than the screen.
  return createPortal(
    <div className="fixed inset-0 z-50 flex overflow-y-auto bg-black/40 p-4 backdrop-blur-[2px]" onMouseDown={(e) => {
        if (!keyboard || e.target !== e.currentTarget) return
        if (onClose) onClose()
        else e.preventDefault() // the focus stays in the dialog
      }}>
      <div ref={ref} tabIndex={-1} role="dialog" aria-modal="true" aria-labelledby={titleId} className={cx('m-auto w-full rounded-xl border border-border bg-surface shadow-2xl outline-none', width)}>
        <div className="flex items-start justify-between gap-4 border-b border-border px-5 py-4">
          <div>
            <h2 id={titleId} className="text-base font-semibold">
              {title}
            </h2>
            {description && <p className="mt-0.5 text-[13px] text-muted">{description}</p>}
          </div>
          {onClose && (
            <IconButton label={t('Close')} data-close onClick={onClose} className="-mr-2 -mt-1">
              <X className="size-4" />
            </IconButton>
          )}
        </div>
        <div className="max-h-[65vh] overflow-y-auto px-5 py-4">{children}</div>
        {footer && <div className="flex justify-end gap-2 border-t border-border px-5 py-3">{footer}</div>}
      </div>
    </div>,
    document.body,
  )
}

/* ---------- Confirm dialog ---------- */

export function ConfirmModal({
  open,
  title,
  message,
  confirmLabel,
  cancelLabel,
  danger,
  success,
  confirmDisabled,
  onConfirm,
  onClose,
}: {
  open: boolean
  title: string
  message?: ReactNode
  confirmLabel?: string
  /** Replaces Cancel where cancelling is itself the action. */
  cancelLabel?: string
  danger?: boolean
  /** Toast shown when onConfirm resolves. */
  success?: string
  confirmDisabled?: boolean
  /** A throw keeps the dialog open and shows the error as a toast. */
  onConfirm: () => Promise<void> | void
  onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const t = useT()
  const toast = useToast()
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={title}
      size="sm"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {cancelLabel ?? t('Cancel')}
          </Button>
          <Button
            variant={danger ? 'danger' : 'primary'}
            loading={busy}
            disabled={confirmDisabled}
            onClick={async () => {
              setBusy(true)
              try {
                await onConfirm()
                if (success) toast('ok', success)
                onClose()
              } catch (e) {
                toast('danger', errorMessage(e))
              } finally {
                setBusy(false)
              }
            }}
          >
            {confirmLabel ?? t('Confirm')}
          </Button>
        </>
      }
    >
      {message && <div className="text-sm text-muted">{message}</div>}
    </Modal>
  )
}

export interface ConfirmOptions {
  title: string
  message?: ReactNode
  confirmLabel?: string
  danger?: boolean
}

const ConfirmContext = createContext<(o: ConfirmOptions) => Promise<boolean>>(() => Promise.resolve(false))

/** Hosts one shared ConfirmModal for useConfirm(); sits inside ToastProvider. */
export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [opts, setOpts] = useState<ConfirmOptions | null>(null)
  const resolver = useRef<((ok: boolean) => void) | null>(null)
  const agreed = useRef(false)
  const settle = useCallback((ok: boolean) => {
    resolver.current?.(ok)
    resolver.current = null
    setOpts(null)
  }, [])
  const ask = useCallback(
    (o: ConfirmOptions) =>
      new Promise<boolean>((resolve) => {
        resolver.current?.(false) // a newer question cancels a pending one
        resolver.current = resolve
        setOpts(o)
      }),
    [],
  )
  return (
    <ConfirmContext.Provider value={ask}>
      {children}
      <ConfirmModal
        open={!!opts}
        title={opts?.title ?? ''}
        message={opts?.message}
        confirmLabel={opts?.confirmLabel}
        danger={opts?.danger}
        // Answered once, when the dialog closes: a question asked right after stays open.
        onConfirm={() => void (agreed.current = true)}
        onClose={() => {
          const ok = agreed.current
          agreed.current = false
          settle(ok)
        }}
      />
    </ConfirmContext.Provider>
  )
}

/** Promise-based replacement for window.confirm: `if (!(await confirm({ title }))) return`. */
export const useConfirm = () => useContext(ConfirmContext)

/** Resolves true when there is nothing to lose or the user agrees to discard unsaved edits. */
export function useConfirmDiscard() {
  const confirm = useConfirm()
  const t = useT()
  return useCallback(
    (dirty: boolean) =>
      dirty ? confirm({ title: t('Discard unsaved changes?'), message: t('Edits you have not saved are lost.'), confirmLabel: t('Discard'), danger: true }) : Promise.resolve(true),
    [confirm, t],
  )
}

/* ---------- Toasts ---------- */

interface Toast {
  id: number
  tone: 'ok' | 'danger' | 'info'
  text: string
}
const ToastContext = createContext<(tone: Toast['tone'], text: string) => void>(() => {})

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([])
  const push = useCallback((tone: Toast['tone'], text: string) => {
    const id = Date.now() + Math.random()
    setToasts((t) => [...t.slice(-3), { id, tone, text }])
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), 4500)
  }, [])
  return (
    <ToastContext.Provider value={push}>
      {children}
      <div className="pointer-events-none fixed right-4 bottom-4 z-[60] flex w-[min(360px,calc(100vw-2rem))] flex-col gap-2" aria-live="polite">
        {toasts.map((t) => {
          const Icon = t.tone === 'ok' ? CheckCircle2 : t.tone === 'danger' ? XCircle : Info
          return (
            <div key={t.id} className="pointer-events-auto flex items-start gap-2.5 rounded-xl border border-border bg-surface px-4 py-3 text-sm shadow-lg">
              <Icon className={cx('mt-px size-4 shrink-0', t.tone === 'ok' ? 'text-ok-text' : t.tone === 'danger' ? 'text-danger-text' : 'text-primary-text')} aria-hidden />
              <span>{tt(t.text)}</span>
            </div>
          )
        })}
      </div>
    </ToastContext.Provider>
  )
}

export const useToast = () => useContext(ToastContext)

/** Copies text: `copied` is true for a moment, and only when it worked (plain HTTP has no clipboard). */
export function useCopy() {
  const toast = useToast()
  const t = useT()
  const [copied, setCopied] = useState(false)
  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch {
      toast('danger', t('The browser blocked the clipboard.'))
    }
  }
  return { copied, copy }
}
