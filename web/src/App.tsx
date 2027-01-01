import { lazy, Suspense, type ReactNode } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useLocation } from 'react-router'
import { AuthProvider, useAuth } from './lib/auth'
import { BrandingProvider } from './lib/branding'
import { I18nProvider } from './lib/i18n'
import { ConfirmProvider, Loading, ToastProvider } from './components/ui'
import { ReauthProvider } from './components/reauth'
import { AppLayout } from './layout/AppLayout'
import Login from './pages/Login'
import Dashboard from './pages/Dashboard'

// Secondary pages are split into their own chunks to keep the first load small.
const Websites = lazy(() => import('./pages/Websites'))
const SiteDetail = lazy(() => import('./pages/SiteDetail'))
const WordPress = lazy(() => import('./pages/WordPress'))
const WordPressSite = lazy(() => import('./pages/WordPressSite'))
const WordPressRemote = lazy(() => import('./pages/WordPressRemote'))
const Databases = lazy(() => import('./pages/Databases'))
const Ftp = lazy(() => import('./pages/Ftp'))
const Mail = lazy(() => import('./pages/Mail'))
const Backups = lazy(() => import('./pages/Backups'))
const Cron = lazy(() => import('./pages/Cron'))
const Terminal = lazy(() => import('./pages/Terminal'))
const AppStore = lazy(() => import('./pages/AppStore'))
const Jobs = lazy(() => import('./pages/Jobs'))
const Users = lazy(() => import('./pages/Users'))
const Settings = lazy(() => import('./pages/Settings'))
const Profile = lazy(() => import('./pages/Profile'))
const Logs = lazy(() => import('./pages/Logs'))
const Files = lazy(() => import('./pages/Files'))
const Docker = lazy(() => import('./pages/Docker'))
const Security = lazy(() => import('./pages/Security'))
const Waf = lazy(() => import('./pages/Waf'))
const Monitoring = lazy(() => import('./pages/Monitoring'))
const Health = lazy(() => import('./pages/Health'))
const NotFound = lazy(() => import('./pages/NotFound'))

function RequireAuth({ children }: { children: ReactNode }) {
  const { me, loading } = useAuth()
  const loc = useLocation()
  if (loading) return <Loading />
  if (!me) return <Navigate to="/login" replace state={{ from: loc.pathname + loc.search }} />
  // "Require 2FA" policy: everything else stays locked until it is set up.
  if (me.must_setup_2fa && loc.pathname !== '/profile') return <Navigate to="/profile" replace />
  return children
}

function RequirePerm({ perm, children }: { perm: string; children: ReactNode }) {
  const { can } = useAuth()
  return can(perm) ? children : <NotFound />
}

export default function App() {
  return (
    <BrowserRouter>
      <I18nProvider>
      <BrandingProvider>
        <AuthProvider>
          <ToastProvider>
          <ConfirmProvider>
          <ReauthProvider>
            <Suspense fallback={<Loading />}>
              <Routes>
                <Route path="/login" element={<Login />} />
                <Route
                  element={
                    <RequireAuth>
                      <AppLayout />
                    </RequireAuth>
                  }
                >
                  <Route index element={<Dashboard />} />
                  <Route path="websites" element={<Websites />} />
                  <Route path="websites/:id" element={<SiteDetail />} />
                  <Route path="wordpress" element={<RequirePerm perm="sites.manage"><WordPress /></RequirePerm>} />
                  <Route path="wordpress/:id" element={<RequirePerm perm="sites.manage"><WordPressSite /></RequirePerm>} />
                  <Route path="wordpress/:id/settings" element={<RequirePerm perm="sites.manage"><SiteDetail /></RequirePerm>} />
                  <Route path="wordpress/remote/:id" element={<RequirePerm perm="sites.create"><WordPressRemote /></RequirePerm>} />
                  <Route path="databases" element={<Databases />} />
                  <Route path="ftp" element={<Ftp />} />
                  <Route path="mail" element={<RequirePerm perm="mail.manage"><Mail /></RequirePerm>} />
                  <Route path="backups" element={<RequirePerm perm="backups.manage"><Backups /></RequirePerm>} />
                  <Route path="cron" element={<Cron />} />
                  <Route path="terminal" element={<RequirePerm perm="terminal"><Terminal /></RequirePerm>} />
                  <Route path="apps" element={<AppStore />} />
                  <Route path="jobs" element={<Jobs />} />
                  <Route path="monitoring" element={<Monitoring />} />
                  <Route path="alerts" element={<Health view="alerts" />} />
                  <Route path="uptime" element={<Health view="uptime" />} />
                  <Route path="processes" element={<RequirePerm perm="logs.server"><Health view="processes" /></RequirePerm>} />
                  <Route path="profile" element={<Profile />} />
                  <Route path="users" element={<RequirePerm perm="users.manage"><Users /></RequirePerm>} />
                  <Route path="settings" element={<RequirePerm perm="settings.manage"><Settings /></RequirePerm>} />
                  <Route path="logs" element={<Logs />} />
                  <Route path="files" element={<RequirePerm perm="files"><Files /></RequirePerm>} />
                  <Route path="docker" element={<RequirePerm perm="docker.manage"><Docker /></RequirePerm>} />
                  <Route path="security" element={<RequirePerm perm="security.manage"><Security /></RequirePerm>} />
                  <Route path="waf" element={<RequirePerm perm="waf.manage"><Waf /></RequirePerm>} />
                  <Route path="audit" element={<Navigate to="/logs?tab=panel" replace />} />
                  <Route path="*" element={<NotFound />} />
                </Route>
              </Routes>
            </Suspense>
          </ReauthProvider>
          </ConfirmProvider>
          </ToastProvider>
        </AuthProvider>
      </BrandingProvider>
      </I18nProvider>
    </BrowserRouter>
  )
}
