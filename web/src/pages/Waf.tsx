import { useCallback, useState, type ComponentType } from 'react'
import { useSearchParams } from 'react-router'
import { api, errorMessage } from '../lib/api'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useRealtimeEvent, type RtEvent } from '../lib/realtime'
import type { Job } from '../lib/types'
import { Alert, Badge, Loading, PageHeader, Tabs, useConfirm, useToast } from '../components/ui'
import { Blockade } from '../components/waf/blockade'
import { useJob, type TabProps, type WAFData } from '../components/waf/common'
import { Global } from '../components/waf/global'
import { Lists } from '../components/waf/lists'
import { AttackMap } from '../components/waf/map'
import { Overview } from '../components/waf/overview'
import { Reports } from '../components/waf/report'
import { Custom, Limits, Region } from '../components/waf/rules'
import { Sites } from '../components/waf/sites'

const tabs = [
  { value: 'overview', label: 'Overview', view: Overview },
  { value: 'sites', label: 'Websites', view: Sites },
  { value: 'blockade', label: 'Blockade', view: Blockade },
  { value: 'lists', label: 'Black & white list', view: Lists },
  { value: 'region', label: 'Region', view: Region },
  { value: 'limit', label: 'Traffic limit', view: Limits },
  { value: 'custom', label: 'Custom rules', view: Custom },
  { value: 'map', label: 'Attack map', view: AttackMap },
  { value: 'report', label: 'Reports', view: Reports },
  { value: 'global', label: 'Global', view: Global },
] satisfies { value: string; label: string; view: ComponentType<TabProps> }[]

export default function Waf() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle('WAF', panelName)
  const toast = useToast()
  const confirm = useConfirm()
  const [params, setParams] = useSearchParams()
  const [hours, setHours] = useState('24')
  const data = useApi<WAFData>('/waf')
  const jobs = useJob(data.reload)
  // Changes by another admin (or an IP blocked from another tab) show up here too.
  const reloadData = data.reload
  useRealtimeEvent(
    useCallback(
      (e: RtEvent) => {
        if (e.type === 'job.done' && (e.data as Job).action === 'waf.sync') reloadData()
      },
      [reloadData],
    ),
  )
  const asked = params.get('tab') === 'events' ? 'blockade' : params.get('tab') // its name before 0.36
  const tab = tabs.find((x) => x.value === asked) ?? tabs[0]
  const View: ComponentType<TabProps> = tab.view
  const open = (value: string) => setParams({ tab: value }, { replace: true })

  const send = async (body: object, done: string) => {
    try {
      await api.post('/waf/block', body)
      toast('ok', done)
      data.reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
  }
  const actions: TabProps['actions'] = {
    block: async (ip) => {
      const ok = await confirm({
        title: t('Block {ip}?', { ip }),
        message: t('Every protected website refuses requests from this address until you remove it under Black & white list.'),
        confirmLabel: t('Block'),
        danger: true,
      })
      if (ok) await send({ ip }, t('Blocking {ip}…', { ip }))
    },
    allow: async ({ ip, url }) => {
      const what = url ?? ip ?? ''
      const ok = await confirm({
        title: t('Allow {what}?', { what }),
        message: url ? t('Every address that starts with this skips the WAF rules on all websites, except the IP block list and rate limits.') : t('This address is never blocked or limited on any website.'),
        confirmLabel: t('Allow'),
      })
      if (ok) await send({ ip, url, allow: true }, t('Allowing {what}…', { what }))
    },
  }
  const d = data.data
  const active = d?.enabled ? d.sites.filter((s) => s.enabled).length : 0
  return (
    <>
      <PageHeader
        title="WAF"
        description={t('Blocks common web attacks, floods and unwanted visitors in nginx before they reach your websites.')}
        actions={d && <Badge tone={active ? 'ok' : 'neutral'}>{active ? t('Protecting {active} website{v1}', { active, v1: active === 1 ? '' : 's' }) : t('Not protecting any website')}</Badge>}
      />
      <div className="mb-6">
        <Tabs value={tab.value} onChange={open} tabs={tabs.map((x) => ({ value: x.value, label: t(x.label) }))} />
      </div>
      {data.error && <Alert>{data.error}</Alert>}
      {!d ? (
        data.loading && <Loading />
      ) : (
        <>
          {active === 0 && tab.value !== 'global' && (tab.value !== 'sites' || !d.enabled) && (
            <div className="mb-4">
              <Alert tone={d.enabled ? 'info' : 'warn'}>
                {d.enabled ? t('The WAF is off on every website.') : t('The main switch is off: no website is protected.')}{' '}
                <button type="button" className="font-medium underline" onClick={() => open(d.enabled ? 'sites' : 'global')}>
                  {d.enabled ? t('Turn it on per website') : t('Open Global')}
                </button>
              </Alert>
            </div>
          )}
          <View data={d} jobs={jobs} actions={actions} hours={hours} setHours={setHours} />
        </>
      )}
    </>
  )
}
