# Upgrade notes

You can update from any version since 0.25 straight to the latest one; you do not have to install the versions in
between. Updates from 0.25.0, 0.30.0 and 0.33.0 are tested with websites, databases, cron jobs and backups
(`scripts/upgrade-test.mjs`).

## Before you update

1. Make a **full server** backup and download it.
2. Check that no task is running (**Activity**).
3. Update:
   - **From 0.28 or later**: in the panel (click the version number), or `sudo kitepanel update` on the server.
   - **From 0.27 or older**: run the installer once on the server. The key that signs releases changed in 0.28, so
     these versions refuse newer releases in the panel. Your data, websites, port and logins are kept.

     ```bash
     curl -fsSL https://raw.githubusercontent.com/pipsyrs/kite-panel/main/scripts/install.sh | sudo bash
     ```

If the new version does not work for you: `sudo kitepanel rollback`.

## What changes on the way

Everything here happens by itself unless it says **you**.

| Coming from before | What changes |
|---|---|
| 0.38 | The webmail moves to its own system user (`kpmail`) and PHP pool. Webmail users sign in again. |
| 0.36 | Blocked countries and URL/user agent rules of a website move to **WAF → Region** and **Custom rules**. New protections stay off on websites that already use the WAF: **you** turn them on there or under **Global**. |
| 0.35 | Alerts, uptime checks and processes are opened from the dashboard or the search (Ctrl+K). Notifications are in **Settings**. |
| 0.34 | A database whose password the panel does not know must get a new password (**Databases**) before **you** can restore it. Update the password in the website's configuration too. |
| 0.28 | Websites can use Apache or Caddy. Existing ones stay on Nginx. |

Every change is in the [changelog](../CHANGELOG.md).

## What stays compatible

From 1.0 on, within 1.x:

- updates need no manual steps;
- a backup restores on every later version, and backups from 0.33 or later restore on 1.0;
- the [Logs API](LOGS-API.md) keeps its addresses and fields.

Until then (0.x) we try to keep all of this, and the changelog says so when we cannot.

## For maintainers

Versions before 0.30 look for updates at the project's old address, `Kovra-Labs/kitepanel`, which GitHub redirects.
Never create a repository with that name again: it would end the redirect, and those servers would find no updates.
(They would not install anything else: releases must carry the project's signature.)

Keep the release key safe and backed up. Versions in use only trust the key built into them, so a new key means that
every server has to run the installer once, as with 0.28.
