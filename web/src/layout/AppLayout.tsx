import { UpdateBanner, UpdateMenu } from '../components/panelupdate'
import { RepairMenu } from '../components/repair'
import { RestartMenu } from '../components/restart'
import { CleanMenu } from '../components/cleanup'
import { ClaudeMenu } from '../components/claude'
import { DownloadsMenu } from '../components/downloads'
import { BackupLock } from '../components/backuplock'
import { ErrorBoundary } from '../components/errorboundary'
import { useEffect, useRef, useState } from 'react'
import { NavLink, Outlet, useLocation, useNavigate } from 'react-router'
import { ChevronsLeft, ChevronsRight, Loader2, LogOut, Menu, Monitor, Moon, Sun, UserCircle, X } from 'lucide-react'
import { useAuth } from '../lib/auth'
import { navGroups } from './nav'
import { CommandPalette } from '../components/commandpalette'
import { languages, useI18n, useT } from '../lib/i18n'
import { useApi } from '../lib/hooks'
import { useBranding } from '../lib/branding'
import { useRealtime } from '../lib/realtime'
import { api } from '../lib/api'
import { openPage } from '../lib/page'
import { applyThemeMode, themeMode } from '../lib/theme'
import type { ThemeMode } from '../lib/types'
import { cx, IconButton, Modal } from '../components/ui'

export function Logo({ className }: { className?: string }) {
  const t = useT()
  const { panelName, logoUrl } = useBranding()
  const [broken, setBroken] = useState('')
  const label = t('{name} logo', { name: panelName })
  if (logoUrl && broken !== logoUrl)
    return <img src={logoUrl} alt={label} onError={() => setBroken(logoUrl)} className={cx('inline-block shrink-0 object-contain', className)} />
  return <span className={cx('kp-logo inline-block shrink-0', className)} role="img" aria-label={label} />
}

function Sidebar({ collapsed, onNavigate }: { collapsed: boolean; onNavigate?: () => void }) {
  const { can } = useAuth()
  const { panelName } = useBranding()
  const t = useT()
  const nav = useRef<HTMLElement>(null)
  // Each menu click loads the page anew: keep the open item in view in a long menu.
  useEffect(() => void nav.current?.querySelector('[aria-current=page]')?.scrollIntoView({ block: 'nearest' }), []) // void: newer browsers return a promise
  return (
    <div className="flex h-full flex-col">
      <div className={cx('flex h-16 items-center gap-2.5 border-b border-border', collapsed ? 'justify-center px-0' : 'px-5')}>
        <Logo className="size-8" />
        {!collapsed && <span className="truncate text-[17px] font-semibold tracking-tight">{panelName}</span>}
      </div>
      <nav ref={nav} className="flex-1 overflow-y-auto p-3" aria-label={t('Main')}>
        {navGroups.map((g, gi) => {
          const items = g.items.filter((n) => !n.perm || can(n.perm))
          if (!items.length) return null
          return (
            <div key={gi} className={cx('space-y-1', gi > 0 && 'mt-4 border-t border-border pt-4')}>
              {g.label && !collapsed && <div className="px-3 pb-1 text-[11px] font-semibold tracking-wide text-subtle uppercase">{t(g.label)}</div>}
              {items.map(({ to, label, icon: Icon, end }) => (
            <NavLink
              key={to}
              to={to}
              end={end}
              reloadDocument // a full page load: the opened page starts fresh, also when it is the current one
              onClick={onNavigate}
              title={collapsed ? t(label) : undefined}
              className={({ isActive }) =>
                cx(
                  'flex h-10 items-center gap-3 rounded-lg text-sm font-medium transition-colors',
                  collapsed ? 'justify-center' : 'px-3',
                  isActive ? 'bg-primary-soft text-primary-text' : 'text-muted hover:bg-surface-2 hover:text-fg',
                )
              }
            >
              <Icon className="size-[18px] shrink-0" aria-hidden />
              {!collapsed && <span className="truncate">{t(label)}</span>}
            </NavLink>
              ))}
            </div>
          )
        })}
      </nav>
    </div>
  )
}

