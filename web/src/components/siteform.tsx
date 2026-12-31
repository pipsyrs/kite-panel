import { useState } from 'react'
import { Boxes, Code2, CornerLeftUp, FileCode2, Folder, Globe, Plus, Server as ServerIcon, Trash2 } from 'lucide-react'
import { useApi, useTouched } from '../lib/hooks'
import { domainError } from '../lib/validate'
import { useAuth } from '../lib/auth'
import type { Server, Site, SiteType, WebServerID } from '../lib/types'
import { AppLogo } from './applogo'
import { Alert, Checkbox, Field, IconButton, Input, Select, Textarea, cx } from './ui'
import { tt, useT } from '../lib/i18n'

export interface SiteFormValue {
  domain: string
  aliases: string
  type: SiteType
  preset: Site['preset']
  php_version: string
  proxy_url: string
  runtime_version: string
  app_port: number
  app_command: string
  app_build: string
  env: { key: string; value: string }[]
  upload_mb: number
  doc_root: string
  /** New layout: an empty document root means the website folder itself. */
  flat: boolean
  docker_access: boolean
  web_server: WebServerID
  note: string
  enabled: boolean
  ssl: boolean
  force_https: boolean
}

export function siteToForm(s: Site): SiteFormValue {
  return {
    domain: s.domain,
    aliases: s.aliases.join('\n'),
    type: s.type,
    preset: s.preset,
    php_version: s.php_version,
    proxy_url: s.proxy_url,
    runtime_version: s.runtime_version,
    app_port: s.app_port || 3000,
    app_command: s.app_command,
    app_build: s.app_build,
    env: Object.entries(s.env ?? {}).map(([key, value]) => ({ key, value })),
    upload_mb: s.upload_mb,
    doc_root: s.doc_root === '.' ? '' : s.doc_root || 'public',
    flat: !!s.flat,
    docker_access: !!s.docker_access,
    web_server: s.web_server || 'nginx',
    note: s.note,
    enabled: s.enabled,
    ssl: s.ssl,
    force_https: s.force_https,
  }
}

export function emptySiteForm(server?: Server): SiteFormValue {
  const php = phpVersions(server)
  return {
    domain: '',
    aliases: '',
    type: php.length ? 'php' : 'static',
    preset: 'default',
    php_version: php[0] ?? '',
    proxy_url: 'http://127.0.0.1:3000',
    runtime_version: '',
    app_port: 3000,
    app_command: '',
    app_build: '',
    env: [],
    upload_mb: 64,
    doc_root: '',
    flat: true,
    docker_access: false,
    web_server: 'nginx',
    note: '',
    enabled: true,
    ssl: false,
    force_https: false,
  }
}

export function formToBody({ flat, ...f }: SiteFormValue) {
  const app = isAppType(f.type)
  return {
    ...f,
    app_port: app || f.type === 'compose' ? Number(f.app_port) || 0 : 0,
    runtime_version: app ? f.runtime_version : '',
    app_command: app ? f.app_command.trim() : '',
    app_build: app ? f.app_build.trim() : '',
    env: app ? Object.fromEntries(f.env.filter((e) => e.key.trim()).map((e) => [e.key.trim(), e.value])) : {},
    web_server: canChooseWeb(f.type) ? f.web_server : 'nginx',
    domain: f.domain.trim(),
    aliases: f.aliases
      .split(/[\s,]+/)
      .map((a) => a.trim())
      .filter(Boolean),
    upload_mb: Number(f.upload_mb) || 64,
    doc_root: f.doc_root.trim().replace(/^\/+|\/+$/g, '') || (flat ? '.' : 'public'),
  }
}

