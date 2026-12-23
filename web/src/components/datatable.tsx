import type { HTMLAttributes, KeyboardEvent, MouseEvent, ReactNode } from 'react'
import { Button, cx, Skeleton } from './ui'
import { tn, tt, useT } from '../lib/i18n'

/** Cell class for log text: shown in full, on as many lines as it needs. */
export const wrapText = 'min-w-64 whitespace-normal wrap-anywhere'

export interface Column<T> {
  key: string
  header: ReactNode
  cell: (row: T) => ReactNode
  /** Extra classes for the desktop cell (e.g. wrapText). */
  className?: string
  align?: 'right'
  /** Card title on small screens. */
  primary?: boolean
  /** Hide on small screens. */
  hideMobile?: boolean
}

/**
 * Click handler for a whole table row. Controls inside the row (checkbox, menu, links) keep
 * their own click; a portal menu bubbles through React too, so only clicks inside the row
 * element count, and selecting text does not open anything.
 */
export function onRowClick(fn: () => void) {
  return (e: MouseEvent<HTMLElement>) => {
    const row = e.currentTarget
    const hit = (e.target as HTMLElement).closest?.('button, a, input, select, textarea, label, [role="menuitem"], [role="dialog"]')
    if (!row.contains(e.target as Node) || (hit && row.contains(hit))) return
    if (window.getSelection()?.toString()) return
    fn()
  }
}

/** Keyboard for an openable row: Enter or Space opens it, arrow keys move to the next row. */
export function onRowKey(fn: () => void) {
  return (e: KeyboardEvent<HTMLElement>) => {
    if (e.target !== e.currentTarget) return // keys inside a control stay with the control
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      fn()
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      const next = e.key === 'ArrowDown' ? e.currentTarget.nextElementSibling : e.currentTarget.previousElementSibling
      if (next instanceof HTMLElement && next.tabIndex >= 0) {
        e.preventDefault()
        next.focus()
      }
    }
  }
}

const openable = 'cursor-pointer focus-visible:bg-surface-2/60 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary'

/** Props that make a plain <tr> open something, by mouse or keyboard. */
export function rowProps(fn?: () => void) {
  return fn ? { className: openable, tabIndex: 0, onClick: onRowClick(fn), onKeyDown: onRowKey(fn) } : {}
}

/**
 * Responsive data table: a real table from md up, a list of cards below it, so pages never
 * scroll sideways on phones. Columns keyed "actions" render at the bottom of each card.
 */
