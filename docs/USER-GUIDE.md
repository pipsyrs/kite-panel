# User guide

How to run your websites with KitePanel. Bahasa Indonesia: [PANDUAN.md](PANDUAN.md).
Installing, updating and recovery are in the [admin guide](ADMIN-GUIDE.md).

**Contents:** [First steps](#first-steps) · [Websites](#websites) · [SSL](#ssl-https) · [Databases](#databases) ·
[Files and FTP](#files-and-ftp) · [Mail](#mail) · [Backups](#backups) · [Security](#security) ·
[Monitoring and alerts](#monitoring-and-alerts) · [Users](#users) · [Something does not work](#something-does-not-work)

Tip: **Ctrl+K** finds every page, website and database.

## First steps

1. **Profile & security**: change your password, set up two-factor login and save the recovery codes.
2. **App Store**: install Nginx, PHP, MariaDB and Certbot. That is enough for most websites.
3. **Security**: turn on the firewall. The panel and SSH ports stay open by themselves.
4. **Backups**: add a schedule and set up off-site storage.

Installing and other longer work runs as a task. You can leave the page; **Activity** shows the progress and the
full output.

## Websites

**Point the domain first.** At your domain provider, set an **A record** for `example.com` (and `www`) to your
server's IP address. This can take a few minutes up to some hours.

**Websites → Add website**, then choose a type:

| Type | For |
|---|---|
| PHP | Laravel (installed for you, with a database), or your own PHP files. Add WordPress in the **WordPress** menu |
| Static | HTML, CSS and JavaScript files |
| Reverse proxy | a program that already listens on a port of this server |
| Node.js, Python, Go | your own app; KitePanel starts it and keeps it running |

The files belong in `/www/wwwroot/example.com`. Each website has its own Linux user, so one website cannot read
another one's files.

Open a website to change it:

- **Settings**: domains, PHP version, document root, turn it off.
- **Access & PHP**: redirects, password protection, maintenance mode, upload size and memory limit.
- **Git**: deploy from GitHub, GitLab or another Git host, by hand or on every push.
- **Logs**: visits, errors and blocked requests.
- **Copy**: a second copy on another domain, to try changes safely.

Deleting a website asks whether its files and databases go too. Make a backup first.

## WordPress

The **WordPress** menu lists every WordPress website on the server, also ones you uploaded yourself. Each website is in one menu only, so these are not
listed under **Websites**. Their domain, SSL, PHP and other settings are under **Website settings** in the menu of the website.

- **Add WordPress** makes the website and its database and installs WordPress.
- **Log in** opens wp-admin signed in. The address works once, for one minute.
- **Update everything** updates plugins, themes and WordPress. To update several websites, tick them and choose **Update**.
- Click a website for its plugins, themes and administrators: turn them on or off, install, delete, or make a new password.
- **WP Sets** are plugins and themes you use together. Create one once, then install it on any website.
- **Data copy** copies plugins, themes and database tables to another WordPress. What has the same name there is replaced. Copying `users` and `usermeta` also replaces who can sign in.
- **Statistics** adds up the traffic of all WordPress websites.

A backup is made before every update, delete and data copy. If that is not possible, for example because the database
is not in the panel, nothing is changed. These backups stay under **Backups** until you delete them. To go back, choose **Restore** in the menu of the website.

**WordPress does not load after a change?** Open the website in the **WordPress** menu. It names the plugin or theme that breaks it,
and you can turn it off there.

### WordPress on other servers

**WordPress → Other servers** manages websites that do not run on this server. They need HTTPS. Choose **Connect website**:

- **Connection code**: download the plugin there, install and activate it in WordPress, open **Settings → KitePanel**,
  create a code and paste it in the panel. The code works once, for 30 minutes.
- **Sign in**: enter an administrator's login. The panel signs in once, installs the plugin and forgets the password. With
  two-step sign-in, a captcha or a security plugin, use the connection code.

You can then log in, update, and manage plugins and themes as with your own websites. **No backup is made before a
change**, because the files are on another server: make one there first. **Disconnect** only takes the website off the list.
You can also end the connection in WordPress, under **Settings → KitePanel**.

## SSL (HTTPS)

Open the website, **SSL**, and request the certificate. It is free (Let's Encrypt) and renews itself.

- **HTTP (file)** works when the domain already points to this server and port 80 is open.
- **DNS (wildcard)** also covers every subdomain. It needs an API token of your DNS provider.

Then turn on **Force HTTPS**.

## Databases

**Databases → Create database**. Leave the password empty for a strong one. Use these values in your website:

| Setting | Value |
|---|---|
| Host | `localhost` (MariaDB, MySQL) or `127.0.0.1` (PostgreSQL) |
| Database, user, password | as shown after creating; the password can be shown again later |

**phpMyAdmin** next to a database opens it without another login. Install phpMyAdmin from the App Store
and choose **Set up web access** once under **Databases**.

## Files and FTP

**Files** uploads, edits, packs and unpacks files in the browser.

For a program such as FileZilla, create an account under **FTP** and connect with **SFTP** and your server's SSH port.
The account only sees the folder you choose. Plain FTP is needed for old devices only; it requires Pure-FTPd from
the App Store.

## Mail

1. Ask your server provider whether **outgoing port 25** is open; many block it. **Mail → Test port 25** checks it.
2. Install the **mail server** from the App Store, then **Mail → Add domain**.
3. Set the DNS records shown there (MX, SPF, DKIM, DMARC), and the reverse DNS (PTR) at your server provider.
   **Check again** tells you what is still missing. Without them, your mail ends up in spam.
4. **Get certificate** for the mail server's name.
5. Add mailboxes. **Publish webmail** gives them a mail page in the browser.

In a mail program: IMAP port 993 and SMTP port 465, both with SSL/TLS. The username is the whole address.

## Backups

- **Back up now** has three choices: **Full** (the whole server), **Website** and **Panel data**. For a website, tick what
  goes with it: its databases, settings (cron jobs, logins, WAF), SSL certificate and Docker volumes. All of it is one file.
- **Add schedule** repeats it daily or weekly and keeps the newest ones.
- **Off-site storage** sends copies to S3-compatible storage or another server. Set a passphrase and keep it in a
  safe place: without it the copies cannot be opened.
- **Restore** replaces the current files or databases with the backup. A website or database that was deleted is made
  again with its old login, so it works without setting anything up.
- **Upload backup** asks only for the file: a KitePanel or Plesk backup, website files of another host (`.tar.gz`, `.zip`) or a
  database dump (`.sql`, `.sql.gz`, `.dump`). The panel finds out what it is; then choose **Restore** in the list.

### Moving from cPanel

**Backups → Import from cPanel** copies websites straight from a cPanel server over SSH.

1. Enter the server address and an SSH login: `root` for every account, or one cPanel user name.
2. Compare the host key the panel shows with the one on your server, then connect.
3. Choose the account, tick the websites and choose **Import**.

Each website becomes a new one here, with its files and MySQL databases. WordPress and Laravel are pointed at the new
database; for other applications change the database login in their configuration yourself. Nothing is changed on the
cPanel server, so you can check everything here before you move the domain's DNS. Mail, DNS, cron jobs, FTP accounts and
PostgreSQL databases are listed but not copied. The login is not saved.

A backup you never restored is a guess. Try it once with a copy of a website.

## Security

**Security** opens with a score and what to do first.

- **Risks**: things to improve. **Repair** fixes one; ignore what does not apply to you.
- **Malware**: looks for harmful files and programs, by hand or on a schedule. Nothing is deleted by itself; move a
  file to the quarantine and put it back if it was fine. ClamAV is optional and needs more memory.
- **Firewall**, **SSH** and **Fail2ban**: who may connect. After a change to SSH, test a new login before you close the
  old window.

**WAF** blocks attacks on websites. Turn it on per website under **WAF → Websites**. If it blocks something you
need, open the request under **Blockade** and choose
**Allow this IP** or **Allow this page**.

## Monitoring and alerts

**Monitoring** shows how busy the server was. Drag over a chart to zoom in.

The **bell** in the top bar lists alerts and finished tasks of the last 7 days as they happen. Click one to read more.

**Settings → Notifications** sends alerts by email, Telegram or webhook: for example when the disk is almost full, a
service stops, or a certificate is about to expire. **Uptime checks** (search with Ctrl+K) test whether your websites
answer.

## Claude

Click the Claude button in the top bar to let Claude help manage the server. Choose **Read only**,
**Manage** or **Full access** and follow the steps for Claude Code or claude.ai. The dot on the button
shows whether it is connected. For claude.ai press **Set up for claude.ai** once: the panel arranges the name
and its SSL, and you manage that address in the same dialog. While the AI works, the panel shows a frame, what it
is doing and a **Stop** button. What Claude did is marked in the activity log. More in the [Claude guide](MCP.md).

## Users

| Role | May |
|---|---|
| Owner, admin | everything |
| Developer | change the websites you assign, with their databases, files and cron jobs |
| Viewer | look, but not change anything |

Give everyone their own account; **Logs → Panel activity** shows who did what.

## Something does not work

| Problem | Try |
|---|---|
| The website shows another page or none | Does the domain point to this server? Is the website turned on? |
| 502 Bad Gateway | The website's **Logs → error**. For apps: is the app running, on the right port? |
| 403 on a website | Is there an `index` file in the document root? Is it blocked by the **WAF** or password protection? |
| The certificate cannot be issued | Wait until DNS points here, and open port 80 at your provider |
| "Error establishing a database connection" | Compare name, user and password with **Databases** |
| The disk is full | **Clean up** in the top bar, and keep fewer backups |
| A task failed | Open it in **Activity**: the last lines say why |
| Something with the panel or a service | **Repair** in the top bar finds problems and fixes them |

You cannot open the panel at all? See [Recovery](ADMIN-GUIDE.md#recovery).
