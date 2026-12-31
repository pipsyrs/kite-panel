<p align="center"><img src="docs/logo.png" width="96" alt="KitePanel logo"></p>
<h1 align="center">KitePanel</h1>
<p align="center">A free, open-source control panel for running websites on your own Ubuntu or Debian server.</p>

KitePanel lets you manage **one Linux server** from your browser: websites, SSL, databases, mail, files,
backups, firewall and monitoring. It is a lightweight alternative to aaPanel, and the panel itself never
runs as root.

> [!WARNING]
> KitePanel is still young (0.x). Try it on a **fresh, empty server** first and keep your own backups.
> Do not install it next to existing websites or another control panel: it changes Nginx, PHP, database
> and firewall settings.

**Contents:** [Install](#install) · [Features](#features) · [Update](#update) · [Locked out?](#locked-out-or-panel-down) · [Files and ports](#files-and-ports) · [How it works](#how-it-works) · [Development](#development)

## Install

**You need:** Ubuntu 22.04, 24.04 or 26.04, or Debian 12 or 13 · amd64 or arm64 · root or `sudo` access ·
1 CPU and 1 GB of memory is enough to try it.

**1. Run the installer** on the server:

```bash
curl -fsSL https://raw.githubusercontent.com/pipsyrs/kite-panel/main/scripts/install.sh | sudo bash
```

The panel gets a random port. To choose one, use `sudo KITEPANEL_PORT=8443 bash` at the end instead.

**2. Save the login details** it prints. The secret path in the URL is required to reach the panel:

```
Panel URL:  https://203.0.113.10:41234/Ab3dEf7hJk
Username:   kpa2b3c4
Password:   ********
```

**3. Open the ports** in your cloud provider's firewall: the panel port, 80, 443 and SSH
([all ports](#files-and-ports)). If UFW is active, the installer opens the panel port there for you.

**4. Log in.** The browser warns about the self-signed certificate; this is expected, so accept it.

**5. Secure your account.** In **Profile**, change the password, turn on two-factor authentication and
save the recovery codes. Then delete the file with the first login details:

```bash
sudo rm /var/lib/kitepanel/initial-credentials
```

**6. Install software** from the **App Store**; nothing is installed by default. A typical start is
Nginx, PHP, MariaDB or MySQL, and Certbot (free SSL).

**7. Add a website.** Point the domain's DNS **A record** to your server, open **Websites → Add website**,
then request the SSL certificate once the DNS change is live.

## Features

| Area | What you get |
|---|---|
| **Websites** | PHP, Laravel (installed in one step), static HTML, reverse proxy, and Node.js, Python or Go apps. Each has its own Linux user and logs. PHP and static sites can use Nginx, Apache (`.htaccess`) or Caddy. |
| **WP Toolkit** | WordPress installed in one step, and all WordPress websites in one list: sign-in with one click, updates with a backup first, plugins and themes, sets, copying data between websites, statistics; also WordPress websites on other servers |
| **Website settings** | Redirects, password protection, maintenance mode, error pages, PHP limits, Nginx snippets and config editor, traffic statistics, disk usage with an optional quota, copies for staging |
| **Git deploy** | GitHub, GitLab, Gitea or any Git host, with a command after each pull and a webhook on push |
| **SSL** | Let's Encrypt with automatic renewal, force HTTPS, HSTS, and wildcards through DNS (Cloudflare, DigitalOcean, Linode, DNSimple, NS1) |
| **Databases** | MariaDB, MySQL and PostgreSQL, with phpMyAdmin (single sign-on) and pgAdmin in one click |
| **Files and FTP** | File manager and editor, zip and tar.gz, SFTP and FTP/FTPS accounts locked to a website's folder |
| **Mail** | Mailboxes with size limits, forwarders, catch-all, DKIM, a DNS check and Roundcube webmail |
| **Backups** | Websites, databases, the panel or the whole server; manual or scheduled; full or partial restore; encrypted copies to S3-compatible storage or SFTP; import from Plesk and cPanel |
| **Monitoring** | Live charts and zoomable history (load, CPU, memory, disk, network, swap), a dashboard overview you arrange yourself, uptime checks, processes, and alerts by email, Telegram or webhook |
| **WAF** | Blocks SQL injection, XSS, path traversal, command execution, scanners, bad and fake bots; custom rules with several conditions, rules per country, traffic limits per address, IP/user agent/URL lists, automatic bans, CDN support, simulated attacks, attack map, monthly/yearly CSV and PDF reports |
| **Security Center** | Security score with trend, hourly risk checks with one-click repair, malware scanner for the whole server with quarantine (ClamAV optional), known vulnerabilities of WordPress and Composer packages (opt-in) |
| **Server security** | UFW, SSH hardening and Fail2ban. The SSH and panel ports always stay reachable. |
| **Login security** | Secret URL, two-factor login, captcha, throttling, IP allow-list, session list, audit log |
| **Users** | Owner, admin, developer (only their own websites) and viewer (read-only) |
| **Docker** | Containers, Compose projects, images, volumes and networks |
| **Tools** | Web terminal, cron jobs, logs with CSV export and a read-only API, config editor with automatic undo, one-click repair, disk clean-up |
| **Interface** | English and Bahasa Indonesia, dark and light themes, your own name and logo, quick search (Ctrl+K) |

**App Store:** Nginx, Apache, OpenLiteSpeed, Caddy, PHP 8.0–8.6 side by side, MariaDB, MySQL, PostgreSQL,
Redis, Memcached, Node.js, Python, Go, Composer, phpMyAdmin, pgAdmin, Docker, Supervisor, Certbot, Fail2ban,
UFW, Pure-FTPd, a mail server and Roundcube. Software comes from official sources only, with pinned repository keys,
SHA-256 checks, end-of-life dates and optional automatic security updates.

## Update

Click the version number in the panel, then **Check for updates**. Updates are signed and checked before
they are installed. Use **Roll back** to return to the previous version. If the database cannot be updated, the
panel returns to the previous version by itself. Versions before 0.30.0 are end of life; see the
[upgrade notes](docs/UPGRADE.md#end-of-life-versions-before-0300).

## Locked out or panel down?

Log in with SSH and run `sudo kitepanel` (short: `sudo kp`) for a menu, or use a command directly:

| `sudo kitepanel ...` | What it does |
|---|---|
| `info` | shows the panel URL, port, secret path and users |
| `status` | checks services, panel port, UFW, disk and memory |
| `start`, `stop`, `restart` | controls the panel and agent; add `panel` or `agent` for only one |
| `logs [panel\|agent] [-f]` | shows the last log lines; `-f` follows them |
| `users` | lists the panel users |
| `reset-password USERNAME` | prints a new password and turns off two-factor login |
| `2fa-off USERNAME` | turns off two-factor login |
| `enable-user USERNAME` | re-activates a disabled user |
| `entrance [show\|new\|off]` | shows, renews or removes the secret path |
| `ip-allow-off` | clears the IP allow-list |
| `recaptcha-off` | turns off reCAPTCHA on the sign-in page |
| `port NUMBER` | moves the panel to another port |
| `update [X.Y.Z]` | updates or repairs the panel; your data is kept |
| `rollback` | returns to the version before the last update |
| `restore FILE` | restores panel data from a panel or full server backup |
| `rotate-key` | encrypts all stored passwords and tokens with a new key |

Put `KP_YES=1` after `sudo` to skip the confirmation questions. If the command is missing (older installs):

```bash
sudo -u kitepanel /opt/kitepanel/panel/kitepanel reset-password USERNAME -data /var/lib/kitepanel
```

## Files and ports

| Path | Contents |
|---|---|
| `/www/wwwroot/<domain>` | website files |
| `/var/lib/kitepanel` | panel data: database, settings, keys |
| `/etc/kitepanel/env` | panel address and data folder |
| `/opt/kitepanel` | panel and agent programs |

| Port | Needed for |
|---|---|
| printed by the installer | the panel |
| 80, 443 | websites |
| 22, or your own SSH port | SSH and SFTP |
| 888 | phpMyAdmin, pgAdmin and webmail, only if published |
| 21, 39000–39999 | FTP, only with Pure-FTPd |
| 25, 465, 587, 993 | mail, only with the mail server; sending also needs **outgoing** port 25 |

## How it works

```
Browser ──HTTPS──► kitepanel (own user, SQLite) ──local WSS──► kite-agent (root) ──► Nginx, PHP, databases, ...
```

The panel sends the agent structured requests, not shell commands. The agent checks each request again and
uses its own built-in install steps and config templates. Configs are tested before use and undone if the
test fails. Two exceptions, on purpose: the **Terminal** and **system cron jobs** run commands from an owner
or admin as root. Both need the right permission and are recorded in the audit log.

## Development

You need Go 1.26+ and Node.js 22+. Built with Go, SQLite, React, Vite and Tailwind.

| Command | What it does |
|---|---|
| `make test` | Go vet and tests, TypeScript check, web tests |
| `make build` | builds the panel and agent into `bin/` |
| `make dev-server` | real test server in a local Ubuntu container (needs Docker); prints the URL and login |
| `make dev-server-update` | reinstalls your current code there and keeps the data |
| `make dev-server-down` | removes that server and its data |
| `node scripts/upgrade-test.mjs 0.33.0` | updates a server with an old version to your current code (after `make dev-tarball`) |

The test server uses 127.0.0.1 ports 34000 (panel), 8080 and 8443 (websites) and 8888 (database tools).
To open a test website, add `127.0.0.1 test.local` to `/etc/hosts`. Let's Encrypt does not work there, and
the container is `--privileged`, so use it only for local testing. More actions:
`scripts/dev-server.sh info | shell | logs | stop | start`.

<details>
<summary><b>Dry run without Docker</b> (the agent only prints its commands)</summary>

1. Run `make dev-panel` (https://127.0.0.1:7800) and, in a second terminal, `make dev-web` (http://localhost:5173).
2. Connect the agent once, with the token and fingerprint printed by the first command:

   ```bash
   go run ./cmd/kitepanel add-server dev -data ./.dev-data
   go run ./cmd/kite-agent enroll --url https://127.0.0.1:7800 --token <token> --fingerprint <fp> --config ./.dev-data/agent.json
   ```

3. Run `make dev-agent`.

</details>

<details>
<summary><b>Make a release</b></summary>

1. Once, create a signing key. Keep it secret and never commit it (`.kite-panel/` is in `.gitignore`):

   ```bash
   mkdir -p -m 700 .kite-panel
   openssl genpkey -algorithm ed25519 -out .kite-panel/release-key.pem
   ```

2. Update [`VERSION`](VERSION) and add a dated section to [`CHANGELOG.md`](CHANGELOG.md); a test checks that they match.
   Use MAJOR for changes that may need manual steps, MINOR for features and PATCH for fixes.
3. Build and sign:

   ```bash
   PUB=$(openssl pkey -in .kite-panel/release-key.pem -pubout -outform DER | tail -c 32 | base64)
   make release PUBKEY=$PUB
   scripts/sign-release.sh .kite-panel/release-key.pem dist/kitepanel_linux_*.tar.gz
   ```

4. Create a GitHub release tagged `v<version>` and upload `dist/*.tar.gz`, `*.sig`, `*.sha256`
   and `kitepanel_sbom.cdx.json` (what is inside). The same commit, Go and Node.js version give the same files.

</details>

<details>
<summary><b>Project layout</b></summary>

| Path | Purpose |
|---|---|
| `cmd/kitepanel`, `cmd/kite-agent` | the two programs |
| `internal/api` | HTTP API, WebSockets, middleware |
| `internal/hub` | agent connections, jobs, live updates |
| `internal/agent` | everything that runs on the server as root |
| `internal/catalog` | App Store list and install steps |
| `internal/spec` | request formats and checks shared by panel and agent |
| `internal/store` | SQLite storage and migrations |
| `web/` | frontend |

</details>

## More

**Guides:** [User guide](docs/USER-GUIDE.md) · [Panduan (Bahasa Indonesia)](docs/PANDUAN.md) ·
[Admin guide](docs/ADMIN-GUIDE.md) · [Upgrade notes](docs/UPGRADE.md) · [Logs API](docs/LOGS-API.md) · [Claude (MCP)](docs/MCP.md)

[Changelog](CHANGELOG.md) · [Roadmap](docs/ROADMAP.md) · [Report a security problem](SECURITY.md) · [MIT License](LICENSE)

Third-party data: IP-to-country data by [DB-IP](https://db-ip.com) (CC BY 4.0). World map from
[Natural Earth](https://www.naturalearthdata.com) (public domain) via [world-atlas](https://github.com/topojson/world-atlas) (ISC).
