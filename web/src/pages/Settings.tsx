import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { ImageUp, Shuffle, Trash2 } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { DEFAULT_PANEL_NAME, useBranding } from '../lib/branding'
import { Logo } from '../layout/AppLayout'
import { recaptchaToken } from '../lib/recaptcha'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { applyPrimary, contrast, DEFAULT_PRIMARY, PRESET_COLORS } from '../lib/theme'
import type { Server, Settings as SettingsMap } from '../lib/types'
import { Alert, Badge, Button, Card, Field, Input, Loading, Meter, PageHeader, Select, Tabs, Textarea, useConfirm, useToast } from '../components/ui'
import { useT } from '../lib/i18n'
import { NotificationsTab } from '../components/health'

function Section({ title, description, children, onSave, saving, dirty }: { title: string; description: string; children: ReactNode; onSave?: () => void; saving?: boolean; dirty?: boolean }) {
  const t = useT()
  return (
    <div className="grid grid-cols-1 gap-4 border-b border-border py-8 first:pt-0 last:border-0 lg:grid-cols-3 lg:gap-8">
      <div>
        <h2 className="text-base font-semibold">{title}</h2>
        <p className="mt-1 text-[13px] text-muted">{description}</p>
      </div>
      <Card className="lg:col-span-2">
        <div className="space-y-5 p-5">{children}</div>
        {onSave && (
          <div className="flex justify-end border-t border-border px-5 py-3">
            <Button loading={saving} disabled={!dirty} onClick={onSave}>
              {t('Save changes')}
            </Button>
          </div>
        )}
      </Card>
    </div>
  )
}

interface RecaptchaView {
  site_key: string
  min_score: number
  enabled: boolean
  secret_set: boolean
}

const SCORES = [0.1, 0.3, 0.5, 0.7, 0.9]

