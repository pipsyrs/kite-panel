import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { Link } from 'react-router'
import { AlertTriangle, Bell, BellOff, CheckCircle2, Info, XCircle } from 'lucide-react'
import { api } from '../lib/api'
import { ago, dateTime } from '../lib/format'
import { useApi, usePopover } from '../lib/hooks'
import { useT } from '../lib/i18n'
import { useLive } from '../lib/live'
import { describeNotification, unread, type Notification, type NotificationTone } from '../lib/notifications'
import { realtime } from '../lib/realtime'
import { describeJob, jobLogPath } from './jobs'
import { cx, EmptyState, IconButton, Loading } from './ui'

interface Feed {
  items: Notification[]
  seen_at: number
}

const icons: Record<NotificationTone, { icon: typeof Bell; cls: string }> = {
  ok: { icon: CheckCircle2, cls: 'text-ok-text' },
  info: { icon: Info, cls: 'text-primary-text' },
  warn: { icon: AlertTriangle, cls: 'text-warn-text' },
  danger: { icon: XCircle, cls: 'text-danger-text' },
}

/** Top-bar bell: alerts and finished tasks, as they happen. */
export function NotificationsMenu() {
  const t = useT()
  const { ref, open, setOpen } = usePopover<HTMLDivElement>()
  const feed = useApi<Feed>('/notifications')
  const { data, setData } = feed
  const connected = useSyncExternalStore(realtime.subscribe, () => realtime.connected)
  // Events come over the socket; polling takes over while it is closed.
  useLive(feed.reload, { on: (e) => e.type === 'alert' || e.type === 'job.done', every: connected ? 60_000 : 10_000 })

  // What was new when the list was opened stays marked until it is closed.
  const [newSince, setNewSince] = useState(0)
  const count = data ? unread(data.items, data.seen_at) : 0
  const newest = data?.items[0]?.at ?? 0
  const see = useCallback(() => {
    setData((d) => d && { ...d, seen_at: newest })
    api.post('/notifications/seen', { until: newest }).catch(() => {}) // counted again at the next load
  }, [newest, setData])
  useEffect(() => {
    if (open && count > 0) see()
  }, [open, count, see])

  return (
    <div className="sm:relative" ref={ref}>
      <IconButton
        label={count ? t('Notifications ({n} new)', { n: count }) : t('Notifications')}
        aria-haspopup="dialog"
        aria-expanded={open}
        className="relative"
        onClick={() => {
          if (!open) setNewSince(data?.seen_at ?? 0)
          setOpen(!open)
        }}
      >
        <Bell className="size-[18px]" />
        {count > 0 && (
          <span className="absolute -top-0.5 -right-0.5 grid min-w-4 place-items-center rounded-full bg-danger px-1 text-[10px] leading-4 font-semibold text-white" aria-hidden>
            {count > 9 ? '9+' : count}
          </span>
        )}
      </IconButton>
      {open && (
        <div role="dialog" aria-label={t('Notifications')} className="absolute inset-x-2 top-full z-40 mt-1 overflow-hidden rounded-xl border border-border bg-surface shadow-lg sm:inset-x-auto sm:right-0 sm:w-96">
          <h2 className="border-b border-border px-4 py-3 text-sm font-semibold">{t('Notifications')}</h2>
          <div className="max-h-[60vh] overflow-y-auto">
            {!data ? (
              feed.error ? <p className="px-4 py-6 text-center text-[13px] text-muted">{feed.error}</p> : <div className="px-4"><Loading rows={3} /></div>
            ) : !data.items.length ? (
              <EmptyState icon={<BellOff className="size-6" />} title={t('No notifications')} description={t('Alerts and finished tasks of the last 7 days appear here.')} />
            ) : (
              <ul className="divide-y divide-border">
                {data.items.map((n) => (
                  <Row key={n.id} n={n} fresh={n.at > newSince} onOpen={() => setOpen(false)} />
                ))}
              </ul>
            )}
          </div>
          <div className="flex justify-between gap-3 border-t border-border px-4 py-2.5 text-[13px]">
            <Link to="/alerts" className="text-primary-text hover:underline" onClick={() => setOpen(false)}>
              {t('All alerts')}
            </Link>
            <Link to="/jobs" className="text-primary-text hover:underline" onClick={() => setOpen(false)}>
              {t('All activity')}
            </Link>
          </div>
        </div>
      )}
    </div>
  )
}

function Row({ n, fresh, onOpen }: { n: Notification; fresh: boolean; onOpen: () => void }) {
  const t = useT()
  const { tone, text } = describeNotification(n)
  const { icon: Icon, cls } = icons[tone]
  return (
    <li>
      <Link to={n.job ? jobLogPath(n.job.id) : '/alerts'} onClick={onOpen} className={cx('flex items-start gap-3 px-4 py-3 hover:bg-surface-2', fresh && 'bg-primary-soft/50')}>
        <Icon className={cx('mt-0.5 size-4 shrink-0', cls)} aria-hidden />
        <span className="min-w-0 flex-1">
          <span className="block text-[13px] font-medium wrap-anywhere">{n.job ? describeJob(n.job) : n.alert?.title}</span>
          {text && <span className="mt-0.5 line-clamp-2 text-xs wrap-anywhere text-muted">{t(text)}</span>}
          <time className="mt-0.5 block text-xs text-subtle" title={dateTime(n.at)}>
            {ago(n.at)}
          </time>
        </span>
        {fresh && <span className="mt-1.5 size-2 shrink-0 rounded-full bg-primary" role="img" aria-label={t('New')} />}
      </Link>
    </li>
  )
}
