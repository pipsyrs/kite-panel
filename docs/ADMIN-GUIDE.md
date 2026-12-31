# Admin guide

For the person who installs KitePanel and looks after the server. Everyday work in the panel is in the
[user guide](USER-GUIDE.md) ([Bahasa Indonesia](PANDUAN.md)).

**Contents:** [Install](#install) · [Update](#update) · [Ports](#ports) · [Recovery](#recovery) ·
[Backups](#backups) · [Move to a new server](#move-to-a-new-server) · [Encryption key](#encryption-key) ·
[Check a release](#check-a-release)

## Install

You need a **fresh** Ubuntu 22.04, 24.04 or 26.04, or Debian 12 or 13 server (amd64 or arm64) with root access.
1 CPU and 1 GB of memory is enough for a few small websites; use 2 GB or more with a mail server or ClamAV.

```bash
curl -fsSL https://raw.githubusercontent.com/pipsyrs/kite-panel/main/scripts/install.sh | sudo bash
```

| Setting (before `bash`) | Meaning |
|---|---|
| `KITEPANEL_PORT=8443` | panel port; random when not set |
| `KITEPANEL_VERSION=0.38.0` | a certain version instead of the latest |
| `KITEPANEL_TARBALL=/root/kitepanel_linux_amd64.tar.gz` | install from a file, without a download |

Then log in, change the password, turn on two-factor login under **Profile & security**, and delete the file
with the first login details: `sudo rm /var/lib/kitepanel/initial-credentials`.

## Update

- **In the panel**: click the version number, then **Check for updates**. The agent is updated first, then the
  panel; websites stay online.
- **On the server**: `sudo kitepanel update`, for example when the panel does not open. It also repairs missing files.

What protects you:

- Every release is signed. The panel and the agent refuse a file with a wrong signature or an older version.
- The panel's database is updated completely or not at all. If that fails, the panel starts the previous
  version again by itself, with your data unchanged. `sudo kitepanel logs` shows why.
- **Roll back** in the version menu, or `sudo kitepanel rollback`, returns to the version before the last update.
  A rollback keeps the database as it is.

An agent that is older than the panel keeps working. If it is asked for something it does not know yet, the panel
says that the agent must be updated.

**Versions before 0.30.0 are end of life.** Run the installer once to leave them; see the [upgrade notes](UPGRADE.md#end-of-life-versions-before-0300).

`sudo kitepanel update X.Y.Z` installs a certain version, 0.30.0 or later.

## Ports

| Port | Needed for |
|---|---|
| printed by the installer | the panel |
| 80, 443 | websites and certificates |
| 22, or your own SSH port | SSH and SFTP |
| 888 | phpMyAdmin, pgAdmin and webmail, only if published |
| 21, 39000–39999 | FTP, only with Pure-FTPd |
| 25, 465, 587, 993 | mail, only with the mail server; sending also needs **outgoing** port 25 |

Open them in your provider's firewall too. **Security → Firewall** manages UFW on the server and never closes the
panel or SSH port.

## Recovery

Log in with SSH and run `sudo kitepanel` for a menu.

| Problem | Command |
|---|---|
| I forgot the address or the secret path | `sudo kitepanel info` |
| The panel does not open | `sudo kitepanel status`, then `sudo kitepanel restart` |
| I forgot the password | `sudo kitepanel reset-password USERNAME` |
| I lost my phone (two-factor login) | `sudo kitepanel 2fa-off USERNAME` |
| My IP address is not on the allow-list | `sudo kitepanel ip-allow-off` |
| reCAPTCHA blocks the sign-in | `sudo kitepanel recaptcha-off` |
| The panel fails after an update | `sudo kitepanel rollback` |
| Panel files are missing or damaged | `sudo kitepanel update` |

`sudo kitepanel logs -f` follows the panel's log, `sudo kitepanel logs agent` shows the agent's.

## Backups

**Backups** makes three kinds, by hand or on a schedule, in `/www/backup` (readable by root only):

| Kind | Contents |
|---|---|
| Full server | everything below, plus mail, configs, certificates and the list of installed software |
| Website | the website's folder and what you tick: databases (a consistent dump with their login), settings, SSL certificate, Docker volumes |
| Panel data | users, settings, websites and the encryption key |

A backup on the same server does not help when that server is lost. Set up **Off-site storage** (S3-compatible or
SFTP) with a passphrase, and **keep the passphrase somewhere else**: without it the copies cannot be opened.

Try a restore from time to time, for example of one website into a copy.

A deleted database is restored with the login it had: from the backup, from the panel (kept, encrypted, for a year after
the database was deleted) or from the `wp-config.php` or `.env` of the website that uses it. If none has it, the database
gets a new login, shown under **Databases**. A deleted website without its certificate asks for a new one by itself, which
needs its domain to point to this server.

Panel and full server backups hold the encryption key and private keys, website backups can hold a certificate's key and
password hashes. Treat them like a password.

## Move to a new server

1. On the old server: **Backups → Back up now → Full**.
2. Install KitePanel on the new server, the same or a newer version.
3. Copy the file over; this is faster than an upload in the browser:

   ```bash
   sudo rsync -avP /www/backup/full/server/server_*.tar.gz root@NEW-SERVER:/www/backup/full/server/
   ```

4. On the new server: **Backups**, choose the file, **Restore**. Missing software is installed first, then
   configs, databases, websites and mail are restored.
5. Users, settings and passwords of the panel are restored separately, on the new server's shell:

   ```bash
   sudo kitepanel restore /www/backup/full/server/server_YYYYMMDD-HHMMSS.tar.gz
   ```

   Afterwards the login of the **old** panel applies.
6. Test the websites before the DNS change, for example with an entry in your computer's `hosts` file.
7. Point the DNS records to the new server. For mail, also set the reverse DNS (PTR) at the new provider.
8. Keep the old server for a few days.

## Encryption key

Database passwords, tokens and app environments are stored encrypted. Change the key when someone may have seen
`/var/lib/kitepanel/secret.key` or a panel backup:

```bash
sudo kitepanel rotate-key
```

The panel stops for a moment and everything is encrypted again with a new key. If the power fails in between, the
change is finished or undone at the next start. Afterwards:

- Make a new panel or full server backup. Older backups keep working: each holds the key it was made with.
- If someone may have **read** the old secrets, change those as well (database passwords, API tokens, off-site
  keys). A new key does not make a known password secret again.

## Check a release

Each release has a signature (`.sig`), a checksum (`.sha256`) and, from 0.38, `kitepanel_sbom.cdx.json`: a list
(CycloneDX) of every library inside, for vulnerability scanners.

Releases can be built again with the same result. With the Go version named in the SBOM and the same Node.js version:

```bash
git clone https://github.com/pipsyrs/kite-panel && cd kite-panel && git checkout v0.38.0
make release PUBKEY=<the public key>
sha256sum dist/*.tar.gz
```