/** Owner only: Google reCAPTCHA v3 on the sign-in page. Keys must pass a test from this browser before it turns on. */
function RecaptchaSection() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const { data, reload } = useApi<RecaptchaView>('/settings/recaptcha')
  const [siteKey, setSiteKey] = useState('')
  const [secret, setSecret] = useState('')
  const [score, setScore] = useState(0.5)
  const [busy, setBusy] = useState('')

  useEffect(() => {
    if (!data) return
    setSiteKey(data.site_key)
    setScore(data.min_score || 0.5)
    setSecret('')
  }, [data])

  const saved = !!data?.site_key && !!data.secret_set
  const keysChanged = siteKey.trim() !== (data?.site_key ?? '') || secret.trim() !== ''
  const ipHost = /^[\d.]+$|:/.test(location.hostname)

  const put = async (what: string, body: Record<string, unknown>) => {
    setBusy(what)
    try {
      return await api.put<{ enabled: boolean; keys_changed: boolean; score: number }>('/settings/recaptcha', body)
    } catch (e) {
      toast('danger', errorMessage(e))
      return null
    } finally {
      setBusy('')
    }
  }

  const saveKeys = async () => {
    const r = await put('keys', { site_key: siteKey.trim(), secret: secret.trim(), min_score: score, enabled: false })
    if (!r) return
    // The page must reload so its security policy lets Google's script in.
    toast('ok', t('Keys saved. The page reloads; then press "Test and turn on".'))
    setTimeout(() => location.reload(), 1500)
  }

  const turnOn = async () => {
    if (!data) return
    setBusy('on')
    const token = await recaptchaToken(data.site_key, 'settings')
    setBusy('')
    if (!token) {
      toast('danger', t('This browser could not get a reCAPTCHA token. Check that the site key is a v3 key, that {host} is in its domains, and reload the page.', { host: location.hostname }))
      return
    }
    const r = await put('on', { site_key: data.site_key, min_score: score, enabled: true, token })
    if (!r) return
    toast('ok', t('reCAPTCHA is on for the sign-in page (test score {score}).', { score: r.score.toFixed(1) }))
    reload()
  }

  const update = async (enabled: boolean) => {
    if (!data) return
    if (await put(enabled ? 'score' : 'off', { site_key: data.site_key, min_score: score, enabled })) {
      toast('ok', enabled ? t('Settings saved') : t('reCAPTCHA is off'))
      reload()
    }
  }

  return (
    <Section title={t('Sign-in reCAPTCHA')} description={t('Google reCAPTCHA v3 checks every sign-in in the background and keeps bots away from the login page. Only owners can change it.')}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-medium">{t('Status')}</span>
        {data?.enabled ? <Badge tone="ok">{t('On')}</Badge> : saved ? <Badge tone="warn">{t('Keys saved, off')}</Badge> : <Badge>{t('Not set up')}</Badge>}
      </div>
      <Alert tone={ipHost ? 'warn' : 'info'}>
        {ipHost
          ? t('This panel is opened by IP address. reCAPTCHA only works on a domain name: open the panel through a domain first.')
          : t('Create a key at google.com/recaptcha/admin: type "Score based (v3)" and add the domain {host}. The sign-in page then loads a script from Google.', { host: location.hostname })}
      </Alert>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Field label={t('Site key')} htmlFor="rc-site">
          <Input id="rc-site" className="font-mono" autoComplete="off" spellCheck={false} value={siteKey} onChange={(e) => setSiteKey(e.target.value)} />
        </Field>
        <Field label={t('Secret key')} htmlFor="rc-secret" hint={data?.secret_set ? t('Saved and encrypted. Leave empty to keep it.') : t('Stored encrypted and never shown again.')}>
          <Input id="rc-secret" type="password" className="font-mono" autoComplete="new-password" spellCheck={false} value={secret} onChange={(e) => setSecret(e.target.value)} />
        </Field>
      </div>
      <Field label={t('Minimum score')} htmlFor="rc-score" hint={t('From 0.0 (bot) to 1.0 (human). Below it, or when Google cannot be reached, the image code is asked instead, so nobody is locked out.')}>
        <Select id="rc-score" value={String(score)} onChange={(e) => setScore(Number(e.target.value))}>
          {SCORES.map((v) => (
            <option key={v} value={v}>
              {v.toFixed(1)}
              {v === 0.5 ? ' (' + t('recommended') + ')' : ''}
            </option>
          ))}
        </Select>
      </Field>
      <p className="text-[13px] text-muted">{t('Locked out anyway? On the server run: kitepanel recaptcha-off')}</p>
      <div className="flex flex-wrap justify-end gap-2 border-t border-border pt-4">
        {saved && (
          <Button
            variant="ghost"
            disabled={!!busy}
            onClick={async () => {
              if (!(await confirm({ title: t('Remove the reCAPTCHA keys?'), message: t('The sign-in page stops using reCAPTCHA.'), confirmLabel: t('Remove'), danger: true }))) return
              try {
                await api.del('/settings/recaptcha')
                toast('ok', t('reCAPTCHA keys removed'))
                setTimeout(() => location.reload(), 1000)
              } catch (e) {
                toast('danger', errorMessage(e))
              }
            }}
          >
            {t('Remove keys')}
          </Button>
        )}
        {keysChanged || !saved ? (
          <Button loading={busy === 'keys'} disabled={!siteKey.trim() || (!secret.trim() && !data?.secret_set) || !!busy} onClick={saveKeys}>
            {t('Save keys')}
          </Button>
        ) : data?.enabled ? (
          <>
            <Button variant="secondary" loading={busy === 'off'} disabled={!!busy} onClick={() => update(false)}>
              {t('Turn off')}
            </Button>
            <Button loading={busy === 'score'} disabled={score === data.min_score || !!busy} onClick={() => update(true)}>
              {t('Save changes')}
            </Button>
          </>
        ) : (
          <Button loading={busy === 'on'} disabled={!!busy} onClick={turnOn}>
            {t('Test and turn on')}
          </Button>
        )}
      </div>
    </Section>
  )
}

const LOGO_TYPES = ['image/png', 'image/jpeg', 'image/webp']
const MAX_LOGO = 512 * 1024

