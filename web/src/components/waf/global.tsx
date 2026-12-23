import { useRef, useState } from 'react'
import { Download, FlaskConical, RotateCcw, Upload } from 'lucide-react'
import { errorMessage } from '../../lib/api'
import { useT } from '../../lib/i18n'
import { Button, Card, CardHeader, Checkbox, Field, Select, Switch, Textarea, buttonClass, useConfirm, useToast } from '../ui'
import type { Protections, SiteWAF, TabProps, WAFData } from './common'
import { ProtectionFields, TestModal } from './sites'

const toLines = (l: string[]) => l.join('\n')
const fromLines = (s: string) => s.split('\n').map((x) => x.trim()).filter(Boolean)

const feedInfo: Record<string, { label: string; hint: string }> = {
  spamhaus: { label: 'Spamhaus DROP', hint: 'Networks run by criminals. Few false positives.' },
  'blocklist-de': { label: 'blocklist.de', hint: 'Addresses that attacked other servers in the last two days. Can include shared addresses.' },
}

export function Global({ data, jobs }: TabProps) {
  const t = useT()
  const confirm = useConfirm()
  const { run, running } = jobs
  const busy = running('waf.sync')
  const toggleAll = async () => {
    if (data.enabled && !(await confirm({ title: t('Turn the WAF off everywhere?'), message: t('No website is protected until you turn it on again. All settings stay as they are.'), confirmLabel: t('Turn off'), danger: true }))) return
    await run('put', '/waf/global', { enabled: !data.enabled })
  }
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader title={t('Main switch')} description={t('Turns the WAF off for every website at once, for example to find out whether it causes a problem.')} actions={<Switch label={t('Main switch')} checked={data.enabled} disabled={busy} onChange={() => void toggleAll()} />} />
      </Card>
      <Defaults key={JSON.stringify(data.defaults)} value={data.defaults} jobs={jobs} />
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <LinesCard key={`w${data.words.join('|')}`} id="words" jobs={jobs} value={data.words} title={t('Forbidden words')} hint={t('Refuses addresses and searches that contain one of these, for example gambling spam. One per line.')} placeholder="slot gacor" />
        <LinesCard key={`c${data.cdn_ranges.join('|')}`} id="cdn_ranges" jobs={jobs} value={data.cdn_ranges} title={t('CDN addresses')} hint={t('Servers of a CDN or load balancer other than Cloudflare, one IP or CIDR per line. They are believed about the visitor address, on websites with CDN on.')} placeholder="192.0.2.0/24" />
      </div>
      <Card>
        <CardHeader title={t('Public block lists')} description={t('Downloaded once a day. Nothing about your visitors is sent. Off unless you turn them on.')} />
        <div className="space-y-2 p-5">
          {data.feed_names.map((f) => (
            <Checkbox
              key={f}
              label={feedInfo[f]?.label ?? f}
              description={feedInfo[f] && t(feedInfo[f].hint)}
              checked={data.feeds.includes(f)}
              disabled={busy}
              onChange={() => void run('put', '/waf/global', { feeds: data.feeds.includes(f) ? data.feeds.filter((x) => x !== f) : [...data.feeds, f] })}
            />
          ))}
        </div>
      </Card>
      <Simulated data={data} />
      <Files jobs={jobs} />
    </div>
  )
}

function Defaults({ value, jobs: { run, running } }: { value: Protections; jobs: TabProps['jobs'] }) {
  const t = useT()
  const confirm = useConfirm()
  const [v, setV] = useState(value)
  const save = async (apply: boolean) => {
    if (apply && !(await confirm({ title: t('Give all websites these protections?'), message: t('Replaces the protections and rate limit of every website. The WAF switch, mode and CDN setting of each website stay.'), confirmLabel: t('Apply to all'), danger: true }))) return
    await run('put', '/waf/defaults', { settings: v, apply })
  }
  return (
    <Card>
      <CardHeader title={t('Default protections')} description={t('What a website starts with when you turn its WAF on.')} />
      <div className="space-y-5 p-5">
        <ProtectionFields value={v} onChange={(p) => setV({ ...v, ...p })} />
      </div>
      <div className="flex flex-wrap justify-end gap-2 border-t border-border px-5 py-3">
        <Button variant="secondary" loading={running('waf.sync')} onClick={() => void save(true)}>
          {t('Save and apply to all websites')}
        </Button>
        <Button loading={running('waf.sync')} onClick={() => void save(false)}>
          {t('Save')}
        </Button>
      </div>
    </Card>
  )
}

