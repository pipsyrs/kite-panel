import { useState } from 'react'
import { RefreshCw, Save } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { bytes, dateTime } from '../lib/format'
import { useApi } from '../lib/hooks'
import { useLive } from '../lib/live'
import { useT } from '../lib/i18n'
import type { DiskUsage, Site } from '../lib/types'
import { Alert, Button, Card, CardHeader, cx, Field, IconButton, Input, Loading, useToast } from './ui'

/** Disk usage of one website (files, logs and data, databases) and its optional quota. */
export function DiskCard({ site, onSaved }: { site: Site; onSaved?: () => void }) {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const res = useApi<DiskUsage>(`/sites/disk?refresh=1`)
  useLive(res.reload, { every: 60_000 })
  const [quota, setQuota] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const d = res.data?.sites[site.id]
  const saved = site.disk_quota_mb ?? 0
  const value = quota ?? (saved ? String(saved / 1024) : '')
  const save = async () => {
    const gb = value.trim() === '' ? 0 : Number(value)
    if (!Number.isFinite(gb) || gb < 0) return toast('danger', t('Enter the quota in GB, or leave it empty for none'))
    setBusy(true)
    try {
      await api.put(`/sites/${site.id}/quota`, { quota_mb: Math.round(gb * 1024) })
      toast('ok', gb ? t('Disk quota saved') : t('Disk quota removed'))
      setQuota(null)
      onSaved?.()
      res.reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  const limit = saved * 1024 * 1024
  const pct = d && limit ? Math.min(100, (d.total / limit) * 100) : 0
  const parts = d
    ? [
        { label: t('Files'), value: d.files },
        { label: t('Logs and data'), value: d.data },
        { label: t('Databases'), value: d.databases },
      ]
    : []
  return (
    <Card className="mb-6">
      <CardHeader
        title={t('Disk usage')}
        description={t('The website folder, its logs and data, and the databases linked to it. Counted in the background every 15 minutes.')}
        actions={
          <IconButton label={t('Refresh')} onClick={res.reload}>
            <RefreshCw className={cx('size-4', (res.loading || res.data?.counting) && 'animate-spin')} />
          </IconButton>
        }
      />
      <div className="space-y-4 p-5">
        {res.error && <Alert>{res.error}</Alert>}
        {!res.data && !res.error && <Loading />}
        {res.data && (!d || !d.at) && <p className="text-sm text-muted">{t('Counting… this takes a moment for large websites.')}</p>}
        {d && d.at > 0 && (
          <>
            <div className="flex flex-wrap items-end gap-x-8 gap-y-3">
              <div>
                <div className={cx('text-2xl font-semibold tabular-nums', limit && d.total >= limit ? 'text-danger-text' : 'text-fg')}>{bytes(d.total)}</div>
                <div className="text-xs text-muted">{limit ? t('of {q} quota', { q: bytes(limit) }) : t('no quota')}</div>
              </div>
              {parts.map((p) => (
                <div key={p.label}>
                  <div className="font-medium tabular-nums">{bytes(p.value)}</div>
                  <div className="text-xs text-muted">{p.label}</div>
                </div>
              ))}
            </div>
            {limit > 0 && (
              <div className="h-2 overflow-hidden rounded-full bg-surface-2" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)} aria-label={t('Share of the quota used')}>
                <div className={cx('h-full rounded-full', pct >= 100 ? 'bg-danger' : pct >= 90 ? 'bg-warn' : 'bg-primary')} style={{ width: `${pct}%` }} />
              </div>
            )}
            <p className="text-xs text-subtle">{t('Counted {at}', { at: dateTime(d.at) })}</p>
          </>
        )}
        {can('sites.create') && (
          <form
            className="flex flex-wrap items-end gap-3 border-t border-border pt-4"
            onSubmit={(e) => {
              e.preventDefault()
              void save()
            }}
          >
            <Field label={t('Quota (GB)')} htmlFor="disk-quota" hint={t('Empty for none. Going over raises a Monitoring alert; nothing is blocked.')}>
              <Input id="disk-quota" type="number" min={0} step="0.5" inputMode="decimal" className="w-36" value={value} placeholder={t('none')} onChange={(e) => setQuota(e.target.value)} />
            </Field>
            <Button type="submit" icon={<Save className="size-4" />} loading={busy} disabled={quota === null}>
              {t('Save')}
            </Button>
          </form>
        )}
      </div>
    </Card>
  )
}
