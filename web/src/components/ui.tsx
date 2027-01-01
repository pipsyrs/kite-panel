import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react'
import { tn, tt, useT } from '../lib/i18n'
import { createPortal } from 'react-dom'
import { Loader2, MoreHorizontal } from 'lucide-react'
import { cx, IconButton } from './ui-core'

// The panel's UI kit; split into modules, re-exported here so imports stay './ui'.
export * from './ui-core'
export * from './ui-form'
export * from './ui-feedback'
export * from './ui-overlay'

/* ---------- Tabs ---------- */

export function Tabs<T extends string>({ value, onChange, tabs }: { value: T; onChange: (v: T) => void; tabs: { value: T; label: ReactNode }[] }) {
  const list = useRef<HTMLDivElement>(null)
  // On a phone the open tab can be outside the visible part of the row.
  useEffect(() => {
    const row = list.current
    const tab = row?.querySelector<HTMLElement>('[aria-selected=true]')
    if (row && tab) row.scrollLeft = tab.offsetLeft - row.offsetLeft - (row.clientWidth - tab.clientWidth) / 2
  }, [value])
  return (
    <div ref={list} role="tablist" className="kp-noscrollbar flex gap-1 overflow-x-auto overflow-y-hidden shadow-[inset_0_-1px_0_var(--kp-border)]">
      {tabs.map((t) => (
        <button
          key={t.value}
          role="tab"
          type="button"
          aria-selected={value === t.value}
          onClick={() => onChange(t.value)}
          className={cx(
            'inline-flex h-10 shrink-0 items-center gap-2 border-b-2 px-3 text-sm font-medium whitespace-nowrap transition-colors',
            value === t.value ? 'border-primary text-fg' : 'border-transparent text-muted hover:text-fg',
          )}
        >
          {tn(t.label)}
        </button>
      ))}
    </div>
  )
}

/* ---------- Table ---------- */

/** On phones every row is a card, with the column names in front of the values (.kp-table). */
export function Table({ children }: { children: ReactNode }) {
  const table = useRef<HTMLTableElement>(null)
  useLayoutEffect(() => {
    const heads = [...(table.current?.querySelectorAll('thead th') ?? [])].map((h) => h.textContent ?? '')
    for (const row of table.current?.querySelectorAll('tbody tr') ?? []) {
      ;[...row.children].forEach((cell, i) => ((cell as HTMLElement).dataset.label = heads[i] ?? ''))
    }
  })
  return (
    <div className="relative overflow-x-auto">
      <table ref={table} className="kp-table w-full text-left text-sm [&_td]:whitespace-nowrap [&_th]:whitespace-nowrap [&_td]:px-5 [&_td]:py-3 [&_th]:h-10 [&_th]:px-5 [&_th]:text-xs [&_th]:font-medium [&_th]:text-muted [&_th]:uppercase [&_th]:tracking-wide [&_tbody_tr]:border-t [&_tbody_tr]:border-border [&_tbody_tr:hover]:bg-surface-2/60">
        {children}
      </table>
    </div>
  )
}

export interface MenuItem {
  label: string
  icon: ReactNode
  onClick: () => void
  danger?: boolean
  hidden?: boolean
  /** Its task is running: shown with a spinner and not clickable. */
  loading?: boolean
}

/**
 * "…" actions menu. Rendered in a portal with fixed positioning so cards and scrolling
 * tables never clip it; opens upwards when there is no room below.
 */
export function ActionMenu({ items, label }: { items: MenuItem[]; label?: string }) {
  const t = useT()
  label ??= t('Actions')
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)
  const btn = useRef<HTMLButtonElement>(null)
  const menu = useRef<HTMLDivElement>(null)
  const visible = items.filter((i) => !i.hidden)

  useLayoutEffect(() => {
    if (!open || !btn.current || !menu.current) return
    const b = btn.current.getBoundingClientRect()
    const m = menu.current.getBoundingClientRect()
    const gap = 4
    const below = b.bottom + gap + m.height <= window.innerHeight - 8
    setPos({
      top: below ? b.bottom + gap : Math.max(8, b.top - gap - m.height),
      left: Math.min(Math.max(8, b.right - m.width), window.innerWidth - m.width - 8),
    })
  }, [open])

  // Once placed (a hidden element takes no focus) the keyboard works in the menu.
  useEffect(() => {
    if (open && pos) menu.current?.querySelector<HTMLElement>('button:not(:disabled)')?.focus({ preventScroll: true })
  }, [open, pos])

  const onMenuKey = (e: ReactKeyboardEvent<HTMLElement>) => {
    const list = [...(menu.current?.querySelectorAll<HTMLElement>('button:not(:disabled)') ?? [])]
    const i = list.indexOf(document.activeElement as HTMLElement)
    const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: -1 }[e.key]
    if (to !== undefined) {
      e.preventDefault()
      list.at(to % list.length)?.focus()
    } else if (e.key === 'Escape' || e.key === 'Tab') {
      e.preventDefault()
      e.stopPropagation() // a dialog below stays open
      setOpen(false)
      btn.current?.focus()
    }
  }

  useEffect(() => {
    if (!open) return
    const close = () => setOpen(false)
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (!menu.current?.contains(t) && !btn.current?.contains(t)) close()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        close()
        btn.current?.focus()
      }
    }
    const onScroll = (e: Event) => {
      if (!menu.current?.contains(e.target as Node)) close()
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', close)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', close)
    }
  }, [open])

  if (!visible.length) return null
  return (
    <>
      <IconButton
        ref={btn}
        label={label}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => {
          setPos(null)
          setOpen((o) => !o)
        }}
      >
        <MoreHorizontal className="size-4" />
      </IconButton>
      {open &&
        createPortal(
          <div
            ref={menu}
            role="menu"
            onKeyDown={onMenuKey}
            style={{ top: pos?.top ?? 0, left: pos?.left ?? 0, visibility: pos ? 'visible' : 'hidden' }}
            className="fixed z-50 w-48 overflow-hidden rounded-lg border border-border bg-surface py-1 shadow-lg"
          >
            {visible.map((i) => (
              <button
                key={i.label}
                type="button"
                role="menuitem"
                disabled={i.loading}
                className={cx('flex w-full items-center gap-2.5 px-3 py-2 text-left text-[13px] hover:bg-surface-2 focus-visible:bg-surface-2 focus-visible:outline-none disabled:opacity-50', i.danger && 'text-danger')}
                onClick={() => {
                  setOpen(false)
                  btn.current?.focus() // a dialog opened by the item returns the focus here
                  i.onClick()
                }}
              >
                <span className="text-muted [&>svg]:size-4">{i.loading ? <Loader2 className="animate-spin" aria-hidden /> : i.icon}</span>
                {tt(i.label)}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </>
  )
}
