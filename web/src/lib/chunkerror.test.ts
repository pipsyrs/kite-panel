import { expect, it } from 'vitest'
import { isChunkError } from './chunkerror'

it('recognizes missing page files only', () => {
  for (const m of [
    'Failed to fetch dynamically imported module: https://x/assets/Files-abc.js',
    'error loading dynamically imported module: https://x/assets/Files-abc.js',
    'Importing a module script failed.',
    'Unable to preload CSS for /assets/Files-abc.css',
  ])
    expect(isChunkError(new TypeError(m)), m).toBe(true)
  expect(isChunkError(new TypeError("Cannot read properties of null (reading 'x')"))).toBe(false)
  expect(isChunkError('dynamically imported module')).toBe(false)
})
