import { useState } from 'react'
import { Clock, Pencil, Play, Plus, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { jobDone, useLive } from '../lib/live'
import type { Cron, Job, Site } from '../lib/types'
import { JobProgress, useOpenJobs } from '../components/jobs'
import { Alert, Badge, Button, Card, Checkbox, ConfirmModal, EmptyState, Field, IconButton, Input, Loading, Modal, PageHeader, Select, Table, useToast } from '../components/ui'
import { tt, useT } from '../lib/i18n'
import { rowProps } from '../components/datatable'

const presets = [
  { label: 'Every minute', value: '* * * * *' },
  { label: 'Every 5 minutes', value: '*/5 * * * *' },
  { label: 'Every 15 minutes', value: '*/15 * * * *' },
  { label: 'Hourly', value: '@hourly' },
  { label: 'Daily (midnight)', value: '@daily' },
  { label: 'Daily at 03:00', value: '0 3 * * *' },
  { label: 'Weekly', value: '@weekly' },
  { label: 'Monthly', value: '@monthly' },
  { label: 'At reboot', value: '@reboot' },
]

export function describeSchedule(s: string) {
  const p = presets.find((p) => p.value === s)
  return p ? tt(p.label) : s
}

function CronForm({ cron, sites, onClose, onSaved }: { cron: Cron | 'new'; sites: Site[]; onClose: () => void; onSaved: () => void }) {
  const t = useT()
  const toast = useToast()
  const { can } = useAuth()
  const admin = can('sites.create')
  const init =
    cron === 'new'
      ? { name: '', site_id: admin ? '' : String(sites[0]?.id ?? ''), schedule: '*/5 * * * *', command: '', enabled: true }
      : { name: cron.name, site_id: cron.site_id ? String(cron.site_id) : '', schedule: cron.schedule, command: cron.command, enabled: cron.enabled }
  const [f, setF] = useState(init)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const site = sites.find((s) => String(s.id) === f.site_id)
  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const body = { ...f, site_id: f.site_id || null }
      if (cron === 'new') await api.post('/crons', body)
      else await api.put(`/crons/${cron.id}`, body)
      onSaved()
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={cron === 'new' ? t('Add cron job') : t('Edit cron job')}
      size="lg"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button loading={busy} disabled={!f.name.trim() || !f.command.trim()} onClick={submit}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <Alert>{error}</Alert>}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field label={t('Name')} htmlFor="cron-name">
            <Input id="cron-name" value={f.name} maxLength={64} placeholder={t('Laravel scheduler')} onChange={(e) => setF({ ...f, name: e.target.value })} />
          </Field>
          <Field label={t('Run as')} htmlFor="cron-site" hint={site ? t('Linux user {user}, in /www/wwwroot/{domain}', { user: site.sys_user, domain: site.domain }) : t('root, in /root')}>
            <Select id="cron-site" value={f.site_id} onChange={(e) => setF({ ...f, site_id: e.target.value })}>
              {admin && <option value="">{t('System (root)')}</option>}
              {sites.map((s) => (
                <option key={s.id} value={s.id}>
                  {t('Website: {domain}', { domain: s.domain })}
                </option>
              ))}
            </Select>
          </Field>
        </div>
        <Field label={t('Schedule')} htmlFor="cron-schedule" hint={t('Five cron fields (minute hour day month weekday) or @hourly, @daily, …')}>
          <div className="flex flex-col gap-2 sm:flex-row">
            <Select aria-label={t('Schedule preset')} className="sm:w-56" value={presets.some((p) => p.value === f.schedule) ? f.schedule : ''} onChange={(e) => e.target.value && setF({ ...f, schedule: e.target.value })}>
              <option value="">{t('Custom')}</option>
              {presets.map((p) => (
                <option key={p.value} value={p.value}>
                  {tt(p.label)}
                </option>
              ))}
            </Select>
            <Input id="cron-schedule" className="font-mono" value={f.schedule} spellCheck={false} onChange={(e) => setF({ ...f, schedule: e.target.value })} />
          </div>
        </Field>
        <Field label={t('Command')} htmlFor="cron-command" hint={t('One line. Output is appended to the job\'s log file.')}>
          <Input id="cron-command" className="font-mono" value={f.command} spellCheck={false} placeholder={t('php artisan schedule:run')} onChange={(e) => setF({ ...f, command: e.target.value })} />
        </Field>
        <Checkbox label={t('Enabled')} checked={f.enabled} onChange={(e) => setF({ ...f, enabled: e.target.checked })} />
      </div>
    </Modal>
  )
}

