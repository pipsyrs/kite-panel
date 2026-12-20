import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router'
import { RefreshCw, ShieldCheck } from 'lucide-react'
import { api, ApiError, errorMessage } from '../lib/api'
import { useAuth } from '../lib/auth'
import { useBranding } from '../lib/branding'
import { useDocumentTitle } from '../lib/hooks'
import { loadRecaptcha, recaptchaToken } from '../lib/recaptcha'
import { languages, useI18n } from '../lib/i18n'
import { Alert, Button, Field, IconButton, Input } from '../components/ui'
import { Logo } from '../layout/AppLayout'

export default function Login() {
  const { me, loading, refresh } = useAuth()
  const { panelName, recaptchaSiteKey } = useBranding()
  const navigate = useNavigate()
  // The page that asked for the sign-in, e.g. after the session ended.
  const from = (useLocation().state as { from?: string } | null)?.from ?? '/'
  const { lang, setLang, t } = useI18n()
  const [step, setStep] = useState<'password' | 'mfa'>('password')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [useRecovery, setUseRecovery] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [captcha, setCaptcha] = useState<{ id: string; image: string } | null>(null)
  const [captchaCode, setCaptchaCode] = useState('')
  useDocumentTitle(t('Sign in'), panelName)

  const loadCaptcha = useCallback(async () => {
    setCaptchaCode('')
    try {
      setCaptcha(await api.get<{ id: string; image: string }>('/auth/captcha'))
    } catch (e) {
      setError(errorMessage(e))
    }
  }, [])

  // Load Google's script early so signing in does not wait for it (not for someone already signed in).
  useEffect(() => {
    if (recaptchaSiteKey && !loading && !me) loadRecaptcha(recaptchaSiteKey).catch(() => {})
  }, [recaptchaSiteKey, loading, me])

  if (me) return <Navigate to={from} replace />

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      if (step === 'password') {
        // With the image code shown, it is checked instead of reCAPTCHA.
        const recaptcha = recaptchaSiteKey && !captcha ? await recaptchaToken(recaptchaSiteKey, 'login') : ''
        const r = await api.post<{ mfa: boolean }>('/auth/login', { username, password, captcha_id: captcha?.id ?? '', captcha: captchaCode, recaptcha })
        if (r.mfa) {
          setStep('mfa')
          setCode('')
          setUseRecovery(false)
          setPassword('')
          return
        }
      } else {
        await api.post('/auth/2fa/verify', { code })
      }
      if (recaptchaSiteKey) {
        // A full page load removes Google's script and its badge. With the origin in front, "//host" stays a path here.
        location.replace(location.origin + from)
        return
      }
      await refresh()
      navigate(from, { replace: true })
    } catch (err) {
      setError(errorMessage(err))
      if (step === 'password' && err instanceof ApiError && err.data?.captcha) await loadCaptcha()
      else if (step === 'password') setCaptcha(null)
      // Too many wrong codes end the sign-in (checked on the untranslated message).
      if (step === 'mfa' && err instanceof ApiError && err.message === 'session expired, log in again') setStep('password')
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="flex min-h-full items-center justify-center bg-bg p-4">
      <div className="w-full max-w-[400px]">
        <div className="mb-8 flex flex-col items-center text-center">
          <Logo className="mb-4 size-16" />
          <h1 className="text-2xl font-semibold tracking-tight">{panelName}</h1>
          <p className="mt-1 text-muted">{t(step === 'password' ? 'Sign in to manage your servers' : 'Two-factor authentication')}</p>
        </div>
        <form onSubmit={submit} className="space-y-4 rounded-xl border border-border bg-surface p-6 shadow-sm" noValidate>
          {error && <Alert>{t(error)}</Alert>}
          {step === 'password' ? (
            <>
              <Field label={t('Username')} htmlFor="username">
                <Input id="username" autoComplete="username" autoFocus required value={username} onChange={(e) => setUsername(e.target.value)} />
              </Field>
              <Field label={t('Password')} htmlFor="password">
                <Input id="password" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
              </Field>
              {captcha && (
                <Field label={t('Security code')} htmlFor="captcha" hint={t('Too many failed sign-ins: type the 5 digits shown in the image.')}>
                  <div className="flex items-center gap-2">
                    <img src={captcha.image} alt={t('Security code image')} width={150} height={50} className="h-10 w-[120px] shrink-0 rounded-md border border-border" />
                    <IconButton label={t('New code')} onClick={loadCaptcha}>
                      <RefreshCw className="size-4" />
                    </IconButton>
                    <Input
                      id="captcha"
                      inputMode="numeric"
                      autoComplete="off"
                      maxLength={5}
                      required
                      value={captchaCode}
                      onChange={(e) => setCaptchaCode(e.target.value.replace(/\D/g, ''))}
                      className="min-w-0 flex-1 text-center font-mono tracking-[0.3em]"
                    />
                  </div>
                </Field>
              )}
            </>
          ) : (
            <div className="space-y-2">
              {useRecovery ? (
                <Field label={t('Recovery code')} htmlFor="code" hint={t('One of the codes you saved when you turned on 2FA. Each works once.')}>
                  <Input
                    id="code"
                    autoComplete="off"
                    maxLength={11}
                    autoFocus
                    required
                    value={code}
                    onChange={(e) => setCode(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ''))}
                    placeholder="xxxxx-xxxxx"
                    className="text-center font-mono text-lg tracking-[0.2em]"
                  />
                </Field>
              ) : (
                <Field label={t('Authentication code')} htmlFor="code" hint={t('Enter the 6-digit code from your authenticator app.')}>
                  <Input
                    id="code"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    pattern="[0-9]{6}"
                    maxLength={6}
                    autoFocus
                    required
                    value={code}
                    onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))}
                    className="text-center font-mono text-lg tracking-[0.4em]"
                  />
                </Field>
              )}
              <button
                type="button"
                className="text-[13px] text-primary-text hover:underline"
                onClick={() => {
                  setUseRecovery(!useRecovery)
                  setCode('')
                }}
              >
                {useRecovery ? t('Use the authenticator app') : t('Lost your device? Use a recovery code')}
              </button>
            </div>
          )}
          <Button type="submit" className="w-full" loading={busy} disabled={step === 'password' ? !username || !password || (!!captcha && captchaCode.length !== 5) : useRecovery ? code.replace(/-/g, '').length !== 10 : code.length !== 6}>
            {t(step === 'password' ? 'Sign in' : 'Verify')}
          </Button>
        </form>
        <p className="mt-6 flex items-center justify-center gap-1.5 text-xs text-subtle">
          <ShieldCheck className="size-3.5" aria-hidden /> {t('Protected connection')} · {panelName}
        </p>
        <div className="mt-3 flex justify-center gap-1 text-xs" role="group" aria-label={t('Language')}>
          {languages.map((l) => (
            <button
              key={l.id}
              type="button"
              aria-pressed={lang === l.id}
              onClick={() => setLang(l.id)}
              className={lang === l.id ? 'rounded-md px-2 py-1 font-medium text-primary-text' : 'rounded-md px-2 py-1 text-subtle hover:text-fg'}
            >
              {l.label}
            </button>
          ))}
        </div>
      </div>
    </main>
  )
}