/** Document root input; when focused it lists the website's folders to pick from. */
function DocRootInput({ value, domain, placeholder, siteId, onChange }: { value: string; domain: string; placeholder: string; siteId?: string; onChange: (v: string) => void }) {
  const tr = useT()
  const [open, setOpen] = useState(false)
  const dir = value.trim().replace(/^\/+|\/+$/g, '')
  const list = useApi<{ entries: { name: string; type: string }[] }>(open && siteId ? `/files?${new URLSearchParams({ site: siteId, path: dir })}` : null)
  const folders = (list.data?.entries ?? []).filter((e) => e.type === 'dir' && !e.name.startsWith('.'))
  const pick = (v: string) => onChange(v ? v + '/' : '')
  return (
    <div className="relative" onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setOpen(false)}>
      <div className="flex items-center rounded-lg border border-border bg-surface focus-within:border-primary">
        <span className="pl-3 font-mono text-[13px] text-subtle select-none">…/{domain}/</span>
        <input
          id="site-docroot"
          className="min-w-0 flex-1 bg-transparent py-2 pr-3 font-mono text-[13px] outline-none"
          value={value}
          placeholder={placeholder}
          maxLength={200}
          spellCheck={false}
          autoComplete="off"
          onFocus={() => setOpen(true)}
          onKeyDown={(e) => e.key === 'Escape' && setOpen(false)}
          onChange={(e) => onChange(e.target.value)}
        />
      </div>
      {open && siteId && (
        <ul className="absolute z-20 mt-1 max-h-60 w-full overflow-auto rounded-lg border border-border bg-surface py-1 font-mono text-[13px] shadow-lg">
          <li>
            <button type="button" className="flex w-full items-center gap-2 px-3 py-1.5 text-left hover:bg-surface-2" onClick={() => (onChange(''), setOpen(false))}>
              <Globe className="size-4 text-subtle" aria-hidden /> {tr('(website folder)')}
            </button>
          </li>
          {dir && (
            <li>
              <button type="button" className="flex w-full items-center gap-2 px-3 py-1.5 text-left hover:bg-surface-2" onClick={() => pick(dir.split('/').slice(0, -1).join('/'))}>
                <CornerLeftUp className="size-4 text-subtle" aria-hidden /> ..
              </button>
            </li>
          )}
          {folders.map((f) => (
            <li key={f.name}>
              <button type="button" className="flex w-full items-center gap-2 px-3 py-1.5 text-left hover:bg-surface-2" onClick={() => pick(dir ? `${dir}/${f.name}` : f.name)}>
                <Folder className="size-4 text-primary-text" aria-hidden /> {dir ? `${dir}/` : ''}
                {f.name}
              </button>
            </li>
          ))}
          {list.data && !folders.length && <li className="px-3 py-1.5 text-subtle">{tr('No folders here yet.')}</li>}
          {list.error && <li className="px-3 py-1.5 text-subtle">{tr('Folders could not be listed.')}</li>}
        </ul>
      )}
    </div>
  )
}

export function phpVersions(server?: Server): string[] {
  return installedVersions(server, 'php')
}

export function installedVersions(server: Server | undefined, app: string): string[] {
  return (server?.apps ?? [])
    .filter((a) => a.id === app)
    .map((a) => a.version)
    .sort((a, b) => b.localeCompare(a, undefined, { numeric: true }))
}

export const isAppType = (t: SiteType) => t === 'node' || t === 'python' || t === 'go'

/** The website runs something of its own (an app process or Compose containers): it has an App tab. */
export const runsApp = (t: SiteType) => isAppType(t) || t === 'compose'

/** Apps answer HTTP themselves; only these types can have a web server of their own behind nginx. */
export const canChooseWeb = (t: SiteType) => t === 'php' || t === 'static'

export const webServers: { id: WebServerID; name: string; hint: string }[] = [
  { id: 'nginx', name: 'Nginx', hint: 'Fastest, least memory' },
  { id: 'apache', name: 'Apache', hint: 'Reads .htaccess files' },
  { id: 'caddy', name: 'Caddy', hint: 'Short, simple config' },
]

export const webServerName = (id?: WebServerID) => webServers.find((w) => w.id === id)?.name ?? 'Nginx'

