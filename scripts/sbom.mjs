#!/usr/bin/env node
// Prints a CycloneDX list of everything built into a release: the Go modules in the binaries
// and the npm packages of the web interface.
//   node scripts/sbom.mjs dist/amd64/kitepanel dist/amd64/kite-agent-linux-amd64
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'

const root = new URL('..', import.meta.url)
const parts = new Map()
const add = (purl, name, version, extra = {}) => parts.set(purl, { type: 'library', 'bom-ref': purl, name, version, purl, ...extra })

const bins = process.argv.slice(2)
if (!bins.length) {
  console.error('usage: sbom.mjs <go binary>...')
  process.exit(2)
}
for (const bin of bins) {
  const info = execFileSync('go', ['version', '-m', bin], { encoding: 'utf8' })
  const go = info.match(/: go(\S+)/)?.[1]
  if (!go) throw new Error(`${bin}: not a Go binary`)
  add(`pkg:golang/stdlib@${go}`, 'stdlib', go)
  for (const [, name, version] of info.matchAll(/^\tdep\t(\S+)\t(\S+)/gm)) add(`pkg:golang/${name}@${version}`, name, version)
}

const lock = JSON.parse(readFileSync(new URL('web/package-lock.json', root), 'utf8'))
for (const [path, p] of Object.entries(lock.packages)) {
  if (!path || p.dev || p.optional || p.devOptional) continue
  const name = path.slice(path.lastIndexOf('node_modules/') + 13)
  add(`pkg:npm/${name.replace('@', '%40')}@${p.version}`, name, p.version, p.license ? { licenses: [{ expression: p.license }] } : {})
}

const version = readFileSync(new URL('VERSION', root), 'utf8').trim()
console.log(
  JSON.stringify(
    {
      bomFormat: 'CycloneDX',
      specVersion: '1.6',
      version: 1,
      metadata: { component: { type: 'application', name: 'kitepanel', version, 'bom-ref': 'kitepanel' } },
      components: [...parts.values()].sort((a, b) => (a.purl < b.purl ? -1 : 1)),
    },
    null,
    2,
  ),
)