export default function CronPage() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle(t('Cron'), panelName)
  const { can } = useAuth()
  const toast = useToast()
  const crons = useApi<Cron[]>('/crons')
  const sites = useApi<Site[]>('/sites')
  useLive(crons.reload, { every: 60_000, on: jobDone('cron.', 'site.delete') })
  const [editing, setEditing] = useState<Cron | 'new' | null>(null)
  const [deleting, setDeleting] = useState<Cron | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const [starting, setStarting] = useState('')
  const jobs = useOpenJobs()

  if (crons.loading && !crons.data) return <Loading />
  if (crons.error && !crons.data) return <Alert>{crons.error}</Alert>
  const manage = can('sites.manage') && (can('sites.create') || (sites.data?.length ?? 0) > 0)

  return (
    <>
      <PageHeader
        title={t('Cron')}
        description={t('Scheduled tasks. Website jobs run as that website\'s own Linux user; system jobs run as root.')}
        actions={
          manage && (
            <Button icon={<Plus className="size-4" />} onClick={() => setEditing('new')}>
              {t('Add cron job')}
            </Button>
          )
        }
      />
      <Card>
        {!crons.data?.length ? (
          <EmptyState icon={<Clock className="size-6" />} title={t('No cron jobs yet')} description={t('e.g. the Laravel scheduler, WordPress cron or a nightly backup script.')} />
        ) : (
          <Table>
            <thead>
              <tr>
                <th>{t('Name')}</th>
                <th>{t('Schedule')}</th>
                <th className="hidden lg:table-cell">{t('Command')}</th>
                <th>{t('Runs as')}</th>
                {manage && <th className="w-px" aria-label={t('Actions')} />}
              </tr>
            </thead>
            <tbody>
              {crons.data.map((c) => (
                <tr key={c.id} {...rowProps(manage ? () => setEditing(c) : undefined)}>
                  <td>
                    <span className="font-medium">{c.name}</span>
                    {!c.enabled && (
                      <Badge className="ml-2" tone="neutral">
                        {t('Paused')}
                      </Badge>
                    )}
                  </td>
                  <td>
                    <span className="font-mono text-[13px]" title={c.schedule}>
                      {describeSchedule(c.schedule)}
                    </span>
                  </td>
                  <td className="hidden max-w-80 truncate font-mono text-[13px] text-muted lg:table-cell" title={c.command}>
                    {c.command}
                  </td>
                  <td className="text-muted">{c.site_id ? c.site_domain : 'root'}</td>
                  {manage && (
                    <td>
                      <div className="flex justify-end gap-1">
                        <IconButton
                          label={t('Run {name} now', { name: c.name })}
                          loading={starting === c.id || jobs.running('cron.run', { id: c.id })}
                          onClick={async () => {
                            setStarting(c.id)
                            try {
                              const j = await api.post<Job>(`/crons/${c.id}/run`)
                              jobs.track(j)
                              setJobId(j.id)
                            } catch (e) {
                              toast('danger', errorMessage(e))
                            } finally {
                              setStarting('')
                            }
                          }}
                        >
                          <Play className="size-4" />
                        </IconButton>
                        <IconButton label={t('Edit {name}', { name: c.name })} onClick={() => setEditing(c)}>
                          <Pencil className="size-4" />
                        </IconButton>
                        <IconButton label={t('Delete {name}', { name: c.name })} className="hover:text-danger-text" onClick={() => setDeleting(c)}>
                          <Trash2 className="size-4" />
                        </IconButton>
                      </div>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      {editing && (
        <CronForm
          cron={editing}
          sites={sites.data ?? []}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            crons.reload()
            toast('ok', t('Cron job saved'))
          }}
        />
      )}
      <ConfirmModal
        open={!!deleting}
        danger
        title={t('Delete {name}?', { name: deleting?.name })}
        message={t('The job is removed from the schedule. Its log file is kept.')}
        confirmLabel={t('Delete')}
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            await api.del(`/crons/${deleting!.id}`)
            crons.reload()
            toast('ok', t('Cron job deleted'))
          } catch (e) {
            toast('danger', errorMessage(e))
          }
        }}
      />
      <JobProgress jobId={jobId} onClose={() => setJobId(null)} />
    </>
  )
}
