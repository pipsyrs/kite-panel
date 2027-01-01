# Roadmap

## Done - v0.1 (foundation)
- Panel + root agent architecture with pinned TLS
- Realtime monitoring and history
- App Store with official-source recipes, upstream version/EOL checks, daily patch auto-update
- Multi-user with roles, 2FA, audit log
- Settings: name, theme colour, security entrance, IP allow-list, sessions
- Signed panel self-update with rollback; installer for Ubuntu/Debian

## Done - v0.2 (self-hosted websites)
- Single-server focus: the dashboard monitors this server; remote servers removed
- Installer installs nothing else; every service comes from the App Store and is configurable there (Nginx, PHP, MariaDB/MySQL, PostgreSQL, Redis) with start/stop/restart
- Websites on Nginx: static, PHP (per-site PHP version, FPM pool, Linux user, `open_basedir`), reverse proxy with WebSockets; aliases; WordPress/Laravel presets
- Let's Encrypt (certbot webroot) with auto-renewal, force HTTPS + HSTS
- Databases & users (MariaDB/MySQL, PostgreSQL), password reset
- Cron jobs (per site or system), run now, log files
- Web terminal (root, admin only, audited)
- Per-website access for developers and viewers

## Done - v0.3 (operations)
- Node.js, Python and Go websites as systemd services
- Files: file manager and editor
- Logs (panel, websites, SSH, system audit, software) and read-only Logs API with scoped keys
- Docker: containers, Compose projects, images, volumes, networks
- Security: UFW, SSH hardening, Fail2ban, security score
- WAF: native Nginx rules, rate limiting, block/allow lists, country blocking, auto-ban, attack map
- `VERSION` file, CHANGELOG and "What's new" in the panel

## Done - v0.4
- Config file editor with backup/validation/rollback; reload for every service
- Website traffic monitoring
- phpMyAdmin / pgAdmin web access
- Unique access URL, random owner, login captcha
- Websites in `/www/wwwroot`, App Store logos, dashboard software & websites cards

## Done - v0.5
- SFTP/FTP accounts per website
- Scheduled backups and restore (websites, databases, panel)
- Wildcard certificates through DNS (Cloudflare, DigitalOcean)
- Terminal opened in a website/folder

## Done - v0.6
- Repair: crashed services, broken website configs, panel data and program
- Full server backup and restore (websites, databases with users, panel, configs)
- 24-hour requests chart per website
- UUID identifiers for every panel record
- English / Bahasa Indonesia UI

## Done - v0.7 – v0.13 (daily work)
- Create a database with a website; automatic ports when a default port is taken
- Files: folder tabs, drag and drop, code editor with syntax colours and line numbers
- Terminal in a dialog; update terminal with a live log; changelog before updating
- Per-website Nginx config editor (tested with `nginx -t`, rolled back on failure), error pages, document root
- Server clean-up; starter pages; Docker Compose websites
- Search engine crawlers never blocked by the WAF

## Done - v0.14 – v0.20 (runtimes and backups)
- Per-website PHP/Node.js/Python/Go versions in the terminal and cron; default runtimes
- App Store shows the versions this server can install; local test server (`make dev-server`)
- Upload backups; website backups as zip or tar.gz; restore files from another host (cPanel/aaPanel); `.sql` restores
- Full restore sets the server up as it was (software, home folders, schedules, access)
- Agent pins the panel's public key; API key page with certificate pin

## Done - v0.21 – v0.26 (operations and security)
- WAF: server-side event filtering, live attack map, WAF test, permanent history in the panel database (90-day and 1-year ranges)
- Website log retention (7–366 days); nginx reloads after rotation so no logs are lost
- Monitoring and alerts (CPU, memory, disk, load, services, agent, certificates), uptime checks, process list
- Notifications by email (SMTP), Telegram and webhook
- Git deploy (https or ssh deploy key, command after pull, webhook, deploy history)
- Access & redirects tab (redirects, password protection, IP rules, PHP settings)
- Off-site backups to S3-compatible storage (S3, R2, B2, Wasabi, MinIO), encrypted
- More DNS providers for wildcard certificates (Linode, DNSimple, NS1)
- PHP extensions after install; quick search (Ctrl+K)
- Sessions list and revoke, 2FA recovery codes and policy, password confirmation before sensitive actions (every 15 minutes or once per sign-in)
- The server agent updates itself with the panel

## Done - v0.27 – v0.30
- Web server per website: Nginx, Apache (with `.htaccess`) or Caddy
- Removing software from the App Store removes its settings, data and package source too
- Your own panel name and logo; optional Google reCAPTCHA on the sign-in page
- `sudo kitepanel` server command for when the panel is down or locks you out

## Done - v0.31
- Mail server: mailboxes, forwarders, DKIM, DNS check, Let's Encrypt (Postfix, Dovecot, OpenDKIM)
- Full server backup as one compressed file; restores are exact and include mail, Compose volumes and panel data

## Done - v0.32
- **One-click WordPress / Laravel**: website, database, download, `wp-config.php`/`.env` and SSL in one step

## Done - v0.33
- WAF reports per month or year as CSV / PDF
- Copy a website (staging) with its databases
- Disk usage per website with an optional quota and alert
- Webmail (Roundcube) for the mail server
- Import from Plesk backups, with a list of what to set up by hand
- SFTP as an off-site backup target
- phpMyAdmin single sign-on from the panel
- Nginx snippets per website as a separate include

## Done - v0.34 – v0.38
- Database restores as the database's own user (v0.34); dashboard overview, monitoring history and restart button (v0.35)
- WAF with ten tabs (v0.36); Security Center: risk checks with repair, malware scanner for the whole server with quarantine, website weaknesses (v0.37)
- Freeze for 1.0 (v0.38): webmail apart from phpMyAdmin, safe database updates, key rotation, reproducible releases with an SBOM, upgrade tests, guides

## Done - v0.43
- **WordPress** menu for the WordPress websites on the server: sign-in, updates with a backup first, plugins and themes, sets, data copy, statistics

## Done - v0.44
- **WordPress** menu for websites on other servers, through a connector plugin
- **Migration from cPanel** over SSH: websites with their files and MySQL databases

## Planned - v1.0
See [V1-PLAN.md](V1-PLAN.md).

## Later
- **Export for Plesk**: a backup Plesk can restore (import from Plesk: done in v0.33)
- WAF request body inspection (optional Coraza/ModSecurity); heavy and prone to false blocks, so off by default
- OpenLiteSpeed as a web server per website (Apache and Caddy: done in v0.28)
