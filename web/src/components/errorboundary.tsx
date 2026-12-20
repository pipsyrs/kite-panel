import { Component, type ReactNode } from 'react'
import { tt } from '../lib/i18n'
import { isChunkError } from '../lib/chunkerror'
import { Button } from './ui-core'

const KEY = 'kp-chunk-reload'

/** True at most once a minute: a file that stays missing must not reload the page forever. */
function mayReload() {
  try {
    if (Date.now() - Number(sessionStorage.getItem(KEY) ?? 0) < 60_000) return false
    sessionStorage.setItem(KEY, String(Date.now()))
    return true
  } catch {
    return false
  }
}

/**
 * Shows a message instead of a blank page when a page fails to render. After a panel update
 * the old page files are gone: the page then loads anew by itself. A new resetKey tries again.
 */
export class ErrorBoundary extends Component<{ resetKey?: string; children: ReactNode }, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  componentDidCatch(error: unknown) {
    if (isChunkError(error) && mayReload()) location.reload()
  }

  componentDidUpdate(prev: { resetKey?: string }) {
    if (this.state.failed && prev.resetKey !== this.props.resetKey) this.setState({ failed: false })
  }

  render() {
    if (!this.state.failed) return this.props.children
    return (
      <div role="alert" className="mx-auto max-w-md px-4 py-20 text-center">
        <h1 className="text-base font-semibold">{tt('This page could not be shown')}</h1>
        <p className="mt-1 mb-5 text-sm text-muted">{tt('Reload the page. If it happens again, report it with the steps that lead here.')}</p>
        <Button onClick={() => location.reload()}>{tt('Reload')}</Button>
      </div>
    )
  }
}
