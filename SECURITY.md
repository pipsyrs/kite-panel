# Security policy

Please report vulnerabilities privately through GitHub Security Advisories
("Report a vulnerability" on the repository's Security tab). Do not open public issues for security bugs.

## Supported versions

| Version | Status |
|---|---|
| Latest release | Gets security and bug fixes |
| 0.30.0 or later | Update to the latest release to get fixes |
| Before 0.30.0 | **End of life**: no fixes, and updates from them are not tested |

Leaving an old version: see the [upgrade notes](docs/UPGRADE.md#end-of-life-versions-before-0300).

## Design notes

- The controller runs as an unprivileged `kitepanel` user under a hardened systemd unit (no capabilities except binding low ports, `ProtectProc=invisible`, `MemoryDenyWriteExecute`, `SystemCallFilter=@system-service`, restricted address families and namespaces).
- Privileged work happens in the local `kite-agent`. App installs only run recipes embedded in its binary (the panel selects app, version and options from an allow-list). Website, database, cron and config payloads are re-validated by the agent (`internal/spec`) and rendered from its own templates; configs are tested and rolled back on failure.
- By design, the browser **Terminal** and **system cron jobs** execute owner/admin-chosen commands as root. They need the `terminal` / admin permission, are written to the audit log, and terminal sessions close after 30 minutes idle (max 5).
- Each website runs as its own Linux user with its own PHP-FPM pool (`open_basedir`); website cron jobs run as that user. Developers can only reach websites assigned to them.
- **Apache and Caddy per website** run as the website's user in a hardened systemd unit, and their configs (also custom ones) are tested and loaded as that user, never as root. They listen on 127.0.0.1 only and refuse requests without a token that Nginx adds, so other local users cannot go around the WAF or a password. The token is not passed on to PHP.
- Binaries executed as root live in `/opt/kitepanel/bin`, owned by root and not writable by the panel user.
- **Database users** get exactly one database: `_` and `%` are escaped in every MySQL `GRANT`. Dumps are imported with the client's own commands turned off (`--binary-mode`). Restores and uploaded dumps run as the database's own user, not as the superuser; only a full server restore, whose archive is KitePanel's own, keeps the superuser.
- **Writes in website folders** by the root agent work on open file handles below the website folder, so a link placed by the website user is not followed.
- Database passwords are passed to the database over stdin and redacted from job logs. The panel keeps them sealed with its encryption key (AES-GCM) so they can be shown again; showing one needs a recent identity confirmation.
- Agent ↔ controller traffic is TLS with certificate pinning (self-signed) or CA validation, authenticated by a secret stored hashed.
- Neither side sends a message above the 8 MiB read limit: log and history answers stop at a byte budget, because visitors decide how long a log line is.
- App environment variables are sealed like database passwords; users who may not change the website see only their names.
- Enrollment tokens are single-use and expire after one hour.
- Passwords use argon2id; TOTP seeds are encrypted at rest (AES-GCM); session and agent tokens are stored as SHA-256 hashes.
- **Sessions**: each user sees and can end their sessions; changing the password, signing out or ending a session also closes its live connections and open terminals. Sessions end after a configurable idle time. Owners can require two-factor authentication for admins or for everyone.
- **Sudo mode**: sensitive actions (users, API keys, settings, showing database passwords, panel backup download and restore, the terminal, notification channels, off-site storage, stopping processes) need the password (and 2FA code) again when the last confirmation is older than 15 minutes (or once per sign-in, if the user chose that). Confirmations are rate limited per user.
- **Two-factor recovery codes**: 10 single-use codes, stored as SHA-256 hashes and shown once. Wrong 2FA codes are limited per user and end the half-finished sign-in after 5 tries (each try is counted before it is checked); a TOTP code cannot be used twice. The failure counters are only cleared by a complete sign-in, and at most 4 password checks run at once.
- **Notifications** (email, Telegram, webhook): secrets are sealed, never returned by the API, and never written to errors or logs. Webhooks may not point at loopback, link-local or metadata addresses and do not follow redirects.
- **Off-site backups** (S3-compatible): keys and the passphrase are sealed on the panel, passed to the agent only inside the job (never stored in job rows or logs), and only sent over HTTPS to a host that is not loopback or link-local. With a passphrase, backups are encrypted before upload (argon2id key, AES-256-GCM in numbered chunks, so a cut, reordered or extended file fails to decrypt); `kite-agent decrypt-backup` reads them without the panel.
- **Website access rules** (redirects, password protection, maintenance mode, PHP settings) reach nginx and PHP-FPM only after strict validation (no quotes, braces, `;`, `$`, spaces or newlines in paths and targets) and are tested with `nginx -t` / `php-fpm -t`. Password protection stores bcrypt hashes in a file readable only by root and nginx's group; the API never returns them.
- **Git deploy** runs git and the deploy command as the website user, with https or ssh only (`GIT_ALLOW_PROTOCOL`), no prompts and repository addresses that cannot be read as options. Each website has its own SSH deploy key in a root-owned folder outside the website and outside the panel's data folder. A webhook address carries a random token stored as a hash; wrong tokens are rate limited per IP.
- **Docker Compose websites** (no longer offered, still run): the agent checks the resolved project before every start and restart. Docker itself follows bind mounts again when it restarts a container on its own, so treat the users of such a website as trusted.
- **Encryption key**: `sudo kitepanel rotate-key` encrypts every stored secret with a new key. A change that is cut off (power loss) is finished or undone at the next start.
- A database update runs completely or not at all; if it fails, the panel goes back to the previous version by itself.
- Releases can be rebuilt byte for byte from their commit (same Go and Node version) and carry a CycloneDX list of what is inside.
- Panel and agent updates are verified against an ed25519 public key compiled into release builds; the installer checks the same signature. The signed tarball states its version, so an old release cannot be offered as a new one.
- **Files** run inside `os.Root` scoped to `/` (admins) or `/www/wwwroot/<domain>` (developers): `..` and symlinks cannot leave the scope, hard-linked files are refused in website scopes, new files are owned by the website user, setuid/setgid and `chown` are admin-only, and archive extraction skips links and entries that escape the folder.
- **API keys** (`kpk_…`) are read-only, shown once and stored as SHA-256 hashes; effective access is the key's scopes intersected with the owner's current rights. Keys can be limited by IP and expiry and are rate limited; session cookies are ignored on `/api/v1`.
- **Security** changes keep the live SSH port and the panel port allowed before UFW is enabled, refuse to delete the rule that keeps them open, refuse to disable SSH passwords when no key is installed, and restore the previous SSH drop-in if `sshd -t` fails.
- **WAF** configuration is rendered by the agent from validated values only (custom rule patterns use a safe character set and are escaped); a failed `nginx -t` restores the previous files. Request bodies are not inspected. Visitors decide how many requests are blocked, so the history stores details of at most 20,000 blocks per website and day; its counters include all of them.
- **Docker** container details never include environment variable values; image and project names are validated before reaching the `docker` CLI.
- **Access**: a new install picks a random port, a random security entrance path and a random owner username/password; they are printed once and stored in `initial-credentials` (0600). Failed sign-ins are rate limited per IP (IPv6: per /64) and per username; after 3 failures a single-use 5-digit image code is required (drawn as paths, not text).
- **Config files** can only be edited when listed in the agent's built-in catalog for an installed app version; the agent keeps the file's owner and mode, backs it up (0600, outside include directories), validates it and restores it on failure. Editing needs the admin `apps.manage` permission.
- **Database tools** (phpMyAdmin, pgAdmin) are never served on the panel's origin: Nginx publishes them on a separate HTTPS port under a random path, phpMyAdmin and the webmail each run in their own PHP-FPM pool as their own unprivileged user with `open_basedir`, so neither can read the other's sessions, root login and empty passwords disabled, and pgAdmin runs as its own user under a hardened systemd unit. The first pgAdmin password is passed through the environment, never on a command line or stored by the panel.
- **FTP / SFTP accounts** are second logins with the website user's UID/GID. SFTP users have no shell and are confined by `ChrootDirectory /www/wwwroot` + `ForceCommand internal-sftp` (other websites' folders are 0750 and owned by other users); forwarding, TTY and tunnels are off, and a final `Match all` keeps these rules from applying to anyone else. The agent only changes or deletes Linux users it created, and new accounts cannot take the name of a system service (`redis`, `dovecot`, ...), which would otherwise run with the website's UID. Pure-FTPd accepts only its own virtual users (no PAM/system logins), chroots everyone and offers TLS.
- **Backups** are root-only files (0600 in 0700 folders) in `/www/backup`. Website archives are extracted and swapped in as the website user, never as root. Panel backups contain the encryption key: downloading one needs the `backups.manage` permission and is audited.
- **DNS API tokens** for wildcard certificates are encrypted on the panel, never returned by the API, and written by the agent only to a root-only certbot credentials file; they are never passed on a command line or written to job logs. Use tokens limited to DNS editing of the zone.
- **Terminal in a folder**: opening a terminal needs the `terminal` permission (admins). Choosing the website user runs the shell with that user's UID/GID and no extra groups.
- **Repair** needs the admin `system.repair` permission. The agent only restarts services it manages after their config test passes, only rewrites configs of websites the panel knows (an unknown broken `kp-` config is moved aside, never deleted) and leaves other failed units alone. The panel program is only replaced by a release whose ed25519 signature verifies.
- **Full backups** contain database password hashes, SSL private keys and the panel encryption key; they are root-only (0600) like other backups. A full restore checks every config path against the agent's allow-list before extracting (no `..`, links only inside the Let's Encrypt folder) and needs the confirmation word in the UI. Database password hashes are validated before use and never passed on a command line.
- **Identifiers** are random UUIDv7 values, so record ids cannot be guessed or enumerated; every request is still checked against the user's permissions.
- The panel creates files with umask 077.
