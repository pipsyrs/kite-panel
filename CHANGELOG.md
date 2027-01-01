# Changelog

All notable changes to KitePanel. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and versions follow `MAJOR.MINOR.PATCH`:

- **MAJOR**: big updates that may need manual steps (read the notes before updating).
- **MINOR**: new features, backwards compatible.
- **PATCH**: bug and security fixes only.

The single source of the version number is the `VERSION` file.

## [0.44.2] - 2027-01-01

### Added
- **Notifications** in the top bar: alerts and finished or failed tasks, the moment they happen. You only see what you have access to. When the live connection is down, the panel asks again every 10 seconds.

### Changed
- **WP Toolkit** is now called **WordPress**, also in the KitePanel Connector plugin (1.0.1). WordPress websites are listed there only, no longer under **Websites**.
- The settings of a website show only what fits its type.
- Terminal output is shown in **Activity** only. Other pages show the progress, and the error when something fails. The panel update window is tidier too.

### Fixed
- On phones: settings wider than the screen, buttons and filters that were cut off, and an open tab that was out of view. Tables are shown as cards.
- Cut-off text in dropdowns, an empty "panel was updated" window, and texts about PHP on websites that do not use it.
- Form labels are linked to their fields, so screen readers read them.

### Security
- Restoring or importing a database runs with the rights of its own user, no longer with those of the database administrator. A prepared dump could otherwise take over the database server.
- The backup of a single website that was not made by this panel no longer brings its own Nginx config or Docker access. The panel leaves these out and shows an alert. **This also applies to single-website backups made before 0.44.2**: set these two again after a restore. Full server backups are not affected.
- A developer can no longer point a reverse proxy website at the panel, another website or a service of the server.

## [0.44.1] - 2027-01-01

### Changed
- A new WordPress website is added in **WP Toolkit → Add WordPress** only; **Add website** no longer offers it. The settings of an existing website keep the choice.

### Fixed
- **Add WordPress** failed with `HTTP 429` when wordpress.org limited the server's IP address. The panel now downloads from downloads.wordpress.org first and from wordpress.org when that fails, and tries again after a short pause when a server is busy.
- WordPress is downloaded before anything is created. When the download fails, no empty website stays behind and the domain can be used again right away. The message says what is wrong and when to try again.

## [0.44.0] - 2026-12-31

### Added
- **WP Toolkit → Other servers**: manage WordPress websites that run on another server. The list shows the WordPress, PHP and connector version, waiting updates and when each was added.
- **Two ways to connect** such a website: install the KitePanel Connector plugin and paste its connection code, or let the panel sign in once and install the plugin. The panel does not keep the password.
- For connected websites: **Log in** with one click, update WordPress, plugins and themes, install, turn on and off and delete them. A plugin that stops WordPress from loading is turned off again. These websites are not backed up from here; the panel says so before an update.
- **Disconnect** takes a website off the list. The website itself stays as it is.
- **Import from cPanel** (Backups): copy websites with their files and MySQL databases straight from a cPanel server over SSH, as root for every account or as one cPanel user. The panel finds which database belongs to which website, points WordPress and Laravel at the new one, and lists what you set up again by hand. Nothing is changed on the cPanel server.

### Security
- Requests to a connected website are signed with a key only your panel has, work once and for a few minutes. They need HTTPS and never go to addresses inside the server's own network.

## [0.43.0] - 2026-12-31

### Added
- **WP Toolkit**: a page with every WordPress website on the server, found by itself, also the ones you uploaded. It shows the version, waiting updates, status, SSL and requests.
- **Log in** opens wp-admin signed in, without the WordPress password. The address works once and for one minute.
- **Update** WordPress, plugins and themes, for one website or several at once. Each website is backed up first; without a good backup nothing is changed. Afterwards the panel checks that WordPress still loads.
- Turn plugins on and off, switch themes, install both from wordpress.org and delete them. This also works when a broken plugin stops WordPress from loading.
- **New password** for a WordPress administrator.
- **WP Sets**: plugins and themes you use together, installed on a website in one go.
- **Data copy**: plugins, themes and database tables from one WordPress to another. The target is always backed up first, and the addresses in the tables change to its own.
- **Statistics** of all WordPress websites together: traffic, requests, IPs, visitors and page views of the last 7 days.

## [0.42.0] - 2026-12-31

### Added
- **Website backups that hold everything**: tick what goes with the files (its databases, settings, SSL certificate, Docker volumes) and it is kept in one file. A restore brings it all back, also after the website was deleted.
- **Restore what was deleted**: a deleted database is made again with the login it had, so the website that uses it works right away. A deleted website is made again too. The panel keeps the login of a deleted database, encrypted, for a year.

### Changed
- **Upload backup** asks only for the file. The panel finds out what it is a backup of and lists it, ready to restore.
- **Back up now** and new schedules have three choices: Full, Website and Panel data. Databases are backed up with their website; existing database schedules keep running.
- The default error pages of websites no longer have a button. Websites that use them get the new pages with the update.

### Fixed
- On Ubuntu 24.04, a new SFTP login was refused until the SSH server restarted.
- A website or database could stay "pending" or "deleting" when the connection to the server agent ended at the moment its task finished.
- A failed certificate request marked a broken website as active.
- The WAF and the database tools were not updated again after an update when the first try failed. They are now retried when the agent reconnects.
- A database password reset that was cut off left the panel with the old password while the server might have the new one. The reset now runs again when the agent reconnects.
- A full restore whose report was too large looked complete although restored websites and databases could be missing from the panel. It now says so and sends an alert.

## [0.41.0] - 2026-12-24

### Added
- **See the AI at work**: while an AI agent uses the panel, every page shows a frame in your theme colour, what the agent is doing and a **Stop** button that cuts it off at once. The button in the top bar moves along.
- The Claude dialog lists the latest actions of the AI, including those that only read.
- The address for claude.ai can be removed in the Claude dialog, with its certificate.

### Changed
- The address for claude.ai is managed in the Claude dialog only and no longer appears under Websites. An address set up with 0.40.0 moves there by itself; a website you already had stays listed.

## [0.40.0] - 2026-12-24

### Added
- **Set up for claude.ai**: one button in the Claude dialog makes a panel on an IP address or another port reachable for claude.ai. It creates a small website with a free certificate that passes on only the connection to Claude. Use your own subdomain, or the suggested name from sslip.io if you have no domain. Claude Code uses it too, and then needs no certificate download.

### Fixed
- The Claude dialog offered to open claude.ai even when the panel could not be reached from there.
- Behind Nginx on the same server, every Claude connection seemed to come from 127.0.0.1.

## [0.39.0] - 2026-12-24

### Added
- **Manage the server with Claude**: the new Claude button in the top bar shows whether Claude is connected and connects it with one click (MCP): claude.ai opens with the address filled in, and for Claude Code the whole command is copied. Choose read only, manage or full access; Claude never gets more than your own role, and each change it makes is marked in the activity log. See the [guide](docs/MCP.md).