function ThemeMenu() {
  const { me } = useAuth()
  const t = useT()
  const [mode, setMode] = useState<ThemeMode>(themeMode())
  const set = (m: ThemeMode) => {
    setMode(m)
    applyThemeMode(m)
    if (me) api.put('/auth/me', { email: me.user.email, theme: m }).catch(() => undefined)
  }
  const opts: { v: ThemeMode; icon: typeof Sun; label: string }[] = [
    { v: 'light', icon: Sun, label: t('Light') },
    { v: 'dark', icon: Moon, label: t('Dark') },
    { v: 'system', icon: Monitor, label: t('System') },
  ]
  return (
    <div role="radiogroup" aria-label={t('Theme')} className="flex items-center rounded-lg border border-border bg-surface-2 p-0.5">
      {opts.map(({ v, icon: Icon, label }) => (
        <button
          key={v}
          type="button"
          role="radio"
          aria-checked={mode === v}
          aria-label={t(label)}
          title={t(label)}
          onClick={() => set(v)}
          className={cx('flex size-7 items-center justify-center rounded-md transition-colors', mode === v ? 'bg-surface text-fg shadow-sm' : 'text-subtle hover:text-fg')}
        >
          <Icon className="size-4" />
        </button>
      ))}
    </div>
  )
}

/** One button per language, always visible in the top bar. */
function LanguageToggle() {
  const { lang, setLang, t } = useI18n()
  return (
    <div role="radiogroup" aria-label={t('Language')} className="flex items-center rounded-lg border border-border bg-surface-2 p-0.5">
      {languages.map((l) => (
        <button
          key={l.id}
          type="button"
          role="radio"
          aria-checked={lang === l.id}
          aria-label={l.label}
          title={l.label}
          onClick={() => setLang(l.id)}
          className={cx('flex h-7 items-center justify-center rounded-md px-1.5 text-xs font-semibold uppercase transition-colors', lang === l.id ? 'bg-surface text-fg shadow-sm' : 'text-subtle hover:text-fg')}
        >
          {l.id}
        </button>
      ))}
    </div>
  )
}

function UserMenu() {
  const { me, logout } = useAuth()
  const t = useT()
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const close = (e: MouseEvent) => ref.current && !ref.current.contains(e.target as Node) && setOpen(false)
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', close)
      document.removeEventListener('keydown', onKey)
    }
  }, [])
  if (!me) return null
  return (
    <div className="relative" ref={ref}>
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
        aria-haspopup="menu"
        aria-label={t('Account menu')}
        className="flex h-9 items-center gap-2 rounded-lg pr-2 pl-1 hover:bg-surface-2"
      >
        <span className="flex size-7 items-center justify-center rounded-full bg-primary text-xs font-semibold text-on-primary uppercase">{me.user.username[0]}</span>
        <span className="hidden text-left leading-tight xl:block">
          <span className="block text-[13px] font-medium">{me.user.username}</span>
          <span className="block text-[11px] text-subtle capitalize">{t(me.user.role)}</span>
        </span>
      </button>
      {open && (
        <div role="menu" className="absolute right-0 z-40 mt-1 w-56 rounded-xl border border-border bg-surface p-1 shadow-lg">
          <button
            role="menuitem"
            type="button"
            onClick={() => {
              setOpen(false)
              openPage('/profile')
            }}
            className="flex h-9 w-full items-center gap-2 rounded-lg px-3 text-sm hover:bg-surface-2"
          >
            <UserCircle className="size-4 text-muted" /> {t('Profile & security')}
          </button>
          <div className="flex items-center justify-between gap-2 px-3 py-1.5 md:hidden">
            <span className="text-[13px]">{t('Language')}</span>
            <LanguageToggle />
          </div>
          <div className="flex items-center justify-between gap-2 px-3 py-1.5 xl:hidden">
            <span className="text-[13px]">{t('Theme')}</span>
            <ThemeMenu />
          </div>
          <div className="my-1 border-t border-border" role="none" />
          <button
            role="menuitem"
            type="button"
            onClick={async () => {
              await logout()
              navigate('/login')
            }}
            className="flex h-9 w-full items-center gap-2 rounded-lg px-3 text-sm text-danger-text hover:bg-danger-soft"
          >
            <LogOut className="size-4" /> {t('Sign out')}
          </button>
        </div>
      )}
    </div>
  )
}

const REPO = 'https://github.com/pipsyrs/kite-panel'

function Footer() {
  const v = useApi<{ current: string }>('/changelog')
  const t = useT()
  const links = [
    { href: `${REPO}#readme`, label: t('Documentation') },
    { href: `${REPO}/blob/main/CHANGELOG.md`, label: t('Changelog') },
    { href: `${REPO}/issues`, label: t('Report a bug') },
    { href: `${REPO}/security/policy`, label: t('Security') },
  ]
  return (
    <footer className="border-t border-border">
      <div className="flex w-full flex-col gap-2 px-4 py-4 text-xs text-subtle sm:flex-row sm:items-center sm:justify-between sm:px-6 lg:px-8">
        <p>
          {t('© {v1} KitePanel', { v1: new Date().getFullYear() })}{v.data ? t(' v{current}', { current: v.data.current }) : ''} · {t('Open source under the MIT licence')}
        </p>
        <nav aria-label={t('Footer')} className="flex flex-wrap gap-x-4 gap-y-1">
          {links.map((l) => (
            <a key={l.label} href={l.href} target="_blank" rel="noopener noreferrer" className="hover:text-fg hover:underline">
              {t(l.label)}
            </a>
          ))}
        </nav>
      </div>
    </footer>
  )
}

