import {
  Activity,
  Archive,
  BellRing,
  ChartLine,
  Cpu,
  HeartPulse,
  FolderUp,
  Newspaper,
  Clock,
  Database,
  Globe,
  LayoutDashboard,
  Mail,
  Package,
  ScrollText,
  Settings,
  SquareTerminal,
  Users,
  FolderOpen,
  Container,
  ShieldCheck,
  ShieldHalf,
} from 'lucide-react'

export type NavItem = { to: string; label: string; icon: typeof Globe; end?: boolean; perm?: string }

export const navGroups: { label?: string; items: NavItem[] }[] = [
  {
    items: [
      { to: '/', label: 'Dashboard', icon: LayoutDashboard, end: true },
      { to: '/websites', label: 'Websites', icon: Globe },
      { to: '/wordpress', label: 'WP Toolkit', icon: Newspaper, perm: 'sites.manage' },
      { to: '/databases', label: 'Databases', icon: Database },
      { to: '/ftp', label: 'FTP', icon: FolderUp },
      { to: '/mail', label: 'Mail', icon: Mail, perm: 'mail.manage' },
      { to: '/cron', label: 'Cron', icon: Clock },
      { to: '/files', label: 'Files', icon: FolderOpen, perm: 'files' },
    ],
  },
  {
    label: 'Server',
    items: [
      { to: '/apps', label: 'App Store', icon: Package },
      { to: '/backups', label: 'Backups', icon: Archive, perm: 'backups.manage' },
      { to: '/docker', label: 'Docker', icon: Container, perm: 'docker.manage' },
      { to: '/waf', label: 'WAF', icon: ShieldHalf, perm: 'waf.manage' },
      { to: '/security', label: 'Security', icon: ShieldCheck, perm: 'security.manage' },
      { to: '/terminal', label: 'Terminal', icon: SquareTerminal, perm: 'terminal' },
      { to: '/monitoring', label: 'Monitoring', icon: ChartLine },
      { to: '/jobs', label: 'Activity', icon: Activity },
      { to: '/logs', label: 'Logs', icon: ScrollText },
    ],
  },
  {
    label: 'Panel',
    items: [
      { to: '/users', label: 'Users', icon: Users, perm: 'users.manage' },
      { to: '/settings', label: 'Settings', icon: Settings, perm: 'settings.manage' },
    ],
  },
]

/** Pages opened from the dashboard overview; quick search finds them too. */
export const overviewPages: NavItem[] = [
  { to: '/alerts', label: 'Alerts', icon: BellRing },
  { to: '/uptime', label: 'Uptime checks', icon: HeartPulse },
  { to: '/processes', label: 'Processes', icon: Cpu, perm: 'logs.server' },
]