export const runtimeInfo: Record<'node' | 'python' | 'go', { app: string; name: string; command: string; build: string; buildHint: string }> = {
  node: { app: 'nodejs', name: 'Node.js', command: 'node server.js', build: '', buildHint: 'e.g. npm ci && npm run build' },
  python: { app: 'python', name: 'Python', command: 'python3 app.py', build: '', buildHint: 'e.g. python3 -m venv .venv && .venv/bin/pip install -r requirements.txt' },
  go: { app: 'go', name: 'Go', command: './server', build: 'go build -o server .', buildHint: 'e.g. go build -o server .' },
}

const siteTypes: { value: SiteType; label: string; hint: string; icon: typeof Globe }[] = [
  { value: 'php', label: 'PHP', hint: 'Laravel, Symfony…', icon: FileCode2 },
  { value: 'static', label: 'Static', hint: 'HTML, SPA build', icon: Globe },
  { value: 'node', label: 'Node.js', hint: 'Express, Next.js…', icon: Code2 },
  { value: 'python', label: 'Python', hint: 'Django, FastAPI…', icon: Code2 },
  { value: 'go', label: 'Go', hint: 'net/http, Gin…', icon: Code2 },
  { value: 'compose', label: 'Docker Compose', hint: 'compose.yaml in the folder', icon: Boxes },
  { value: 'proxy', label: 'Reverse proxy', hint: 'Any local port', icon: ServerIcon },
]

