import type { ReactNode } from 'react'
import { CircleAlert, Info, TriangleAlert } from 'lucide-react'
import { useT } from '../../lib/i18n'
import { levelLabels, levelTone, type Level } from '../../lib/security'
import { Badge } from '../ui'

const icons = { high: CircleAlert, medium: TriangleAlert, low: Info }

export function LevelBadge({ level }: { level: Level }) {
  const t = useT()
  const Icon = icons[level]
  return (
    <Badge tone={levelTone[level]}>
      <span className="inline-flex items-center gap-1">
        <Icon className="size-3.5" aria-hidden /> {t(levelLabels[level])}
      </span>
    </Badge>
  )
}

/** Name and value pairs in a detail dialog; empty ones are left out. */
export function Details({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-1 gap-x-4 gap-y-2 text-sm sm:grid-cols-[9rem_minmax(0,1fr)]">
      {rows.map(([k, v]) =>
        v ? (
          <div key={k} className="contents">
            <dt className="text-muted">{k}</dt>
            <dd className="mb-1 wrap-anywhere whitespace-pre-line sm:mb-0">{v}</dd>
          </div>
        ) : null,
      )}
    </dl>
  )
}
