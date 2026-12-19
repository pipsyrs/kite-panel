/** Loading, alerts, meters and copy fields. */
import type { ReactNode } from 'react'
import { timeOnly } from '../lib/format'
import { tt, useT } from '../lib/i18n'
import { AlertTriangle, Check, CheckCircle2, Copy, Info, Loader2, XCircle } from 'lucide-react'
import { cx, Button } from './ui-core'
import { useCopy } from './ui-overlay'

/* ---------- Feedback ---------- */

export function Spinner({ className }: { className?: string }) {
  const t = useT()
  return <Loader2 className={cx('size-5 animate-spin text-subtle', className)} aria-label={t('Loading')} />
}

/** A grey placeholder bar shaped like the content that is on its way. */
export function Skeleton({ className }: { className?: string }) {
  return <div className={cx('animate-pulse rounded-md bg-surface-2', className)} aria-hidden />
}

/** Placeholder lines while a section loads; same height as before so nothing jumps. */
export function Loading({ rows = 4 }: { rows?: number }) {
  const t = useT()
  const widths = ['w-2/3', 'w-11/12', 'w-1/2', 'w-4/5', 'w-3/5']
  return (
    <div role="status" className="flex min-h-40 flex-col justify-center gap-3 py-4">
      <span className="sr-only">{t('Loading')}</span>
      {Array.from({ length: rows }, (_, i) => (
        <Skeleton key={i} className={cx('h-4', widths[i % widths.length])} />
      ))}
    </div>
  )
}

export function Alert({ tone = 'danger', children }: { tone?: 'danger' | 'warn' | 'ok' | 'info'; children: ReactNode }) {
  const map = {
    danger: ['bg-danger-soft text-danger-text', XCircle],
    warn: ['bg-warn-soft text-warn-text', AlertTriangle],
    ok: ['bg-ok-soft text-ok-text', CheckCircle2],
    info: ['bg-primary-soft text-primary-text', Info],
  } as const
  const [cls, Icon] = map[tone]
  return (
    <div role={tone === 'danger' ? 'alert' : 'status'} className={cx('flex items-start gap-2 rounded-lg px-3 py-2.5 text-[13px]', cls)}>
      <Icon className="mt-px size-4 shrink-0" aria-hidden />
      <div className="min-w-0">{children}</div>
    </div>
  )
}

export function EmptyState({ icon, title, description, action }: { icon: ReactNode; title: string; description?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center px-6 py-14 text-center">
      <div className="mb-3 flex size-12 items-center justify-center rounded-xl bg-primary-soft text-primary-text">{icon}</div>
      <h3 className="font-semibold">{title}</h3>
      {description && <p className="mt-1 max-w-sm text-[13px] text-muted">{description}</p>}
      {action && <div className="mt-4">{action}</div>}
    </div>
  )
}

/** How full something is: below 70% is fine, from 90% it needs attention now. */
export const severity = (v: number) => (v >= 90 ? 'danger' : v >= 70 ? 'warn' : 'ok')

/** Bare capacity bar, green → yellow → red. The value must be printed next to it. */
export function CapacityBar({ label, value }: { label: string; value: number }) {
  const v = Math.max(0, Math.min(100, value))
  const fill = { ok: 'bg-ok', warn: 'bg-warn', danger: 'bg-danger' }[severity(v)]
  return (
    <div className="h-1.5 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label={label} aria-valuenow={Math.round(v)} aria-valuemin={0} aria-valuemax={100}>
      <div className={cx('h-full w-full origin-left rounded-full transition-[translate,background-color] duration-1000 ease-out', fill)} style={{ translate: `${v - 100}% 0` }} />
    </div>
  )
}

/** Horizontal meter: fill shows severity (primary → warning → critical), value always printed. */
export function Meter({ label, value, detail }: { label: string; value: number; detail?: string }) {
  const v = Math.max(0, Math.min(100, value))
  const fill = v >= 90 ? 'bg-danger' : v >= 75 ? 'bg-warn' : 'bg-primary'
  return (
    <div>
      <div className="mb-1 flex items-baseline justify-between gap-2 text-xs">
        <span className="text-muted">{tt(label)}</span>
        <span className="font-medium tabular-nums">
          {v.toFixed(v < 10 ? 1 : 0)}%{detail && <span className="ml-1 font-normal text-subtle">{detail}</span>}
        </span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-primary-soft-2" role="meter" aria-label={tt(label)} aria-valuenow={Math.round(v)} aria-valuemin={0} aria-valuemax={100}>
        <div className={cx('h-full rounded-full transition-[width] duration-500', fill)} style={{ width: `${v}%` }} />
      </div>
    </div>
  )
}

/** "● Live · updated 14:31:05": shows a view follows the server by itself. timeOnly drops
 * the label, for views that already have a Live switch. */
export function LiveStamp({ at, paused, timeOnly: bare }: { at: number; paused?: boolean; timeOnly?: boolean }) {
  const t = useT()
  return (
    <span className="inline-flex items-center gap-1.5 text-xs whitespace-nowrap text-muted">
      {!bare && (
        <>
          <span className={cx('size-2 rounded-full', paused ? 'bg-subtle' : 'animate-pulse bg-ok')} aria-hidden />
          <span className="font-medium text-fg">{paused ? t('Paused') : t('Live')}</span>
          <span aria-hidden>·</span>
        </>
      )}
      <span className="tabular-nums">{t('updated {time}', { time: timeOnly(at) })}</span>
    </span>
  )
}

/** Task progress (0–100): primary while running, green when done, red when it failed. */
export function ProgressBar({ value, label, tone = 'primary' }: { value: number; label: string; tone?: 'primary' | 'ok' | 'danger' }) {
  const v = Math.max(0, Math.min(100, value))
  const fill = { primary: 'bg-primary', ok: 'bg-ok', danger: 'bg-danger' }[tone]
  return (
    <div className="h-2 overflow-hidden rounded-full bg-primary-soft-2" role="progressbar" aria-label={label} aria-valuenow={Math.round(v)} aria-valuemin={0} aria-valuemax={100}>
      <div className={cx('h-full rounded-full transition-[width] duration-500 ease-out', fill)} style={{ width: `${v}%` }} />
    </div>
  )
}

export function CopyField({ value, multiline }: { value: string; multiline?: boolean }) {
  const t = useT()
  const { copied, copy } = useCopy()
  return (
    <div className="flex items-stretch gap-2">
      <code
        className={cx(
          'min-w-0 flex-1 rounded-lg border border-border bg-surface-2 px-3 py-2 font-mono text-xs',
          multiline ? 'break-all whitespace-pre-wrap' : 'truncate',
        )}
      >
        {value}
      </code>
      <Button variant="secondary" size="sm" className="h-auto" onClick={() => copy(value)} icon={copied ? <Check className="size-4" /> : <Copy className="size-4" />}>
        {t(copied ? 'Copied' : 'Copy')}
      </Button>
    </div>
  )
}
