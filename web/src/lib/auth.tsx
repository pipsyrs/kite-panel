import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react'
import { api, ApiError, setCsrf, setUnauthorizedHandler, setUnreachableHandler } from './api'
import { realtime } from './realtime'
import { applyThemeMode } from './theme'
import type { Me } from './types'

interface AuthState {
  me: Me | null
  loading: boolean
  refresh: () => Promise<Me | null>
  logout: () => Promise<void>
  can: (perm: string) => boolean
}

const AuthContext = createContext<AuthState | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null)
  const [loading, setLoading] = useState(true)

  const refresh = useCallback(async () => {
    try {
      const m = await api.get<Me>('/auth/me')
      setCsrf(m.csrf)
      setMe(m)
      applyThemeMode(m.user.theme)
      if (m.must_setup_2fa) realtime.stop()
      else realtime.start()
      return m
    } catch (e) {
      // Signed out only when the panel says so: a restart or a lost connection keeps the open page.
      if (e instanceof ApiError && e.status === 401) {
        setMe(null)
        realtime.stop()
      }
      return null
    } finally {
      setLoading(false)
    }
  }, [])

  const logout = useCallback(async () => {
    await api.post('/auth/logout').catch(() => undefined)
    realtime.stop()
    setCsrf('')
    setMe(null)
  }, [])

  useEffect(() => {
    setUnauthorizedHandler(() => {
      realtime.stop()
      setMe(null)
    })
    setUnreachableHandler(() => void realtime.check())
    realtime.onExpired = () => void refresh() // shows the sign-in page
    refresh()
  }, [refresh])

  const can = useCallback((perm: string) => !!me?.permissions.includes(perm), [me])

  return <AuthContext.Provider value={{ me, loading, refresh, logout, can }}>{children}</AuthContext.Provider>
}

export function useAuth() {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth outside AuthProvider')
  return ctx
}
