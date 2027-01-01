import { useEffect, useState } from 'react'
import { renderSVG } from 'uqr'
import { Copy, Download, KeyRound, LogOut, MonitorSmartphone, ShieldCheck, ShieldOff } from 'lucide-react'
import { api, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useApi, useDocumentTitle } from '../lib/hooks'
import { dateTime } from '../lib/format'
import { themeMode } from '../lib/theme'
import type { SessionInfo } from '../lib/types'
import { Alert, Badge, Button, Card, CardHeader, Checkbox, Field, Input, PageHeader, useConfirm, useCopy, useToast } from '../components/ui'
import { useT } from '../lib/i18n'

/** Shows freshly created recovery codes once, with copy and download. */
function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const t = useT()
  const text = codes.join('\n')
  return (
    <div className="space-y-3">
      <Alert tone="warn">{t('Save these recovery codes now. Each code signs you in once if you lose your authenticator. They are not shown again.')}</Alert>
      <ul className="grid grid-cols-2 gap-2 rounded-lg border border-border bg-surface-2 p-3 font-mono text-sm sm:grid-cols-5">
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
      <div className="flex flex-wrap gap-2">
        <CopyButton text={text} />
        <Button
          variant="secondary"
          icon={<Download className="size-4" />}
          onClick={() => {
            const a = document.createElement('a')
            a.href = URL.createObjectURL(new Blob([text + '\n'], { type: 'text/plain' }))
            a.download = 'kitepanel-recovery-codes.txt'
            a.click()
            URL.revokeObjectURL(a.href)
          }}
        >
          {t('Download')}
        </Button>
        <Button onClick={onDone}>{t('I saved them')}</Button>
      </div>
    </div>
  )
}

function CopyButton({ text }: { text: string }) {
  const t = useT()
  const { copied, copy } = useCopy()
  return (
    <Button variant="secondary" icon={<Copy className="size-4" />} onClick={() => copy(text)}>
      {copied ? t('Copied') : t('Copy')}
    </Button>
  )
}