export function SiteFields({
  value,
  onChange,
  server,
  isNew,
  siteId,
  installing,
  fixed,
}: {
  value: SiteFormValue
  onChange: (v: SiteFormValue) => void
  server?: Server
  isNew: boolean
  /** Lets the document root field browse the website's folders. */
  siteId?: string
  /** WordPress or Laravel is installed with the website: it decides the document root. */
  installing?: boolean
  /** Type and application are given already. */
  fixed?: boolean
}) {
  const tr = useT()
  const canDocker = useAuth().can('docker.manage')
  const set = <K extends keyof SiteFormValue>(k: K, v: SiteFormValue[K]) => onChange({ ...value, [k]: v })
  const php = phpVersions(server)
  const www = value.domain && !value.domain.startsWith('www.') ? `www.${value.domain.trim()}` : ''
  const touched = useTouched()
  const badAlias = value.aliases.split(/[\s,]+/).find((a) => a && domainError(a))

  return (
    <div className="space-y-4">
      <Field label={tr('Domain')} htmlFor="site-domain" error={isNew ? touched.show('domain', domainError(value.domain)) : ''} hint={isNew ? tr('Point its DNS A/AAAA record to this server before requesting SSL.') : tr('The primary domain cannot be changed.')}>
        <Input id="site-domain" value={value.domain} disabled={!isNew} onBlur={touched.blur('domain')} placeholder="example.com" autoComplete="off" spellCheck={false} onChange={(e) => set('domain', e.target.value.toLowerCase())} />
      </Field>
      <Field
        label={tr('Aliases')}
        htmlFor="site-aliases"
        error={touched.show('aliases', badAlias ? tr('Invalid alias: {a}', { a: badAlias }) : '')}
        hint={
          <>
            {tr('One per line.')}{' '}
            {www && !value.aliases.includes(www) && (
              <button type="button" className="font-medium text-primary-text hover:underline" onClick={() => set('aliases', [value.aliases.trim(), www].filter(Boolean).join('\n'))}>
                {tr('Add {www}', { www })}
              </button>
            )}
          </>
        }
      >
        <Textarea id="site-aliases" rows={2} onBlur={touched.blur('aliases')} value={value.aliases} placeholder="www.example.com" spellCheck={false} onChange={(e) => set('aliases', e.target.value.toLowerCase())} />
      </Field>
      <div hidden={fixed}>
        <div className="mb-1.5 text-[13px] font-medium" id="site-type-label">
          {tr('Website type')}
        </div>
        <div role="radiogroup" aria-labelledby="site-type-label" className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          {/* Docker Compose is no longer offered; a website that already uses it keeps it. */}
          {siteTypes.filter((t) => t.value !== 'compose' || value.type === 'compose').map((t) => {
            const on = value.type === t.value
            return (
              <button
                key={t.value}
                type="button"
                role="radio"
                aria-checked={on}
                onClick={() => {
                  const next = { ...value, type: t.value, php_version: value.php_version || php[0] || '' }
                  if (isAppType(t.value) && t.value !== value.type) {
                    const info = runtimeInfo[t.value as 'node']
                    const versions = installedVersions(server, info.app)
                    Object.assign(next, { runtime_version: versions[0] ?? '', app_command: info.command, app_build: info.build })
                  }
                  onChange(next)
                }}
                className={cx(
                  'flex items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-primary',
                  on ? 'border-primary bg-primary-soft' : 'border-border hover:bg-surface-2',
                )}
              >
                <t.icon className={cx('mt-0.5 size-4 shrink-0', on ? 'text-primary-text' : 'text-subtle')} aria-hidden />
                <span className="min-w-0">
                  <span className="block text-[13px] font-medium">{tt(t.label)}</span>
                  <span className="block truncate text-xs text-muted">{tt(t.hint)}</span>
                </span>
              </button>
            )
          })}
        </div>
      </div>
      {value.type === 'php' &&
        (php.length === 0 ? (
          <Alert tone="warn">{tr('No PHP version is installed. Install PHP from the App Store first, or choose another type.')}</Alert>
        ) : (
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label={tr('PHP version')} htmlFor="site-php">
              <Select id="site-php" value={value.php_version} onChange={(e) => set('php_version', e.target.value)}>
                {!php.includes(value.php_version) && value.php_version && <option value={value.php_version}>{value.php_version} {tr('(not installed)')}</option>}
                {php.map((v) => (
                  <option key={v} value={v}>
                    PHP {v}
                  </option>
                ))}
              </Select>
            </Field>
            {!fixed && (
              <Field label={tr('Application')} htmlFor="site-preset" hint={tr('Sets the right URL rewrite rules.')}>
                <Select id="site-preset" value={value.preset} onChange={(e) => set('preset', e.target.value as Site['preset'])}>
                  <option value="default">{tr('Generic PHP')}</option>
                  <option value="laravel">{tr('Laravel / Symfony')}</option>
                  {/* New WordPress websites are added in WP Toolkit; one that exists keeps its rewrite rules. */}
                  {!isNew && <option value="wordpress">{tr('WordPress')}</option>}
                </Select>
              </Field>
            )}
          </div>
        ))}
      {!canChooseWeb(value.type) && <p className="text-[13px] text-muted">{tr('Nginx passes visitors straight to your app, so there is no web server to choose. Apache and Caddy are for PHP and static websites.')}</p>}
      {canChooseWeb(value.type) && <WebServerField value={value} set={set} server={server} isNew={isNew} />}
      {value.type === 'proxy' && (
        <Field label={tr('Forward to')} htmlFor="site-proxy" hint={tr('A local app such as Node.js, Python or Docker, e.g. http://127.0.0.1:3000. WebSockets are supported.')}>
          <Input id="site-proxy" value={value.proxy_url} spellCheck={false} onChange={(e) => set('proxy_url', e.target.value.trim())} />
        </Field>
      )}
      {isAppType(value.type) && <AppFields value={value} set={set} server={server} isNew={isNew} />}
      {value.type === 'compose' && (
        <Field
          label={tr('Container port')}
          htmlFor="site-port"
          hint={tr('Nginx forwards the domain to 127.0.0.1 at this port. Publish it in compose.yaml on 127.0.0.1 only, e.g. "127.0.0.1:{port}:80".', { port: value.app_port || 8080 })}
        >
          <Input id="site-port" type="number" min={1024} max={65535} value={value.app_port} onChange={(e) => set('app_port', Number(e.target.value))} />
        </Field>
      )}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Field label={tr('Upload limit (MB)')} htmlFor="site-upload">
          <Input id="site-upload" type="number" min={1} max={4096} value={value.upload_mb} onChange={(e) => set('upload_mb', Number(e.target.value))} />
        </Field>
      </div>
      {(value.type === 'php' || value.type === 'static') && !installing && (
        <Field
          label={tr('Document root')}
          htmlFor="site-docroot"
          hint={
            value.flat
              ? tr('Folder served to visitors. Empty serves the website folder itself; click the field to pick one of its folders, or type any path.')
              : tr('Folder served to visitors, inside /www/wwwroot/{domain}/. Created if missing. Laravel uses public; logs and tmp cannot be served.', { domain: value.domain.trim() || 'domain' })
          }
        >
          <DocRootInput value={value.doc_root} domain={value.domain.trim() || 'domain'} placeholder={value.flat ? tr('(website folder)') : 'public'} siteId={siteId} onChange={(v) => set('doc_root', v)} />
        </Field>
      )}
      {!isNew && (
        <>
          <Field label={tr('Note')} htmlFor="site-note">
            <Input id="site-note" value={value.note} maxLength={500} onChange={(e) => set('note', e.target.value)} />
          </Field>
          <Checkbox label={tr('Website enabled')} description={tr('When disabled, visitors see a 503 page and nothing else is served.')} checked={value.enabled} onChange={(e) => set('enabled', e.target.checked)} />
          {canDocker && (
            <div className={cx('rounded-lg border p-3', value.docker_access ? 'border-danger bg-danger-soft' : 'border-border')}>
              <Checkbox
                label={tr('Allow Docker in the terminal')}
                description={tr('Adds the website user to the docker group, so docker and docker compose work in its terminal (open a new terminal after saving). Docker access is root access to the whole server: anyone who controls this website, including a hacked script, can take over the server.')}
                checked={value.docker_access}
                onChange={(e) => set('docker_access', e.target.checked)}
              />
            </div>
          )}
        </>
      )}
    </div>
  )
}

