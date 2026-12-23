/** Form controls and the code editor. */
import {
  cloneElement,
  isValidElement,
  useEffect,
  useId,
  useRef,
  useState,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from 'react'
import { tn, tt, useT } from '../lib/i18n'
import { cx } from './ui-core'

/* ---------- Form controls ---------- */

const control =
  'rounded-lg border border-border bg-surface px-3 text-sm text-fg placeholder:text-subtle transition-colors focus:border-primary focus:outline-none focus:ring-3 focus:ring-primary-ring disabled:opacity-60 aria-invalid:border-danger aria-invalid:focus:ring-danger/25'

const sentence = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

export function Field({ label, hint, error, children, htmlFor }: { label: string; hint?: ReactNode; error?: string; children: ReactNode; htmlFor?: string }) {
  const id = useId()
  const t = useT()
  const ids = [error && `${id}-e`, hint && `${id}-h`].filter(Boolean).join(' ')
  // Tie the messages to the control so screen readers announce them with the field.
  const field =
    isValidElement<{ 'aria-invalid'?: boolean; 'aria-describedby'?: string }>(children) && ids
      ? cloneElement(children, { 'aria-invalid': error ? true : undefined, 'aria-describedby': ids })
      : children
  return (
    <div className="space-y-1.5">
      <label htmlFor={htmlFor} className="block text-[13px] font-medium">
        {label}
      </label>
      {field}
      {error && (
        <p id={`${id}-e`} role="alert" className="text-xs text-danger-text">
          {sentence(t(error))}
        </p>
      )}
      {hint && (
        <p id={`${id}-h`} className="text-xs text-muted">
          {hint}
        </p>
      )}
    </div>
  )
}

const widthOf = (c?: string) => (c && /(^|\s)(w-|min-w-|flex-1)/.test(c) ? '' : 'w-full')

export function Input({ className, ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return <input {...rest} className={cx(control, widthOf(className), 'h-9', className)} />
}

export function Textarea({ className, ...rest }: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea {...rest} className={cx(control, widthOf(className), 'py-2', className)} />
}

/* ---------- CodeArea ---------- */

let editorModule: Promise<typeof import('../lib/codemirror')> | null = null
const loadEditor = () => (editorModule ??= import('../lib/codemirror'))

/**
 * Code editor with Sublime-style (Monokai) syntax colours, line numbers and Tab to indent.
 * language is a name ("nginx", "html") or a file name; Ctrl/Cmd+S calls onSave.
 * A plain textarea stands in while the editor loads or if it cannot load.
 */
export function CodeArea({
  className,
  value,
  onChange,
  onSave,
  readOnly,
  language,
  autoFocus,
  'aria-label': label,
}: {
  className?: string
  value: string
  onChange?: (value: string) => void
  onSave?: () => void
  readOnly?: boolean
  language?: string
  autoFocus?: boolean
  'aria-label'?: string
}) {
  const host = useRef<HTMLDivElement>(null)
  const editor = useRef<import('../lib/codemirror').EditorHandle | null>(null)
  const cb = useRef({ onChange, onSave })
  cb.current = { onChange, onSave }
  const [ready, setReady] = useState(false)
  const initial = useRef({ value, readOnly, autoFocus })
  initial.current.value = value
  initial.current.readOnly = readOnly

  useEffect(() => {
    let gone = false
    loadEditor().then(
      (m) => {
        if (gone || !host.current) return
        const i = initial.current
        editor.current = m.createEditor(host.current, { value: i.value, readOnly: i.readOnly, language, label }, cb)
        if (i.autoFocus) editor.current.focus()
        setReady(true)
      },
      () => {},
    )
    return () => {
      gone = true
      editor.current?.destroy()
      editor.current = null
      setReady(false)
    }
  }, [language, label])
  useEffect(() => editor.current?.setValue(value), [value, ready])
  useEffect(() => editor.current?.setReadOnly(!!readOnly), [readOnly, ready])

  return (
    <div className={cx('relative overflow-hidden rounded-lg border border-border bg-[#272822] focus-within:border-primary', className)}>
      <div ref={host} className={cx('h-full', !ready && 'hidden')} />
      {!ready && (
        <textarea
          aria-label={label}
          value={value}
          readOnly={readOnly}
          wrap="off"
          spellCheck={false}
          onChange={(e) => onChange?.(e.target.value)}
          onKeyDown={(e) => {
            if ((e.ctrlKey || e.metaKey) && e.key === 's') {
              e.preventDefault()
              onSave?.()
            }
            if (e.key === 'Tab' && !readOnly) {
              e.preventDefault()
              const el = e.currentTarget
              const { selectionStart: a, selectionEnd: b } = el
              onChange?.(value.slice(0, a) + '    ' + value.slice(b))
              requestAnimationFrame(() => el.setSelectionRange(a + 4, a + 4))
            }
          }}
          className="h-full w-full resize-none bg-transparent p-3 font-mono text-xs leading-relaxed text-[#f8f8f2] outline-none"
        />
      )}
    </div>
  )
}

export function Select({ className, children, ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select {...rest} className={cx(control, widthOf(className), 'h-9 pr-8', className)}>
      {children}
    </select>
  )
}

export function Checkbox({ label, description, ...rest }: InputHTMLAttributes<HTMLInputElement> & { label: ReactNode; description?: ReactNode }) {
  const id = useId()
  return (
    <label htmlFor={id} className="flex cursor-pointer items-start gap-2.5 rounded-lg p-1.5 hover:bg-surface-2">
      <input id={id} type="checkbox" {...rest} className="mt-0.5 size-4 shrink-0 accent-[var(--kp-primary)]" />
      <span className="min-w-0">
        <span className="block text-sm">{label}</span>
        {description && <span className="block text-xs text-muted">{description}</span>}
      </span>
    </label>
  )
}

export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (on: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cx('inline-flex h-5 w-9 shrink-0 items-center rounded-full p-0.5 transition-colors disabled:cursor-not-allowed disabled:opacity-50', checked ? 'bg-primary' : 'bg-border')}
    >
      <span className={cx('size-4 rounded-full bg-white shadow-sm transition-transform', checked && 'translate-x-4')} />
    </button>
  )
}

export function Segmented<T extends string>({ value, onChange, options, label }: { value: T; onChange: (v: T) => void; options: { value: T; label: ReactNode }[]; label: string }) {
  return (
    <div role="radiogroup" aria-label={tt(label)} className="inline-flex rounded-lg border border-border bg-surface-2 p-0.5">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={value === o.value}
          onClick={() => onChange(o.value)}
          className={cx(
            'inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-[13px] font-medium whitespace-nowrap transition-colors sm:px-3',
            value === o.value ? 'bg-surface text-fg shadow-sm' : 'text-muted hover:text-fg',
          )}
        >
          {tn(o.label)}
        </button>
      ))}
    </div>
  )
}
