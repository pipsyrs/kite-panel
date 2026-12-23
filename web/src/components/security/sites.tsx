import { useState } from 'react'
import { ChevronDown, ExternalLink, RefreshCw } from 'lucide-react'
import { Link } from 'react-router'
import { api, errorMessage } from '../../lib/api'
import { ago } from '../../lib/format'
import { useApi, usePollWhile } from '../../lib/hooks'
import { useT } from '../../lib/i18n'
import { useLive } from '../../lib/live'
import { issueLabels, type SiteIssue, type SiteRisk, type SiteRisks } from '../../lib/security'
import { Alert, Badge, Button, Card, CardHeader, EmptyState, Loading, Switch, cx, useConfirm, useToast } from '../ui'
import { LevelBadge } from './common'

export function SitesTab() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const res = useApi<SiteRisks>('/security/sites')
  useLive(res.reload, { every: 60_000, on: (e) => e.type === 'security.sites' })
  usePollWhile(!!res.data?.running, res.reload, 3000)
  const d = res.data
  if (!d) return res.error ? <Alert>{res.error}</Alert> : <Loading />
  const call = async (fn: () => Promise<unknown>) => {
    try {
      await fn()
    } catch (e) {
      toast('danger', errorMessage(e))
    }
    await res.reload()
  }
  const online = async (on: boolean) => {
    if (
      on &&
      !(await confirm({
        title: t('Look up known vulnerabilities online?'),
        message: t('The panel sends the names and versions of WordPress plugins, themes and Composer packages to wpvulnerability.net and osv.dev, and reads the list of versions from wordpress.org. Your domains and files are never sent; those services see the address of this server.'),
        confirmLabel: t('Turn on'),
      }))
    )
      return
    await call(async () => {
      await api.put('/security/settings', { online: on })
      if (on && !d.running) await api.post('/security/sites/scan', {})
    })
  }
  const ignore = (s: SiteRisk, i: SiteIssue) => call(() => api.post('/security/risks/ignore', { id: `site:${s.site_id}:${i.key}`, ignore: !i.ignored }))
  const open = (s: SiteRisk) => s.issues.filter((i) => !i.ignored).length
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title={t('Website weaknesses')}
          description={t('Checks WordPress, its plugins and themes, Laravel and Composer packages, debug mode and files that should not be public. Once a day.')}
          actions={
            <Button size="sm" loading={d.running} icon={<RefreshCw className="size-4" />} onClick={() => call(() => api.post('/security/sites/scan', {}))}>
              {d.running ? t('{done} of {total}', { done: d.done, total: d.total }) : t('Check now')}
            </Button>
          }
        />
        <div className="flex items-start gap-4 p-5">
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium">{t('Known vulnerabilities')}</div>
            <p className="text-[13px] text-muted">{d.online ? t('Versions are compared with public databases.') : t('Off: versions are listed, but not compared with public databases of vulnerabilities.')}</p>
          </div>
          <Switch label={t('Look up known vulnerabilities online')} checked={d.online} onChange={online} />
        </div>
      </Card>
      {d.sites.length === 0 && (
        <Card>
          <EmptyState icon={<RefreshCw className="size-5" />} title={t('No websites yet')} />
        </Card>
      )}
      {[...d.sites]
        .sort((a, b) => open(b) - open(a) || a.domain.localeCompare(b.domain))
        .map((s) => (
          <SiteCard key={s.site_id} s={s} online={d.online} onIgnore={(i) => ignore(s, i)} />
        ))}
    </div>
  )
}

function SiteCard({ s, online, onIgnore }: { s: SiteRisk; online: boolean; onIgnore: (i: SiteIssue) => void }) {
  const t = useT()
  const issues = s.issues.filter((i) => !i.ignored)
  const hidden = s.issues.length - issues.length
  const [all, setAll] = useState(false)
  const [soft, setSoft] = useState(false)
  const list = all ? s.issues : issues
  return (
    <Card>
      <CardHeader
        title={
          <Link to={`/websites/${s.site_id}`} className="hover:underline">
            {s.domain}
          </Link>
        }
        description={s.checked_at ? t('Checked {ago}', { ago: ago(s.checked_at) }) : t('Not checked yet')}
        actions={s.checked_at > 0 && (issues.length ? <Badge tone={issues.some((i) => i.level === 'high') ? 'danger' : 'warn'}>{t('{n} weaknesses', { n: issues.length })}</Badge> : <Badge tone="ok">{t('Nothing found')}</Badge>)}
      />
      {s.failed && online && (
        <div className="px-5 pt-4">
          <Alert tone="warn">{t('A database of vulnerabilities could not be reached, so this list may be incomplete.')}</Alert>
        </div>
      )}
      {s.partial && (
        <div className="px-5 pt-4">
          <Alert tone="info">{t('This website has very many folders; only a part was read.')}</Alert>
        </div>
      )}
      {list.length > 0 && (
        <ul className="divide-y divide-border">
          {list.map((i) => (
            <li key={i.key} className={cx('flex flex-wrap items-start gap-x-3 gap-y-2 px-5 py-3', i.ignored && 'opacity-60')}>
              <LevelBadge level={i.level} />
              <div className="min-w-0 flex-1 basis-60">
                <div className="text-sm font-medium wrap-anywhere">{i.name ? `${i.name} ${i.version}` : t(issueLabels[i.kind])}</div>
                <p className="text-[13px] wrap-anywhere text-muted">
                  {i.name ? [t(issueLabels[i.kind]), i.kind === 'vulnerable' && i.ref !== 'insecure' && i.ref, i.text].filter(Boolean).join(' · ') : <span className="font-mono text-xs">{i.path}</span>}
                </p>
                {i.fixed && <p className="text-[13px] text-muted">{t('Update to {version} or newer.', { version: i.fixed })}</p>}
              </div>
              <div className="flex gap-1">
                {i.url && (
                  <a href={i.url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 px-2 py-1 text-[13px] text-primary hover:underline">
                    {t('Details')} <ExternalLink className="size-3.5" />
                  </a>
                )}
                <Button size="sm" variant="ghost" onClick={() => onIgnore(i)}>
                  {i.ignored ? t('Stop ignoring') : t('Ignore')}
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {s.checked_at > 0 && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-border px-5 py-3 text-[13px] text-muted">
          <span>{t('{n} programs, {packages} packages', { n: s.software.length, packages: s.packages })}</span>
          {s.software.length > 0 && (
            <button type="button" aria-expanded={soft} className="inline-flex items-center gap-1 hover:text-fg" onClick={() => setSoft(!soft)}>
              {t('Show versions')} <ChevronDown className={cx('size-4 transition-transform', soft && 'rotate-180')} />
            </button>
          )}
          {hidden > 0 && (
            <button type="button" className="hover:text-fg" onClick={() => setAll(!all)}>
              {all ? t('Hide ignored') : t('Show {n} ignored', { n: hidden })}
            </button>
          )}
        </div>
      )}
      {soft && (
        <ul className="grid grid-cols-1 gap-x-6 gap-y-1 px-5 pb-4 text-[13px] sm:grid-cols-2 xl:grid-cols-3">
          {s.software.map((x, n) => (
            <li key={n} className="flex justify-between gap-3">
              <span className="min-w-0 wrap-anywhere">{x.name}</span>
              <span className="text-muted tabular-nums">{x.version || '–'}</span>
            </li>
          ))}
        </ul>
      )}
    </Card>
  )
}