function LinesCard({ id, value, title, hint, placeholder, jobs: { run, running } }: { id: 'words' | 'cdn_ranges'; value: string[]; title: string; hint: string; placeholder: string; jobs: TabProps['jobs'] }) {
  const t = useT()
  const [text, setText] = useState(toLines(value))
  return (
    <Card className="flex flex-col p-5">
      <Field label={title} htmlFor={`g-${id}`} hint={hint}>
        <Textarea id={`g-${id}`} spellCheck={false} className="h-32 font-mono text-xs" placeholder={placeholder} value={text} onChange={(e) => setText(e.target.value)} />
      </Field>
      <div className="mt-4 flex justify-end">
        <Button loading={running('waf.sync')} disabled={toLines(fromLines(text)) === toLines(value)} onClick={() => run('put', '/waf/global', { [id]: fromLines(text) })}>
          {t('Save & apply')}
        </Button>
      </div>
    </Card>
  )
}

function Simulated({ data }: { data: WAFData }) {
  const t = useT()
  const on = data.sites.filter((s) => s.enabled)
  const [id, setId] = useState('')
  const [test, setTest] = useState<SiteWAF | null>(null)
  const site = on.find((s) => s.id === id) ?? on[0]
  return (
    <Card>
      <CardHeader title={t('Simulated attack')} description={t('Checks with harmless requests which attacks a website stops.')} />
      <div className="flex flex-wrap items-center gap-3 p-5">
        <Select aria-label={t('Website')} className="w-full sm:w-64" value={site?.id ?? ''} disabled={!site} onChange={(e) => setId(e.target.value)}>
          {!site && <option value="">{t('No website is protected')}</option>}
          {on.map((s) => (
            <option key={s.id} value={s.id}>
              {s.domain}
            </option>
          ))}
        </Select>
        <Button variant="secondary" icon={<FlaskConical className="size-4" />} disabled={!site || !data.enabled} onClick={() => setTest(site)}>
          {t('Test')}
        </Button>
      </div>
      {test && <TestModal site={test} onClose={() => setTest(null)} />}
    </Card>
  )
}

function Files({ jobs: { run, running } }: { jobs: TabProps['jobs'] }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const file = useRef<HTMLInputElement>(null)
  const busy = running('waf.sync')
  const load = async (f: File) => {
    let body: object
    try {
      if (f.size > 4 << 20) throw new Error(t('The file is too large.'))
      body = JSON.parse(await f.text())
    } catch (e) {
      toast('danger', e instanceof SyntaxError ? t('This is not a KitePanel WAF export.') : errorMessage(e))
      return
    }
    if (await confirm({ title: t('Import these WAF settings?'), message: t('Replaces all current WAF settings. Websites are matched by domain; settings of websites that do not exist here are left out.'), confirmLabel: t('Import'), danger: true })) await run('post', '/waf/import', body)
  }
  const reset = async () => {
    if (await confirm({ title: t('Reset the WAF?'), message: t('Deletes every list and rule and turns the WAF off on all websites. The attack history stays. Export the settings first if you may need them.'), confirmLabel: t('Reset'), danger: true })) await run('post', '/waf/reset')
  }
  return (
    <Card>
      <CardHeader title={t('Settings file')} description={t('Move the WAF settings to another server, or start over.')} />
      <div className="flex flex-wrap gap-2 p-5">
        <a className={buttonClass('secondary')} href="/api/waf/export" download>
          <Download className="size-4" aria-hidden /> {t('Export')}
        </a>
        <Button variant="secondary" icon={<Upload className="size-4" />} loading={busy} onClick={() => file.current?.click()}>
          {t('Import')}
        </Button>
        <Button variant="danger" icon={<RotateCcw className="size-4" />} loading={busy} onClick={reset}>
          {t('Reset')}
        </Button>
        <input
          ref={file}
          type="file"
          accept=".json,application/json"
          className="hidden"
          aria-label={t('Choose file')}
          onChange={(e) => {
            const f = e.target.files?.[0]
            if (f) void load(f)
            e.target.value = ''
          }}
        />
      </div>
    </Card>
  )
}