### Changed
- **Versions before 0.30.0 are end of life**: no more fixes, and updates from them are no longer tested. See the [upgrade notes](docs/UPGRADE.md#end-of-life-versions-before-0300).

## [0.38.0] - 2026-12-24

### Added
- **Change the encryption key**: `sudo kitepanel rotate-key` encrypts every stored password and token with a new key. A change that is cut off is finished or undone at the next start.
- Guides: [user guide](docs/USER-GUIDE.md) in English and [Bahasa Indonesia](docs/PANDUAN.md), [admin guide](docs/ADMIN-GUIDE.md), [upgrade notes](docs/UPGRADE.md) and the [Logs API](docs/LOGS-API.md) with an OpenAPI description.
- Releases carry a list of what is inside (SBOM, CycloneDX) and can be built again with exactly the same result.

### Changed
- An agent that is older than the panel is named as the reason when it cannot do something yet, with what to do.
- **Much less memory.** The panel gives back the 64 MB each password check needs (about 20 MB instead of 150 MB after a start or sign-in), and the agent's country database is stored in less than half the space.
- Grey texts have more contrast in both themes.

### Fixed
- **Webmail could not be published on a new install**: Roundcube 1.7 creates its database itself, which the panel took for an error.
- `sudo kitepanel update` and the installer keep the version before, so it can be rolled back like an update in the panel.
- The top bar was wider than the screen on tablets and small laptops (768 to 1100 px). The theme switch is in the account menu there.
- The agent waited up to a minute before it connected again after the panel restarted; now at most 10 seconds.
- **A failed database update no longer stops the panel.** All steps are applied together or not at all, and the panel starts the previous version again by itself.
- After a full restore on a new server, PHP could fail for every website because of settings for phpMyAdmin or webmail that were not installed there.

### Security
- **The webmail runs as its own system user** with its own PHP pool, so a flaw in it cannot reach phpMyAdmin's sessions, and the other way round. This happens by itself; webmail users sign in again.
- The installer and `sudo kitepanel update` check the release's signature, not only its checksum, as updates in the panel already did.
- Signing in with a disabled user answered faster than with an unknown one, which told that the user exists.

## [0.37.2] - 2026-12-23

### Changed
- ClamAV can be installed and used with 700 MB of free memory when there is enough swap (1.7 GB together). Scans then take longer.

### Fixed
- A scan said ClamAV was used although it was ended early because memory ran out.

## [0.37.1] - 2026-12-23

### Added
- **Install ClamAV from the panel.** Security, Malware shows a button while it is not installed. The panel first checks memory, swap and disk space and says what is missing.

### Changed
- ClamAV runs with 1 GB of free memory (measured with the official virus database) instead of 1.6 GB, as long as memory and swap together have 1.3 GB. When memory runs out, ClamAV is ended before your websites and database.

### Fixed
- A scan said ClamAV was used although its virus database was not downloaded yet.

## [0.37.0] - 2026-12-23

### Added
- **Security Center.** Security now opens with a score, its trend and what to do first.
  - Risks: 20 checks of the firewall, SSH, accounts, system files, kernel settings, updates, websites and the WAF, repeated every hour. Repair one, or everything that is safe with one click; ignore what does not apply. Changes that could lock you out are never part of the one-click repair.
  - **Malware scan of the whole server**: web shells, hidden PHP code, crypto miners, botnets, rootkits, reverse shells, system programs that differ from their package, suspicious tasks and running programs. Quick or whole-server, by hand or on a schedule (weekly by default), with the lowest priority; later scans read only new and changed files. Uses ClamAV too when it is installed.
  - Findings are only reported. Files can go to a quarantine only root can read, and back.
  - Website weaknesses: versions of WordPress, plugins, themes and Composer packages, debug mode, and backups, phpinfo pages or database tools anyone can open. Comparing versions with public vulnerability databases is off until you turn it on.
- Alerts for new malware findings and new high security risks, sent to your notification channels.

### Changed
- The security card on the dashboard shows the score and counts malware and website weaknesses too.
- Automatic security updates count as on only when they really run, not when their settings file exists.

## [0.36.0] - 2026-12-23

### Added
- **WAF with ten tabs**: Overview, Websites, Blockade, Black & white list, Region, Traffic limit, Custom rules, Attack map, Reports and Global.
  - Overview: requests and malicious requests compared with the period before, requests per second, traffic sent, response time (averaged from a 10% sample), map, top addresses and HTTP status codes.
  - Websites: switches in the table; a simulated attack per website.
  - Blockade: blocked requests with details, search, CSV export and clearing; a record of temporary blocks (kept for a year); hits per rule.
  - Lists for IP addresses (also ranges such as `192.0.2.1-192.0.2.50` and IPv6), user agents and URLs, with notes, import and export.
  - Region rules per website: block countries or allow only some, answering 403, 404, 503 or closing the connection.
  - Traffic limits per address, counted per IP or per IP and user agent; going over can block the IP for a while.
  - Custom rules with up to eight conditions on URL, query, user agent, referer, cookie, method, IP and country.
  - Global: main switch, default protections, forbidden words, CDN addresses, public block lists (Spamhaus DROP, blocklist.de; off by default, only downloaded), export, import and reset.
- New protections: command execution, fake search engines, missing user agent, unusual HTTP methods. Off on websites that already use the WAF; turn them on there or for all websites under Global.
- Visitor addresses behind Cloudflare or another CDN (off by default, per website).

### Changed
- Blocked countries and the URL/user agent rules of each website became Region and Custom rules. This happens by itself; what is blocked stays the same.

### Fixed
- Blocked POST requests were recorded as GET.
- A rate limit with burst 0 was rejected by nginx.
- Automatic bans never block the servers of Cloudflare or of your own CDN list.
- The user menu was cut off in the top bar on phones.

## [0.35.0] - 2026-12-23

### Added
- **Restart button in the top bar.** Restart panel or Restart server, each after a confirmation that says what goes offline, and your password. Refused while a task or a panel update is running; recorded in the audit log. Owners and admins only.
- **Dashboard overview.** Up to six modules of your choice instead of the four fixed counters: websites, FTP, databases, security risks, memo, monitoring, WAF, SSH logins, certificates, alerts, uptime checks, processes, cron jobs and services. Each opens its page; drag them (or use the arrow keys) to reorder. Saved per user.
- **Traffic details on the dashboard**: upstream, downstream, total sent and total received since the server started.
- **New Monitoring page**: load average (usage and 1/5/15 minutes), CPU, memory, disk I/O (speed, count, wait), network I/O per interface, and swap. Each chart shows yesterday, today, the last 7 days or your own dates, and can be zoomed by dragging or with the slider below it, and opened full screen. Turn recording on or off, choose how many days to keep, see its size and clear it.

### Changed
- Alerts, uptime checks and processes left the Monitoring page: open them from the dashboard overview or the search. Notifications and alert rules are now in Settings → Notifications. Old links lead there.
- Log lists show the whole text and wrap it instead of cutting it off. Longer log lines (16 KB), request addresses (4 KB) and user agents (1 KB) are kept; entries stored before this version stay as they were.
- Load 5/15, swap and disk history start with this version.

## [0.34.0] - 2026-12-21

### Security
- **Database restores run as the database's own user.** Restoring a website's database, or a dump uploaded from another host, now signs in with that database's login from an unprivileged process, instead of as the MariaDB/MySQL `root` or PostgreSQL `postgres` superuser. Whatever the file holds (`USE other_db;`, `GRANT`, `\c`, `\!`) can no longer reach other databases or the server. `DEFINER` clauses become the database's own user, and the statements dumps of replicated MySQL servers start with are left out, so normal dumps still load. The login is checked before anything is changed, and a failed import puts the previous contents back as before. Website copies and imports from Plesk load their dumps the same way. Full server restores still load KitePanel's own dumps as the superuser.

### Changed
- A database whose password the panel does not hold (created before passwords were saved) must have its password reset in Databases before it can be restored; the restore dialog says so.

## [0.33.0] - 2026-12-21

### Added
- **Copy a website (staging).** Website → Copy creates a new website on another domain (e.g. `staging.example.com`) with a copy of the files and, if you like, of its databases with new users and passwords. WordPress and Laravel copies are pointed at the copied databases and the new address (WordPress also inside its database, serialized values included). PHP and static websites; the original is not changed.
- **Import from Plesk.** Backups → Import from Plesk: upload a backup downloaded from Plesk (one `.tar`, gzip or zstd inside), choose the domains, and each one becomes a website with its files (`httpdocs`, document root kept) and databases (new users and passwords; WordPress and Laravel are pointed at them). Mailboxes, DNS records, cron jobs, FTP accounts, certificates, subdomains and aliases are listed per domain to set up again by hand. Dumps are imported as the new database's own user, so a backup cannot touch other databases. Exporting to Plesk is not included.
- **Webmail (Roundcube).** Install Roundcube Webmail from the App Store (needs the Mail Server and PHP), then Mail → Publish webmail. It is served next to phpMyAdmin on the database tools' HTTPS port and secret address, and signs in to the mailboxes of this server. Downloaded from the official GitHub release and checked against its SHA-256.
- **phpMyAdmin single sign-on.** Databases → phpMyAdmin on a MariaDB/MySQL database opens phpMyAdmin already signed in as that database's own user, through a one-time link that works for one minute. The panel asks for your password first (as for showing a password). The login form of phpMyAdmin stays as it was.
- **Disk usage per website**, with an optional quota. The Websites list shows each website's size; the website's Monitoring tab shows files, logs and data, and linked databases. Going over the quota raises an alert (Monitoring → Alert rules, on by default); nothing is blocked. Counted in the background every 15 minutes.
- **WAF reports per month or year.** WAF → Reports: requests and blocks per day or month with the top websites, rules, countries and IP addresses, from the permanent history, downloadable as CSV or PDF.
- **SFTP as off-site backup storage**, besides S3-compatible storage: password or private key, and the server's host key is pinned on the first test so copies never go to another machine.
- **Nginx snippets per website.** Website → Nginx → Nginx snippet: directives (headers, caching, extra locations) included in the generated config, so later changes in Settings and SSL still apply. Tested with `nginx -t`; a failing snippet is rolled back.

## [0.32.0] - 2026-12-20

### Added
- **WordPress and Laravel in one step.** Add website → PHP → Application: WordPress or Laravel now also installs it, with its database, configuration and, if you like, a Let's Encrypt certificate. WordPress comes fully set up: choose the admin username and email, and the password is shown once at the end. Laravel (PHP 8.2 or newer, needs Composer from the App Store) comes in production mode with its tables created, on MariaDB, MySQL or PostgreSQL. If the domain does not point to the server yet, the website is installed over http and the certificate can be requested later. A failed installation removes its files and database again. Turn "Install ... now" off to upload your own files, as before.

### Fixed
- **Websites on Apache could not be created**, and one that was turned off could not be turned on again ("the Apache config is not valid").
- **Visitors of other PHP websites could get a 502** whenever a website was created, saved or deleted: PHP-FPM cut their running requests. These now get up to 5 seconds to finish. A `process_control_timeout` of your own in `php-fpm.conf` is kept. It takes effect after the first website you save for each PHP version.
- Deleting a website with its files also ends the processes of its user (requests, SFTP sessions), which could keep the user on the server.

## [0.31.4] - 2026-12-20

### Security
- **New FTP / SFTP accounts can no longer use the name of a system service** (`redis`, `dovecot`, `postfix`, ...). A service installed later would have run as the website's user. Accounts that already have such a name keep working: replace them if you plan to install that service.
- **Firewall: changing the default for incoming traffic to deny or reject now allows the SSH and panel ports first**, as turning the firewall on already did.
- **Viewers no longer receive the secret address of phpMyAdmin / pgAdmin** or the list of DNS accounts with the last characters of their tokens.
- Password-protected folders: the limit of 20 users is checked before any password is hashed, so one request cannot keep the CPU busy.

### Fixed
- **Files: the octal mode typed under Permissions was ignored.** The field and the checkboxes now follow each other, and setuid, setgid and sticky bits are kept.
- **Files: the old folder's files stayed listed under the new path while it loaded**, or when it failed to load, so an action could hit the wrong file.
- **A blank page when a page file was missing**, e.g. in a tab left open during a panel update. The page now reloads by itself, or shows a message with a reload button.
- **Terminal: "New session" could show Closed** while the new session was connected.
- **The Linux user shown for a website and its cron jobs was wrong.**
- The "..." menus work with the keyboard: arrow keys, Home, End and Escape. Escape also closes the account menu and the phone menu, and Tab no longer leaves an open dialog.
- A failed delete in Files or password reset in Users keeps the dialog open, so you can try again.
- Uploading a backup: changing the type clears the chosen file, and the type cannot change during the upload.
- FTP accounts no longer stay on "Creating..." or "Deleting..." after a missed live update.
- Website logs no longer fail to load at the moment they are rotated.
- Settings forms no longer flash an error while loading, folder suggestions are readable when hovered, and several texts and chart times now follow the chosen language.

## [0.31.3] - 2026-12-20

### Added
- **The panel is locked while a backup or restore runs.** A dialog shows the current step, a progress bar and the time, on every page and also after a reload, until it is done. Only the user who started it is locked; scheduled backups lock nobody. A running backup can be cancelled there; a restore cannot. After a restore of the panel's data the lock stays until the panel has restarted.

### Fixed
- **Fail2ban listed IPs as banned without blocking them** on servers without `nftables` or `iptables`: the App Store did not install them along with Fail2ban. New installs include them. On existing servers, Security says so when bans cannot work; save the SSH jail there to fix it.
- **SSH bans only closed port 22**, also when SSH runs on another port. The jail now uses SSH's real port and follows it when you change it. If you changed the port before this version, save the SSH jail once.

## [0.31.2] - 2026-12-20

### Added
- **A dialog when the connection to the panel is lost.** It appears as soon as the panel cannot be reached, cannot be closed, and goes away by itself once the panel answers again. The page is not reloaded, so what you typed stays. If your session ended meanwhile, the sign-in page opens.

### Changed
- **Dashboard: the Overview card is gone.** Open alerts, uptime checks and expiring certificates are on the Monitoring page.
- **Settings: the Monitoring section is gone.** Metric history and website log files are kept as long as you last chose (by default 30 and 31 days).

### Fixed
- **Dashboard charts started empty after every menu change or refresh.** The live charts now show the last 3 minutes right away, and the chosen time range is remembered.
- **The reCAPTCHA badge stayed on screen after signing in.** The page now loads anew after a sign-in with reCAPTCHA.
- A live connection that died without notice, e.g. after changing networks, is now noticed and opened again.

## [0.31.1] - 2026-12-19

### Changed
- **Files: the path is one button per folder**, so you can go back to any folder above the open one. From a website's folder, owners and admins can go on up to `/www/wwwroot` and `/`, also with the arrow; that switches from the website to the whole server.
- **Files: the website list is gone** for everyone who can reach the other websites through the path. Developers with more than one website keep it.
- **Files: hidden files are always listed**, in grey, instead of behind a checkbox. "Select all" now includes them.

### Fixed
- **Files: folders showed no size.** Folder sizes now appear shortly after the list. Counting stops after a few seconds: a folder that is not finished by then shows the size counted so far, as `> 1.2 GB`.

## [0.31.0] - 2026-12-19

### Added
- **Mail server** (App Store → Mail Server, then the new **Mail** page). Mailboxes with a size limit, forwarders and a catch-all per domain, on Postfix, Dovecot (IMAP) and OpenDKIM. The page lists the DNS records of each domain (MX, SPF, DKIM, DMARC, reverse DNS) and checks them, gets a Let's Encrypt certificate and tests whether your provider blocks outgoing port 25. Sending needs a login over TLS, a mailbox can only send from its own addresses, and Fail2ban (when installed) bans password guessing. Owners and admins can manage it. There is no webmail yet: use any mail program.
- **Zoom on the WAF attack map**: buttons, Ctrl + scroll, pinch and drag.
- **Alert for an incomplete backup.** A full backup or restore that had to leave something out says what, in the task and (for backups) as an alert.

### Changed
- **A full server backup is now one compressed file**, `server_<time>.tar.gz`, with the panel data inside instead of in a separate panel backup. Older `server_*.tar` files can still be restored.
- **A full restore brings the server back as it was.** Each website folder and database gets exactly the contents of the backup (files and tables added later are removed), and mail, App Store settings, Docker volumes of Compose websites and, for owners, the panel data are restored too. The archive is checked completely first: a damaged one changes nothing. `kitepanel restore` accepts the full backup file and takes only the panel data from it. FTP passwords are not stored and must be set again for new logins.
- **Dashboard**: CPU, memory, disk, load and swap are at the very top with a green, yellow or red bar. The Health card is now **Overview**, in third place. Chart lines are curved and glide to new values.
- **The language switch is in the top bar.**
- **New versions show up by themselves**, usually within a few minutes of the release; the update window opens once per new version without pressing "Check for updates".

## [0.30.1] - 2026-12-19

### Changed
- **Clean up** no longer shows a terminal log in its window. The full log is in Activity, as for every task.

### Fixed
- **Buttons could be pressed again while their task was still running.** Issue and renew SSL, start/stop/restart/build of apps and containers, Git deploy, website settings, App Store services, updates and installs, cron "Run now", backups and restores, WAF, firewall, SSH, Fail2ban, Docker, database and FTP passwords now show as loading and stay disabled until the task ends, also after reloading the page or when another user started it.
- **The same task could be queued twice.** The server now refuses a second SSL request, app start/stop/restart, build, Git deploy, cron run, backup, restore, off-site download, archive, Docker clean-up or App Store action for the same target while the first one is unfinished. Scheduled backups and deploys on push are still queued.
- **Activity: some tasks had an empty log.** Every finished task now has at least its result in the log, and an interrupted one says why.

## [0.30.0] - 2026-12-18

### Added
- **Server command for when the panel is down or locks you out.** Run `sudo kitepanel` (short: `sudo kp`) over SSH for a menu, or a command: `info` (panel URL, port, entrance path and users), `status` (services, port, firewall, disk and memory), `start`/`stop`/`restart`, `logs`, `reset-password`, `2fa-off`, `enable-user`, `users`, `entrance show|new|off`, `ip-allow-off`, `recaptcha-off`, `port <number>` (also updates the firewall and the local agent), `rollback` to the version before the last update, `update` to reinstall or repair with the installer (data is kept) and `restore`. The agent installs it in `/usr/local/bin` and keeps it up to date, also after updates from the panel. Changes that need it restart the panel for you.
- The panel program has the matching recovery commands `info`, `users`, `entrance`, `ip-allow-off`, `2fa-off` and `enable-user`.

## [0.29.0] - 2026-12-17

### Added
- **Your own panel name and logo** (Settings → Panel name and logo). The name shows in the menu, on the sign-in page, in the browser tab and in authenticator apps for new two-factor setups; the logo replaces the kite in the menu, on the sign-in page and as the tab icon. PNG, JPEG or WebP up to 512 KB; SVG is refused because it can carry scripts. Leave the name empty, or remove the logo, to get KitePanel's own back. Both are kept in panel backups.

## [0.28.2] - 2026-12-17

### Changed
- **The project moved to [github.com/pipsyrs/kite-panel](https://github.com/pipsyrs/kite-panel).** Panel and agent updates, the installer and the links in the panel now use the new repository. Servers on older versions still update: GitHub forwards the old address.

## [0.28.1] - 2026-12-17

### Security
- **Deleting a website left its keys on the server.** Its Git deploy key always stayed. With "Also delete all files and logs", the Let's Encrypt certificate that KitePanel issued and its DNS provider token are now removed too; a certificate that another config still uses is kept.
- `/etc/cron.d/kitepanel` could be read by every user of the server, with any password in a cron command. Only root can read it now.
- An app's start script can only be read by its own website user, not by other websites.
- SSH: passwords could be turned off when the only key was root's while root login was off, which locked everyone out of SSH.
- Docker Compose websites can no longer claim the server's GPUs or other devices through `deploy`.

### Fixed
- **Node.js, Python, Go and other app websites could not start**: their Linux user could not enter `/etc/kitepanel`. Corrected when the agent starts after the update.
- **Files: ticked names stayed ticked after changing folder** with the tabs or the back button, so Delete, Move or Compress worked on files of the same name in the new folder.
- On a new server, saving an app's config or the WAF lists before adding the first website closed the agent's folder to Nginx, so Let's Encrypt checks and the error pages failed.
- Deploys started by a Git push, and websites restored from a full backup, ran without the app's environment variables.
- Deleting an SFTP account failed or ended the website's own programs, because both share one Linux user ID.
- Cron commands longer than about 900 characters never ran: cron refuses such lines. They now run from a script file.
- Full restore used the old folder layout for websites that keep their data outside the website folder.
- WAF: requests that a website in "Log only" mode merely recorded could ban a visitor on every website.
- Stopping an App Store job, or losing the connection during it, could leave the package manager half configured.
- Uptime: the 7-day view of a check that runs every minute missed the newest days.
- A scheduled backup that could not start raised no alert.
- Databases and SFTP accounts stay listed as they were when their deletion could not be queued.
- Website logs with a time range: "Load older" could show up without anything older to load, and the page asked the server more often than needed.
- **Logs: SSH logins and the other live logs looked like they reloaded every few seconds.** Live updates now run in the background: no spinner, no flashing list or error. A server that needed more than 5 seconds to read its log never showed any entries. SSH logins update every 15 seconds.
- Website settings: unsaved changes were lost when a job of the website finished.
- Backups: "Run now" on a ZIP schedule made a tar.gz.
- Files: folders named `logs` or `tmp` inside websites of the new layout can be changed and deleted.
- A failed signature check now says what to do, and website types without a web server choice say why.
- **App config files: switching files quickly could save one file's text over another**, because a slow answer for the first file landed in the second.
- **One failed background reload replaced the whole page with an error**, so an open dialog or a half-filled form was lost, for example while the panel restarted. The page now stays, and its "updated" time shows when data last arrived.
- Security → SSH: the form went back to the saved values every 15 seconds while it was being edited.
- Panel settings: saving one section threw away unsaved changes in the others.
- Website config editor (Nginx, Apache, Caddy): edits were lost when the config failed its test. Error pages, redirects, Git and off-site settings keep unsaved changes too.
- WAF: lifting a ban threw away unsaved changes to the block and allow lists.
- Installing or updating an app opens its live log again.
- Monitoring: alerts, uptime checks and channels that could not be loaded showed as "All clear" or as an empty list.
- Copy buttons said "Copied", or nothing, when the browser blocked the clipboard, also for recovery codes.
- Databases: a shown password stayed the old one after a reset.
- Signing in again after the session ended returns to the page that was open, and a lost connection no longer shows the sign-in page.
- Saving the profile could undo a theme chosen in the top bar.
- Smaller fixes: the Enter key in "Add website" ignored the checks of its button, an expired certificate showed negative days, the terminal named the wrong website user, and several labels were not translated.

## [0.28.0] - 2026-12-16

### Added
- **Choose a web server per website**: PHP and static websites can run on Nginx, **Apache** (with `.htaccess`) or **Caddy**, chosen like a PHP version when adding a website or later in its settings. Nginx, Apache and Caddy can now be installed side by side.
- Each website that chooses Apache or Caddy runs its own process of it, as the website's Linux user, with its own config. A new tab shows its status and output, restarts it, and edits its config: a change is tested first, and the previous config comes back when the test or the start fails. Nginx stays in front for SSL, the WAF, passwords, redirects, statistics and logs.

### Security
- **MySQL/MariaDB: a database user could reach other databases.** `_` is a wildcard in the database name of a `GRANT`, so the user of `shop_pro_` could also open `shop_prod`, and a suitable name even matched the server's own `mysql` database. Names are now escaped, and the access of existing databases is narrowed once after the update (job "Limit database users to their own database").
- Importing a MySQL dump no longer runs client commands hidden in it (`\! command` ran as root).
- Docker Compose websites: Restart checks the project again (a folder could be swapped for a link to the server after the start), and other projects' volumes and networks, Dockerfiles outside the website folder, local build caches and values in an unknown form are refused. External or custom volume and network names no longer work in Compose websites.
- Docker Compose websites: a project could attach the volumes and networks of another website whose domain starts the same (`shop.com` and `shop.com.br`), and a build could read or write folders of the server through a cache entry in other letter case or a build folder written like a web address. Restart now also checks the folders of the containers that exist. Only `registry` and `inline` build caches are allowed.
- Files and folders that the agent creates in a website folder can no longer be redirected by a link the website user prepared.
- Password-protected folders could be opened through `/index.php/<folder>`. Prefix redirects no longer pass line breaks or a leading backslash on to the new address.
- **Visitors could cut the panel off from its server.** Long blocked requests made the WAF history larger than one message may be, so the agent lost its connection and every running job failed, again on each retry. Log pages and container logs could do the same when opened. Answers are now split by size, and neither side sends a message the other cannot read.
- Viewers could read the values of an app website's environment variables. They now only see the names.
- Parallel 2FA guesses could get more than 5 tries out of one sign-in: an attempt is now counted before the code is checked.
- Limits per IP address count an IPv6 visitor by /64 network, not by single address.
- Sign-in: wrong 2FA codes add up across sign-ins, parallel guesses stay within the limits, password checks have a memory limit, and turning on 2FA cannot be repeated to get new recovery codes without the password.
- Live connections and terminals close when their session expires, not only when it is ended by hand.
- Behind a proxy that adds its own `X-Forwarded-For` line, the client's made-up address is no longer used.
- **A website user could block work on every website.** Any program or container named `nginx` was taken for another control panel's web server, so website changes were refused. Only root's processes on the server itself count now.
- **Visitors could fill the disk through the WAF history.** Details (path, browser) are now stored for up to 20,000 blocked requests per website and day. The totals, rules, countries and IPs still count every block, and the website's log files still hold every request. Details stored earlier are kept.
- The signature of a release now covers its version number: an old signed release offered as a new one is refused.
- Restoring a panel backup signs everyone out: sessions ended after the backup no longer come back.
- Saving an app's config file no longer follows a link prepared in a folder that the app's own user controls (such as `/etc/redis`).
- **Password-protected folders of app and proxy websites could be opened with a `#` in the address** (`/a#/../admin/`), when the app cleans up such paths itself. Nginx now refuses these requests. Run Repair once, or save the website, to apply it to existing websites.

### Changed
- **Removing software from the App Store now removes all of it**: settings, data, logs, the packages only it needed, and its package source. The dialog lists the folders, names the databases that go with it and asks for the name before databases or Docker volumes are deleted; turn the option off to keep them. Files that websites still use (nginx and PHP configs, certificates) stay. API clients must send `"purge": true`; without it the data is kept as before.
- Downloads lists only jobs that are running, waiting or paused, and Stop is now Cancel; cancelled jobs are in Activity. Every dialog opens in the middle of the screen.
- Menu items, the quick search and Profile now load the page anew, so filters, tabs and dialogs start fresh, also when the open page is clicked again. The browser asks first while an upload is running.
- Apache and Caddy from the App Store need Nginx and no longer run as a server of their own on ports 80 and 443. **If you run Apache or Caddy without Nginx**, it keeps running after the update. To use it for websites here, press Stop for it in the App Store (it then stays off, also after a reboot) and install Nginx. Their config files are no longer edited in the App Store but per website.
- Apache or Caddy cannot be removed while a website uses it.
- OpenLiteSpeed is unchanged: it still replaces the other web servers and cannot be chosen per website.

### Fixed
- Installing MySQL after removing MariaDB (or the reverse) stopped because the old data was still in `/var/lib/mysql`. That folder is now moved aside to `/var/lib/mysql.<name>-<date>.bak` and the new server starts empty.
- Removed software could keep running where the system refuses service changes by package scripts (containers, some VPS images): the agent now stops every app itself, keeps its packages when it does not stop, and stops what an earlier removal left running before the same or a conflicting app is installed.
- Removing MySQL or MariaDB left its client and server programs installed, which could block installing another version.
- Restoring a full backup brought back the files but not the websites and databases in the panel when their records were larger than 4 KB; long repair reports were empty for the same reason.
- A website could come back on the server without a record in the panel when it was changed while being deleted. Changes are now refused, and a change that was already running no longer hides the deletion.
- A disabled owner could not be deleted or given another role while only one active owner was left, and two owners removing each other at the same moment could leave none.
- WAF auto-ban and the live attack map could read a website's whole log again when nginx was in the middle of writing a line.
- A job cut off by a lost agent connection left its website or database stuck on "pending" or "deleting", also when the agent reconnected within the same second. A database or FTP account whose creation was cut off now shows "error" and can be deleted, and the agent removes what a failed or stopped creation left behind.
- Turning 2FA off and on again within half a minute refused the new authenticator's code.
- Git webhooks: GitHub's default form format was not understood, so a push to any branch started a deploy; ping and branch-deleted calls did too. Bitbucket's branch is now read as well.
- Compressing files in a top folder dropped the dot of names such as `.env`.
- Unpacking a named pipe blocked every later job, and a terminal program that does not read its input could freeze the agent.
- Redirecting a path prefix to `/` sent an empty address.
- Saving the theme or email could undo a role change made by an admin at the same moment.
- Clean-up and repair could show "running" for up to 30 minutes after a very quick run, and leaving the page during an update check showed "could not reach the release server" for 15 minutes.
- Running the installer again now restarts the panel and the agent with the new version. It keeps the panel's port and says so when another one is asked for, instead of showing an address that does not work.
- Two quick clicks on Repair started two repairs, and the result of the first was lost.
- Lifting a WAF ban while nginx was being reloaded could bring the ban back.
- Python websites could use 3.12.9 although 3.12.10 was installed.
- A full disk or a crash while the agent saved its settings could lose its connection to the panel.
- Leaving a page could fail with a script error in recent versions of Chrome.

## [0.27.0] - 2026-12-12

### Added
- Settings → Sign-in reCAPTCHA (owners only): Google reCAPTCHA v3 on the login page. The secret key is stored encrypted, and reCAPTCHA only turns on after a test from your browser passes. A low score, or Google being unreachable, asks for the image code instead, so nobody is locked out; `kitepanel recaptcha-off` turns it off from the server.

## [0.26.0] - 2026-12-12

### Added
- WAF history is kept in the panel database for good: blocked requests and traffic no longer disappear when the log files rotate. New 90-day and 1-year ranges, and repeats of the same attack within a minute are shown once with a ×N count. Existing log files, rotated ones included, are imported once on update. The page still updates live.
- Settings → Monitoring: how long website log files are kept (7 to 366 days, default 31).
- Profile → Password confirmation: each account can choose to confirm its password once per sign-in for sensitive actions, instead of every 15 minutes.

### Changed
- A password confirmation for sensitive actions now lasts 15 minutes (was 10).

### Fixed
- WAF statistics and website logs looked reset every day: after the nightly log rotation nginx could not reopen the logs (permission denied) and kept writing to the rotated file, which was then compressed. nginx now reloads after rotation, so no log lines are lost.
- Website logs were never rotated on systems without logrotate; it is now installed with the panel and when the log setting is saved.

## [0.25.2] - 2026-12-12

### Fixed
- Copying the top folder of a website (or of the server) in the file manager copied the copy into itself without end until the 10 GB limit or a full disk. It is now refused like copying any folder into itself.

### Security
- The link to a release's notes is only shown when it is an https address.

### Changed
- CI also runs staticcheck.

## [0.25.1] - 2026-12-11

### Fixed
- The command after a Git deploy did not find Node.js, Python or Go installed from the App Store ("npm: not found"), and ran the newest PHP instead of the website's own version. It now gets the same runtimes as the website's terminal, and composer and npm keep their caches in the website's data folder.

## [0.25.0] - 2026-12-11

### Added
- Deploy history on a website's Git tab: every deploy, by hand or on push, with its status (running, succeeded, failed), start time, duration, what started it and the error, updated live. Each row opens the full log. Deploy now opens the live log right away, and the log ends with the commit that is now in place.
- The Git tab explains what to put in the webhook form: leave Secret empty, and turn SSL verification off when the panel uses its own certificate.

## [0.24.0] - 2026-12-11

### Added
- Monitoring page with alerts: CPU, memory, disk and load above a threshold for a chosen time, stopped services, an offline server agent, certificates close to expiry, failed backups, sign-ins from a new IP, repeated failed sign-ins, WAF attack spikes and new KitePanel versions. Alerts resolve themselves when the problem goes away; repeats are throttled.
- Notifications by email (SMTP), Telegram and webhook, with a test button. Secrets are stored encrypted and never shown again.
- Uptime checks per website (status code and optional keyword, every 1 to 60 minutes) with 24-hour history, and a health card on the Dashboard.
- Process list (CPU, memory, user, command line with secrets masked) with stop and kill for processes that are safe to stop.
- Sessions on the Profile page: see where you are signed in and sign out one device or all others.
- Two-factor recovery codes, shown once, each usable once. Owners can require two-factor authentication for admins or for everyone, and set an idle time after which sessions end.
- Identity confirmation (password and 2FA code) before sensitive actions when the last one is older than 10 minutes.
- Website "Access & redirects" tab (with PHP settings for PHP websites): redirects (301/302/307/308, optionally with everything below a path), password protection for the whole website or one folder, maintenance mode with allowed IP addresses, and PHP memory limit, execution time, input vars, workers, blocking shell functions, showing errors and OPcache.
- Git deploy tab: pull a website from a Git repository over https, or over ssh with a deploy key made for that website; run a command after each pull (for example composer install); deploy on every push with a webhook. App websites restart after a deploy.
- Off-site backups: copy every new website, database and full server backup to S3-compatible storage (Amazon S3, Cloudflare R2, Backblaze B2, Wasabi, MinIO), encrypted with your passphrase, keep the newest copies, list them and download one back to the server to restore it. `kite-agent decrypt-backup` decrypts a copy without the panel.
- PHP extensions can be added or removed after PHP is installed (App Store → Manage → Extensions).
- Wildcard certificates through Linode, DNSimple and NS1 DNS.
- Quick search (Ctrl+K, ⌘K or /): jump to any page or website from the keyboard.
- Breadcrumbs on website pages, and the open website tab is kept in the address, so reloading or sharing the link opens the same tab.
- Forms check websites, aliases, database and FTP names, passwords, usernames and email addresses while you fill them in, before anything is sent.

### Changed
- README and SECURITY now say correctly that database passwords are stored encrypted so they can be shown again (the case since 0.8.0).
- The logo is bundled with the app instead of served from the public folder.
- Dependencies updated (golang.org/x/crypto 0.61.0, golang.org/x/sys 0.51.0, Vite, React Router, CodeMirror, Lucide).
- The panel sends its scripts and styles compressed with Brotli or gzip, prepared when the panel is built: the main script is about 120 KB instead of 450 KB.
- Lists that open something on click (websites, users, cron jobs, files, jobs and others) work with the keyboard: Tab to a row, Enter to open it, arrow keys to move.
- Sections show grey placeholder lines while loading instead of a spinner, so the page does not jump.
- Large source files are split by topic, and new tests cover the encryption helpers, configuration, protocol and the web app (Vitest). Each change is checked automatically on GitHub (tests with the race detector, vulnerability scans with govulncheck and npm audit), and Dependabot proposes dependency updates.

### Fixed
- After a session expired, the login page in Indonesian did not explain that you need to sign in again.
- On phones the account button was pushed past the edge of the top bar. The theme switch now sits in the account menu on small screens.
- On phones and tablets the website list scrolled sideways inside its table. It is now a list of cards there, like the other lists.

### Security
- The panel's systemd unit is hardened further: no capabilities except binding low ports, hidden processes of other users, no writable and executable memory, system call and address family filters.
- Signing out, changing the password or ending a session now also closes that session's live connections and open terminals.
- Wrong two-factor codes end a half-finished sign-in after 5 tries, and changing the password is rate limited.
- The client IP behind a reverse proxy is taken from the last X-Forwarded-For entry, so it cannot be spoofed by the visitor.

## [0.23.1] - 2026-12-11

### Changed
- Every WAF tab is live: Overview, Attack map, Events, Websites (new "Blocked (24h)" column), Block & allow (auto-bans) and Region (new count of region blocks) update by themselves as attacks are logged, with a "Live · updated" time. Changes made by another admin show up without reloading.
- Monitoring pages are live as well, with a "Live · updated" time, and refresh nothing while the browser tab is hidden: Logs (panel activity the moment it is recorded, website, SSH, system and software logs, with a Live switch that also pauses while older lines are open), Security, Docker, Backups, Websites (traffic every 15 seconds instead of every minute), a website's Logs, App and Monitoring tabs, and the Dashboard counts. Cron and Databases follow changes made elsewhere.
- Panel updates show a progress bar and their stages (check, server agent, download with percentage, install, restart), and the page reloads by itself 3 seconds after the new version answers. This applies from the next update on: the dialog belongs to the version being replaced.

### Removed
- The WAF test on the Attack map tab. Its requests came from the server itself, so they could not be shown on the map.

### Fixed
- With "reduce motion" turned on in the system (on Windows: Animation effects off), the attack map drew nothing. Attacks now still appear as arcs that fade out without moving.

## [0.23.0] - 2026-12-11

### Added
- Live attack map on the WAF Attack map tab: each blocked request is drawn as an arc from its country to your server within about 2 seconds, coloured by kind (injection, scanners and bots, flood, access rules), next to a live feed with a block button per IP and counters for the last minute. Motion is off for visitors who prefer reduced motion; the feed still updates.
- WAF test: sends a normal request and 5 harmless attack samples (SQL injection, XSS, path traversal, scanner probe, malicious bot) from the server to a protected website and shows which ones the WAF caught. The samples appear on the map and in Events as coming from 127.0.0.1.

### Changed
- Confirmations (block an IP, discard unsaved changes, open a link printed in the Terminal) use the panel's own dialog instead of the browser's. Terminal links open only for http and https addresses.
- The WAF watcher reads new log lines every 2 seconds instead of 15, so auto-bans also start sooner.
- The country database takes about 70% less memory on the server.

### Security
- A developer could run code as root through an app website's build: environment variables such as LD_PRELOAD reached the root process that switches to the website user. The build now starts directly as the website user, and loader variables (LD_*, GCONV_PATH, GLIBC_TUNABLES) are refused.
- A website user could publish another website's files (wp-config.php, .env) through nginx with a symbolic link. nginx now follows a link only when it and its target have the same owner; this applies to existing websites when the agent starts.
- An alias could take over a subdomain of another website that serves a wildcard (*.domain). Such aliases are now refused.
- Built with Go 1.27.5 (pinned in go.mod), which fixes four standard library vulnerabilities in net/http and encoding/json (GO-2026-7038, GO-2026-7049, GO-2026-7051, GO-2026-7052).

### Fixed
- Requests from private and reserved addresses (such as 127.0.0.1) were counted as an "Unknown Region" country.
- The server itself (127.0.0.1) could be auto-banned by the WAF.

## [0.22.0] - 2026-12-10

### Added
- Deleting a website can delete databases with it: tick any of the website's databases (owners and admins also see databases linked to no website). Nothing is ticked by default.
- Every save, delete and update now ends with a notification saying whether it worked: background tasks when they finish, direct actions right away, and errors in forms and confirmation dialogs too.

### Fixed
- Deleting a website could keep showing "Deleting…" until the page was reloaded, although the website was gone. A burst of log lines filled the browser's event queue and the "job finished" event was dropped; state events are now never dropped, and pages also check unfinished tasks every few seconds.
- An error in a confirmation dialog was silently ignored.

## [0.21.0] - 2026-12-10

### Added
- App Store search (name, description, category) and a compact list layout; the filter is now All or Installed.
- WAF Events are filtered and paged on the server (rule, IP, path, website, user agent), 50 per page over the newest 10,000 matches, and update live every 5 seconds on the first page.

### Changed
- New design for the default Nginx error pages, with an icon for each status. No scripts, no auto refresh, still no branding or server details.
- The live job log opens only for installs and updates. Other tasks run in the background and report with a notification when they finish; every log is still in Activity.
- The country database card is gone from the WAF Region tab: the database downloads and updates itself.
- The Edit button is hidden on owner accounts in Users; owners edit their own details under Profile.

### Removed
- Website and server categories: the Categories page, the filter, the column and the field in the website form, and the `/api/categories` endpoints. The update drops the `categories` table and the `category_id` columns; user website access is unchanged.

### Fixed
- Filtering WAF Events by a rule (Malicious bot, for example) showed nothing when its blocks were older than the latest 50 events.
- The WAF overview's recent events came from the first protected website only.

## [0.20.0] - 2026-12-10

### Added
- The API keys page shows the panel's certificate key pin and a ready `curl -k --pinnedpubkey …` example, so scripts can reach the API safely over the self-signed certificate.

### Changed
- The panel's self-signed certificate now covers the address you open the panel with, such as a public IP behind NAT (Tencent Cloud, AWS, …) or a domain. curl and other tools no longer fail with "no alternative certificate subject name matches". The certificate keeps its key and is swapped without a restart.
- Agents now pin the panel's public key as well as its certificate, learned on their first connection after the update. The certificate is only reissued once every server's agent is online and pins the key, so no agent loses its connection.

## [0.19.3] - 2026-12-10

### Changed
- **WAF country database is automatic**: it is downloaded as soon as the server is online (no need to open the WAF first, and even before Nginx is installed) and refreshed every month when DB-IP publishes a new one. A failed download is retried after 6 hours. The Update button in the Region tab still works for a manual refresh.

### Fixed
- Jobs stuck on "running" forever after the panel or the agent restarted while they ran. When the agent connects it now reports the jobs it still runs; the server's other open jobs are marked failed ("interrupted … run it again"), and what waits on them (a website's status, for example) is updated.

## [0.19.2] - 2026-12-10

### Added
- **Full restore sets the server up as it was**: full backups list the App Store software that was installed (with its options, such as PHP extensions). A restore installs what this server lacks first, then restores configs, databases and websites, so a restore on a new server runs without installing anything by hand. Software that conflicts with what is installed (MySQL vs MariaDB) is left out with a warning.
- Full backups keep each website's home folder (`/www/sitedata/<domain>`: SSH keys, git and tool settings), and a restore puts it back.
- A restored website or database also gets back its backup schedules, and its users get back their access to it.

### Fixed
- `node: command not found` (also `go`, `python`) in a website's terminal and cron jobs after installing the runtime from the App Store: with no default version chosen in Settings, terminals and cron jobs now use the newest installed version. Installing or removing a runtime updates existing cron jobs.

## [0.19.1] - 2026-12-10

### Fixed
- **Full restore brings back deleted websites and databases**: a restored website or database that the panel no longer lists is added again with its settings, Linux user, cron jobs, WAF settings and SFTP/FTP accounts (their passwords included, so they log in as before). Everything still in the panel is kept as it is: only missing items come back, and restoring twice adds nothing. All of it stays in the one `server_*.tar` file. Websites from backups made before 0.19.1 come back as static websites (change the type afterwards).
- New SFTP accounts could not log in: the password was never set for the SFTP login (only for FTP).
- Restoring a deleted website failed with "group exists" / "unknown user": the leftover group is reused, and deleting a website now removes its group too.
- `nginx -t` failed after a full restore with `unknown log format "kp_waf"`: the WAF's shared nginx file is now part of full backups, and the WAF is re-synced after a restore.

## [0.19.0] - 2026-12-10

### Added
- **Upload backup** (Backups page): upload a full server backup (`server_*.tar`), a website archive (`.tar.gz` or `.zip`), a database dump (`.sql`, `.sql.gz` or PostgreSQL `.dump`) or a panel backup (`panel_*.tar.gz`), with a progress bar. The file is checked by its content when complete, stored as `<name>_<time>-up.<ext>`, listed with an "uploaded" badge and restored like any backup. Free disk space is checked first.
- **Website backups as .zip or .tar.gz**: choose the format in "Back up now" and in schedules. Zip archives are made and unpacked as the website's own user.
- **Restore website files from another host**: restore a website archive into the document root only (for example a cPanel or aaPanel export, or a zip of `public_html/`). A single top folder in the archive is unwrapped; logs and panel folders are kept.
- Database restore from plain `.sql` dumps (MySQL and PostgreSQL) and from `.sql.gz` for PostgreSQL.

### Fixed
- **Moving to a new server**: `kitepanel restore` with a backup from another server no longer locks out the new server's agent ("agent offline"). The restored panel takes this server's agent identity, and `/etc/kite-agent/agent.json` is updated (the old file is kept). Run the restore as root, then `systemctl start kitepanel && systemctl restart kite-agent`.
- Two backups of the same website made in the same second (for example the safety copy made before a restore) no longer overwrite each other.
- Uploaded backups are never removed by schedule retention or by the disk cleaner.

## [0.18.0] - 2026-12-10

### Added
- **Per-website runtime versions in the terminal and cron**: a website's terminal and its cron jobs now use the website's own version. `php` (and `composer`, `phpize`, …) is that website's PHP version; for Node.js, Python and Go websites, `node`/`npm`, `python`/`pip` and `go` are the website's version. Websites with different versions no longer share the server-wide `php`.
- **Settings > Default runtimes**: choose the PHP, Node.js, Python and Go version that the server terminal and server (root) cron jobs use, and that a website uses for the runtimes it does not pin itself. "System default" keeps today's behaviour.
- Changing a website's PHP or runtime version, or a default runtime, updates the cron schedule so scheduled jobs use the new version.

### Fixed
- On Debian, a terminal's login shell reset `PATH`, losing `/opt/kitepanel/bin`. The agent now installs `/etc/profile.d/kitepanel-path.sh`, which only restores the PATH a panel terminal was opened with.

## [0.17.0] - 2026-12-10

### Added
- **App Store shows which versions this server can install**: the install dialog asks the agent, which checks the server's package repositories and those the install would add (for example the Ondřej Surý PHP repository). Versions that are not built for the server's OS release are greyed out as "not available for this OS". Applies to apps with one package per version (PHP, PostgreSQL); the answer is cached for 30 minutes.

### Fixed
- Installing a version no repository offers (for example PHP 8.6, or any PHP but 8.5, on Ubuntu 26.04 while the PPA has no builds for it yet) now stops before `apt-get install` with one clear message, instead of a "Unable to locate package" error per package. A missing extension is named, so it can be deselected. The repository added by the failed install is removed again, as before.

## [0.16.0] - 2026-12-09

### Added
- **Local test server** for development: `make dev-server` runs the current code in an Ubuntu 24.04 container with systemd, installed by `scripts/install.sh` exactly as on a VPS, so nginx, PHP, MySQL, website users, files, cron and the terminal really work. `make dev-server-update` reinstalls after code changes (data is kept); `scripts/dev-server.sh info|shell|logs|stop|start` and `make dev-server-down`. Ports on 127.0.0.1: panel 34000, websites 8080/8443, database tools 8888.

### Removed
- **Docker Compose website type**: no longer offered when creating or editing a website. Run a project with `docker compose` (for example from a website terminal with Docker access) and put a **Reverse proxy** website in front of it. Existing Docker Compose websites keep working.

## [0.15.0] - 2026-12-09

### Added
- **Allow Docker in the terminal** (website > Settings, Docker admins only, off by default): adds the website's Linux user to the `docker` group, so `docker` and `docker compose` work in the website's terminal (open a new terminal after saving). Turning it off removes the user from the group. Every change is in the audit log.

### Security
- Docker access is root access to the server: with this option, anyone who controls the website (a hacked PHP script, its cron jobs, its terminal) can take over the server. Turn it on only for trusted websites.
- The website terminal keeps only the `docker` group, and only when the website was given Docker access; other supplementary groups are still dropped.

## [0.14.0] - 2026-12-09

### Changed
- **The Docker page only monitors and deletes.** It lists containers (with logs), Compose projects, images, volumes and networks, and can remove them or clean up. Starting, stopping, pausing and restarting containers, pulling images, and creating, editing or running Compose projects were removed: containers are run by **Docker Compose websites**, whose compose file is checked first. Compose projects made on the Docker page before keep running; they can only be deleted from the panel now. The limit is enforced by the server agent, not only hidden in the page.

## [0.13.1] - 2026-12-09

### Fixed
- **Installing Docker (or another app with its own repository) failed with `Conflicting values set for option Signed-By`** when the server already had that repository set up by hand with another key. The App Store now uses the repository that is already there instead of adding a second copy.

## [0.13.0] - 2026-12-09

### Added
- **Docker Compose websites**: a new website type that runs the Compose project in the website folder (`compose.yaml` and your Dockerfile). Nginx forwards the domain, with SSL, WAF and error pages, to the port the project publishes on 127.0.0.1. The App tab lists the containers and their output, with *Build & start* (`docker compose up -d --build`), *Restart* and *Stop*. The website user never gets access to Docker: the panel runs Compose for it. *Create and start a sample compose.yaml* serves a starter page from an nginx container. Deleting the website removes its containers; named volumes are kept.

### Security
- Before every start the compose file is resolved as the website user (it can only read that user's files) and checked. Privileged containers, extra capabilities, devices, host networking/PID/IPC, the Docker socket, bind mounts, build contexts and env files outside the website folder (symlinks resolved), volume driver options, and ports not published on 127.0.0.1 are refused. Docker runs only the checked copy, never the file in the website folder. Starting containers needs the Docker permission.

## [0.12.0] - 2026-12-09

### Changed
- **The website folder stays truly empty**: the panel's data for new websites (PHP sessions, uploads and logs, cron logs, Go cache) moved from the hidden `.kp` folder to `/www/sitedata/<domain>`, outside the website folder. The website user's home folder moved there too, so shell history from the terminal no longer lands in the website folder. Websites created with 0.11.0-0.11.1 are moved automatically once after updating (their `.kp` folder is moved, not deleted).
- **Document root is free**: it starts at the website folder itself for every application, Laravel included. In website settings, click the field to pick one of the website's folders (and its subfolders), or type any path.

### Fixed
- The starter `index.html` was not created when the website folder already existed (for example files kept from a deleted website). It is now written unless the folder already has an `index.html` or `index.php`, and the job log says when it is skipped.
- The website settings form was reformatted by mistake in 0.11.1; its code style is restored.

### Security
- The panel never changes permissions through a symlink a website user placed in a folder it manages.
- PHP's `open_basedir` covers only the website folder and its own temp folder in `/www/sitedata`.

## [0.11.1] - 2026-12-09

### Fixed
- **Document root could not be left empty** for Laravel websites: the field silently went back to `public`. Leaving it empty now serves the website folder itself for every preset except Laravel, which shows a warning and keeps `public` (its folder holds `.env`, `storage/` and `vendor/`).

### Changed
- New websites no longer get a `public/` folder, not even Laravel (its project brings `public/`, and `composer create-project` needs an empty folder). The panel does not create the document root folder of a new website.
- The optional starter `index.html` is written to the website folder itself, and is offered only when the website serves its own folder.

## [0.11.0] - 2026-12-09

### Changed
- **New websites start with an empty folder**: `/www/wwwroot/<domain>` no longer gets `public/`, `logs/`, `tmp/` or `app/`. Website files (or the Node.js, Python or Go app code) go straight into the website folder. PHP sessions, uploads and logs, cron logs and the Go cache live in the hidden `.kp/` folder, which nginx never serves and Files will not delete. The Laravel preset still uses `public/`. Existing websites keep their current layout.

### Added
- **Starter page option** when creating a website: *Create a starter page (index.html)* for PHP and static websites, or *Create a sample app* for Node.js, Python and Go, to check the website works. Off by default.

### Security
- A website using the old layout cannot use its own folder as document root (it would expose `logs/` and `tmp/`), and `.kp` can never be a document root.

## [0.10.0] - 2026-12-09

### Added
- **Delete a website with its databases**: the delete dialog offers *Also delete its databases* (listed by name) when the website has linked databases. They are dropped only after the website itself was deleted, so a failed delete leaves them untouched. Needs the right to manage databases.
- **Actions column in Websites**: manage, open its files, or delete a website straight from the list.
- **Move files by drag and drop**: drag files or folders onto a folder, a breadcrumb or the *Up one folder* button to move them (all selected items move together). Files dropped from your computer onto a folder are uploaded into it. *Move* in the row menu and the selection bar does the same from the keyboard or a phone. A folder cannot be moved into itself.
- **Code editor with syntax colours**: every editor (Files, Nginx config, error pages, app configuration) highlights code like Sublime Text (Monokai), with the language picked from the file name: PHP, HTML, CSS, JavaScript/TypeScript, JSON, Python, SQL, XML, YAML, Markdown, Nginx, shell, INI/.env, TOML, Go and Dockerfile. Tab and Shift+Tab indent, brackets match and close, multiple cursors, folding, and Ctrl+F search. Ctrl/Cmd+S saves in every editor. Esc then Tab leaves the editor. The editor is loaded only when opened.

### Changed
- Deleting a website reports the outcome: on success you are taken back to Websites with a confirmation; if it fails you stay on the page with the error and the log.
- New PHP and static websites start with an empty `public/` folder instead of a placeholder page.

## [0.9.1] - 2026-12-09

### Fixed
- **Creating a website failed with `unknown "kp_waf_reason" variable`** after a website protected by the WAF had been deleted: the WAF's shared nginx file still referred to it. The variable is now always declared, deleting a website also removes its WAF settings, and the WAF files are rewritten once after updating so affected servers are repaired.

## [0.9.0] - 2026-12-09

### Added
- **Clean up the server** (broom button in the top bar, owners and admins): measures what can be freed, then deletes only what you tick: package cache and unused packages (old kernels included), system journal older than 7 days, rotated system logs, temporary files untouched for 10 days, crash reports, Docker leftovers (volumes are kept), old backups beyond the newest N per website/database, and website logs above a size limit. The live log is shown while it runs and every clean-up is in the audit log. Files are removed without ever following a symlink.
- **Error pages** (website > Error pages): errors nginx produces itself (missing file, PHP or app not responding, upload too large, WAF block, disabled website) show a clean, neutral page with no server name or version. Errors sent by the website's own code (a Laravel or WordPress 404, an app's 500) are never replaced. Per website: default pages, your own HTML per status code (with preview), or nginx's plain pages. Existing websites get the pages the next time they are saved or after Repair.
- **Nginx config editor** (website > Nginx, owners and admins): edit the website's own nginx config with line numbers. It is tested with `nginx -t` before it is applied and the previous file is kept if the test fails; *Use generated config* goes back to the panel's config. Repair keeps your config.
- **Document root**: PHP and static websites can serve another folder than `public/` (for example `public_html` or `web`). A missing folder is created as the website user; `logs/`, `tmp/`, hidden folders and `..` are refused.
- Tables open on a click anywhere on the row, like Files: websites, activity, Docker containers (logs) and Compose projects, cron jobs, users, backup schedules and WAF websites.

### Changed
- Updating KitePanel keeps the terminal log on screen through the restart and reports the version that came back; the page reloads only when you click *Reload page*.
- The "new version available" dialog appears at most once a day until the panel is updated, instead of once per version.
- Terminals and log views are black in both light and dark mode, so they no longer blend into the dark theme.

### Fixed
- phpMyAdmin returned 404 after logging in: it was told it lived at `/index.php` instead of `/<secret>/phpmyadmin/index.php`, so it redirected to `/index.php?route=/`. Servers that already published phpMyAdmin get the corrected config automatically once after updating.

## [0.8.0] - 2026-12-09

### Added
- **Database passwords in the list**: Databases has a Password column, masked, with buttons to show and copy it. Passwords are kept encrypted with the panel key and saved only once the server confirms them; every view is recorded in the audit log. Databases created before this version show "-" until their password is reset once.
- **Update terminal**: updating KitePanel opens a live log of every step (release check, server agent update with its own log, download and signature check, install, restart), so you can follow it and see where it stops.
- **Changes before updating**: a new release opens a dialog with its changelog and an *Update & restart* button, and the update dialog has a *What's changed* button. The "updated to" notice is a dialog too.
- **Search engine crawlers are never blocked by the WAF**: Google, Bing, Apple (Applebot) and DuckDuckGo crawlers pass WAF rules, region blocks, rate limits and auto-bans. They are recognised by the IP ranges each engine publishes, refreshed daily; a crawler user agent alone is not trusted. If one list cannot be downloaded, its saved ranges are kept.
- Files: click anywhere on a row to open the folder or file.

### Changed
- Downloads lists only installs and updates that are running, paused or stopped, and is empty when nothing runs; finished and failed jobs are in Activity.

### Fixed
- Files and the website Terminal failed with "invalid file scope" (or "invalid user") for websites created since 0.6: their Linux users (`kp` + 12 hex characters) were rejected.
- A flaky test failed when run in the first minute of an hour.
- Dashes in titles and messages are plain hyphens.

## [0.7.2] - 2026-12-09

### Added
- Line numbers in the file editor (Files) and in the app configuration file editor (App Store). Long lines no longer wrap, so the numbers stay aligned; scroll sideways to read them.

### Fixed
- MariaDB or MySQL stopped starting ("systemctl start mariadb failed") when another control panel (BT/aaPanel) wrote `/etc/my.cnf` after the install, pointing the server to that panel's data folder. Starting, restarting or reloading the database, saving its settings and Repair now stop with a clear message and the command to move the file away, instead of a bare failure. Repair also warns while the server still runs, since its next restart would fail.
- When a service fails to start or restart, the job log now shows the last lines of its system log, so the real cause is visible in the panel.

## [0.7.1] - 2026-12-09

### Fixed
- Issuing the first SSL certificate for a website marked it as HTTPS but kept serving it over plain HTTP: the HTTPS server block is now written right after the certificate is obtained. Websites already affected are fixed by running Repair, or by turning *Serve over HTTPS* off and on.
- Websites returned 502 Bad Gateway, or another panel's pages, when the nginx of another control panel (BT/aaPanel, `/www/server/nginx`) was still running or had taken over `nginx.service`. Creating or saving a website and installing Nginx now stop with a clear message and the commands to hand ports 80/443 back to KitePanel's nginx, and Repair no longer restarts the other panel's nginx.

## [0.7.0] - 2026-12-08

### Added
- **Create a database with a website**: *Add website* can also create a database and its user, named after the domain and linked to the website; the login is shown once after creation.
- **Automatic database ports**: when MySQL, MariaDB or Redis is installed and its default port is already used (for example by a Docker container), it is set up on the next free port. The real port of MySQL, MariaDB, PostgreSQL and Redis is shown with database logins and in the app settings, where it can also be changed.
- **Folder tabs in Files**: open folders in tabs; they are kept when you leave Files and the last one opens again when you come back.
- **Terminal in a dialog**: the Terminal button in Files and on a website page opens the shell in a dialog, so you stay on the page. A website page also has a *Files* button that opens its folder in a tab.
- *Generate* button for database names; names already in use are flagged before submitting.

### Fixed
- Creating a database failed with "database client not found" on MariaDB 11, which only ships the `mariadb` command. The same applied to MySQL root checks and database backups.
- A database or user that already exists on the database server (created outside KitePanel) is now refused with a clear message; a create that fails half-way no longer leaves a database behind, so the same name can be used again.
- The terminal text no longer touches the edges of its frame.

## [0.6.9] - 2026-12-08

### Fixed
- Adding a PHP website (for example Laravel) on PHP 8.5 failed with "FPM initialization failed": PHP-FPM 8.5 no longer accepts `#` comments, which KitePanel wrote at the top of its pool files. Pool files now use `;` comments. phpMyAdmin on PHP 8.5 had the same problem.
- When a PHP-FPM configuration test fails, the job log now shows the actual reason instead of only "FPM initialization failed".
- App Store: the selected version jumped back to the newest one every time the server status refreshed, so an older version (for example MySQL 8.4) could be installed as the newest one instead.
- Installing MySQL stops with a clear message, and the commands to clean up, when packages of another MySQL version are still installed, instead of failing with an apt dependency error.

## [0.6.8] - 2026-12-08

### Added
- **Update banner**: when a new release is published, every open panel shows it within 15 minutes, without a reload, with what is new in it and *Update now* / *Later*. After an update the banner shows what changed in the new version once.

### Fixed
- After updating and restarting, the top bar could keep offering the update that had just been installed (the browser kept an old check for hours). The check is now kept by the panel itself, so a restarted panel only offers newer versions.
- Installing MySQL or MariaDB stops with a clear message when `/var/lib/mysql` still holds the other server's data, which it cannot open; the message shows how to back it up and start empty.
- After installing MySQL, a root user without a password is switched to socket login (`auth_socket`), so only the server's root user can log in as the database root.

## [0.6.7] - 2026-12-08

### Fixed
- When an install failed after its packages were installed (for example the service did not start), 0.6.6 also removed the software's repository, so it could no longer be updated. The repository is now only removed when the packages themselves were not installed.

## [0.6.6] - 2026-12-08

### Fixed
- MySQL installs failed with "EXPKEYSIG B7B3B788A8D3785C": the MySQL repository key is now fetched by fingerprint, which includes its extended expiry (2027).
- A failed install no longer leaves its repository behind. A broken repository (for example one with an expired key) made `apt-get update`, and so every later App Store install, fail; the sources and keys the failed install added are now removed again.
- The agent now refuses to install software that conflicts with what is installed on the server (for example MySQL while MariaDB is installed), even when the panel's list of installed apps is out of date. Before, apt could silently remove the other database server.

## [0.6.5] - 2026-12-08

### Fixed
- A package config file that had been deleted (for example `/etc/mysql/mariadb.cnf` after another panel was removed) stayed missing after installing from the App Store, so MariaDB read the wrong settings and did not start. Installs, updates, Repair and stopped jobs now restore missing config files and still keep changed ones.
- Installing MariaDB or MySQL now stops at once with a clear message when `/etc/my.cnf` from another control panel (aaPanel, BT, …) is present, instead of failing inside dpkg. The message says how to move it away; existing data is not touched.

## [0.6.4] - 2026-12-08

### Added
- **Downloads** (download icon in the top bar, admins): every App Store install, update and removal with its current step. **Pause** freezes the running install, **Start** resumes it or runs a failed or stopped one again, **Stop** ends it and finishes half-installed packages so apt keeps working, **Uninstall** removes software that was installed. A paused install keeps the package manager locked, so other installs wait.
- **The server agent updates itself**: *Update now* first updates the agent to the same signed release (checked with the same ed25519 key, downgrades refused), then the panel. The update dialog shows the agent version and offers *Update agent* when it is behind. Agents older than 0.6.4 must be updated by hand once; the dialog shows the command.

### Fixed
- Some App Store installs (for example MariaDB) never finished: a service started by the package kept the install's output open, and the agent waited for it forever. The agent now stops waiting once the command has exited, without disturbing the service.

## [0.6.3] - 2026-12-08

### Fixed
- PHP and Apache installs from the Ondřej Surý PPA (Ubuntu) failed on Ubuntu 26.04 with "untrusted public key algorithm: rsa1024": the PPA's current RSA-4096 signing key is now used. A broken PPA key also made every other App Store install fail, because `apt-get update` stopped on it.

## [0.6.2] - 2026-12-08

### Fixed
- App Store installs (for example Nginx) failed with "end of file on stdin at conffile prompt" when a config file of the package already existed on the server. Package installs, updates and Repair now keep the existing config file instead of waiting for an answer.

## [0.6.1] - 2026-12-08

### Fixed
- Release builds reported their version as `x.y.z-dev`, so the panel kept offering the same update after installing it.
- The installer failed on Ubuntu with "URL rejected: Malformed input": `/etc/os-release` overwrote its version setting.
- The installer, self-updater and footer link now point to the `Kovra-Labs/kitepanel` repository.

## [0.6.0] - 2026-12-08

### Added
- **Repair** (wrench in the top bar, admins): one click checks the panel database, data-folder permissions and (optionally) re-downloads the signed panel program; restarts crashed web servers, PHP-FPM, databases and app websites after a config test, with their last log lines; rebuilds missing or broken Nginx / PHP-FPM website configs from the panel; finishes interrupted package installs and warns about full disks. Results are shown as a report and kept for the next visit.
- **Full server backup**: one archive with every website, every database (with its users and their password hashes), the panel data and the managed server configs (Nginx, PHP-FPM, SSL certificates, cron, app services, SSH/FTP/Fail2ban/firewall rules). Run now or on a schedule; restore all of it or only websites, databases or configs. `kitepanel restore` accepts the full archive to bring the panel back on a new server.
- **Requests chart per website**: the Websites list shows requests over the last 24 hours as a sparkline with the total and server errors, refreshed every minute.
- **English / Bahasa Indonesia**: choose the language from the account menu or the sign-in page (English by default, remembered per browser). Every screen is translated, including server error messages, job titles, App Store descriptions and dates. The Indonesian dictionary only loads when it is chosen.

### Changed
- **UUID identifiers**: every panel record (servers, websites, users, jobs, backups, …) now uses a UUIDv7 instead of a number. Existing data is migrated automatically on start and existing websites keep their Linux user. API clients that stored numeric ids must re-read them. Older agents keep working until they are updated.
- Pages use the full width of the window.

### Security
- The panel now creates every file with umask 077 (data folder, database, backups); Repair fixes the modes of existing files.

## [0.5.0] - 2026-12-08

### Added
- **FTP / SFTP accounts** (new FTP page): logins locked to one website's folder that act as the website's own user. SFTP works through OpenSSH (chroot, no shell, no forwarding); FTP/FTPS through Pure-FTPd, new in the App Store (virtual users only, TLS, passive ports 39000-39999). Developers can create accounts for their own websites. Passwords are shown once and never stored.
- **Backups** (new Backups page, admins): website files, databases (mysqldump / pg_dump while online) and panel data (database snapshot + encryption key). Run now or on a daily/weekly schedule with "keep the newest N"; download, restore and delete. A website restore first backs up the current files and swaps files in as the website user. Panel data is restored with `kitepanel restore <file>`.
- **Wildcard SSL with DNS verification**: add a Cloudflare or DigitalOcean API token (encrypted on the panel) and issue a certificate for `domain` + `*.domain`; renewals keep working through certbot.
- **Terminal in a folder**: open a terminal from a website (in `/www/wwwroot/<domain>`, as the website user or root) or from any folder in Files. The audit log records the folder and user.

### Fixed
- Row action menus (…) are no longer cut off by cards and tables: they open above when there is no room below.
- Backups and FTP tables fit on phones.

## [0.4.0] - 2026-12-08

### Added
- **Config files**: edit the main configuration files of Nginx, Apache, OpenLiteSpeed, Caddy, PHP (FPM, CLI, php-fpm.conf), MariaDB, MySQL, PostgreSQL (incl. `pg_hba.conf`), Redis, Memcached, Docker, Supervisor and Fail2ban from App Store → Manage. Each save is backed up, validated (`nginx -t`, `php-fpm -t`, …) and rolled back if the test or the reload fails.
- **Reload** next to Start / Stop / Restart for every service.
- **Website monitoring**: a Monitoring tab per website with requests, visitors, bandwidth, server errors, top pages, visitors, responses, status codes and referrers (1 h – 30 days, rotated logs included).
- **phpMyAdmin and pgAdmin** buttons in Databases. Both are served by Nginx on their own HTTPS port (default 888) under a random secret path; phpMyAdmin runs in its own PHP-FPM pool and user, pgAdmin 4 (new in the App Store, from PyPI) in its own Python environment.
- **Login captcha**: after 3 failed sign-ins (per IP or username) the login form also asks for a 5-digit image code.
- **Unique access** on new installs: random panel port, random security entrance path, random owner username and password, all printed at the end of the installer as one URL.
- App logos in the App Store, Dashboard cards for installed software and websites, and a footer.

### Changed
- Websites now live in `/www/wwwroot/<domain>`.
- The panel name is fixed to KitePanel and no longer configurable.
- Dashboard charts are more compact.

### Fixed
- Tab bars no longer show a vertical scrollbar (e.g. on the website page).

## [0.3.0] - 2026-12-08

### Added
- **Logs**: one place for panel activity, website logs (access, error, app output, WAF blocks), SSH logins, system audit logs (journal, syslog, auth, kernel, packages, firewall) and software logs. Filters, "load older" paging and CSV export.
- **Logs API**: read-only `/api/v1/logs/...` endpoints with scoped API keys (per log type and website, IP allow-list, expiry, rate limit). Keys are shown once and stored hashed.
- **Files**: file manager with editor, chunked upload, download, copy/rename, permissions, owner, zip/tar.gz compress and extract. Admins browse the whole server; developers only the folders of their websites, acting as the website user.
- **Docker**: containers (start, stop, restart, pause, logs, remove), Compose projects with an editor, images (pull, remove, clean up), volumes and networks.
- **Security**: security score with fixes, UFW firewall rules and default policy, SSH hardening (port, root login, passwords, auth tries) checked with `sshd -t`, Fail2ban SSH jail, bans and unbans, listening ports.
- **WAF**: native-nginx web application firewall per website: SQL injection, XSS, path traversal, scanner probes, malicious bots, custom URL/user-agent rules, per-IP rate limiting (CC), block/allow lists, country blocking (DB-IP Lite), auto-ban, log-only mode, traffic overview, attack map and event list.
- Websites can run **Node.js, Python and Go** apps as systemd services behind Nginx, with runtime versions from the App Store, encrypted environment variables, build command and app logs.
- Go runtime in the App Store.
- Panel version, update check and "What's new" in the top bar.
- `VERSION` file and this changelog.

### Changed
- The Audit log page moved into Logs → Panel (`/audit` redirects there).
- Panel updates moved from Settings to the top bar.
- Tables become card lists on phones and tablets; all pages were checked for horizontal overflow and double scrollbars at phone, tablet and desktop sizes.

### Fixed
- The dashboard could scroll twice (page and content) because hidden chart tables escaped their container.

### Security
- File operations go through `os.Root`: no `..` or symlink can leave the allowed folder; hard-linked files, setuid bits and archive entries that escape the target are refused.
- Firewall and SSH changes always keep the SSH and panel ports reachable, and SSH changes are rolled back if `sshd -t` fails.
- Docker container details never send environment variable values to the browser.

## [0.2.0]

### Added
- Websites on Nginx: static, PHP (per-site PHP version, FPM pool, Linux user, `open_basedir`) and reverse proxy with WebSockets; aliases; WordPress/Laravel presets; categories.
- Let's Encrypt certificates with auto-renewal, force HTTPS and HSTS.
- Databases and users for MariaDB/MySQL and PostgreSQL, with password reset.
- Cron jobs per website or system-wide, run now, logs.
- Web terminal (admins only, audited).
- Per-website access for developers and viewers.

### Changed
- Single-server focus: the dashboard monitors this server; remote servers were removed.
- The installer installs nothing else; every service comes from the App Store.

## [0.1.0]

### Added
- Panel and root agent with pinned TLS between them.
- Realtime monitoring with history.
- App Store with official-source recipes, upstream version and end-of-life checks, daily patch auto-update.
- Users with roles, two-factor authentication and an audit log.
- Settings: name, theme colour, security entrance, IP allow-list, sessions, data retention.
- Signed panel self-update with rollback; installer for Ubuntu and Debian.