export function DataTable<T>({
  rows,
  columns,
  rowKey,
  onRowClick: rowOpen,
  empty,
  loading,
  dense,
  rowAttrs,
}: {
  rows: T[]
  columns: Column<T>[]
  rowKey: (row: T, i: number) => string | number
  onRowClick?: (row: T) => void
  empty?: ReactNode
  loading?: boolean
  dense?: boolean
  /** Extra attributes for each row, e.g. drag and drop handlers. */
  rowAttrs?: (row: T) => HTMLAttributes<HTMLElement>
}) {
  const t = useT()
  if (loading && rows.length === 0) {
    return (
      <div role="status" className="divide-y divide-border">
        <span className="sr-only">{t('Loading')}</span>
        {Array.from({ length: 4 }, (_, i) => (
          <div key={i} className="flex items-center gap-4 px-5 py-3.5">
            <Skeleton className="h-4 w-1/3" />
            <Skeleton className="h-4 flex-1" />
            <Skeleton className="hidden h-4 w-20 md:block" />
          </div>
        ))}
      </div>
    )
  }
  if (rows.length === 0) return <div className="px-5 py-10 text-center text-[13px] text-muted">{empty ?? t('Nothing to show.')}</div>
  const primary = columns.find((c) => c.primary) ?? columns[0]
  const actions = columns.find((c) => c.key === 'actions')
  const rest = columns.filter((c) => c !== primary && c !== actions && !c.hideMobile)
  const open = (r: T) => (rowOpen ? rowProps(() => rowOpen(r)) : {})
  // Wide tables switch to cards up to lg so actions never hide behind a scroll on tablets.
  const wide = columns.length >= 6
  return (
    <>
      {/* relative: keeps absolutely positioned children (sr-only) inside the scroll box */}
      <div className={cx('relative hidden overflow-x-auto', wide ? 'lg:block' : 'md:block')}>
        <table className="w-full text-left text-sm">
          <thead>
            <tr>
              {columns.map((c) => (
                <th key={c.key} scope="col" className={cx('h-10 px-5 text-xs font-medium tracking-wide whitespace-nowrap text-muted uppercase', c.align === 'right' && 'text-right')}>
                  {tn(c.header)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => (
              <tr key={rowKey(r, i)} {...rowAttrs?.(r)} {...open(r)} className={cx('border-t border-border hover:bg-surface-2/60', open(r).className, rowAttrs?.(r).className)}>
                {columns.map((c) => (
                  <td key={c.key} className={cx('px-5 align-middle', dense ? 'py-2' : 'py-3', c.align === 'right' && 'text-right', c.className ?? 'whitespace-nowrap')}>
                    {c.cell(r)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ul className={cx('divide-y divide-border', wide ? 'lg:hidden' : 'md:hidden')}>
        {rows.map((r, i) => (
          <li key={rowKey(r, i)} {...rowAttrs?.(r)} {...open(r)} className={cx('px-4 py-3', open(r).className, rowAttrs?.(r).className)}>
            <div className="min-w-0 text-sm font-medium wrap-anywhere">{primary.cell(r)}</div>
            {rest.length > 0 && (
              <dl className="mt-1.5 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-[13px]">
                {rest.map((c) => (
                  <div key={c.key} className="contents">
                    <dt className="text-xs leading-5 text-subtle">{tn(c.header)}</dt>
                    <dd className="min-w-0 wrap-anywhere text-muted">{c.cell(r)}</dd>
                  </div>
                ))}
              </dl>
            )}
            {actions && (
              <div className="mt-2 flex justify-end" onClick={(e) => e.stopPropagation()}>
                {actions.cell(r)}
              </div>
            )}
          </li>
        ))}
      </ul>
    </>
  )
}

/** A row of filters that wraps on small screens. */
export function FilterBar({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cx('flex flex-wrap items-end gap-2 [&>*]:min-w-0', className)}>{children}</div>
}

export function LoadMore({ onClick, loading, hasMore, label = 'Load older' }: { onClick: () => void; loading?: boolean; hasMore: boolean; label?: string }) {
  if (!hasMore) return null
  return (
    <div className="flex justify-center border-t border-border p-3">
      <Button size="sm" variant="secondary" loading={loading} onClick={onClick}>
        {tt(label)}
      </Button>
    </div>
  )
}

export function Pager({ page, total, perPage, onPage }: { page: number; total: number; perPage: number; onPage: (p: number) => void }) {
  const t = useT()
  const pages = Math.max(1, Math.ceil(total / perPage))
  if (pages <= 1) return null
  return (
    <div className="flex items-center justify-between gap-3 border-t border-border px-5 py-3 text-[13px] text-muted">
      <span>
        {t('Page {page} of {pages} · {v5} entries', { page, pages, v5: total.toLocaleString() })}
      </span>
      <div className="flex gap-2">
        <Button size="sm" variant="secondary" disabled={page <= 1} onClick={() => onPage(page - 1)}>
          {t('Previous')}
        </Button>
        <Button size="sm" variant="secondary" disabled={page >= pages} onClick={() => onPage(page + 1)}>
          {t('Next')}
        </Button>
      </div>
    </div>
  )
}

/** Downloads rows as CSV (client side). */
export function downloadCSV(name: string, header: string[], rows: (string | number | null | undefined)[][]) {
  const esc = (v: string | number | null | undefined) => {
    const s = v == null ? '' : String(v)
    // Neutralise spreadsheet formulas and quote every cell.
    const safe = /^[=+\-@\t\r]/.test(s) ? `'${s}` : s
    return `"${safe.replace(/"/g, '""')}"`
  }
  const body = [header, ...rows].map((r) => r.map(esc).join(',')).join('\r\n')
  const url = URL.createObjectURL(new Blob([body], { type: 'text/csv;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
