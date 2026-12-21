import { Activity, Boxes, FolderUp, Mail, ShieldBan, Zap, MemoryStick, Package } from 'lucide-react'
import { BRANDS } from '../assets/brands'
import { cx } from './ui'

const ALIAS: Record<string, string> = { pgadmin: 'postgresql' }
const FALLBACK: Record<string, typeof Package> = { openlitespeed: Zap, memcached: MemoryStick, supervisor: Activity, fail2ban: ShieldBan, composer: Boxes, pureftpd: FolderUp, mailserver: Mail, roundcube: Mail }

/** App icon: the project's mark on a white tile (readable in both themes), or a neutral glyph. */
export function AppLogo({ id, name, size = 'md' }: { id: string; name: string; size?: 'xs' | 'sm' | 'md' }) {
  const brand = BRANDS[ALIAS[id] ?? id]
  const box = size === 'xs' ? 'size-5 rounded' : size === 'sm' ? 'size-8 rounded-lg' : 'size-11 rounded-xl'
  const glyph = size === 'xs' ? 'size-3.5' : size === 'sm' ? 'size-4.5' : 'size-6'
  if (brand) {
    return (
      <span className={cx('flex shrink-0 items-center justify-center border border-border bg-white', box)} aria-hidden>
        <svg viewBox="0 0 24 24" className={glyph} fill={brand.hex}>
          <path d={brand.path} />
        </svg>
      </span>
    )
  }
  const Icon = FALLBACK[id] ?? Package
  return (
    <span className={cx('flex shrink-0 items-center justify-center bg-primary-soft text-primary-text', box)} aria-hidden title={name}>
      <Icon className={glyph} />
    </span>
  )
}
