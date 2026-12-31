import { useState } from 'react'
import { Archive } from 'lucide-react'
import type { BackupData, BackupFile } from '../../lib/backup'
import { bytes, dateTime } from '../../lib/format'
import { useApi } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import { RestoreBackup } from '../backupforms'
import { useBackupLock } from '../backuplock'
import { Alert, Button, EmptyState, Loading, Modal } from '../ui'

/** The backups of one website, to restore one of them. */
export function SiteBackups({ site, onClose }: { site: { id: string; domain: string }; onClose: () => void }) {
  const t = useT()
  const { track } = useBackupLock()
  const { data, error } = useApi<BackupData>('/backups')
  const [chosen, setChosen] = useState<BackupFile | null>(null)
  if (chosen && data)
    return (
      <RestoreBackup
        backup={chosen}
        data={data}
        onClose={() => setChosen(null)}
        onStarted={(j) => {
          track(j)
          onClose()
        }}
      />
    )
  const list = (data?.backups ?? []).filter((b) => b.kind === 'site' && b.target_id === site.id).sort((a, b) => b.time - a.time)
  return (
    <Modal open onClose={onClose} title={t('Backups of {domain}', { domain: site.domain })} footer={<Button onClick={onClose}>{t('Close')}</Button>}>
      {error && <Alert>{error}</Alert>}
      {!data && !error && <Loading />}
      {data && list.length === 0 && <EmptyState icon={<Archive className="size-6" />} title={t('No backups yet')} description={t('Make one with “Back up” in the menu of the website.')} />}
      {list.length > 0 && (
        <ul className="max-h-96 divide-y divide-border overflow-y-auto rounded-lg border border-border">
          {list.map((b) => (
            <li key={b.file} className="flex items-center gap-3 px-3 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium tabular-nums">{dateTime(b.time)}</div>
                <div className="text-xs text-muted">
                  {bytes(b.size)} · {b.contents?.databases.length ? t('Files and database') : t('Files only')}
                </div>
              </div>
              <Button size="sm" variant="secondary" onClick={() => setChosen(b)}>
                {t('Restore')}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  )
}
