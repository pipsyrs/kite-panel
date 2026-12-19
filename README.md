<p align="center"><img src="docs/logo.png" width="96" alt="KitePanel logo"></p>
<h1 align="center">KitePanel</h1>
<p align="center">A free, open-source control panel for running websites on your own Ubuntu or Debian server.</p>

---

> [!WARNING]
> **Test KitePanel on your own test server first.**
> KitePanel is still young (version 0.x). Before you use it on a server that runs real websites,
> install it on a **fresh, empty test server** that you own (a cheap VPS or a virtual machine),
> try the things you need (websites, SSL, databases, backups) and check that everything works.
> Do not install it on a server that already hosts websites or another control panel: it changes
> Nginx, PHP, database and firewall settings. Always keep your own backups.

## What is KitePanel?

KitePanel lets you manage a Linux server from your browser instead of the command line.
You install it on the same server that hosts your websites. From the panel you can:

- install software (Nginx, PHP, MariaDB/MySQL, PostgreSQL, Redis, Node.js, Docker, …) from its official sources,
- add websites and get free SSL certificates,
- create databases, mailboxes, FTP/SFTP accounts and cron jobs,
- manage files, backups, the firewall and a web application firewall (WAF),
- watch CPU, memory, disk and traffic in real time.

It is a lightweight alternative to aaPanel for **one server**. The panel itself never runs as root:
a small helper program (`kite-agent`) does the work that needs root, and it only accepts checked requests.

## Requirements

- A server with **Ubuntu 22.04, 24.04 or 26.04**, or **Debian 12 or 13**
- **amd64** (x86_64) or **arm64** processor
- **root** access (or a user that can run `sudo`)
- A fresh server is strongly recommended (see the warning above)

## Install, step by step

### Step 1: Get a test server

Create a new, empty server at your cloud provider (or a virtual machine at home) with one of the
supported systems above. 1 CPU and 1 GB of memory is enough to try it.

### Step 2: Connect to the server

From your computer, open a terminal and log in with SSH:

```bash
ssh root@YOUR_SERVER_IP
```

### Step 3: Run the installer

Copy and paste this single command:

```bash
curl -fsSL https://raw.githubusercontent.com/pipsyrs/kite-panel/main/scripts/install.sh | sudo bash
```

It downloads the latest release, checks its checksum and installs the panel and its agent.
It does **not** install a web server or a database yet; you choose those later in the panel.

To use a fixed panel port instead of a random one, run it like this:
`curl -fsSL https://raw.githubusercontent.com/pipsyrs/kite-panel/main/scripts/install.sh | sudo KITEPANEL_PORT=8443 bash`

### Step 4: Write down your login details

When the installer finishes, it prints something like this:

```
  Panel URL:  https://203.0.113.10:41234/Ab3dEf7hJk
  Username:   kpa2b3c4
  Password:   ********
```

Save these details somewhere safe. The URL contains a random port and a secret path: without the
secret path the panel cannot be found. The same details are stored in
`/var/lib/kitepanel/initial-credentials` until you delete that file.

### Step 5: Open the ports in your cloud firewall

If your cloud provider has its own firewall (security group), allow these ports:

| Port | Used for |
|------|----------|
| the panel port (printed by the installer) | KitePanel |
| 80 and 443 | your websites |
| your SSH port (22 by default) | SSH and SFTP accounts |
| 888 (only if you publish it) | phpMyAdmin / pgAdmin |
| 21 and 39000-39999 (only if Pure-FTPd is installed) | FTP / FTPS |
| 25, 465, 587 and 993 (only if the mail server is installed) | mail; sending also needs **outgoing** port 25 |

If UFW is active on the server, the installer opens the panel port for you.

### Step 6: Log in

1. Open the **Panel URL** in your browser.
2. Your browser warns that the certificate is not trusted. This is expected: the panel uses a
   self-signed certificate. Accept it to continue.
3. Log in with the username and password from step 4.

### Step 7: Secure your account

1. Open **Profile** and choose **Change password**.
2. On the same page, turn on **Two-factor authentication** (an app such as Google Authenticator or Aegis).
   Save the **recovery codes** it shows: each one signs you in once if you lose your phone.
3. Delete the file with the first login details:

   ```bash
   sudo rm /var/lib/kitepanel/initial-credentials
   ```

### Step 8: Install your software

Nothing is installed by default. Open the **App Store** (or follow the checklist on the Dashboard) and
install what you need, for example:

1. **Nginx** (web server)
2. **PHP** (one or more versions)
3. **MariaDB** or **MySQL** (databases)
4. **Certbot** (free SSL certificates)

You can change their settings later under **Manage → Configure**.

### Step 9: Add your first website

