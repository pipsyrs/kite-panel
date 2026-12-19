import { describe, expect, it } from 'vitest'
import { crumbs } from './crumbs'

const short = (root: string, path: string) => crumbs(root, path).map((c) => [c.label, c.path, c.outside])

describe('crumbs', () => {
  it('splits a website folder: those above it are on the server', () => {
    expect(short('/www/wwwroot/a.com', '/public/img')).toEqual([
      ['/', '/', true],
      ['www', '/www', true],
      ['wwwroot', '/www/wwwroot', true],
      ['a.com', '/', false],
      ['public', '/public', false],
      ['img', '/public/img', false],
    ])
  })
  it('stays inside the server location', () => {
    expect(short('/', '/')).toEqual([['/', '/', false]])
    expect(short('/', '/www/wwwroot')).toEqual([
      ['/', '/', false],
      ['www', '/www', false],
      ['wwwroot', '/www/wwwroot', false],
    ])
  })
})
