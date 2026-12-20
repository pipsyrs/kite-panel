import type { Server } from './types'

export type InstallApp = 'wordpress' | 'laravel'

export const isInstallApp = (p: string): p is InstallApp => p === 'wordpress' || p === 'laravel'

const adminUser = /^[A-Za-z0-9][A-Za-z0-9._@-]{2,59}$/
const email = /^[A-Za-z0-9!#$%&'*+/=?^_{|}~.-]+@([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z0-9][A-Za-z0-9-]*[A-Za-z0-9]$/

/** Mirrors internal/spec/siteinstall.go; '' means valid. */
export function installError(app: InstallApp, v: { user: string; email: string }): { user: string; email: string } {
  if (app !== 'wordpress') return { user: '', email: '' }
  return {
    user: adminUser.test(v.user) ? '' : 'the admin username must be 3-60 letters, digits or . _ @ -',
    email: email.test(v.email) ? '' : 'invalid admin email',
  }
}

/** Software an application needs that is not installed yet. */
export function installMissing(app: InstallApp, server?: Server): { app: string; name: string }[] {
  const has = (...ids: string[]) => !!server?.apps.some((a) => ids.includes(a.id))
  const out: { app: string; name: string }[] = []
  if (!(app === 'wordpress' ? has('mariadb', 'mysql') : has('mariadb', 'mysql', 'postgresql'))) out.push({ app: 'mariadb', name: 'MariaDB' })
  if (app === 'laravel' && !has('composer')) out.push({ app: 'composer', name: 'Composer' })
  return out
}

/** A username that is not the first one attackers try. */
export function newAdminUser(): string {
  const a = 'abcdefghjkmnpqrstuvwxyz23456789'
  return 'admin_' + [...crypto.getRandomValues(new Uint8Array(4))].map((n) => a[n % a.length]).join('')
}
