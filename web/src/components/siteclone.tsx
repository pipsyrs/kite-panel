import { useState } from 'react'
import { useNavigate } from 'react-router'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useApi } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { domainError } from '../lib/validate'
import type { Database, Job, Site } from '../lib/types'
import { Alert, Button, Checkbox, Field, Input, Modal } from './ui'

/** Copies a PHP or static website (and its databases) to a new domain, e.g. a staging copy. */
export function CloneSiteModal({ site, onClose }: { site: Site; onClose: () => void }) {
  const t = useT()
  const navigate = useNavigate()
  const { can } = useAuth()
  const canDb = can('sites.manage')
  const dbs = useApi<{ databases: Database[] }>(canDb ? '/databases' : null)
  const linked = (dbs.data?.databases ?? []).filter((d) => d.site_id === site.id && d.status === 'active')
  const [domain, setDomain] = useState(`staging.${site.domain}`)
  const [withDb, setWithDb] = useState(true)
  const [ssl, setSsl] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const derr = domainError(domain)
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await api.post<{ site: Site; job: Job }>(`/sites/${site.id}/clone`, { domain: domain.trim(), databases: canDb && withDb && linked.length > 0, ssl })
      onClose()
      navigate(`/websites/${r.site.id}?tab=activity`)
    } catch (e) {
      setError(errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={t('Copy {domain}', { domain: site.domain })}
      description={t('Creates a new website with a copy of the files, for staging or testing. The original is not changed.')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!domain.trim() || !!derr} onClick={submit}>
            {t('Copy website')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <Field label={t('New domain')} htmlFor="clone-domain" error={derr} hint={t('A subdomain works well, e.g. staging.example.com. Point it to this server first for SSL.')}>
          <Input id="clone-domain" value={domain} autoFocus onChange={(e) => setDomain(e.target.value)} />
        </Field>
        {canDb && linked.length > 0 && (
          <Checkbox
            label={t('Copy its databases ({v0})', { v0: linked.map((d) => d.name).join(', ') })}
            description={t('Each one is copied into a new database with its own user. WordPress and Laravel are pointed at the copies and the new address.')}
            checked={withDb}
            onChange={(e) => setWithDb(e.target.checked)}
          />
        )}
        <Checkbox label={t('Request an SSL certificate')} description={t('Needs the new domain to point to this server already.')} checked={ssl} onChange={(e) => setSsl(e.target.checked)} />
        {(!canDb || linked.length === 0 || !withDb) && <Alert tone="info">{t('Without copied databases the copy uses the same database as the original: changes on one show on both.')}</Alert>}
      </div>
    </Modal>
  )
}
