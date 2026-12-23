import { useBranding } from '../lib/branding'
import { useDocumentTitle } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { AlertsTab, ProcessesTab, UptimeTab } from '../components/health'
import { Breadcrumbs, PageHeader } from '../components/ui'

const views = {
  alerts: { title: 'Alerts', desc: 'Problems found on this server and its websites.', body: AlertsTab },
  uptime: { title: 'Uptime checks', desc: 'Whether your websites answer, checked from this server.', body: UptimeTab },
  processes: { title: 'Processes', desc: 'What uses the CPU and memory right now.', body: ProcessesTab },
}

/** Pages behind the dashboard overview: alerts, uptime checks and processes. */
export default function Health({ view }: { view: keyof typeof views }) {
  const t = useT()
  const { panelName } = useBranding()
  const v = views[view]
  useDocumentTitle(t(v.title), panelName)
  return (
    <>
      <Breadcrumbs items={[{ label: t('Dashboard'), to: '/' }, { label: t(v.title) }]} />
      <PageHeader title={t(v.title)} description={t(v.desc)} />
      <v.body />
    </>
  )
}
