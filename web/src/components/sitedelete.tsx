import { useState } from 'react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { useT } from '../lib/i18n'
import type { Database, Job, Site } from '../lib/types'
import { Alert, Button, Checkbox, Field, Input, Modal, useToast } from './ui'
import { useJobWatch } from './jobs'

/**
 * Confirms and runs a website delete, optionally with its files and chosen databases.
 * The dialog closes once the delete is queued; a toast reports the result when the job ends
 * (realtime, with a poll as fallback), and onDeleted runs only after success.
 */
export function DeleteSiteModal({ site, onClose, onDeleted }: { site: Pick<Site, 'id' | 'domain'>; onClose: () => void; onDeleted: () => void }) {
  const t = useT()
  const { can, me } = useAuth()
  const toast = useToast()
  const canDb = can('sites.manage')
  // Owners and admins may also pick databases that belong to no website.
  const seesAll = me?.user.role === 'owner' || me?.user.role === 'admin'
  const dbs = useApi<{ databases: Database[] }>(canDb ? '/databases' : null)
  const choices = (dbs.data?.databases ?? []).filter((d) => d.status !== 'deleting' && (d.site_id === site.id || (seesAll && !d.site_id)))
  const [files, setFiles] = useState(false)
  // Nothing is ticked by default: dropping a database cannot be undone.
  const [picked, setPicked] = useState<string[]>([])
  const chosen = picked.filter((id) => choices.some((d) => d.id === id))
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [jobId, setJobId] = useState<string | null>(null)
  const [dbCount, setDbCount] = useState(0)

  useJobWatch(jobId, (j: Job) => {
    if (j.status === 'success') {
      toast('ok', dbCount ? t('{domain} was deleted. Its databases are being deleted.', { domain: site.domain }) : t('{domain} was deleted.', { domain: site.domain }))
      onDeleted()
    } else {
      toast('danger', t('Could not delete {domain}: {v0}', { domain: site.domain, v0: j.error || t('see Activity for details') }))
      onClose()
    }
  })

  const toggle = (id: string, on: boolean) => setPicked((cur) => (on ? [...cur.filter((x) => x !== id), id] : cur.filter((x) => x !== id)))

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const q = new URLSearchParams()
      if (files) q.set('delete_files', '1')
      if (canDb && chosen.length) q.set('delete_db_ids', chosen.join(','))
      const j = await api.del<Job>(`/sites/${site.id}${q.size ? `?${q}` : ''}`)
      setDbCount(canDb ? chosen.length : 0)
      setJobId(j.id)
      toast('info', t('Deleting {domain}…', { domain: site.domain }))
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', t('Could not delete {domain}: {v0}', { domain: site.domain, v0: errorMessage(e) }))
    } finally {
      setBusy(false)
    }
  }

  // Deleting runs in the background; the toast reports the result.
  if (jobId) return null
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Delete {domain}?', { domain: site.domain })}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button variant="danger" loading={busy} disabled={confirm !== site.domain} onClick={submit}>
            {t('Delete website')}
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (confirm === site.domain) submit()
        }}
      >
        {error && <Alert>{t(error)}</Alert>}
        <Checkbox label={t('Also delete all files and logs')} description={t('Permanently removes /www/wwwroot/{domain}, its Linux user and its Let\'s Encrypt certificate. This cannot be undone.', { domain: site.domain })} checked={files} onChange={(e) => setFiles(e.target.checked)} />
        {canDb && choices.length > 0 && (
          <fieldset className="rounded-lg border border-border p-3">
            <legend className="px-1 text-[13px] font-medium">{t('Also delete databases')}</legend>
            <p className="mb-1 text-xs text-muted">{t('Dropped with their users after the website is deleted. This cannot be undone.')}</p>
            <div className="max-h-48 overflow-y-auto">
              {choices.map((d) => (
                <Checkbox
                  key={d.id}
                  label={
                    <span className="font-mono text-[13px]">
                      {d.name} <span className="font-sans text-xs text-subtle">· {d.engine === 'mysql' ? 'MySQL' : 'PostgreSQL'}{d.site_id === site.id ? ` · ${t('linked to this website')}` : ''}</span>
                    </span>
                  }
                  checked={chosen.includes(d.id)}
                  onChange={(e) => toggle(d.id, e.target.checked)}
                />
              ))}
            </div>
          </fieldset>
        )}
        <Field label={t('Type {domain} to confirm', { domain: site.domain })} htmlFor="del-confirm">
          <Input id="del-confirm" value={confirm} autoComplete="off" onChange={(e) => setConfirm(e.target.value)} />
        </Field>
        <button type="submit" hidden />
      </form>
    </Modal>
  )
}
