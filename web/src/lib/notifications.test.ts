import { describe, expect, it } from 'vitest'
import { describeNotification, unread, type Notification } from './notifications'

const job = (status: string, error = '') => ({ id: 'j', at: 5, job: { status, error } }) as Notification
const alarm = (level: string, status: string) => ({ id: 'a', at: 5, alert: { level, status, message: 'm' } }) as Notification

describe('notifications', () => {
  it('counts what came after the last look', () => {
    expect(unread([{ id: 'a', at: 3 }, { id: 'b', at: 2 }, { id: 'c', at: 1 }], 2)).toBe(1)
  })
  it('tells a partly done task from a good and a failed one', () => {
    expect(describeNotification(job('success'))).toEqual({ tone: 'ok', text: 'Done' })
    expect(describeNotification(job('success', 'one file is missing'))).toEqual({ tone: 'warn', text: 'one file is missing' })
    expect(describeNotification(job('failed', 'no space'))).toEqual({ tone: 'danger', text: 'no space' })
  })
  it('shows a closed alert as good news', () => {
    expect(describeNotification(alarm('critical', 'firing')).tone).toBe('danger')
    expect(describeNotification(alarm('critical', 'resolved'))).toEqual({ tone: 'ok', text: 'Resolved' })
  })
})