function WebServerField({
  value,
  set,
  server,
  isNew,
}: {
  value: SiteFormValue
  set: <K extends keyof SiteFormValue>(k: K, v: SiteFormValue[K]) => void
  server?: Server
  isNew: boolean
}) {
  const t = useT()
  const ready = (id: WebServerID) => id === 'nginx' || installedVersions(server, id).length > 0
  const missing = webServers.filter((w) => !ready(w.id))
  return (
    <div>
      <div className="mb-1.5 text-[13px] font-medium" id="site-web-label">
        {t('Web server')}
      </div>
      <div role="radiogroup" aria-labelledby="site-web-label" className="grid grid-cols-1 gap-2 sm:grid-cols-3">
        {webServers.map((w) => {
          const on = value.web_server === w.id
          const ok = ready(w.id)
          return (
            <button
              key={w.id}
              type="button"
              role="radio"
              aria-checked={on}
              disabled={!ok && !on}
              onClick={() => set('web_server', w.id)}
              className={cx(
                'flex items-center gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-primary disabled:cursor-not-allowed disabled:opacity-60',
                on ? 'border-primary bg-primary-soft' : 'border-border enabled:hover:bg-surface-2',
              )}
            >
              <AppLogo id={w.id} name={w.name} size="xs" />
              <span className="min-w-0">
                <span className="block text-[13px] font-medium">{w.name}</span>
                <span className="block truncate text-xs text-muted">{ok ? t(w.hint) : t('Not installed')}</span>
              </span>
            </button>
          )
        })}
      </div>
      <p className="mt-1.5 text-xs text-muted">
        {value.web_server === 'nginx'
          ? t('Nginx serves this website directly.')
          : t('{name} runs for this website only, with its own config. Nginx stays in front for SSL, the firewall and logs.', { name: webServerName(value.web_server) })}{' '}
        {!isNew && t('Switching starts with a fresh config for the new web server.')}{' '}
        {missing.length > 0 && t('Install {names} from the App Store to choose it here.', { names: missing.map((w) => w.name).join(', ') })}
      </p>
    </div>
  )
}

