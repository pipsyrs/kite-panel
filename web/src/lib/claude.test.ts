import { expect, it } from 'vitest'
import { claudeCommand, claudeInstallLink, claudeStatus } from './claude'

const conn = (last_used_at: number | null, expires_at: number | null = null) => ({ last_used_at, expires_at })

it('shows the best state of all connections', () => {
  expect(claudeStatus([], 100)).toBe('none')
  expect(claudeStatus([conn(null)], 100)).toBe('waiting')
  expect(claudeStatus([conn(50, 99)], 100)).toBe('expired')
  expect(claudeStatus([conn(50, 99), conn(null), conn(60, 200)], 100)).toBe('connected')
})

it('builds a command with a valid server name', () => {
  expect(claudeCommand('https://[2001:db8::1]:7800/mcp', 'kpm_x', '[2001:db8::1]')).toBe(
    'claude mcp add --transport http --scope user kitepanel-2001-db8-1 https://[2001:db8::1]:7800/mcp --header "Authorization: Bearer kpm_x"',
  )
})

it('fills in the claude.ai dialog', () => {
  expect(claudeInstallLink('https://panel.example.com/mcp', 'panel.example.com')).toBe(
    'https://claude.ai/customize/connectors?modal=add-custom-connector&connectorName=KitePanel%20panel.example.com&connectorUrl=https%3A%2F%2Fpanel.example.com%2Fmcp',
  )
})
