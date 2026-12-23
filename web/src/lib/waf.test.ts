import { describe, expect, it } from 'vitest'
import { mergeEntries, parseEntries, ruleGroups, ruleLabels } from './waf'

describe('WAF lists', () => {
  it('reads plain lines, notes and comments', () => {
    expect(parseEntries('# office\n1.2.3.4\n\n 5.6.7.0/24 , branch, second floor\r\n1.2.3.4,again')).toEqual([
      { value: '1.2.3.4', note: 'again' },
      { value: '5.6.7.0/24', note: 'branch, second floor' },
    ])
  })
  it('reads back its own export', () => {
    expect(parseEntries('"value","note"\r\n"Evil, ""Bot""","\'=SUM"\r\n"/x",""')).toEqual([
      { value: 'Evil, "Bot"', note: '=SUM' },
      { value: '/x', note: '' },
    ])
  })
  it('merges without duplicates', () => {
    expect(mergeEntries('blacklist', ['a'], [{ value: 'a', note: 'x' }, { value: 'b', note: '' }])).toEqual({ values: ['a', 'b'], notes: { 'blacklist|a': 'x' } })
  })
  it('gives every rule a map colour group', () => {
    const grouped = ruleGroups.flatMap((g) => g.rules)
    expect([...grouped].sort()).toEqual(Object.keys(ruleLabels).sort())
  })
})
