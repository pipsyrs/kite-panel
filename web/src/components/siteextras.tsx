import { useId, useState } from 'react'
import { Plus, Save, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi, useSavedForm } from '../lib/hooks'
import { useT } from '../lib/i18n'
import type { Job, Site, SiteExtras } from '../lib/types'
import type { OpenJobs } from './jobs'
import { Alert, Button, Card, CardHeader, Checkbox, Field, IconButton, Input, Loading, Select, Textarea, useToast } from './ui'

const emptyRedirect = { from: '', to: '', code: 301, prefix: false }

/** Redirects, password protection, maintenance mode and PHP settings of one website. */
export function ExtrasTab({ site, jobs, onJob, canEdit }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void; canEdit: boolean }) {
  const t = useT()
  const toast = useToast()
  const res = useApi<SiteExtras>(`/sites/${site.id}/extras`)
  const [f, setF] = useState<SiteExtras | null>(null)
  const [ips, setIps] = useState('')
  const [busy, setBusy] = useState(false)
  const id = useId()

  const saved = useSavedForm(res.data, (d) => {
    setF(d)
    setIps(d.maintenance.allow_ips.join('\n'))
  })

  if (!f || !res.data) return res.error ? <Alert>{res.error}</Alert> : <Loading />
  const php = site.type === 'php'
  const allowIPs = ips.split(/[\s,]+/).filter(Boolean)
  const dirty = JSON.stringify({ ...f, maintenance: { ...f.maintenance, allow_ips: allowIPs } }) !== JSON.stringify(res.data)
  const set = (p: Partial<SiteExtras>) => setF({ ...f, ...p })
  const setRedirect = (i: number, p: Partial<SiteExtras['redirects'][number]>) =>
    set({ redirects: f.redirects.map((r, j) => (j === i ? { ...r, ...p } : r)) })
  const setUser = (i: number, p: { name?: string; password?: string }) =>
    set({ protect: { ...f.protect, users: f.protect.users.map((u, j) => (j === i ? { ...u, ...p } : u)) } })
  const num = (v: string) => (v === '' ? 0 : Math.max(0, Math.floor(Number(v)) || 0))

  const save = async () => {
    setBusy(true)
    try {
      const body = { ...f, maintenance: { ...f.maintenance, allow_ips: allowIPs } }
      const r = await api.put<{ job: Job }>(`/sites/${site.id}/extras`, body)
      onJob(r.job)
      saved()
      res.reload()
      toast('info', t('Testing the config with nginx -t…'))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }

  const saveButton = canEdit && (
    <Button icon={<Save className="size-4" />} loading={busy || jobs.running('site.apply')} disabled={!dirty || site.status === 'pending'} onClick={save}>
      {t('Save')}
    </Button>
  )

  return (
    <div className="space-y-5">
      {site.nginx_custom && <Alert tone="warn">{t('This website uses its own nginx config, so these settings are not applied until it uses the generated config again.')}</Alert>}
      {site.status === 'pending' && <Alert tone="info">{t('A change is being applied…')}</Alert>}

      <Card>
        <CardHeader title={t('Maintenance mode')} description={t('Visitors get the 503 error page while you work on the website. Addresses you allow still see the website.')} actions={saveButton} />
        <div className="space-y-3 p-5">
          <Checkbox
            label={t('Show the maintenance page')}
            checked={f.maintenance.enabled}
            disabled={!canEdit}
            onChange={(e) => set({ maintenance: { ...f.maintenance, enabled: e.target.checked } })}
          />
          <Field label={t('Allowed addresses')} hint={t('One IP address or range (CIDR) per line, for example your own address.')} htmlFor={`${id}-ips`}>
            <Textarea id={`${id}-ips`} rows={3} className="font-mono text-[13px]" value={ips} disabled={!canEdit} onChange={(e) => setIps(e.target.value)} placeholder="203.0.113.7" />
          </Field>
        </div>
      </Card>

      <Card>
        <CardHeader title={t('Password protection')} description={t('Ask for a username and password before showing the website or one of its folders, for example a staging copy or /wp-admin.')} />
        <div className="space-y-3 p-5">
          <Checkbox
            label={t('Ask for a password')}
            checked={f.protect.enabled}
            disabled={!canEdit}
            onChange={(e) => set({ protect: { ...f.protect, enabled: e.target.checked } })}
          />
          <Field label={t('Protected path')} hint={t('/ protects the whole website.')} htmlFor={`${id}-path`}>
            <Input id={`${id}-path`} className="font-mono" value={f.protect.path} disabled={!canEdit} onChange={(e) => set({ protect: { ...f.protect, path: e.target.value } })} />
          </Field>
          <div className="space-y-2">
            <p className="text-[13px] font-medium">{t('Users')}</p>
            {f.protect.users.length === 0 && <p className="text-[13px] text-muted">{t('No users yet.')}</p>}
            {f.protect.users.map((u, i) => (
              <div key={i} className="flex flex-wrap items-center gap-2">
                <Input className="w-40" aria-label={t('Username')} value={u.name} disabled={!canEdit} onChange={(e) => setUser(i, { name: e.target.value })} autoComplete="off" />
                <Input
                  className="min-w-0 flex-1"
                  type="password"
                  aria-label={t('Password')}
                  placeholder={res.data!.protect.users.some((o) => o.name === u.name) ? t('Unchanged') : t('Password (8+ characters)')}
                  value={u.password ?? ''}
                  disabled={!canEdit}
                  onChange={(e) => setUser(i, { password: e.target.value })}
                  autoComplete="new-password"
                />
                {canEdit && (
                  <IconButton label={t('Remove')} onClick={() => set({ protect: { ...f.protect, users: f.protect.users.filter((_, j) => j !== i) } })}>
                    <Trash2 className="size-4" />
                  </IconButton>
                )}
              </div>
            ))}
            {canEdit && (
              <Button variant="secondary" size="sm" icon={<Plus className="size-4" />} onClick={() => set({ protect: { ...f.protect, users: [...f.protect.users, { name: '', password: '' }] } })}>
                {t('Add user')}
              </Button>
            )}
          </div>
        </div>
      </Card>

      <Card>
        <CardHeader title={t('Redirects')} description={t('Send visitors from an old address to a new one. Redirects are checked before the website itself.')} />
        <div className="space-y-2 p-5">
          {f.redirects.length === 0 && <p className="text-[13px] text-muted">{t('No redirects yet.')}</p>}
          {f.redirects.map((r, i) => (
            <div key={i} className="grid gap-2 rounded-lg border border-border p-3 md:grid-cols-[1fr_1fr_auto_auto] md:items-center md:border-0 md:p-0">
              <Input className="font-mono" aria-label={t('From path')} placeholder="/old-page" value={r.from} disabled={!canEdit} onChange={(e) => setRedirect(i, { from: e.target.value })} />
              <Input className="font-mono" aria-label={t('To')} placeholder={t('/new-page or https://…')} value={r.to} disabled={!canEdit} onChange={(e) => setRedirect(i, { to: e.target.value })} />
              <Select aria-label={t('Type')} value={r.code} disabled={!canEdit} onChange={(e) => setRedirect(i, { code: Number(e.target.value) })} className="md:w-44">
                <option value={301}>{t('301 permanent')}</option>
                <option value={302}>{t('302 temporary')}</option>
                <option value={307}>{t('307 temporary (keep method)')}</option>
                <option value={308}>{t('308 permanent (keep method)')}</option>
              </Select>
              <div className="flex items-center justify-between gap-1">
                <Checkbox label={t('With subpaths')} checked={r.prefix} disabled={!canEdit} onChange={(e) => setRedirect(i, { prefix: e.target.checked })} />
                {canEdit && (
                  <IconButton label={t('Remove')} onClick={() => set({ redirects: f.redirects.filter((_, j) => j !== i) })}>
                    <Trash2 className="size-4" />
                  </IconButton>
                )}
              </div>
            </div>
          ))}
          {canEdit && (
            <Button variant="secondary" size="sm" icon={<Plus className="size-4" />} onClick={() => set({ redirects: [...f.redirects, { ...emptyRedirect }] })}>
              {t('Add redirect')}
            </Button>
          )}
          <p className="text-xs text-muted">{t('"With subpaths" also moves everything below the path: /blog/post-1 goes to the new address + /post-1.')}</p>
        </div>
      </Card>

      {php && (
        <Card>
          <CardHeader title={t('PHP settings')} description={t('Applied to this website\'s own PHP-FPM pool. Leave a field empty to use the PHP default.')} />
          <div className="grid gap-4 p-5 sm:grid-cols-2">
            <Field label={t('Memory limit (MB)')} hint="32–8192" htmlFor={`${id}-mem`}>
              <Input id={`${id}-mem`} type="number" min={32} max={8192} value={f.php.memory_mb || ''} disabled={!canEdit} onChange={(e) => set({ php: { ...f.php, memory_mb: num(e.target.value) } })} />
            </Field>
            <Field label={t('Max execution time (seconds)')} hint="5–3600" htmlFor={`${id}-exec`}>
              <Input id={`${id}-exec`} type="number" min={5} max={3600} value={f.php.max_execution || ''} disabled={!canEdit} onChange={(e) => set({ php: { ...f.php, max_execution: num(e.target.value) } })} />
            </Field>
            <Field label={t('Max input vars')} hint="100–100000" htmlFor={`${id}-vars`}>
              <Input id={`${id}-vars`} type="number" min={100} max={100000} value={f.php.max_input_vars || ''} disabled={!canEdit} onChange={(e) => set({ php: { ...f.php, max_input_vars: num(e.target.value) } })} />
            </Field>
            <Field label={t('PHP workers')} hint={t('At most this many requests run at once (default 10).')} htmlFor={`${id}-kids`}>
              <Input id={`${id}-kids`} type="number" min={1} max={200} value={f.php.max_children || ''} disabled={!canEdit} onChange={(e) => set({ php: { ...f.php, max_children: num(e.target.value) } })} />
            </Field>
            <div className="space-y-1 sm:col-span-2">
              <Checkbox
                label={t('Block shell commands')}
                description={t('Turns off exec, shell_exec, system, passthru, proc_open and popen. Some plugins need them.')}
                checked={f.php.disable_exec}
                disabled={!canEdit}
                onChange={(e) => set({ php: { ...f.php, disable_exec: e.target.checked } })}
              />
              <Checkbox
                label={t('Show PHP errors in pages')}
                description={t('For development only: errors can reveal paths and settings to visitors.')}
                checked={f.php.display_errors}
                disabled={!canEdit}
                onChange={(e) => set({ php: { ...f.php, display_errors: e.target.checked } })}
              />
              <Checkbox
                label={t('Turn off OPcache')}
                description={t('Code changes show at once, but PHP gets slower. For debugging.')}
                checked={f.php.opcache_disable}
                disabled={!canEdit}
                onChange={(e) => set({ php: { ...f.php, opcache_disable: e.target.checked } })}
              />
            </div>
          </div>
        </Card>
      )}
      {canEdit && <div className="flex justify-end">{saveButton}</div>}
    </div>
  )
}