function TwoFactor() {
  const t = useT()
  const { me, refresh } = useAuth()
  const toast = useToast()
  const [setup, setSetup] = useState<{ secret: string; url: string } | null>(null)
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [confirmCode, setConfirmCode] = useState('')
  const [mode, setMode] = useState<'' | 'disable' | 'codes'>('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const enabled = me?.user.totp_enabled

  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try {
      await fn()
    } catch (e) {
      setError(errorMessage(e))
      toast('danger', errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  const resetForm = () => {
    setMode('')
    setPassword('')
    setConfirmCode('')
    setError('')
  }

  return (
    <Card>
      <CardHeader
        title={t('Two-factor authentication')}
        description={t('Require a code from an authenticator app at sign-in.')}
        actions={enabled ? <Badge tone="ok"><ShieldCheck className="size-3.5" /> {t('Enabled')}</Badge> : <Badge tone="warn"><ShieldOff className="size-3.5" /> {t('Disabled')}</Badge>}
      />
      <div className="space-y-4 p-5">
        {error && <Alert>{error}</Alert>}
        {codes ? (
          <RecoveryCodes codes={codes} onDone={() => setCodes(null)} />
        ) : enabled ? (
          <>
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <KeyRound className="size-4 text-muted" aria-hidden />
              <span>{t('{n} unused recovery codes', { n: me?.recovery_codes_left ?? 0 })}</span>
              {(me?.recovery_codes_left ?? 0) < 3 && <Badge tone="warn">{t('Create new codes')}</Badge>}
            </div>
            {mode ? (
              <form
                className="flex flex-wrap items-end gap-2"
                onSubmit={(e) => {
                  e.preventDefault()
                  run(async () => {
                    if (mode === 'disable') {
                      await api.post('/auth/2fa/disable', { password, code: confirmCode })
                      toast('ok', t('Two-factor authentication disabled'))
                    } else {
                      const r = await api.post<{ recovery_codes: string[] }>('/auth/2fa/recovery-codes', { password, code: confirmCode })
                      setCodes(r.recovery_codes)
                    }
                    resetForm()
                    await refresh()
                  })
                }}
              >
                <div className="min-w-48 flex-1">
                  <Field label={t('Password')} htmlFor="tfa-pass">
                    <Input id="tfa-pass" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
                  </Field>
                </div>
                <div className="w-48">
                  <Field label={t('Two-factor code')} htmlFor="tfa-confirm">
                    <Input id="tfa-confirm" autoComplete="one-time-code" maxLength={11} className="font-mono tracking-widest" value={confirmCode} onChange={(e) => setConfirmCode(e.target.value.trim())} />
                  </Field>
                </div>
                <Button type="submit" variant={mode === 'disable' ? 'danger' : 'primary'} loading={busy} disabled={!password || !confirmCode}>
                  {mode === 'disable' ? t('Disable 2FA') : t('Create new codes')}
                </Button>
                <Button variant="ghost" onClick={resetForm}>
                  {t('Cancel')}
                </Button>
              </form>
            ) : (
              <div className="flex flex-wrap gap-2">
                <Button variant="secondary" onClick={() => setMode('codes')}>
                  {t('Create new recovery codes')}
                </Button>
                <Button variant="danger" onClick={() => setMode('disable')}>
                  {t('Disable 2FA')}
                </Button>
              </div>
            )}
          </>
        ) : setup ? (
          <div className="grid grid-cols-1 items-start gap-6 sm:grid-cols-[180px_1fr]">
            {/* QR rendered locally as SVG; the secret never leaves the browser/panel. */}
            <div className="rounded-lg bg-white p-2" dangerouslySetInnerHTML={{ __html: renderSVG(setup.url, { border: 1 }) }} aria-label={t('QR code for authenticator app')} role="img" />
            <form
              className="space-y-4"
              onSubmit={(e) => {
                e.preventDefault()
                run(async () => {
                  const r = await api.post<{ recovery_codes: string[] }>('/auth/2fa/enable', { code })
                  setSetup(null)
                  setCode('')
                  setCodes(r.recovery_codes)
                  await refresh()
                  toast('ok', t('Two-factor authentication enabled'))
                })
              }}
            >
              <p className="text-[13px] text-muted">
                {t('Scan the QR code with Google Authenticator, 1Password, Authy or similar. Can\'t scan? Enter this key:')} <code className="font-mono break-all text-fg">{setup.secret}</code>
              </p>
              <Field label={t('6-digit code')} htmlFor="tfa-code">
                <Input id="tfa-code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} className="w-40 font-mono tracking-widest" value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} />
              </Field>
              <div className="flex gap-2">
                <Button type="submit" loading={busy} disabled={code.length !== 6}>
                  {t('Verify & enable')}
                </Button>
                <Button variant="ghost" onClick={() => setSetup(null)}>
                  {t('Cancel')}
                </Button>
              </div>
            </form>
          </div>
        ) : (
          <Button loading={busy} onClick={() => run(async () => setSetup(await api.post('/auth/2fa/setup')))}>
            {t('Set up 2FA')}
          </Button>
        )}
      </div>
    </Card>
  )
}

/** Short "Firefox on Linux"-style label from a user agent. */
function deviceLabel(ua: string) {
  const browser = /Edg\//.test(ua) ? 'Edge' : /OPR\//.test(ua) ? 'Opera' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : /curl\//.test(ua) ? 'curl' : ''
  const os = /Windows/.test(ua) ? 'Windows' : /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iOS' : /Mac OS X/.test(ua) ? 'macOS' : /Linux/.test(ua) ? 'Linux' : ''
  return [browser, os].filter(Boolean).join(' · ') || ua.slice(0, 40) || '—'
}

/** How often sensitive actions ask for the password again: every 15 minutes, or once per sign-in. */
function Confirmation() {
  const t = useT()
  const toast = useToast()
  const { me, refresh } = useAuth()
  const [busy, setBusy] = useState(false)
  const once = !!me?.user.reauth_once
  return (
    <Card>
      <CardHeader title={t('Password confirmation')} description={t('Sensitive actions (users, backups, terminal, settings…) ask for your password first.')} />
      <div className="p-3.5">
        <Checkbox
          label={t('Ask only once per sign-in')}
          description={once ? t('Your password is not asked again until you sign out or the session ends.') : t('Off: asked again 15 minutes after the last confirmation. Safer on shared computers.')}
          checked={once}
          disabled={busy}
          onChange={async (e) => {
            setBusy(true)
            try {
              await api.put('/auth/reauth-mode', { once: e.target.checked })
              await refresh()
              toast('ok', t('Saved'))
            } catch (err) {
              toast('danger', errorMessage(err))
            } finally {
              setBusy(false)
            }
          }}
        />
      </div>
    </Card>
  )
}

function Sessions() {
  const t = useT()
  const toast = useToast()
  const confirm = useConfirm()
  const { data, reload } = useApi<SessionInfo[]>('/auth/sessions')
  const others = (data ?? []).filter((x) => !x.current).length
  return (
    <Card>
      <CardHeader
        title={t('Active sessions')}
        description={t('Browsers signed in to your account. Sign out any you do not recognise.')}
        actions={
          others > 0 && (
            <Button
              variant="secondary"
              size="sm"
              icon={<LogOut className="size-4" />}
              onClick={async () => {
                if (!(await confirm({ title: t('Sign out all other sessions?'), confirmLabel: t('Sign out'), danger: true }))) return
                try {
                  await api.post('/auth/sessions/revoke-others')
                  toast('ok', t('Other sessions signed out'))
                  reload()
                } catch (e) {
                  toast('danger', errorMessage(e))
                }
              }}
            >
              {t('Sign out others')}
            </Button>
          )
        }
      />
      <ul className="divide-y divide-border">
        {(data ?? []).map((x) => (
          <li key={x.id} className="flex flex-wrap items-center gap-3 px-5 py-3 text-sm">
            <MonitorSmartphone className="size-4 shrink-0 text-muted" aria-hidden />
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2 font-medium">
                <span className="truncate" title={x.user_agent}>{deviceLabel(x.user_agent)}</span>
                {x.current && <Badge tone="ok">{t('This browser')}</Badge>}
              </div>
              <div className="text-[13px] text-muted">
                <span className="font-mono">{x.ip || '—'}</span> · {t('Signed in {when}', { when: dateTime(x.created_at) })} · {t('Last active {when}', { when: dateTime(x.last_seen_at) })}
              </div>
            </div>
            {!x.current && (
              <Button
                variant="ghost"
                size="sm"
                onClick={async () => {
                  try {
                    await api.del(`/auth/sessions/${encodeURIComponent(x.id)}`)
                    toast('ok', t('Session signed out'))
                    reload()
                  } catch (e) {
                    toast('danger', errorMessage(e))
                  }
                }}
              >
                {t('Sign out')}
              </Button>
            )}
          </li>
        ))}
      </ul>
    </Card>
  )
}

export default function Profile() {
  const t = useT()
  const { me, refresh } = useAuth()
  const { panelName } = useBranding()
  useDocumentTitle(t('Profile'), panelName)
  const toast = useToast()
  const [email, setEmail] = useState('')
  const [pw, setPw] = useState({ current: '', next: '', confirm: '' })
  const [pwError, setPwError] = useState('')
  const [busy, setBusy] = useState('')
  const savedEmail = me?.user.email ?? ''
  useEffect(() => setEmail(savedEmail), [savedEmail])
  if (!me) return null

  return (
    <>
      <PageHeader title={t('Profile & security')} description={t('Signed in as {username} ({role}).', { username: me.user.username, role: t(me.user.role) })} />
      {me.must_setup_2fa && (
        <div className="mb-6">
          <Alert tone="warn">{t('Your administrator requires two-factor authentication. Set it up below to continue using the panel.')}</Alert>
        </div>
      )}
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
        <Card>
          <CardHeader title={t('Account')} />
          <form
            className="space-y-4 p-5"
            onSubmit={async (e) => {
              e.preventDefault()
              setBusy('email')
              try {
                await api.put('/auth/me', { email, theme: themeMode() })
                await refresh()
                toast('ok', t('Profile saved'))
              } catch (err) {
                toast('danger', errorMessage(err))
              } finally {
                setBusy('')
              }
            }}
          >
            <Field label={t('Username')} htmlFor="pf-user">
              <Input id="pf-user" value={me.user.username} disabled />
            </Field>
            <Field label={t('Email')} htmlFor="p-email" hint={t('Used for notifications in a future release.')}>
              <Input id="p-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} />
            </Field>
            <Button type="submit" loading={busy === 'email'} disabled={email === me.user.email}>
              {t('Save')}
            </Button>
          </form>
        </Card>
        <Card>
          <CardHeader title={t('Change password')} description={t('Other devices are signed out after the change.')} />
          <form
            className="space-y-4 p-5"
            onSubmit={async (e) => {
              e.preventDefault()
              setPwError('')
              if (pw.next !== pw.confirm) return setPwError(t('New passwords do not match'))
              setBusy('pw')
              try {
                await api.post('/auth/password', { current: pw.current, new: pw.next })
                setPw({ current: '', next: '', confirm: '' })
                toast('ok', t('Password changed'))
              } catch (err) {
                setPwError(errorMessage(err))
                toast('danger', errorMessage(err))
              } finally {
                setBusy('')
              }
            }}
          >
            {pwError && <Alert>{pwError}</Alert>}
            <Field label={t('Current password')} htmlFor="p-cur">
              <Input id="p-cur" type="password" autoComplete="current-password" value={pw.current} onChange={(e) => setPw({ ...pw, current: e.target.value })} />
            </Field>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Field label={t('New password')} htmlFor="p-new" hint={t('10+ characters, letters and digits.')}>
                <Input id="p-new" type="password" autoComplete="new-password" value={pw.next} onChange={(e) => setPw({ ...pw, next: e.target.value })} />
              </Field>
              <Field label={t('Confirm new password')} htmlFor="p-conf">
                <Input id="p-conf" type="password" autoComplete="new-password" value={pw.confirm} onChange={(e) => setPw({ ...pw, confirm: e.target.value })} />
              </Field>
            </div>
            <Button type="submit" loading={busy === 'pw'} disabled={!pw.current || !pw.next}>
              {t('Change password')}
            </Button>
          </form>
        </Card>
        <div className="xl:col-span-2">
          <TwoFactor />
        </div>
        <div className="xl:col-span-2">
          <Confirmation />
        </div>
        {!me.must_setup_2fa && (
          <div className="xl:col-span-2">
            <Sessions />
          </div>
        )}
      </div>
    </>
  )
}
