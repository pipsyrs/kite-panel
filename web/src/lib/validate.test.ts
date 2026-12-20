import { describe, expect, it } from 'vitest'
import { dbNameError, domainError, emailError, ftpUserError, panelPasswordError, panelUserError, systemPasswordError } from './validate'

// Same cases as the Go tests of the server rules.
describe('inline validation', () => {
  it('domains', () => {
    for (const d of ['example.com', 'a.b.example.co.uk', 'xn--bcher-kva.example', 'Example.COM.', 'my-site.io', '']) expect(domainError(d), d).toBe('')
    for (const d of ['localhost', 'example', '-a.com', 'a-.com', 'a..com', 'exa mple.com', 'example.c', 'example.123', 'ex_ample.com', 'a.' + 'b'.repeat(64) + '.com', '$(id).com'])
      expect(domainError(d), d).not.toBe('')
  })
  it('database names', () => {
    expect(dbNameError('shop_db')).toBe('')
    expect(dbNameError('root')).toBe('that name is reserved')
    for (const n of ['1db', 'a', 'Shop', 'shop-db', 'x'.repeat(33)]) expect(dbNameError(n), n).not.toBe('')
  })
  it('system passwords', () => {
    expect(systemPasswordError('')).toBe('')
    expect(systemPasswordError('Abcdef123456!')).toBe('')
    for (const p of ['short1!', "has'quote12345", 'has space 12345', 'x'.repeat(65), 'dollar$1234567']) expect(systemPasswordError(p), p).not.toBe('')
  })
  it('FTP users', () => {
    expect(ftpUserError('shop_ftp')).toBe('')
    for (const u of ['kpuser', 'root', 'ab', '1abc', 'Abc', 'a-b-c']) expect(ftpUserError(u), u).not.toBe('')
    for (const u of ['redis', 'dovecot', 'www']) expect(ftpUserError(u), u).toBe('that name is reserved')
  })
  it('panel users and passwords', () => {
    expect(panelUserError('jane.doe')).toBe('')
    for (const u of ['ab', '.jane', 'jane doe', 'x'.repeat(33)]) expect(panelUserError(u), u).not.toBe('')
    expect(panelPasswordError('abcdefghi1')).toBe('')
    expect(panelPasswordError('kata sandi 2026')).toBe('')
    expect(panelPasswordError('abc1')).toBe('password must be 10-128 characters')
    expect(panelPasswordError('abcdefghijk')).toBe('password must contain letters and digits')
    expect(panelPasswordError('12345678901')).toBe('password must contain letters and digits')
  })
  it('emails', () => {
    for (const e of ['', 'a@b.co', 'first.last+tag@example.com']) expect(emailError(e), e).toBe('')
    for (const e of ['a', 'a@b', 'a b@c.com', '<a@b.com>', 'a@b.com, c@d.com']) expect(emailError(e), e).not.toBe('')
  })
})