function AppFields({
  value,
  set,
  server,
  isNew,
}: {
  value: SiteFormValue
  set: <K extends keyof SiteFormValue>(k: K, v: SiteFormValue[K]) => void
  server?: Server
  isNew: boolean
}) {
  const t = useT()
  const info = runtimeInfo[value.type as 'node']
  const versions = installedVersions(server, info.app)
  const env = value.env
  const setEnv = (i: number, patch: Partial<{ key: string; value: string }>) => set('env', env.map((e, j) => (j === i ? { ...e, ...patch } : e)))
  if (versions.length === 0 && !value.runtime_version) {
    return <Alert tone="warn">{info.name} {t('is not installed. Install it from the App Store first, or choose another type.')}</Alert>
  }
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Field label={t('{name} version', { name: info.name })} htmlFor="site-runtime">
          <Select id="site-runtime" value={value.runtime_version} onChange={(e) => set('runtime_version', e.target.value)}>
            {value.runtime_version && !versions.includes(value.runtime_version) && <option value={value.runtime_version}>{value.runtime_version} {t('(not installed)')}</option>}
            {versions.map((v) => (
              <option key={v} value={v}>
                {info.name} {v}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t('App port')} htmlFor="site-port" hint={t('The app listens on 127.0.0.1 at this port ($PORT). Nginx forwards to it.')}>
          <Input id="site-port" type="number" min={1024} max={65535} value={value.app_port} onChange={(e) => set('app_port', Number(e.target.value))} />
        </Field>
      </div>
      <Field label={t('Start command')} htmlFor="site-cmd" hint={<>{t('Runs in')} <code>app/</code> {t('as the website\'s own Linux user and restarts automatically if it crashes.')}</>}>
        <Input id="site-cmd" className="font-mono text-[13px]" value={value.app_command} spellCheck={false} placeholder={info.command} onChange={(e) => set('app_command', e.target.value)} />
      </Field>
      <Field label={t('Build command (optional)')} htmlFor="site-build" hint={t('{buildHint}. Run it from the App tab after uploading code{v1}.', { buildHint: info.buildHint, v1: isNew ? '; a sample app is created for you' : '' })}>
        <Input id="site-build" className="font-mono text-[13px]" value={value.app_build} spellCheck={false} placeholder={info.buildHint.replace(/^e\.g\. /, '')} onChange={(e) => set('app_build', e.target.value)} />
      </Field>
      <div>
        <div className="mb-1.5 flex items-center justify-between">
          <span className="text-[13px] font-medium">{t('Environment variables')}</span>
          <button type="button" className="inline-flex items-center gap-1 text-[13px] font-medium text-primary-text hover:underline" onClick={() => set('env', [...env, { key: '', value: '' }])}>
            <Plus className="size-3.5" aria-hidden /> {t('Add variable')}
          </button>
        </div>
        {env.length === 0 ? (
          <p className="text-xs text-muted">{t('PORT, HOST and HOME are set automatically. Values are stored encrypted.')}</p>
        ) : (
          <div className="space-y-2">
            {env.map((e, i) => (
              <div key={i} className="flex gap-2">
                <Input aria-label={t('Name')} className="w-2/5 font-mono text-[13px]" value={e.key} placeholder="DATABASE_URL" spellCheck={false} onChange={(ev) => setEnv(i, { key: ev.target.value.replace(/[^A-Za-z0-9_]/g, '') })} />
                <Input aria-label={t('Value')} className="flex-1 font-mono text-[13px]" value={e.value} spellCheck={false} onChange={(ev) => setEnv(i, { value: ev.target.value })} />
                <IconButton label={t('Remove variable')} onClick={() => set('env', env.filter((_, j) => j !== i))}>
                  <Trash2 className="size-4" />
                </IconButton>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  )
}
