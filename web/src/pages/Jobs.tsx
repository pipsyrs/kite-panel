import { useSearchParams } from 'react-router'
import { useBranding } from '../lib/branding'
import { useDocumentTitle } from '../lib/hooks'
import { JobsTable } from '../components/jobs'
import { Card, PageHeader } from '../components/ui'
import { useT } from '../lib/i18n'

export default function Jobs() {
  const t = useT()
  const { panelName } = useBranding()
  const [params, setParams] = useSearchParams()
  useDocumentTitle(t('Activity'), panelName)
  return (
    <>
      <PageHeader title={t('Activity')} description={t('Latest tasks run on this server: installs, website changes, SSL, databases and cron. Click a row for the live log.')} />
      <Card>
        <JobsTable openId={params.get('job')} onClose={() => setParams({}, { replace: true })} />
      </Card>
    </>
  )
}
