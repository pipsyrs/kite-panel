import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { CornerDownLeft, Globe, Search, UserCircle } from 'lucide-react'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { openPage } from '../lib/page'
import type { Site } from '../lib/types'
import { navGroups, overviewPages } from '../layout/nav'
import { cx, Modal } from './ui'

interface Command {
  id: string
  label: string
  hint: string
  to: string
  icon: typeof Globe
}

/** Ctrl/Cmd+K, or "/" outside a text field. */
function isOpenKey(e: globalThis.KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') return true
  const el = e.target as HTMLElement
  const typing = el.isContentEditable || /^(input|textarea|select)$/i.test(el.tagName)
  return e.key === '/' && !typing && !e.ctrlKey && !e.metaKey && !e.altKey
}

/** Quick jump to any page or website. Lists only what the user may open. */
export function CommandPalette() {
  const [open, setOpen] = useState(false)
  const t = useT()
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (!isOpenKey(e) || document.querySelector('[role="dialog"]')) return
      e.preventDefault()
      setOpen(true)
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])
  const mac = /Mac|iPhone|iPad/.test(navigator.platform)
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-keyshortcuts="Control+K Meta+K"
        className="flex h-9 items-center gap-2 rounded-lg border border-border bg-surface-2 px-2.5 text-[13px] text-subtle transition-colors hover:text-fg sm:w-40 xl:w-56"
      >
        <Search className="size-4 shrink-0" aria-hidden />
        <span className="hidden flex-1 text-left sm:inline">{t('Search…')}</span>
        <span className="sr-only sm:hidden">{t('Search')}</span>
        <kbd className="hidden rounded border whitespace-nowrap border-border bg-surface px-1.5 font-sans text-[11px] sm:inline">{mac ? '⌘K' : 'Ctrl K'}</kbd>
      </button>
      {open && <Palette onClose={() => setOpen(false)} />}
    </>
  )
}

function Palette({ onClose }: { onClose: () => void }) {
  const t = useT()
  const { can } = useAuth()
  const sites = useApi<Site[]>('/sites')
  const [q, setQ] = useState('')
  const [active, setActive] = useState(0)
  const listId = useId()
  const listRef = useRef<HTMLUListElement>(null)

  const all = useMemo<Command[]>(() => {
    const pages = [...navGroups.flatMap((g) => g.items), ...overviewPages]
      .filter((n) => !n.perm || can(n.perm))
      .map((n) => ({ id: 'p' + n.to, label: t(n.label), hint: t('Page'), to: n.to, icon: n.icon }))
    pages.push({ id: 'p/profile', label: t('Profile & security'), hint: t('Page'), to: '/profile', icon: UserCircle })
    const webs = (sites.data ?? []).map((s) => ({ id: 's' + s.id, label: s.domain, hint: t('Website'), to: `/websites/${s.id}`, icon: Globe }))
    return [...pages, ...webs]
  }, [sites.data, can, t])

  const results = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean)
    if (!words.length) return all.slice(0, 30)
    const score = (c: Command) => {
      const l = c.label.toLowerCase()
      if (!words.every((w) => l.includes(w) || c.hint.toLowerCase().includes(w))) return -1
      return l.startsWith(words[0]) ? 2 : l.includes(words[0]) ? 1 : 0
    }
    return all
      .map((c) => [c, score(c)] as const)
      .filter(([, s]) => s >= 0)
      .sort((a, b) => b[1] - a[1])
      .slice(0, 30)
      .map(([c]) => c)
  }, [all, q])

  useEffect(() => setActive(0), [q])
  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [active])

  const go = (c?: Command) => {
    if (!c) return
    onClose()
    openPage(c.to)
  }
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    const n = results.length
    if (e.key === 'ArrowDown' && n) setActive((a) => (a + 1) % n)
    else if (e.key === 'ArrowUp' && n) setActive((a) => (a - 1 + n) % n)
    else if (e.key === 'Enter') go(results[active])
    else return
    e.preventDefault()
  }

  return (
    <Modal open onClose={onClose} title={t('Go to')} size="md">
      <div className="-mx-5 -mt-4 border-b border-border px-5 py-3">
        <div className="relative">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" aria-hidden />
          <input
            role="combobox"
            aria-expanded="true"
            aria-controls={listId}
            aria-activedescendant={results[active] ? `${listId}-${active}` : undefined}
            aria-label={t('Search pages and websites')}
            autoComplete="off"
            spellCheck={false}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={onKey}
            placeholder={t('Search pages and websites')}
            className="h-10 w-full rounded-lg border border-border bg-surface pr-3 pl-9 text-sm outline-none focus:border-primary"
          />
        </div>
      </div>
      <ul id={listId} ref={listRef} role="listbox" aria-label={t('Results')} className="-mx-2 mt-2 h-80 overflow-y-auto">
        {results.map((c, i) => (
          <li
            key={c.id}
            id={`${listId}-${i}`}
            role="option"
            aria-selected={i === active}
            onMouseMove={() => setActive(i)}
            onClick={() => go(c)}
            className={cx('flex h-10 cursor-pointer items-center gap-3 rounded-lg px-3 text-sm', i === active && 'bg-primary-soft text-primary-text')}
          >
            <c.icon className="size-4 shrink-0 text-muted" aria-hidden />
            <span className="min-w-0 flex-1 truncate">{c.label}</span>
            <span className="text-xs text-subtle">{c.hint}</span>
            {i === active && <CornerDownLeft className="size-3.5 text-subtle" aria-hidden />}
          </li>
        ))}
        {results.length === 0 && <li className="px-3 py-6 text-center text-[13px] text-muted">{sites.loading ? t('Loading…') : t('Nothing matches “{q}”.', { q })}</li>}
      </ul>
    </Modal>
  )
}