1. Point your domain's DNS **A record** to your server's IP address.
2. Open **Websites → Add website** and enter the domain.
3. Choose the type: PHP, WordPress, Laravel, static HTML, or a reverse proxy to an app. PHP and static
   websites can also choose their web server: Nginx, Apache or Caddy (install them in the App Store first).
4. Open the website and request a free SSL certificate. This works only after the DNS change from
   step 1 is live.

Done. Test everything you need on this test server before you move on to a real server.

## Updating KitePanel

Click the version number in the panel, then **Check for updates**. Updates are downloaded from the
signed GitHub releases and checked before they are installed. If something goes wrong, use
**Roll back** to return to the previous version. The *What's new* list shows what changed.

## When the panel is down or you are locked out

Log in to the server with SSH and use the `kitepanel` server command (short name: `kp`). Run it
without arguments for a menu:

```bash
sudo kitepanel
```

| Command | What it does |
|---------|--------------|
| `sudo kitepanel info` | panel URL, port, entrance path and users |
| `sudo kitepanel status` | checks the services, the panel port, UFW, disk and memory |
| `sudo kitepanel restart` | restarts the panel and the agent (also `start`, `stop`; add `panel` or `agent` for one) |
| `sudo kitepanel logs [panel\|agent] [-f]` | the last log lines (`-f` follows them) |
| `sudo kitepanel reset-password USERNAME` | prints a new random password (and turns off 2FA for that user) |
| `sudo kitepanel 2fa-off USERNAME` | turns off two-factor sign-in, e.g. after losing your phone and recovery codes |
| `sudo kitepanel enable-user USERNAME` | re-activates a disabled user |
| `sudo kitepanel users` | lists the panel users |
| `sudo kitepanel entrance [show\|new\|off]` | shows, renews or removes the secret entrance path |
| `sudo kitepanel ip-allow-off` | clears the IP allow-list, when your IP address changed |
| `sudo kitepanel recaptcha-off` | turns off reCAPTCHA on the sign-in page |
| `sudo kitepanel port NUMBER` | moves the panel to another port (UFW and the agent follow) |
| `sudo kitepanel rollback` | goes back to the version before the last update |
| `sudo kitepanel update [X.Y.Z]` | reinstalls or updates with the installer, which also repairs damaged files; your data is kept |
| `sudo kitepanel restore FILE` | restores the panel data from a panel or full server backup |

Commands that change a setting restart the panel for you. Add `KP_YES=1` before the command to skip
the confirmation questions. The agent installs the command in `/usr/local/bin` and keeps it up to date.

If the command is missing (an older install), reset a password with the panel program itself:

```bash
sudo -u kitepanel /opt/kitepanel/panel/kitepanel reset-password USERNAME -data /var/lib/kitepanel
```

## Where KitePanel keeps its files

| Path | What it is |
|------|------------|
| `/opt/kitepanel/panel/kitepanel` | the panel program (runs as the `kitepanel` user) |
| `/opt/kitepanel/bin` | the agent, which runs as root |
| `/var/lib/kitepanel` | panel data (database, settings, keys) |
| `/etc/kitepanel/env` | panel address and data folder |
| `/usr/local/bin/kitepanel` | the server command for recovery (`kp` is a short name) |
| `/www/wwwroot/<domain>` | the files of each website |

## Features

