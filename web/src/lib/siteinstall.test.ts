import { describe, expect, it } from 'vitest'
import { installError, installMissing, newAdminUser } from './siteinstall'
import type { Server } from './types'

const server = (...ids: string[]) => ({ apps: ids.map((id) => ({ id, version: '1' })) }) as unknown as Server

describe('site install', () => {
  it('checks the WordPress administrator only for WordPress', () => {
    expect(installError('wordpress', { user: 'ana', email: 'ana@example.com' })).toEqual({ user: '', email: '' })
    expect(installError('wordpress', { user: 'a b', email: 'x' }).user).not.toBe('')
    expect(installError('wordpress', { user: 'ana', email: 'Ana <ana@example.com>' }).email).not.toBe('')
    expect(installError('wordpress', { user: 'ana', email: 'añа@example.com' }).email).not.toBe('')
    expect(installError('wordpress', { user: 'ana', email: 'ana@localhost' }).email).not.toBe('')
    expect(installError('wordpress', { user: 'ana', email: "o'b+shop@mail.example.co.id" }).email).toBe('')
    expect(installError('laravel', { user: '', email: '' })).toEqual({ user: '', email: '' })
  })
  it('lists the missing software', () => {
    expect(installMissing('wordpress', server('mysql'))).toEqual([])
    expect(installMissing('wordpress', server('postgresql')).map((m) => m.app)).toEqual(['mariadb'])
    expect(installMissing('laravel', server('postgresql')).map((m) => m.app)).toEqual(['composer'])
    expect(installMissing('laravel', server('mariadb', 'composer'))).toEqual([])
  })
  it('suggests a valid username', () => {
    expect(installError('wordpress', { user: newAdminUser(), email: 'a@b.co' }).user).toBe('')
  })
})
