/** Buttons, cards, badges and breadcrumbs. */
import { type ButtonHTMLAttributes, type ReactNode, type Ref } from 'react'
import { useT } from '../lib/i18n'
import { ChevronRight, Loader2, RefreshCw } from 'lucide-react'
import { Link } from 'react-router'

export function cx(...c: (string | false | null | undefined)[]) {
  return c.filter(Boolean).join(' ')
}

/* ---------- Button ---------- */

type Variant = 'primary' | 'secondary' | 'ghost' | 'danger'
const variants: Record<Variant, string> = {
  primary: 'bg-primary text-on-primary hover:bg-primary-hover shadow-sm',
  secondary: 'bg-surface text-fg border border-border hover:bg-surface-2',
  ghost: 'text-muted hover:bg-surface-2 hover:text-fg',
  danger: 'bg-danger text-white hover:brightness-95 shadow-sm',
}

export function buttonClass(variant: Variant = 'primary', size: 'sm' | 'md' = 'md', className?: string) {
  return cx(
    'inline-flex items-center justify-center gap-2 rounded-lg font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-60 whitespace-nowrap',
    size === 'sm' ? 'h-8 px-3 text-[13px]' : 'h-9 px-4 text-sm',
    variants[variant],
    className,
  )
}

export function Button({
  variant = 'primary',
  size = 'md',
  loading,
  icon,
  className,
  children,
  disabled,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; size?: 'sm' | 'md'; loading?: boolean; icon?: ReactNode }) {
  return (
    <button
      type="button"
      {...rest}
      disabled={disabled || loading}
      className={buttonClass(variant, size, className)}
    >
      {loading ? <Loader2 className="size-4 animate-spin" aria-hidden /> : icon}
      {children}
    </button>
  )
}

/** Reloads what is shown next to it; turns while it does. */
export function RefreshButton({ loading, onClick }: { loading: boolean; onClick: () => void }) {
  const t = useT()
  return (
    <IconButton label={t('Refresh')} onClick={onClick}>
      <RefreshCw className={cx('size-4', loading && 'animate-spin')} />
    </IconButton>
  )
}

export function IconButton({ label, loading, disabled, className, children, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string; loading?: boolean; ref?: Ref<HTMLButtonElement> }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      {...rest}
      disabled={disabled || loading}
      className={cx('inline-flex size-9 items-center justify-center rounded-lg text-muted transition-colors hover:bg-surface-2 hover:text-fg disabled:opacity-50', className)}
    >
      {loading ? <Loader2 className="size-4 animate-spin" aria-hidden /> : children}
    </button>
  )
}

/* ---------- Card ---------- */

export function Card({ className, children, ...rest }: { className?: string; children: ReactNode } & React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div {...rest} className={cx('rounded-xl border border-border bg-surface shadow-[0_1px_2px_rgb(0_0_0/0.04)]', className)}>
      {children}
    </div>
  )
}

export function CardHeader({ title, description, actions }: { title: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="flex min-h-14 flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b sm:flex-nowrap border-border px-5 py-3">
      <div className="min-w-0">
        <h2 className="truncate text-[15px] font-semibold">{title}</h2>
        {description && <p className="mt-0.5 text-[13px] text-muted">{description}</p>}
      </div>
      {actions && <div className="flex min-w-0 flex-wrap items-center gap-2 sm:shrink-0 sm:flex-nowrap">{actions}</div>}
    </div>
  )
}

/** Where the page sits: earlier levels link back, the last one is the current page. */
export function Breadcrumbs({ items }: { items: { label: string; to?: string }[] }) {
  const t = useT()
  return (
    <nav aria-label={t('Breadcrumb')} className="mb-4 min-w-0">
      <ol className="flex min-w-0 items-center gap-1.5 text-[13px] text-muted">
        {items.map((it, i) => (
          <li key={i} className={cx('flex items-center gap-1.5', i === 0 ? 'shrink-0' : 'min-w-0')}>
            {i > 0 && <ChevronRight className="size-3.5 shrink-0 text-subtle" aria-hidden />}
            {it.to ? (
              <Link to={it.to} className="truncate rounded hover:text-fg hover:underline">
                {it.label}
              </Link>
            ) : (
              <span aria-current="page" className="truncate text-fg">
                {it.label}
              </span>
            )}
          </li>
        ))}
      </ol>
    </nav>
  )
}

/** Top of a page; badge is the state of the one thing a detail page is about. */
export function PageHeader({ title, badge, description, actions }: { title: string; badge?: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
      <div className="min-w-0 grow basis-96">
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="truncate text-[22px] font-semibold tracking-tight">{title}</h1>
          {badge}
        </div>
        {description && <p className="mt-1 text-muted">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}

/* ---------- Badge & status ---------- */

type Tone = 'neutral' | 'primary' | 'ok' | 'warn' | 'danger'
const tones: Record<Tone, string> = {
  neutral: 'bg-surface-2 text-muted border-border',
  primary: 'bg-primary-soft text-primary-text border-primary-soft-2',
  ok: 'bg-ok-soft text-ok-text border-transparent',
  warn: 'bg-warn-soft text-warn-text border-transparent',
  danger: 'bg-danger-soft text-danger-text border-transparent',
}

export function Badge({ tone = 'neutral', children, className }: { tone?: Tone; children: ReactNode; className?: string }) {
  return (
    <span className={cx('inline-flex h-6 items-center gap-1 rounded-md border px-2 text-xs font-medium whitespace-nowrap', tones[tone], className)}>
      {children}
    </span>
  )
}

/** Online/offline indicator: dot + text, never colour alone. */
export function StatusDot({ online, label }: { online: boolean; label?: string }) {
  const t = useT()
  return (
    <span className={cx('inline-flex items-center gap-1.5 text-xs font-medium', online ? 'text-ok-text' : 'text-subtle')}>
      <span className={cx('size-2 rounded-full', online ? 'bg-ok shadow-[0_0_0_3px] shadow-ok-soft' : 'bg-subtle/60')} aria-hidden />
      {label ?? t(online ? 'Online' : 'Offline')}
    </span>
  )
}
