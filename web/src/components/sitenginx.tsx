import { useEffect, useMemo, useState } from 'react'
import { Eye, RotateCcw, Save } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useApi, useSavedForm } from '../lib/hooks'
import { useT } from '../lib/i18n'
import type { Job, Site } from '../lib/types'
import type { OpenJobs } from './jobs'
import { webServerName } from './siteform'
import { Alert, Button, Card, CardHeader, CodeArea, ConfirmModal, Loading, Modal, Segmented, useToast } from './ui'

/** The site's nginx config, or (web) that of its own web server, in an editor. Saving makes it the user's own. */
export function ConfigEditor({ site, jobs, onJob, web = false }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void; web?: boolean }) {
  const t = useT()
  const name = web ? webServerName(site.web_server) : 'Nginx'
  const url = `/sites/${site.id}/${web ? 'web' : 'nginx'}`
  const toast = useToast()
  const res = useApi<{ custom: boolean; config: string }>(url)
  const [text, setText] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const applying = jobs.running('site.apply')
  const [reset, setReset] = useState(false)
  const reload = res.reload

  // Reload the file once a change is applied (the site leaves "pending").
  useEffect(() => {
    if (site.status !== 'pending') reload()
  }, [site.status, reload])
  // A config that failed its test stays in the editor, to be corrected.
  useSavedForm(res.data, (d) => setText(d.config))

  if (res.loading && !res.data) return <Loading />
  if (!res.data) return <Alert>{res.error ?? t('Could not load these settings')}</Alert>
  const title = web ? t('{name} configuration', { name }) : t('Nginx configuration')
  const value = text ?? ''
  const dirty = !!res.data && value !== res.data.config

  const save = async (body: { config?: string; reset?: boolean }) => {
    setBusy(true)
    try {
      const r = await api.put<{ job: Job }>(url, body)
      onJob(r.job)
      toast('info', web ? t('Testing the config with {name}…', { name }) : t('Testing the config with nginx -t…'))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card>
      <CardHeader
        title={title}
        description={web ? t('The config of this website\'s own {name}. It is tested before it is applied; if the test or the start fails, the previous config stays.', { name }) : t('The config file of this website only. It is tested with nginx -t before it is applied; if the test fails, the previous config stays.')}
        actions={
          <div className="flex gap-2">
            {res.data?.custom && (
              <Button variant="secondary" icon={<RotateCcw className="size-4" />} disabled={busy || applying} onClick={() => setReset(true)}>
                {t('Use generated config')}
              </Button>
            )}
            <Button icon={<Save className="size-4" />} loading={busy || applying} disabled={!dirty || site.status === 'pending'} onClick={() => save({ config: value })}>
              {t('Save & test')}
            </Button>
          </div>
        }
      />
      <div className="space-y-3 p-5">
        {res.data?.custom ? (
          <Alert tone="warn">
            {web ? t('This website uses your own config. Changes to the document root or PHP version do not reach {name} until you switch back to the generated config. Keep the port and the X-KP-Token check.', { name }) : t('This website uses your own config. Changes in Settings and SSL (domains, document root, PHP version, HTTPS, error pages) no longer reach nginx until you switch back to the generated config.')}
          </Alert>
        ) : (
          <Alert tone="info">{t('This config is generated from the website settings. Once you save your own, the panel stops rewriting it.')}</Alert>
        )}
        {site.status === 'pending' && <Alert tone="info">{t('A change is being applied…')}</Alert>}
        <CodeArea language={web && site.web_server === 'apache' ? 'xml' : 'nginx'} value={value} onChange={setText} onSave={() => dirty && !busy && !applying && site.status !== 'pending' && save({ config: value })} className="h-[60vh] min-h-80" aria-label={title} />
      </div>
      <ConfirmModal
        open={reset}
        title={t('Use the generated config?')}
        message={t('Your own config is discarded and the panel writes the config from the website settings again.')}
        confirmLabel={t('Use generated config')}
        onClose={() => setReset(false)}
        onConfirm={() => save({ reset: true })}
      />
    </Card>
  )
}

/** Nginx directives added to the generated server blocks, kept in their own included file. */
export function SnippetEditor({ site, jobs, onJob }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void }) {
  const t = useT()
  const toast = useToast()
  const url = `/sites/${site.id}/nginx-snippet`
  const res = useApi<{ snippet: string; custom: boolean; path: string }>(url)
  const [text, setText] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const applying = jobs.running('site.apply')
  const reload = res.reload
  useEffect(() => {
    if (site.status !== 'pending') reload()
  }, [site.status, reload])
  useSavedForm(res.data, (d) => setText(d.snippet))

  if (res.loading && !res.data) return <Loading />
  if (!res.data) return <Alert>{res.error ?? t('Could not load these settings')}</Alert>
  const value = text ?? ''
  const dirty = value.trim() !== res.data.snippet
  const save = async () => {
    setBusy(true)
    try {
      const r = await api.put<{ job: Job }>(url, { snippet: value })
      onJob(r.job)
      toast('info', t('Testing the config with nginx -t…'))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Card>
      <CardHeader
        title={t('Nginx snippet')}
        description={t('Directives added to the generated config of this website, such as headers, caching or extra locations. The panel keeps writing the rest, so later changes in Settings and SSL still apply.')}
        actions={
          <Button icon={<Save className="size-4" />} loading={busy || applying} disabled={!dirty || site.status === 'pending'} onClick={save}>
            {t('Save & test')}
          </Button>
        }
      />
      <div className="space-y-3 p-5">
        {res.data.custom ? (
          <Alert tone="warn">{t('This website uses your own config below, which does not include the snippet. Switch back to the generated config to use it.')}</Alert>
        ) : (
          <Alert tone="info">
            {t('Included in each server block (HTTP and HTTPS) from {path}. It is tested with nginx -t; if the test fails, the previous snippet stays. Do not add a "location /": the generated config has one.', { path: res.data.path })}
          </Alert>
        )}
        <CodeArea language="nginx" value={value} onChange={setText} onSave={() => dirty && !busy && !applying && site.status !== 'pending' && save()} className="h-64 min-h-48" aria-label={t('Nginx snippet')} />
        <p className="text-xs text-subtle">{t('Example: add_header X-Frame-Options "SAMEORIGIN" always;  or  location /downloads/ { autoindex on; }')}</p>
      </div>
    </Card>
  )
}

interface ErrorPagesData {
  mode: 'panel' | 'custom' | 'off'
  pages: Record<string, string>
  defaults: Record<string, string>
  codes: number[]
}

const codeTitle: Record<number, string> = {
  400: 'Bad request',
  401: 'Unauthorized',
  403: 'Forbidden',
  404: 'Not found',
  405: 'Method not allowed',
  408: 'Request timeout',
  413: 'Content too large',
  414: 'Address too long',
  429: 'Too many requests',
  500: 'Server error',
  502: 'Bad gateway',
  503: 'Unavailable',
  504: 'Gateway timeout',
}

/** Pages for errors nginx makes itself; errors from the website's code are untouched. */
export function ErrorPagesTab({ site, jobs, onJob, canEdit }: { site: Site; jobs: OpenJobs; onJob: (j: Job) => void; canEdit: boolean }) {
  const t = useT()
  const toast = useToast()
  const res = useApi<ErrorPagesData>(`/sites/${site.id}/error-pages`)
  const [mode, setMode] = useState<ErrorPagesData['mode']>('panel')
  const [pages, setPages] = useState<Record<string, string>>({})
  const [code, setCode] = useState(404)
  const [busy, setBusy] = useState(false)
  const applying = jobs.running('site.apply')
  const [preview, setPreview] = useState(false)

  const saved = useSavedForm(res.data, (d) => {
    setMode(d.mode)
    setPages(d.pages)
  })

  const d = res.data
  const body = useMemo(() => pages[code] ?? d?.defaults[code] ?? '', [pages, code, d])
  if (res.loading && !d) return <Loading />
  if (!d) return <Alert>{res.error ?? t('Could not load the error pages')}</Alert>
  const dirty = mode !== d.mode || JSON.stringify(pages) !== JSON.stringify(d.pages)

  const save = async () => {
    setBusy(true)
    try {
      const custom = Object.fromEntries(Object.entries(pages).filter(([c, html]) => html.trim() && html !== d.defaults[c]))
      const r = await api.put<{ job: Job }>(`/sites/${site.id}/error-pages`, { mode, pages: mode === 'custom' ? custom : {} })
      onJob(r.job)
      saved()
      res.reload()
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card>
      <CardHeader
        title={t('Error pages')}
        description={t('Shown when nginx itself answers with an error: a missing file, the PHP or app process not responding, an upload that is too large, a WAF block. Errors from your website\'s own code are shown as your website sends them.')}
        actions={
          canEdit && (
            <Button icon={<Save className="size-4" />} loading={busy || applying} disabled={!dirty || site.status === 'pending'} onClick={save}>
              {t('Save')}
            </Button>
          )
        }
      />
      <div className="space-y-4 p-5">
        {site.nginx_custom && <Alert tone="warn">{t('This website uses its own nginx config, so these settings are not applied until it uses the generated config again.')}</Alert>}
        <Segmented
          label={t('Error pages')}
          value={mode}
          onChange={(v) => canEdit && setMode(v)}
          options={[
            { value: 'panel', label: t('Default') },
            { value: 'custom', label: t('Custom') },
            { value: 'off', label: t('Off (nginx)') },
          ]}
        />
        <p className="text-[13px] text-muted">
          {mode === 'panel'
            ? t('A clean, neutral page for each error, with no server name or version.')
            : mode === 'custom'
              ? t('Write your own HTML for any status; the others keep the default page. Keep each page self-contained (inline CSS, at most 32 KB).')
              : t('nginx shows its own plain error pages.')}
        </p>
        {mode !== 'off' && (
          <div className="grid gap-4 lg:grid-cols-[180px_1fr]">
            <ul className="flex gap-1 overflow-x-auto lg:flex-col" aria-label={t('Status codes')}>
              {d.codes.map((c) => (
                <li key={c}>
                  <button
                    type="button"
                    onClick={() => setCode(c)}
                    aria-current={code === c}
                    className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[13px] whitespace-nowrap ${code === c ? 'bg-primary-soft text-primary-text' : 'hover:bg-surface-2'}`}
                  >
                    <span className="font-mono font-semibold tabular-nums">{c}</span>
                    <span className="hidden truncate text-muted lg:inline">{t(codeTitle[c] ?? '')}</span>
                    {mode === 'custom' && pages[c] !== undefined && pages[c] !== d.defaults[c] && <span className="ml-auto size-1.5 shrink-0 rounded-full bg-primary" aria-label={t('customised')} />}
                  </button>
                </li>
              ))}
            </ul>
            <div className="min-w-0 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-medium">
                  {code} {t(codeTitle[code] ?? '')}
                </span>
                <div className="flex gap-2">
                  {mode === 'custom' && canEdit && pages[code] !== undefined && (
                    <Button
                      size="sm"
                      variant="secondary"
                      icon={<RotateCcw className="size-3.5" />}
                      onClick={() =>
                        setPages((p) => {
                          const n = { ...p }
                          delete n[code]
                          return n
                        })
                      }
                    >
                      {t('Use default')}
                    </Button>
                  )}
                  <Button size="sm" variant="secondary" icon={<Eye className="size-3.5" />} onClick={() => setPreview(true)}>
                    {t('Preview')}
                  </Button>
                </div>
              </div>
              <CodeArea
                value={body}
                readOnly={mode !== 'custom' || !canEdit}
                language="html"
                onSave={() => dirty && !busy && !applying && site.status !== 'pending' && save()}
                onChange={(v) => setPages((p) => ({ ...p, [code]: v }))}
                className="h-[50vh] min-h-72"
                aria-label={t('HTML of the {code} page', { code })}
              />
              {body.length > 32 * 1024 && <p className="text-xs text-danger-text">{t('This page is larger than 32 KB.')}</p>}
            </div>
          </div>
        )}
      </div>
      {preview && (
        <Modal open size="xl" onClose={() => setPreview(false)} title={t('Preview: {code}', { code })}>
          {/* Sandboxed with no permissions: scripts and forms in the page do not run. */}
          <iframe title={t('Preview')} sandbox="" srcDoc={body} className="h-[60vh] w-full rounded-lg border border-border bg-white" />
        </Modal>
      )}
    </Card>
  )
}
