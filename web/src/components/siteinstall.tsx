import { Link } from 'react-router'
import { installError, installMissing, type InstallApp } from '../lib/siteinstall'
import { useTouched } from '../lib/hooks'
import type { Server } from '../lib/types'
import { useT } from '../lib/i18n'
import { Alert, Button, Checkbox, CopyField, Field, Input, Modal } from './ui'

export interface InstallValue {
  on: boolean
  title: string
  user: string
  email: string
  ssl: boolean
}

export const installNames: Record<InstallApp, string> = { wordpress: 'WordPress', laravel: 'Laravel' }

/** "Install WordPress now" in the Add website dialog, with what the application needs to know. */
export function InstallFields({
  app,
  value,
  onChange,
  server,
  php,
  domain,
}: {
  app: InstallApp
  value: InstallValue
  onChange: (v: InstallValue) => void
  server?: Server
  php: string
  domain: string
}) {
  const t = useT()
  const touched = useTouched()
  const name = installNames[app]
  const missing = installMissing(app, server)
  const oldPHP = app === 'laravel' && (php === '8.0' || php === '8.1')
  const certbot = !!server?.apps.some((a) => a.id === 'certbot')
  const blocked = missing.length > 0 || oldPHP
  const set = (p: Partial<InstallValue>) => onChange({ ...value, ...p })
  const err = installError(app, value)
  return (
    <div className="space-y-3 rounded-lg border border-border p-3">
      <Checkbox
        label={t('Install {name} now', { name })}
        description={
          app === 'wordpress'
            ? t('Downloads the latest WordPress, creates its database and finishes the setup. Turn this off to upload your own files.')
            : t('Creates a new Laravel project with Composer, with its database and .env ready. Turn this off to upload your own files.')
        }
        checked={value.on && !blocked}
        disabled={blocked}
        onChange={(e) => set({ on: e.target.checked })}
      />
      {blocked && (
        <Alert tone="info">
          {oldPHP ? t('Laravel needs PHP 8.2 or newer') : t('To install {name} here, first add from the App Store:', { name })}{' '}
          {!oldPHP &&
            missing.map((m, i) => (
              <span key={m.app}>
                {i > 0 && ', '}
                <Link to={`/apps?install=${m.app}`} className="font-medium underline">
                  {m.name}
                </Link>
              </span>
            ))}
        </Alert>
      )}
      {value.on && !blocked && (
        <>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label={t('Website title')} htmlFor="install-title">
              <Input id="install-title" value={value.title} maxLength={100} placeholder={domain || 'example.com'} autoComplete="off" onChange={(e) => set({ title: e.target.value })} />
            </Field>
            {app === 'wordpress' && (
              <>
                <Field label={t('Admin username')} htmlFor="install-user" error={touched.show('user', t(err.user))} hint={t('The password is made for you and shown at the end.')}>
                  <Input id="install-user" value={value.user} maxLength={60} autoComplete="off" spellCheck={false} onBlur={touched.blur('user')} onChange={(e) => set({ user: e.target.value.trim() })} />
                </Field>
                <Field label={t('Admin email')} htmlFor="install-email" error={touched.show('email', t(err.email))} hint={t('WordPress sends password resets here.')}>
                  <Input id="install-email" type="email" value={value.email} maxLength={100} autoComplete="off" onBlur={touched.blur('email')} onChange={(e) => set({ email: e.target.value.trim() })} />
                </Field>
              </>
            )}
          </div>
          <Checkbox
            label={t('Get a free SSL certificate')}
            description={
              certbot
                ? t('From Let\'s Encrypt. The domain must already point to this server; if not, the website is installed over http and you can request it later.')
                : t('Needs Certbot from the App Store (Security).')
            }
            checked={value.ssl && certbot}
            disabled={!certbot}
            onChange={(e) => set({ ssl: e.target.checked })}
          />
        </>
      )}
    </div>
  )
}

export interface AdminLogin {
  username: string
  password: string
  url: string
}

/** WordPress's admin login, shown once: the panel does not keep it. */
export function AdminCredentials({ info, onClose }: { info: AdminLogin | null; onClose: () => void }) {
  const t = useT()
  if (!info) return null
  return (
    <Modal open onClose={onClose} title={t('WordPress login')} footer={<Button onClick={onClose}>{t('Done')}</Button>}>
      <div className="space-y-3">
        <Alert tone="warn">{t('Copy the password now: KitePanel does not keep it and cannot show it again.')}</Alert>
        <Field label={t('Address')}>
          <CopyField value={info.url} />
        </Field>
        <Field label={t('Username')}>
          <CopyField value={info.username} />
        </Field>
        <Field label={t('Password')}>
          <CopyField value={info.password} />
        </Field>
      </div>
    </Modal>
  )
}
