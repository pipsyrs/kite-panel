import { useEffect, useState, type ReactNode } from 'react'
import { api, ensureSudo, errorMessage } from '../../lib/api'
import { useApi } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import type { WPExtension, WPKind } from '../../lib/wordpress'
import { Alert, Loading, Segmented, useToast, SearchInput } from '../ui'

const compact = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 })

/** Opens wp-admin signed in, with an address that works once. */
export function useWPLogin(base: '/wordpress' | '/wp-remotes' = '/wordpress') {
  const t = useT()
  const toast = useToast()
  const [busy, setBusy] = useState<string | null>(null)
  const login = async (id: string, user = 0) => {
    let win: Window | null = null
    setBusy(`${id}:${user}`)
    try {
      // Asked before the window opens: its dialog would be hidden behind it.
      if (!(await ensureSudo())) return
      win = window.open('about:blank', '_blank')
      const r = await api.post<{ url: string }>(`${base}/${id}/login`, { user })
      if (!/^https?:\/\//.test(r.url)) throw new Error('invalid address')
      if (!win) return toast('info', t('Allow pop-ups for the panel to open WordPress.'))
      win.opener = null
      win.location.href = r.url
    } catch (e) {
      win?.close()
      toast('danger', errorMessage(e))
    } finally {
      setBusy(null)
    }
  }
  return { login, busy: (id: string, user = 0) => busy === `${id}:${user}` }
}

/** Search in the wordpress.org directory; each result gets the button action draws. */
export function DirectorySearch({ kind, onKind, action }: { kind: WPKind; /** Left out: the kind cannot be changed. */ onKind?: (k: WPKind) => void; action: (x: WPExtension) => ReactNode }) {
  const t = useT()
  const [q, setQ] = useState('')
  const [asked, setAsked] = useState('')
  useEffect(() => {
    const id = setTimeout(() => setAsked(q.trim()), 400)
    return () => clearTimeout(id)
  }, [q])
  const { data, error, loading } = useApi<WPExtension[]>(`/wordpress/directory?${new URLSearchParams({ kind, q: asked })}`)
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        {onKind && (
          <Segmented
            label="Kind"
            value={kind}
            onChange={onKind}
            options={[
              { value: 'plugin', label: 'Plugins' },
              { value: 'theme', label: 'Themes' },
            ]}
          />
        )}
        <SearchInput label={t('Search wordpress.org')} className="min-w-0 flex-1" value={q} maxLength={100} onChange={setQ} />
      </div>
      {error && <Alert>{t(error)}</Alert>}
      {loading ? (
        <Loading rows={3} />
      ) : (
        <ul className="max-h-80 divide-y divide-border overflow-y-auto rounded-lg border border-border">
          {(data ?? []).map((x) => (
            <li key={x.slug} className="flex items-center gap-3 px-3 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="truncate text-sm font-medium">{x.title}</div>
                <div className="truncate text-xs text-muted">{x.text}</div>
                <div className="text-xs text-subtle tabular-nums">
                  {x.version}
                  {x.installs > 0 && ` · ${t('{n}+ installs', { n: compact.format(x.installs) })}`}
                </div>
              </div>
              {action(x)}
            </li>
          ))}
          {data?.length === 0 && <li className="px-3 py-6 text-center text-[13px] text-muted">{t('Nothing found.')}</li>}
        </ul>
      )}
    </div>
  )
}