function LiveIndicator() {
  const rt = useRealtime()
  const t = useT()
  return (
    <span className={cx('hidden items-center gap-1.5 text-xs font-medium sm:inline-flex', rt.connected ? 'text-ok-text' : 'text-warn-text')} role="status">
      <span className={cx('size-2 rounded-full', rt.connected ? 'bg-ok animate-pulse' : 'bg-warn')} aria-hidden />
      {t(rt.connected ? 'Live' : 'Reconnecting…')}
    </span>
  )
}

/** Covers the page while the panel cannot be reached and goes away by itself once it answers. */
function ConnectionLost() {
  const rt = useRealtime()
  const t = useT()
  return (
    <Modal open={rt.lost && !rt.quiet} title={t('Connection lost')} size="sm">
      <p className="text-sm text-muted">{t('The panel cannot be reached. Keep this page open: it continues by itself once the connection is back, and what you typed stays here.')}</p>
      <p className="mt-4 flex items-center gap-2 text-sm font-medium" role="status">
        <Loader2 className="size-4 animate-spin text-primary" aria-hidden /> {t('Reconnecting…')}
      </p>
    </Modal>
  )
}

export function AppLayout() {
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem('kp-sidebar') === '1')
  const [mobile, setMobile] = useState(false)
  const loc = useLocation()
  const t = useT()
  useEffect(() => setMobile(false), [loc.pathname])
  useEffect(() => {
    if (!mobile) return
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setMobile(false)
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [mobile])
  useEffect(() => localStorage.setItem('kp-sidebar', collapsed ? '1' : '0'), [collapsed])

  return (
    <div className="flex h-full">
      <a href="#main" className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-lg focus:bg-surface focus:px-3 focus:py-2">
        {t('Skip to content')}
      </a>
      <aside className={cx('hidden shrink-0 border-r border-border bg-surface transition-[width] duration-200 lg:block', collapsed ? 'w-[72px]' : 'w-[248px]')}>
        <Sidebar collapsed={collapsed} />
      </aside>
      {mobile && (
        <div className="fixed inset-0 z-40 lg:hidden">
          <div className="absolute inset-0 bg-black/40" onClick={() => setMobile(false)} />
          <aside className="absolute inset-y-0 left-0 w-[264px] border-r border-border bg-surface shadow-xl">
            <IconButton label={t('Close menu')} className="absolute top-3.5 right-3" onClick={() => setMobile(false)}>
              <X className="size-4" />
            </IconButton>
            <Sidebar collapsed={false} onNavigate={() => setMobile(false)} />
          </aside>
        </div>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex h-16 shrink-0 items-center gap-0.5 border-b border-border bg-surface/85 px-2 backdrop-blur sm:gap-3 sm:px-4 lg:px-6">
          <div className="lg:hidden">
            <IconButton label={t('Open menu')} onClick={() => setMobile(true)}>
              <Menu className="size-5" />
            </IconButton>
          </div>
          <div className="hidden lg:block">
            <IconButton label={t(collapsed ? 'Expand sidebar' : 'Collapse sidebar')} onClick={() => setCollapsed((c) => !c)}>
              {collapsed ? <ChevronsRight className="size-5" /> : <ChevronsLeft className="size-5" />}
            </IconButton>
          </div>
          <CommandPalette />
          <div className="flex-1" />
          <LiveIndicator />
          <ClaudeMenu />
          <UpdateMenu />
          <DownloadsMenu />
          <RepairMenu />
          <CleanMenu />
          <RestartMenu />
          <div className="hidden md:block">
            <LanguageToggle />
          </div>
          <div className="hidden xl:block">
            <ThemeMenu />
          </div>
          <UserMenu />
        </header>
        <main id="main" className="relative flex flex-1 flex-col overflow-y-auto">
          <div className="w-full min-w-0 flex-1 p-4 sm:p-6 lg:p-8">
            <UpdateBanner />
            <BackupLock>
              <ErrorBoundary resetKey={loc.pathname}>
                <Outlet />
              </ErrorBoundary>
            </BackupLock>
          </div>
          <Footer />
        </main>
      </div>
      <ConnectionLost />
    </div>
  )
}
