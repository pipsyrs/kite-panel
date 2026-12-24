#!/usr/bin/env node
// Upgrade test: installs a released version in a container, fills it, updates it to the current
// build and checks that everything is still there and works.
//   make dev-tarball && node scripts/upgrade-test.mjs 0.30.0 0.33.0 [--mail] [--keep] [--reuse]
// --reuse goes on with the containers an earlier run kept before it updated them.
// Needs Docker, the internet and the image of scripts/dev-server.sh. --mail also installs the
// mail server with webmail and phpMyAdmin (versions from 0.33).
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

process.removeAllListeners('warning')
process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0' // the panel's own certificate, on 127.0.0.1
const root = fileURLToPath(new URL('..', import.meta.url))
const arch = { x64: 'amd64', arm64: 'arm64' }[process.arch]
const flags = process.argv.slice(2).filter((a) => a.startsWith('--'))
const versions = process.argv.slice(2).filter((a) => !a.startsWith('--'))
if (!versions.length || versions.some((v) => !/^\d+\.\d+\.\d+$/.test(v))) {
  console.error('usage: upgrade-test.mjs <version>... [--mail] [--keep] [--reuse]')
  process.exit(2)
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const docker = (args, input) => execFileSync('docker', args, { input, encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'], maxBuffer: 64 << 20 }).trim()

class Server {
  constructor(version) {
    this.version = version
    this.name = `kp-upgrade-${version.replaceAll('.', '-')}`
    this.jar = {}
    this.failed = []
  }
  log(...a) {
    console.log(`[${this.version}]`, ...a)
  }
  sh(cmd) {
    return docker(['exec', '-i', this.name, 'bash', '-e'], cmd)
  }
  check(what, ok, detail = '') {
    this.log(ok ? 'ok  ' : 'FAIL', what, ok ? '' : detail)
    if (!ok) this.failed.push(what)
  }
  async start() {
    const old = flags.includes('--reuse') && docker(['ps', '-q', '-f', `name=^${this.name}$`])
    if (!old) docker(['run', '-d', '--name', this.name, '--hostname', 'upgrade-test', '--privileged', '--cgroupns=private', '--tmpfs', '/run', '--tmpfs', '/run/lock', '-p', '127.0.0.1::34000', 'kitepanel-dev-server:24.04'])
    for (let i = 0; i < 60; i++) {
      try {
        if (/running|degraded/.test(this.sh('systemctl is-system-running || true'))) break
      } catch {}
      await sleep(1000)
    }
    this.base = 'https://' + docker(['port', this.name, '34000']).split('\n')[0]
    if (!old) {
      docker(['exec', '-i', this.name, 'tee', '/root/old.sh'], execFileSync('git', ['-C', root, 'show', `v${this.version}:scripts/install.sh`]))
      this.sh(`KITEPANEL_VERSION=${this.version} KITEPANEL_PORT=34000 bash /root/old.sh >/root/old.log 2>&1`)
    }
    this.cred = Object.fromEntries(this.sh('cat /var/lib/kitepanel/initial-credentials').split('\n').map((l) => l.split(': ')))
  }
  async call(method, path, body) {
    const res = await fetch(this.base + path, {
      method,
      redirect: 'manual',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': this.csrf ?? '', cookie: Object.entries(this.jar).map((x) => x.join('=')).join('; ') },
      body: body && JSON.stringify(body),
    })
    for (const c of res.headers.getSetCookie()) {
      const [k, v] = c.split(';')[0].split(/=(.*)/)
      this.jar[k] = v
    }
    const text = await res.text()
    let data
    try {
      data = JSON.parse(text)
    } catch {
      data = text.slice(0, 200)
    }
    if (path.startsWith('/api/') && res.status >= 400) throw new Error(`${method} ${path}: ${res.status} ${JSON.stringify(data)}`)
    return data
  }
  async login() {
    this.jar = {}
    for (let i = 0; ; i++) {
      try {
        await this.call('GET', this.cred.entrance || '/')
        await this.call('POST', '/api/auth/login', { username: this.cred.username, password: this.cred.password })
        break
      } catch (e) {
        if (i > 20) throw e
        await sleep(1000)
      }
    }
    this.csrf = (await this.call('GET', '/api/auth/me')).csrf
  }
  /** Runs a job to its end. */
  async job(method, path, body, name = path) {
    for (let i = 0; ; i++) {
      try {
        const r = await this.call(method, path, body)
        return await this.wait(r.job?.id ?? r.id ?? r.job_id, name)
      } catch (e) {
        if (i > 10 || !/offline|not connected|is running|wait|unavailable/i.test(e.message)) throw e
        await sleep(3000)
      }
    }
  }
  async wait(id, name) {
    for (let i = 0; i < 900; i++) {
      const r = await this.call('GET', '/api/jobs/' + id)
      const j = r.job ?? r
      if (j.status === 'success') return j
      if (['failed', 'canceled'].includes(j.status)) throw new Error(`${name}: ${j.error}\n${String(r.log ?? j.log ?? '').slice(-1500)}`)
      await sleep(1000)
    }
    throw new Error(name + ': timed out')
  }
  /** Old agents wait up to a minute before they connect again. */
  async online() {
    for (let i = 0; i < 90; i++) {
      if ((await this.call('GET', '/api/system/info')).agent_version) return
      await sleep(1000)
    }
  }
  async idle() {
    await this.online()
    for (let i = 0; i < 300; i++) {
      const r = await this.call('GET', '/api/jobs?limit=50')
      if (!(r.items ?? r.jobs ?? r).some((j) => ['queued', 'running'].includes(j.status))) return
      await sleep(1000)
    }
  }
  async app(app, version = 'latest', options = []) {
    const apps = (await this.call('GET', '/api/server')).apps ?? []
    if (apps.some((a) => a.id === app)) return
    this.log('install', app, version)
    return this.job('POST', '/api/apps/action', { action: 'install', app, version, options }, 'install ' + app)
  }
  page(host, path = '/') {
    return this.sh(`curl -sk -o - -w ' %{http_code}' --max-time 10 -H 'Host: ${host}' 'http://127.0.0.1${path}' || true`)
  }

  async fill(mail) {
    await this.app('nginx', 'stable')
    await this.app('php', '8.4', mail ? ['mysql', 'mbstring', 'xml', 'intl', 'sqlite3', 'curl', 'zip', 'gd'] : ['mysql', 'mbstring', 'xml'])
    await this.app('mariadb', '11.4')
    if (!(await this.call('GET', '/api/sites')).length)
      await this.job('POST', '/api/sites', { domain: 'shop.test', aliases: ['www.shop.test'], type: 'php', php_version: '8.4', enabled: true, upload_mb: 64, note: 'before' }, 'create website')
    const site = (await this.call('GET', '/api/sites')).find((s) => s.domain === 'shop.test')
    if (!JSON.stringify(await this.call('GET', '/api/databases')).includes('shop'))
      await this.job('POST', '/api/databases', { engine: 'mysql', name: 'shop', username: 'shop', password: 'Upgrade-Test-1234', site_id: site.id }, 'create database')
    this.docroot = this.sh('d=/www/wwwroot/shop.test/public; [ -d $d ] || d=/www/wwwroot/shop.test; echo $d')
    this.sh(`cat > ${this.docroot}/index.php <<'P'
<?php $d = new mysqli('localhost', 'shop', 'Upgrade-Test-1234', 'shop'); $r = $d->query('SELECT v FROM t')->fetch_row(); echo 'php ', $r[0];
P
rm -f ${this.docroot}/index.html; $(command -v mariadb || command -v mysql) shop -e "CREATE TABLE IF NOT EXISTS t(v TEXT); INSERT INTO t VALUES('works')"`)
    if (!(await this.call('GET', '/api/crons')).length)
      await this.call('POST', '/api/crons', { name: 'mark', site_id: site.id, schedule: '* * * * *', command: 'date > $HOME/cron-mark', enabled: true })
    await this.call('PUT', '/api/settings', { panel_name: 'Upgraded' }).catch(() => {})
    await this.job('POST', '/api/backups', { kind: 'site', target_id: site.id }, 'website backup')
    if (mail) {
      await this.app('phpmyadmin')
      await this.app('mailserver')
      await this.app('roundcube')
      await this.job('POST', '/api/dbtools', { port: 888 }, 'publish tools').catch(async (e) => {
        // Versions before 0.38 cannot create the database of Roundcube 1.7.
        this.log('note', e.message.split('\n')[0])
        this.sh('runuser -u kptools -- php8.4 /opt/kitepanel/apps/roundcube/bin/initdb.sh --dir=/opt/kitepanel/apps/roundcube/SQL --update')
        await this.job('POST', '/api/dbtools', { port: 888 }, 'publish tools')
      })
    }
    await this.idle()
  }
  async state() {
    const pick = (l, ...k) => l.map((x) => Object.fromEntries(k.map((n) => [n, x[n]]))).sort((a, b) => JSON.stringify(a).localeCompare(JSON.stringify(b)))
    const dbs = await this.call('GET', '/api/databases')
    return JSON.stringify({
      sites: pick(await this.call('GET', '/api/sites'), 'id', 'domain', 'aliases', 'type', 'php_version', 'note', 'status', 'sys_user'),
      databases: pick(dbs.items ?? dbs.databases ?? dbs, 'id', 'name', 'username', 'status'),
      crons: pick(await this.call('GET', '/api/crons'), 'id', 'name', 'schedule', 'command', 'enabled'),
      page: this.page('shop.test'),
    })
  }
  tools() {
    const conf = '/etc/nginx/conf.d/kitepanel-tools.conf'
    const secret = this.sh(`grep -oE 'location \\^~ /[^/]+/webmail/' ${conf} | cut -d/ -f2`)
    const get = (p) => this.sh(`curl -skL -o - -w ' %{http_code}' --max-time 15 -c /tmp/jar -b /tmp/jar https://127.0.0.1:888/${secret}/${p}/ | tail -c 60000; rm -f /tmp/jar`)
    return { webmail: get('webmail'), pma: get('phpmyadmin') }
  }
  async run(mail) {
    await this.start()
    await this.login()
    await this.fill(mail)
    const before = await this.state()
    this.check('works before the update', before.includes('php works 200'), before)
    if (mail) this.sh('echo keep > /var/lib/kitepanel-tools/roundcube/temp/keep')

    // First as the panel's own update does it: with a database that cannot be updated, the
    // panel must come back in the old version.
    docker(['cp', `${root}dist-dev/kitepanel_linux_${arch}.tar.gz`, this.name + ':/root/new.tar.gz'])
    docker(['cp', `${root}scripts/install.sh`, this.name + ':/root/new.sh'])
    const panel = '/opt/kitepanel/panel/kitepanel'
    const asPanel = `runuser -u kitepanel --`
    this.sh(`mkdir -p /root/new && tar -C /root/new -xzf /root/new.tar.gz
systemctl stop kitepanel
mv ${panel} ${panel}.bak; install -o kitepanel -g kitepanel -m 0755 /root/new/kitepanel ${panel}`)
    const last = this.sh(`command -v sqlite3 >/dev/null || (apt-get update -qq && apt-get install -y -qq sqlite3) >/dev/null 2>&1; sqlite3 /var/lib/kitepanel/kitepanel.db "SELECT COUNT(*) FROM sqlite_master WHERE name='security_history'"`)
    if (last === '0') {
      this.sh(`sqlite3 /var/lib/kitepanel/kitepanel.db "CREATE TABLE security_history(x)"; chown -R kitepanel:kitepanel /var/lib/kitepanel; systemctl start kitepanel; sleep 9`)
      this.check('a failed database update goes back to the old version', this.sh(`${asPanel} ${panel} version`) === this.version, this.sh('journalctl -u kitepanel -n 15 --no-pager'))
      await this.login()
      this.check('nothing lost after going back', (await this.state()) === before)
      this.sh('systemctl stop kitepanel; sqlite3 /var/lib/kitepanel/kitepanel.db "DROP TABLE security_history"; chown -R kitepanel:kitepanel /var/lib/kitepanel')
    }

    // The panel is replaced after the agent, or alone: it must work with the other one's version.
    this.sh(`cp ${panel} /root/old-panel; install -o kitepanel -g kitepanel -m 0755 /root/new/kitepanel ${panel}; systemctl restart kitepanel`)
    await this.login()
    await sleep(6000)
    await this.idle()
    this.check('new panel works with the old agent', (await this.state()) === before)
    const logs = await this.call('GET', '/api/logs/sites/shop.test/access').catch((e) => e.message)
    this.check('logs can be read through the old agent', (logs.entries ?? []).length > 0, JSON.stringify(logs).slice(0, 300))

    this.sh(`systemctl stop kitepanel; install -o kitepanel -g kitepanel -m 0755 /root/old-panel ${panel}; systemctl start kitepanel`)
    this.log('update')
    const updated = Date.now() / 1000
    this.sh('KITEPANEL_TARBALL=/root/new.tar.gz bash /root/new.sh >/root/new.log 2>&1')
    await this.login()
    await sleep(8000)
    await this.idle()
    const after = await this.state()
    this.check('new version runs', !this.sh(`${asPanel} ${panel} version`).startsWith(this.version))
    this.check('websites, databases, cron jobs and pages are the same', after === before, `\n${before}\n${after}`)
    const sites = await this.call('GET', '/api/sites')
    const db = await this.call('GET', '/api/databases')
    const keep = ['domain', 'aliases', 'type', 'php_version', 'enabled', 'upload_mb', 'force_https']
    await this.job('PUT', '/api/sites/' + sites[0].id, { ...Object.fromEntries(keep.map((k) => [k, sites[0][k]])), note: 'after' }, 'edit website')
    this.check('website can be changed', this.page('shop.test').includes('php works 200'))
    this.check('stored database password opens', JSON.stringify(await this.call('GET', `/api/databases/${(db.items ?? db.databases ?? db)[0].id}/password`)).includes('Upgrade-Test-1234'))
    const backups = await this.call('GET', '/api/backups')
    const b = (backups.items ?? backups.backups ?? backups).find((x) => x.kind === 'site')
    this.sh(`echo broken > ${this.docroot}/index.php`)
    await this.job('POST', '/api/backups/restore', { kind: 'site', target_id: sites[0].id, file: b.file }, 'restore')
    this.check('old backup restores', this.page('shop.test').includes('php works 200'), this.page('shop.test'))
    await sleep(65_000 - (Date.now() % 60_000)) // cron starts its jobs up to 2 s into the minute
    this.check('cron job runs', this.sh(`find /home /www -name cron-mark -mmin -1.5 2>/dev/null | head -1`) !== '')
    if (mail) {
      const t = this.tools()
      this.check('webmail opens', /200$/.test(t.webmail) && /rcmloginuser/.test(t.webmail), t.webmail.slice(-300))
      this.check('phpMyAdmin opens', /200$/.test(t.pma) && /pma_username/.test(t.pma), t.pma.slice(-300))
      this.check('webmail runs as its own user', this.sh('stat -c %U /var/lib/kitepanel-tools/roundcube /var/lib/kitepanel-tools/roundcube/temp/keep /var/lib/kitepanel-tools/roundcube/roundcube.db /var/lib/kitepanel-tools/phpmyadmin | tr "\\n" " "').trim() === 'kpmail kpmail kpmail kptools')
      this.check('the two cannot read each other', this.sh('runuser -u kpmail -- ls /var/lib/kitepanel-tools/phpmyadmin/sessions 2>&1 | grep -c denied; runuser -u kptools -- ls /var/lib/kitepanel-tools/roundcube 2>&1 | grep -c denied').replace(/\s/g, '') === '11')
    }
    this.check('key change', /New encryption key/.test(this.sh('KP_YES=1 kitepanel rotate-key 2>&1')))
    await this.login()
    this.check('same after the key change', (await this.state()).includes('php works 200'))
    if (last === '0') {
      const now = await this.state()
      this.sh('KP_YES=1 kitepanel rollback')
      await this.login()
      this.check('roll back to the old version', this.sh(`${asPanel} ${panel} version`) === this.version && (await this.state()) === now)
      this.sh('KITEPANEL_TARBALL=/root/new.tar.gz bash /root/new.sh >/root/new.log 2>&1')
      await this.login()
      await sleep(5000)
      await this.idle()
      this.check('and update again', (await this.state()) === now)
    }
    const failed = (await this.call('GET', '/api/jobs?limit=100&status=failed'))
    const bad = (failed.items ?? failed.jobs ?? failed).filter((j) => j.status === 'failed' && j.created_at >= updated)
    this.check('no failed tasks since the update', bad.length === 0, bad.map((j) => `${j.title}: ${j.error}`).join('\n'))
    const errors = this.sh(`journalctl -u kitepanel -u kite-agent --no-pager | grep -E 'level=ERROR|panic' | grep -v 'database update failed' | tail -5 || true`)
    this.check('no errors in the log', errors === '', errors)
  }
}

let bad = 0
await Promise.all(
  versions.map(async (v) => {
    const s = new Server(v)
    try {
      await s.run(flags.includes('--mail') && v >= '0.33')
    } catch (e) {
      s.log('FAIL', e.message, String(e.stderr ?? '').slice(-800))
      s.failed.push('stopped')
    }
    s.log(s.failed.length ? `${s.failed.length} failed` : 'passed')
    bad += s.failed.length
    if (!flags.includes('--keep')) docker(['rm', '-f', '-v', s.name])
  }),
)
process.exit(bad ? 1 : 0)
