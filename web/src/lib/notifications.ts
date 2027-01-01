import type { Job, PanelAlert } from './types'

/** One entry of the bell: an alert or a task that ended. */
export interface Notification {
  id: string
  at: number
  alert?: PanelAlert
  job?: Job
}

export type NotificationTone = 'ok' | 'info' | 'warn' | 'danger'

export const unread = (items: Notification[], seenAt: number) => items.filter((n) => n.at > seenAt).length

export function describeNotification({ alert, job }: Notification): { tone: NotificationTone; text: string } {
  if (job) {
    if (job.status === 'failed') return { tone: 'danger', text: job.error || 'Failed' }
    return job.error ? { tone: 'warn', text: job.error } : { tone: 'ok', text: 'Done' }
  }
  if (alert?.status === 'resolved') return { tone: 'ok', text: 'Resolved' }
  return { tone: alert?.level === 'critical' ? 'danger' : alert?.level === 'warning' ? 'warn' : 'info', text: alert?.message ?? '' }
}
