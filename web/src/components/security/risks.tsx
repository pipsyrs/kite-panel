import { useState } from 'react'
import { CheckCircle2, EyeOff, RefreshCw, RotateCcw, Wrench } from 'lucide-react'
import { useNavigate } from 'react-router'
import { api, errorMessage } from '../../lib/api'
import { ago, dateTime } from '../../lib/format'
import { useT } from '../../lib/i18n'
import { areaLabels, type Risk, type Risks } from '../../lib/security'
import type { SecurityJobs } from '../../pages/Security'
import { DataTable, type Column } from '../datatable'
import { Badge, Button, Card, CardHeader, Field, Input, Modal, Segmented, useConfirm, useToast } from '../ui'
import { Details, LevelBadge } from './common'

type View = 'open' | 'ignored' | 'ok'

// What a repair that is not part of the one-click repair does.
const warnings: Record<string, string> = {
  firewall: 'Only SSH, the panel, ports 80 and 443 and your own firewall rules stay reachable. Other services, such as mail or a game server, need a rule first.',
  firewall_in: 'Only SSH, the panel, ports 80 and 443 and your own firewall rules stay reachable. Other services, such as mail or a game server, need a rule first.',
  updates: 'All waiting packages are updated now. Services such as the database or web server can restart for a moment.',
}

