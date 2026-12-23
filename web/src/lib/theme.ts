import type { ThemeMode } from './types'

export const DEFAULT_PRIMARY = '#6162b4'

export const PRESET_COLORS = [
  { name: 'Kite (logo)', hex: '#6162b4' },
  { name: 'Ocean', hex: '#2563eb' },
  { name: 'Teal', hex: '#0f8b8d' },
  { name: 'Forest', hex: '#2f7d4f' },
  { name: 'Amber', hex: '#b7791f' },
  { name: 'Rose', hex: '#c2416b' },
  { name: 'Graphite', hex: '#4b5563' },
]

function channel(c: number) {
  const s = c / 255
  return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
}

export function luminance(hex: string): number {
  const n = parseInt(hex.slice(1), 16)
  return 0.2126 * channel((n >> 16) & 255) + 0.7152 * channel((n >> 8) & 255) + 0.0722 * channel(n & 255)
}

export function contrast(a: string, b: string): number {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p)
  return (x + 0.05) / (y + 0.05)
}

/** White or near-black text, whichever reads better on the colour. */
export function onColor(hex: string): string {
  return contrast(hex, '#ffffff') >= contrast(hex, '#14152a') ? '#ffffff' : '#14152a'
}

export function applyPrimary(hex: string) {
  if (!/^#[0-9a-f]{6}$/i.test(hex)) hex = DEFAULT_PRIMARY
  const root = document.documentElement.style
  root.setProperty('--kp-primary', hex)
  root.setProperty('--kp-on-primary', onColor(hex))
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', hex)
  try {
    localStorage.setItem('kp-primary', hex)
  } catch {
    /* storage may be disabled */
  }
}

const media = window.matchMedia('(prefers-color-scheme: dark)')
let currentMode: ThemeMode = (localStorage.getItem('kp-theme') as ThemeMode) || 'system'

function render() {
  const dark = currentMode === 'dark' || (currentMode === 'system' && media.matches)
  document.documentElement.classList.toggle('dark', dark)
}

media.addEventListener('change', () => currentMode === 'system' && render())

export function applyThemeMode(mode: ThemeMode) {
  currentMode = mode
  try {
    localStorage.setItem('kp-theme', mode)
  } catch {
    /* ignore */
  }
  render()
}

export const themeMode = () => currentMode