- **Dashboard**: live CPU, memory, disk, load, network and disk I/O (updated every 2 seconds), 30-day history and a getting-started checklist.
- **Websites** (Nginx): PHP (generic, WordPress and Laravel presets), static HTML, or a reverse proxy to a local app (WebSockets supported). Each website gets its own Linux user, its own PHP-FPM pool with `open_basedir`, a `/www/wwwroot/<domain>` folder and its own logs. Every config is tested (`nginx -t`, `php-fpm -t`) and undone if the test fails.
- **Web server per website**: Nginx, Apache (with `.htaccess`) or Caddy, installed side by side. Apache and Caddy run as a separate process per website, under its own Linux user and with its own editable config, behind Nginx, which keeps handling SSL, the WAF and logs.
- **Per-website Nginx settings**: document root, error pages (built-in, your own HTML per status code, or off) and an Nginx config editor for admins, tested and undone on error.
- **SSL**: free Let's Encrypt certificates, automatic renewal, force HTTPS and HSTS. Wildcard certificates through DNS (Cloudflare, DigitalOcean, Linode, DNSimple, NS1).
- **Access & redirects** per website: 301/302/307/308 redirects, password protection for the whole website or one folder, a maintenance mode with allowed IP addresses, and PHP settings (memory, execution time, workers, blocking shell functions).
- **Git deploy**: pull a website from GitHub, GitLab, Gitea or any Git host (https, or ssh with a per-website deploy key), run a command after each pull, and deploy on every push with a webhook.
- **Databases**: MariaDB/MySQL and PostgreSQL, each with its own local user. Passwords are stored encrypted, so they can be shown again after you confirm your password. phpMyAdmin and pgAdmin open in one click, on a separate HTTPS port under a secret path.
- **Apps**: Node.js, Python and Go apps run as systemd services (own Linux user, hardened unit) behind Nginx, with encrypted environment variables, a build command and app logs.
- **Files**: file manager and editor with large uploads and downloads, permissions, zip and tar.gz. Admins see the whole server; developers see only their websites.
- **FTP / SFTP accounts** per website (SFTP through OpenSSH, FTP/FTPS through Pure-FTPd), locked to the website folder.
- **Mail server**: mailboxes with size limits, forwarders and catch-all on Postfix, Dovecot and OpenDKIM, with the DNS records to set and a check of them. No webmail yet.
- **Cron jobs**: website jobs run as the website user, system jobs as root; run now and see each job's log.
- **Backups** of websites, databases, the panel or the **whole server**, on demand or daily/weekly with automatic clean-up of old backups. A full server backup is one compressed file. Download and restore all or part of a backup. **Off-site copies** to any S3-compatible storage (Amazon S3, Cloudflare R2, Backblaze B2, Wasabi, MinIO), encrypted with your passphrase, and downloaded back in one click.
- **Monitoring & alerts**: alerts for CPU, memory, disk and load, stopped services, an offline agent, expiring certificates, failed backups, sign-ins from a new IP, failed sign-ins, WAF attack spikes and new versions, sent by email, Telegram or webhook. Uptime checks per website with 24-hour history, and a process list with the option to stop a process.
- **WAF** (built on Nginx, no extra modules): blocks SQL injection, XSS, path traversal, scanners and bad bots; custom rules, rate limits per IP, block/allow lists, country blocking, automatic bans, log-only mode, a traffic overview and an attack map.
- **Security**: security score, UFW firewall rules, SSH hardening, Fail2ban, bans and open ports. The SSH and panel ports always stay reachable, so you cannot lock yourself out.
- **Logs**: panel activity, website access/error/app/WAF logs, SSH logins, system logs and software logs, with filters and CSV export. A read-only **Logs API** (`/api/v1/logs/...`) with limited, IP-restricted, expiring API keys can feed monitoring tools.
- **Docker**: containers, Compose projects (editor, up/down/pull), images, volumes and networks.
- **App Store**: install, configure (upload limits, memory, timeouts, …), add or remove PHP extensions, start/stop and update Nginx, Apache, OpenLiteSpeed, Caddy, PHP 8.0–8.6 side by side, MariaDB, MySQL, PostgreSQL, Redis, Memcached, Node.js, Python, Composer, phpMyAdmin, Docker, Supervisor, Fail2ban, UFW, Certbot and a mail server.
- **Config files**: edit nginx.conf, php.ini, my.cnf, postgresql.conf, redis.conf and more, with a backup, a test and automatic undo on error.
- **Official sources only**: software comes from nginx.org, sury.org / Ondřej PPA, dlm.mariadb.com, repo.mysql.com, apt.postgresql.org, packages.redis.io, nodejs.org, download.docker.com and so on. Repository keys are pinned and downloads are checked with SHA-256.
- **Automatic updates**: shows new versions and end-of-life dates; optional daily security/patch updates.
- **Repair**: one click finds crashed services and broken configs, fixes what is safe and reports the rest.
- **Clean up**: shows and frees disk space (package cache, old logs, temp files, Docker leftovers, old backups, …); only what you tick is deleted.
- **Website statistics**: requests, visitors, bandwidth, errors, top pages and referrers per website.
- **Terminal** in the browser for owners and admins, also inside a website's folder as the website user; recorded in the audit log and closed after 30 minutes without activity.
- **Users and roles**: owner, admin, developer and viewer. Developers manage only the websites given to them; viewers can only look. Two-factor login with recovery codes (optionally required for admins or everyone), a list of your sessions with sign-out per device, identity confirmation before sensitive actions, and an audit log.
- **Languages**: English and Bahasa Indonesia.
- **Quick search**: press Ctrl+K (⌘K on a Mac) or / to jump to any page or website.
- **Themes**: dark, light or system mode per user, a theme colour of your choice, and your own panel name and logo.
- **Login protection**: random port and secret URL path, a captcha after failed logins, login throttling, IP allow-list, CSRF protection and a strict Content Security Policy.

## How it works

```
 Browser ──HTTPS/WSS──► kitepanel (panel, user "kitepanel", SQLite)
                              │  WSS on localhost, pinned certificate, secret
                              ▼
                        kite-agent (root) ──► nginx, php-fpm, databases, cron, certbot
```