export function RisksTab({ d, setData, reload, jobs: { run, running } }: { d: Risks; setData: (d: Risks) => void; reload: () => unknown; jobs: SecurityJobs }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const navigate = useNavigate()
  const [view, setView] = useState<View>('open')
  const [detail, setDetail] = useState<string | null>(null)
  const [ignoring, setIgnoring] = useState<Risk | null>(null)
  const [scanning, setScanning] = useState(false)
  const lists: Record<View, Risk[]> = { open: d.checks.filter((c) => !c.ok && !c.ignored), ignored: d.checks.filter((c) => !c.ok && c.ignored), ok: d.checks.filter((c) => c.ok) }
  const auto = lists.open.filter((c) => c.fix === 'auto')
  const busy = running('security.job')
  const shown = d.checks.find((c) => c.id === detail)

  const rescan = async () => {
    setScanning(true)
    try {
      setData(await api.get<Risks>('/security/risks?days=90&fresh=1'))
      toast('ok', t('Checked again'))
    } catch (e) {
      toast('danger', errorMessage(e))
    }
    setScanning(false)
  }
  const repair = async (c: Risk) => {
    if (c.fix === 'confirm' && !(await confirm({ title: t('Repair “{risk}”?', { risk: t(c.risk) }), message: t(warnings[c.id] ?? c.hint), confirmLabel: t('Fix') }))) return
    setDetail(null)
    await run('post', '/security/risks/fix', { ids: [c.id] })
  }
  const repairAll = async () => {
    const ok = await confirm({
      title: t('Repair {n} risks?', { n: auto.length }),
      message: (
        <>
          <ul className="mb-2 list-disc pl-5">
            {auto.map((c) => (
              <li key={c.id}>{t(c.risk)}</li>
            ))}
          </ul>
          {t('Nothing here can lock you out. The firewall, passwords and root login are changed only one by one.')}
        </>
      ),
      confirmLabel: t('Fix'),
    })
    if (ok) await run('post', '/security/risks/fix')
  }
  const ignore = async (c: Risk, on: boolean, note = '') => {
    try {
      await api.post('/security/risks/ignore', { id: c.id, ignore: on, note })
      setIgnoring(null)
      setDetail(null)
      await reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const actions = (c: Risk) =>
    c.ok ? null : (
      <>
        {c.ignored ? (
          <Button size="sm" variant="ghost" icon={<RotateCcw className="size-4" />} onClick={() => ignore(c, false)}>
            {t('Stop ignoring')}
          </Button>
        ) : (
          <>
            {c.fix && (
              <Button size="sm" variant="secondary" icon={<Wrench className="size-4" />} disabled={busy} onClick={() => repair(c)}>
                {t('Fix')}
              </Button>
            )}
            {c.link && (
              <Button size="sm" variant="ghost" onClick={() => navigate(c.link!)}>
                {t('Open')}
              </Button>
            )}
            <Button size="sm" variant="ghost" icon={<EyeOff className="size-4" />} onClick={() => setIgnoring(c)}>
              {t('Ignore')}
            </Button>
          </>
        )}
      </>
    )
  const cols: Column<Risk>[] = [
    { key: 'level', header: 'Level', cell: (c) => (c.ok ? <span className="inline-flex items-center gap-1.5 text-[13px] text-ok-text"><CheckCircle2 className="size-4" /> {t('Passed')}</span> : <LevelBadge level={c.level} />) },
    {
      key: 'risk',
      header: 'Check',
      primary: true,
      className: 'whitespace-normal min-w-64',
      cell: (c) => (
        <div>
          <div className="text-sm font-medium">{t(c.ok ? c.title : c.risk)}</div>
          {!c.ok && <p className="text-[13px] font-normal text-muted">{t(c.hint)}</p>}
          {c.ignored?.note && <p className="text-[13px] font-normal text-muted">{t('Note: {note}', { note: c.ignored.note })}</p>}
        </div>
      ),
    },
    { key: 'area', header: 'Area', cell: (c) => <Badge>{t(areaLabels[c.area] ?? c.area)}</Badge> },
    { key: 'actions', header: <span className="sr-only">{t('Actions')}</span>, align: 'right', cell: (c) => <div className="flex flex-wrap justify-end gap-1 md:flex-nowrap">{actions(c)}</div> },
  ]
  return (
    <Card>
      <CardHeader
        title={t('Security risks')}
        description={t('Checked {ago}, and again every hour.', { ago: ago(d.at) })}
        actions={
          <>
            <Button size="sm" variant="secondary" loading={scanning} icon={<RefreshCw className="size-4" />} onClick={rescan}>
              {t('Check again')}
            </Button>
            <Button size="sm" loading={running('security.job', { op: 'fix' })} disabled={busy || !auto.length} icon={<Wrench className="size-4" />} onClick={repairAll}>
              {t('One-click repair')}
            </Button>
          </>
        }
      />
      <div className="border-b border-border p-4">
        <Segmented<View>
          label={t('Show')}
          value={view}
          onChange={setView}
          options={[
            { value: 'open', label: `${t('Unresolved')} (${lists.open.length})` },
            { value: 'ignored', label: `${t('Ignored')} (${lists.ignored.length})` },
            { value: 'ok', label: `${t('Passed')} (${lists.ok.length})` },
          ]}
        />
      </div>
      <DataTable rows={lists[view]} columns={cols} rowKey={(c) => c.id} onRowClick={(c) => setDetail(c.id)} empty={view === 'open' ? t('Everything we check looks good.') : t('Nothing here.')} />
      {shown && (
        <Modal open onClose={() => setDetail(null)} title={t(shown.ok ? shown.title : shown.risk)} footer={shown.ok ? undefined : <div className="flex flex-wrap justify-end gap-1">{actions(shown)}</div>}>
          <Details
            rows={[
              [t('Level'), <LevelBadge key="l" level={shown.level} />],
              [t('Area'), t(areaLabels[shown.area] ?? shown.area)],
              [t('What to do'), !shown.ok && t(shown.hint)],
              [t('Found'), shown.detail && <span className="font-mono text-[13px]">{shown.detail}</span>],
              [t('Ignored'), shown.ignored && `${shown.ignored.by}, ${dateTime(shown.ignored.at)}${shown.ignored.note ? `\n${shown.ignored.note}` : ''}`],
            ]}
          />
        </Modal>
      )}
      {ignoring && <IgnoreModal risk={ignoring} onClose={() => setIgnoring(null)} onIgnore={(note) => ignore(ignoring, true, note)} />}
    </Card>
  )
}

function IgnoreModal({ risk, onClose, onIgnore }: { risk: Risk; onClose: () => void; onIgnore: (note: string) => void }) {
  const t = useT()
  const [note, setNote] = useState('')
  return (
    <Modal
      open
      size="sm"
      onClose={onClose}
      title={t('Ignore “{risk}”?', { risk: t(risk.risk) })}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button onClick={() => onIgnore(note)}>{t('Ignore')}</Button>
        </>
      }
    >
      <p className="mb-4 text-sm text-muted">{t('It no longer counts for the score and sends no alerts. You can undo this at any time.')}</p>
      <Field label={t('Why (optional)')} htmlFor="ignore-note">
        <Input id="ignore-note" maxLength={300} value={note} onChange={(e) => setNote(e.target.value)} />
      </Field>
    </Modal>
  )
}