/** Panel name (saved with the section) and logo (saved on choosing a file). */
function BrandingSection({ name, onName, onSave, saving, dirty }: { name: string; onName: (v: string) => void; onSave: () => void; saving: boolean; dirty: boolean }) {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const branding = useBranding()
  const [busy, setBusy] = useState(false)
  const file = useRef<HTMLInputElement>(null)

  const upload = async (f: File | undefined) => {
    if (file.current) file.current.value = '' // the same file can be picked again
    if (!f) return
    if (!LOGO_TYPES.includes(f.type)) return toast('danger', t('Use a PNG, JPEG or WebP image.'))
    if (f.size > MAX_LOGO) return toast('danger', t('The logo must be 512 KB or smaller.'))
    setBusy(true)
    try {
      await api.upload('/settings/logo', f)
      await branding.reload()
      toast('ok', t('Logo saved'))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }

  const remove = async () => {
    if (!(await confirm({ title: t('Remove the custom logo?'), message: t('The panel shows the KitePanel logo again.'), confirmLabel: t('Remove'), danger: true }))) return
    setBusy(true)
    try {
      await api.del('/settings/logo')
      await branding.reload()
      toast('ok', t('Logo removed'))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }

  const shown = name.trim() || DEFAULT_PANEL_NAME
  return (
    <Section title={t('Panel name and logo')} description={t('Shown in the menu, on the sign-in page, in the browser tab and in authenticator apps.')} onSave={onSave} saving={saving} dirty={dirty && !/[<>]/.test(name)}>
      <Field label={t('Panel name')} hint={t('Up to 40 characters. Leave empty for KitePanel.')} error={/[<>]/.test(name) ? t('The name cannot contain < or >.') : undefined}>
        <Input value={name} maxLength={40} placeholder={DEFAULT_PANEL_NAME} onChange={(e) => onName(e.target.value)} />
      </Field>
      <Field label={t('Logo')} hint={t('PNG, JPEG or WebP, up to 512 KB, square works best. Saved as soon as you choose it.')}>
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex size-16 items-center justify-center rounded-lg border border-border bg-bg">
            <Logo className="size-10" />
          </div>
          <input ref={file} type="file" accept={LOGO_TYPES.join(',')} className="sr-only" tabIndex={-1} aria-hidden onChange={(e) => upload(e.target.files?.[0])} />
          <Button variant="secondary" loading={busy} onClick={() => file.current?.click()}>
            <ImageUp className="size-4" /> {branding.logo ? t('Change logo') : t('Upload logo')}
          </Button>
          {branding.logo && (
            <Button variant="ghost" disabled={busy} onClick={remove}>
              <Trash2 className="size-4" /> {t('Use the KitePanel logo')}
            </Button>
          )}
        </div>
      </Field>
      <div className="rounded-lg border border-border bg-bg p-4">
        <div className="mb-3 text-xs font-medium text-subtle uppercase">{t('Preview')}</div>
        <div className="flex h-12 max-w-xs items-center gap-2.5 rounded-lg border border-border bg-surface px-4">
          <Logo className="size-8" />
          <span className="truncate text-[17px] font-semibold tracking-tight">{shown}</span>
        </div>
      </div>
    </Section>
  )
}

const RUNTIMES = [
  { key: 'runtime_php', app: 'php', name: 'PHP' },
  { key: 'runtime_nodejs', app: 'nodejs', name: 'Node.js' },
  { key: 'runtime_python', app: 'python', name: 'Python' },
  { key: 'runtime_go', app: 'go', name: 'Go' },
]

export default function Settings() {
  const t = useT()
  const [params, setParams] = useSearchParams()
  const { panelName } = useBranding()
  useDocumentTitle(t('Settings'), panelName)
  const tab = params.get('tab') === 'notifications' ? 'notifications' : 'general'
  return (
    <>
      <PageHeader title={t('Settings')} description={t('Panel-wide configuration. Changes are recorded in the audit log.')} />
      <div className="mb-6">
        <Tabs
          value={tab}
          onChange={(v) => setParams(v === 'general' ? {} : { tab: v }, { replace: true })}
          tabs={[
            { value: 'general', label: t('General') },
            { value: 'notifications', label: t('Notifications') },
          ]}
        />
      </div>
      {tab === 'general' ? <General /> : <NotificationsTab />}
    </>
  )
}

function General() {
  const t = useT()
  const branding = useBranding()
  const { me } = useAuth()
  const toast = useToast()
  const { data, loading, error, setData } = useApi<SettingsMap>('/settings')
  const [form, setForm] = useState<SettingsMap>({})
  const [saving, setSaving] = useState('')
  const server = useApi<Server>('/server')

  useEffect(() => {
    if (data) setForm((f) => (Object.keys(f).length ? f : data))
  }, [data])

  // Live preview while picking a colour; revert if the page is left unsaved.
  useEffect(() => {
    if (form.primary_color && /^#[0-9a-f]{6}$/i.test(form.primary_color)) applyPrimary(form.primary_color)
  }, [form.primary_color])
  useEffect(() => () => applyPrimary(branding.primary), [branding.primary])

  if (loading && !data) return <Loading />
  if (error && !data) return <Alert>{error}</Alert>

  const set = (k: string, v: string) => setForm((f) => ({ ...f, [k]: v }))
  const dirty = (keys: string[]) => keys.some((k) => form[k] !== data?.[k])
  const save = (section: string, keys: string[]) => async () => {
    setSaving(section)
    try {
      const body = Object.fromEntries(keys.map((k) => [k, form[k] ?? '']))
      const next = await api.put<SettingsMap>('/settings', body)
      setData(next)
      setForm((f) => ({ ...f, ...Object.fromEntries(keys.map((k) => [k, next[k]])) })) // other sections keep unsaved edits
      await branding.reload()
      toast('ok', t('Settings saved'))
    } catch (e) {
      toast('danger', errorMessage(e))
    } finally {
      setSaving('')
    }
  }

  const color = form.primary_color ?? DEFAULT_PRIMARY
  const cr = /^#[0-9a-f]{6}$/i.test(color) ? Math.min(contrast(color, '#ffffff'), contrast(color, '#17182f')) : 0

  return (
    <>
      <BrandingSection
        name={form.panel_name ?? ''}
        onName={(v) => set('panel_name', v)}
        onSave={save('branding', ['panel_name'])}
        saving={saving === 'branding'}
        dirty={dirty(['panel_name'])}
      />

      <Section title={t('Appearance')} description={t('Theme colour for every user. Light/dark mode is chosen per user in the top bar.')} onSave={save('appearance', ['primary_color'])} saving={saving === 'appearance'} dirty={dirty(['primary_color'])}>
        <Field label={t('Theme colour')}>
          <div className="flex flex-wrap items-center gap-2">
            {PRESET_COLORS.map((p) => (
              <button
                key={p.hex}
                type="button"
                title={p.name}
                aria-label={p.name}
                aria-pressed={color.toLowerCase() === p.hex}
                onClick={() => set('primary_color', p.hex)}
                className="size-9 rounded-lg ring-offset-2 ring-offset-surface aria-pressed:ring-2 aria-pressed:ring-fg"
                style={{ background: p.hex }}
              />
            ))}
            <input type="color" aria-label={t('Custom colour')} value={color} onChange={(e) => set('primary_color', e.target.value)} className="h-9 w-12 cursor-pointer rounded-lg border border-border bg-surface" />
            <Input aria-label={t('Hex colour')} className="w-28 font-mono" maxLength={7} value={color} onChange={(e) => set('primary_color', e.target.value)} />
            <Button variant="ghost" size="sm" onClick={() => set('primary_color', DEFAULT_PRIMARY)}>
              {t('Reset to logo colour')}
            </Button>
          </div>
        </Field>
        {cr > 0 && cr < 3 && <Alert tone="warn">{t('This colour has low contrast ({v1}:1) on light or dark backgrounds. Text on primary buttons stays readable, but accents may be hard to see.', { v1: cr.toFixed(1) })}</Alert>}
        <div className="rounded-lg border border-border bg-bg p-4">
          <div className="mb-3 text-xs font-medium text-subtle uppercase">{t('Preview')}</div>
          <div className="flex flex-wrap items-center gap-3">
            <Button>{t('Primary action')}</Button>
            <Button variant="secondary">{t('Secondary')}</Button>
            <Badge tone="primary">{t('Badge')}</Badge>
            <span className="text-primary-text font-medium">{t('Link text')}</span>
          </div>
          <div className="mt-4 max-w-sm">
            <Meter label="CPU" value={42} />
          </div>
        </div>
      </Section>

      <Section
        title={t('Security')}
        description={t('Hide the panel and limit who can reach it. Agents are not affected by these rules.')}
        onSave={save('security', ['entry_path', 'ip_whitelist', 'session_hours', 'session_idle_minutes', 'require_2fa'])}
        saving={saving === 'security'}
        dirty={dirty(['entry_path', 'ip_whitelist', 'session_hours', 'session_idle_minutes', 'require_2fa'])}
      >
        <Field label={t('Security entrance')} htmlFor="s-entry" hint={form.entry_path ? t('Visit {origin}/{entry_path} once to unlock the panel in a browser. Keep it secret.', { origin: location.origin, entry_path: form.entry_path }) : t('Optional secret path (6–32 letters, digits, - or _). Without it, the login page is public.')}>
          <div className="flex gap-2">
            <Input id="s-entry" className="font-mono" value={form.entry_path ?? ''} onChange={(e) => set('entry_path', e.target.value.trim())} placeholder={t('disabled')} />
            <Button
              variant="secondary"
              icon={<Shuffle className="size-4" />}
              onClick={() => set('entry_path', Array.from(crypto.getRandomValues(new Uint8Array(6)), (b) => b.toString(16).padStart(2, '0')).join(''))}
            >
              {t('Generate')}
            </Button>
          </div>
        </Field>
        <Field label={t('IP allow-list')} htmlFor="s-ips" hint={t('Comma-separated IPs or CIDR ranges. Leave empty to allow all. Your current IP must be included.')}>
          <Textarea id="s-ips" rows={2} className="font-mono" value={form.ip_whitelist ?? ''} onChange={(e) => set('ip_whitelist', e.target.value)} placeholder="203.0.113.10, 10.0.0.0/8" />
        </Field>
        <Field label={t('Session lifetime')} htmlFor="s-sess">
          <Select id="s-sess" value={form.session_hours} onChange={(e) => set('session_hours', e.target.value)}>
            {['1', '4', '8', '12', '24', '72', '168'].map((h) => (
              <option key={h} value={h}>
                {Number(h) < 24 ? t('{h} hours', { h }) : t('{v0} day{v1}', { v0: Number(h) / 24, v1: h === '24' ? '' : 's' })}
              </option>
            ))}
          </Select>
        </Field>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field label={t('Sign out when idle')} htmlFor="s-idle" hint={t('Ends a session after this long without any request.')}>
            <Select id="s-idle" value={form.session_idle_minutes} onChange={(e) => set('session_idle_minutes', e.target.value)}>
              <option value="0">{t('Never')}</option>
              {['15', '30', '60', '120', '240', '480'].map((m) => (
                <option key={m} value={m}>
                  {Number(m) < 60 ? t('{m} minutes', { m }) : t('{h} hours', { h: Number(m) / 60 })}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('Require two-factor authentication')} htmlFor="s-2fa" hint={t('Users in scope must set up 2FA before they can use the panel. Turn it on for your own account first.')}>
            <Select id="s-2fa" value={form.require_2fa} onChange={(e) => set('require_2fa', e.target.value)}>
              <option value="off">{t('Not required')}</option>
              <option value="admins">{t('Owners and admins')}</option>
              <option value="all">{t('Everyone')}</option>
            </Select>
          </Field>
        </div>
      </Section>

      {me?.user.role === 'owner' && <RecaptchaSection />}

      <Section
        title={t('Updates')}
        description={t('Keep the panel and every installed environment current with their official upstream releases.')}
        onSave={save('updates', ['update_channel', 'app_auto_update', 'auto_update_hour'])}
        saving={saving === 'updates'}
        dirty={dirty(['update_channel', 'app_auto_update', 'auto_update_hour'])}
      >
        <p className="text-[13px] text-muted">{t('Panel updates are checked automatically: use the version button in the top bar to update or roll back.')}</p>
        <div className="grid grid-cols-1 gap-4 border-t border-border pt-5 sm:grid-cols-3">
          <Field label={t('Panel channel')} htmlFor="s-chan">
            <Select id="s-chan" value={form.update_channel} onChange={(e) => set('update_channel', e.target.value)}>
              <option value="stable">{t('Stable')}</option>
              <option value="beta">{t('Beta')}</option>
            </Select>
          </Field>
          <Field label={t('Environment auto-update')} htmlFor="s-auto" hint={t('Installs patch releases of the installed branch.')}>
            <Select id="s-auto" value={form.app_auto_update} onChange={(e) => set('app_auto_update', e.target.value)}>
              <option value="off">{t('Off (manual)')}</option>
              <option value="patch">{t('Daily patch updates')}</option>
            </Select>
          </Field>
          <Field label={t('Run at (server time)')} htmlFor="s-hour">
            <Select id="s-hour" value={form.auto_update_hour} disabled={form.app_auto_update !== 'patch'} onChange={(e) => set('auto_update_hour', e.target.value)}>
              {Array.from({ length: 24 }, (_, h) => (
                <option key={h} value={String(h)}>
                  {String(h).padStart(2, '0')}:00
                </option>
              ))}
            </Select>
          </Field>
        </div>
      </Section>

      <Section
        title={t('Default runtimes')}
        description={t('Versions terminals and cron jobs use for php, node, python and go. A website always uses its own version for its own type (a PHP website its PHP version); for the others, and on the server, these apply. Not chosen: the newest installed version.')}
        onSave={save('runtimes', RUNTIMES.map((r) => r.key))}
        saving={saving === 'runtimes'}
        dirty={dirty(RUNTIMES.map((r) => r.key))}
      >
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {RUNTIMES.map((r) => {
            const installed = (server.data?.apps ?? []).filter((a) => a.id === r.app).map((a) => a.version)
            const cur = form[r.key] ?? ''
            const versions = cur && !installed.includes(cur) ? [...installed, cur] : installed
            return (
              <Field key={r.key} label={r.name} htmlFor={`s-${r.key}`}>
                <Select id={`s-${r.key}`} value={cur} onChange={(e) => set(r.key, e.target.value)}>
                  <option value="">{t('Newest installed')}</option>
                  {versions.map((v) => (
                    <option key={v} value={v}>
                      {r.name} {v}
                      {installed.includes(v) ? '' : t(' (not installed)')}
                    </option>
                  ))}
                </Select>
              </Field>
            )
          })}
        </div>
      </Section>
    </>
  )
}
