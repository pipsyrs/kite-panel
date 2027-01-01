import { describe, expect, it } from 'vitest'
import { isWordPress, takesUploads, usesDocker, usesGit } from './siteoptions'

describe('site options', () => {
  it('leaves out what a WordPress website does not use', () => {
    const wp = { type: 'php', preset: 'wordpress' } as const
    expect([isWordPress(wp), usesGit(wp), usesDocker(wp), takesUploads(wp)]).toEqual([true, false, false, true])
  })
  it('ignores a preset left over from another type', () => {
    expect(isWordPress({ type: 'static', preset: 'wordpress' })).toBe(false)
  })
  it('keeps the settings of other websites', () => {
    expect(usesGit({ type: 'php', preset: 'laravel' })).toBe(true)
    expect(usesGit({ type: 'proxy', preset: 'default' })).toBe(false)
    expect(takesUploads({ type: 'static', preset: 'default' })).toBe(false)
    expect(usesDocker({ type: 'node', preset: 'default' })).toBe(true)
  })
})