- The panel does not send shell commands to the agent. For an install it sends only *app id + version + options*; the install steps are built into the agent (`internal/catalog/catalog.json`).
- Website, database, cron and config changes are sent as structured data. The agent checks the data again (`internal/spec`) and writes the files from its own templates.
- Two exceptions, on purpose: the **Terminal** and **system cron jobs** run commands chosen by an owner or admin as root. Both need the right permission and are recorded in the audit log.

## For developers

You need Go 1.26 or newer and Node.js 22 or newer.

### Run the code on your computer (dry run)

In dry-run mode the agent only prints the commands it would run, so nothing on your computer changes.

1. Start the panel: `make dev-panel` (opens on https://127.0.0.1:7800, data in `./.dev-data`).
2. In a second terminal, start the frontend: `make dev-web` (http://localhost:5173).
3. Connect the agent once:

   ```bash
   go run ./cmd/kitepanel add-server dev -data ./.dev-data
   go run ./cmd/kite-agent enroll --url https://127.0.0.1:7800 --token <token> --fingerprint <fp> --config ./.dev-data/agent.json
   ```

4. Start the agent: `make dev-agent`.

Other commands:

```bash
make test    # go vet + go test + TypeScript check + web tests (Vitest)
make build   # bin/kitepanel + bin/kite-agent-linux-amd64 (frontend included)
```

Every push and pull request runs the same checks on GitHub Actions (`.github/workflows/ci.yml`), plus
the race detector, `govulncheck` and `npm audit`; Dependabot proposes dependency updates every week.

### Local test server (everything real)

To test for real (Nginx, PHP, MySQL, website users, files, cron, terminal) without touching your own
machine, run the current code in an Ubuntu 24.04 container with systemd. It is installed by
`scripts/install.sh`, exactly like on a VPS. You need Docker.

1. Start it: `make dev-server` (builds, starts the container, installs, then prints the panel URL and login).
2. After code changes: `make dev-server-update` (rebuilds and reinstalls; your data is kept).
3. Other actions: `scripts/dev-server.sh info | shell | logs | stop | start`.
4. Remove it with all its data: `make dev-server-down`.

Ports on 127.0.0.1: panel 34000, websites 8080 (HTTP) and 8443 (HTTPS), database tools 8888.
To open a test website, add `127.0.0.1 test.local` to `/etc/hosts` and browse to `http://test.local:8080`.
Let's Encrypt cannot reach your computer, so SSL certificates cannot be issued here. The container
runs `--privileged` (for systemd and Docker inside it): use it only for local testing.

### Version numbers

Versions look like `MAJOR.MINOR.PATCH`:

- **MAJOR**: big changes that may need manual steps,
- **MINOR**: new features,
- **PATCH**: bug fixes only.

The current number is in [`VERSION`](VERSION). Every change is listed in [`CHANGELOG.md`](CHANGELOG.md),
which the panel also shows under *What's new*.

### Making a release

1. Create a signing key once and keep it secret (never commit it):

   ```bash
   openssl genpkey -algorithm ed25519 -out release-key.pem
   ```

2. Update [`VERSION`](VERSION) and add a dated section at the top of [`CHANGELOG.md`](CHANGELOG.md). A test checks that both match.
3. Build the release with the public key built in:

   ```bash
   PUB=$(openssl pkey -in release-key.pem -pubout -outform DER | tail -c 32 | base64)
   make release PUBKEY=$PUB
   ```

4. Sign the files:

   ```bash
   scripts/sign-release.sh release-key.pem dist/kitepanel_linux_*.tar.gz
   ```

5. Create a GitHub release tagged `v<version>` (for example `v0.22.0`) and upload `dist/*.tar.gz`, `*.sig` and `*.sha256`.

### Project layout

| Path | Purpose |
|---|---|
| `cmd/kitepanel` | panel program (serve, add-server and the recovery commands) |
| `cmd/kite-agent` | agent program (enroll, run) |
| `internal/api` | HTTP API, WebSockets, middleware |
| `internal/hub` | agent connections, jobs, live updates to the browser |
| `internal/catalog` | App Store list, install steps, version checks |
| `internal/agent` | everything the agent does: metrics, installs, websites, apps, databases, cron, terminal, files, logs, Docker, security, WAF |
| `internal/spec` | request formats and checks shared by the panel and the agent |
| `internal/store` | SQLite storage and migrations |
| `web/` | React + Vite + Tailwind frontend |

See [docs/ROADMAP.md](docs/ROADMAP.md) for what is planned next. To report a security problem, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)

Third-party data: IP-to-country data by [DB-IP](https://db-ip.com) (CC BY 4.0), downloaded and updated automatically by the agent.
World map from [Natural Earth](https://www.naturalearthdata.com) (public domain) via [world-atlas](https://github.com/topojson/world-atlas) (ISC), pre-projected into `web/src/assets/world.json`.
