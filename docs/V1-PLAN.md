# KitePanel 1.0.0 plan

Status: **0.38, freeze**. Done items are marked with ✅ and the version.

## What 1.0 means

1.0 is a promise, not a feature list. After 1.0:

- **Updates never need manual steps within 1.x.** Anything that does is 2.0.
- **Panel data, backups and the Logs API stay compatible within 1.x.** A 1.0 backup restores on any 1.x; a 0.33 backup restores on 1.0.
- **Supported systems are tested, not assumed**: Ubuntu 22.04 / 24.04 LTS and Debian 12 / 13, amd64 and arm64.
- **Security fixes for the latest 1.x minor**, released as patch versions.

So the work for 1.0 is mostly stability, security and proof, with only the features a first stable release cannot do without.

## Phases

| Phase | Goal | Exit criteria |
|---|---|---|
| 0.34 – 0.35 | Hardening and real-world checks (below) | All **Must** items done |
| 0.36 | WAF: overview, website table, block records, lists, regions, traffic limits, custom rules | Audited, old settings carried over |
| 0.37 | Security Center with a malware scanner for the whole server | Audited |
| 0.38 | Freeze: no new features, only fixes, docs and tests | Two weeks without a new High/Critical bug |
| 1.0.0-rc.1 … rc.n | Public release candidates, upgrade tests from 0.2x / 0.3x | Upgrade matrix green, external audit closed |
| 1.0.0 | Stable | Release checklist (end of this file) |

## Must (blocks 1.0)

### Security
1. ✅ *(0.34)* **Database restores run as the database's own user**, not as the superuser. Today an uploaded MariaDB/MySQL dump is imported as `root` (a `USE other_db;` in the file writes into another database), and a plain PostgreSQL `.sql` runs through `psql` as `postgres` (meta-commands such as `\!` and `\c` are processed). Done in 0.34 for restores, uploaded dumps, website copies and Plesk imports. Full server restores keep the superuser: their archive is KitePanel's own and is trusted like the server configs it restores.
2. ✅ *(0.38)* **Separate PHP pool for webmail** (`kp-mail`, its own Linux user and sessions folder) so a Roundcube flaw cannot read phpMyAdmin sessions, and the other way round.
3. **External security audit / pentest** of the panel, agent protocol, installer and update chain; every High/Critical finding fixed before rc.1.
4. ✅ *(0.38)* **Supply chain**: reproducible release builds, an SBOM per release, `govulncheck` and `npm audit` in CI that fail the build on known vulnerabilities, pinned GitHub Actions.
5. ✅ *(0.38, `kitepanel rotate-key`)* **Secrets at rest**: document and test key rotation for the panel's encryption key (sealed DB passwords, off-site credentials, app environments).

### Stability and upgrades
6. 🔶 *(0.38: `scripts/upgrade-test.mjs`, run by hand in containers; not in CI yet)* **Upgrade test matrix in CI**: install 0.25, 0.30 and 0.33, create websites, databases, mail, backups, then update to the candidate and check that everything still works (and roll back).
7. **Integration tests on real systems** (VMs per supported OS): App Store installs, website types, SSL with a test ACME server, mail, backups and restores, WAF.
8. ✅ *(0.38)* **Migration safety**: every store migration tested on a copy of an old database; a failed migration leaves the old version running.
9. ✅ *(0.38)* **Agent / panel version skew**: a newer panel works with an agent one minor older (during self-update) and says clearly when it cannot.
10. **Backups you can trust**: optional automatic test restore of the latest backup into a temporary location, with an alert when it fails.

### Proof for the 0.33 features
11. **Import from Plesk with real backups** from Plesk 18 (zstd and gzip, admin- and reseller-owned domains, addon domains, multi-volume content). 0.33 is tested with synthetic backups built from the documented structure only.
12. **Website copies** of large websites (10+ GB, 1M files, multi-GB databases): time, disk checks before starting, progress in the job log.
13. **Roundcube** updates through the App Store keep settings and contacts.

### Documentation
14. ✅ *(0.38)* **User guide** (websites, databases, mail, backups, security) in English and Bahasa Indonesia.
15. ✅ *(0.38)* **Admin guide**: install, update, ports, recovery (`sudo kitepanel`), moving to a new server.
16. ✅ *(0.38)* **API reference** for the Logs API (OpenAPI) and a compatibility policy for it.
17. ✅ *(0.38)* **Upgrade notes** from any 0.x to 1.0.

## Should (planned for 1.0, can move to 1.1)

- **Spam and virus filtering** for the mail server (Rspamd), with per-mailbox settings.
- **Disk quota enforcement** as an option (today the quota only raises an alert).
- **Per-website resource limits** (CPU / memory through systemd slices for PHP-FPM pools and apps).
- **Audit log export and retention** settings.
- **Accessibility pass** (keyboard, screen readers, contrast) across all pages.
- **Performance budget**: panel idle < 60 MB RAM, agent < 30 MB; first page load < 1 s on a 1 vCPU server.

## Could (1.x)

- Export for Plesk (a backup Plesk can restore).
- WAF request body inspection (Coraza), off by default.
- OpenLiteSpeed as a web server per website.
- Staging → production "push back" for website copies (files and database, with a preview of the changes).
- More DNS providers; DNS hosting.

## Out of scope for 1.x

- Managing more than one server from one panel (single-server focus since v0.2).
- Reseller hosting with billing.

## Release checklist for 1.0.0

- [ ] All **Must** items done and tested
- [ ] External audit report closed (no open High/Critical)
- [ ] Upgrade matrix green from 0.25, 0.30, 0.33 and every rc
- [ ] Integration tests green on every supported OS and architecture
- [ ] Docs published (user guide EN/ID, admin guide, API reference, upgrade notes)
- [ ] CHANGELOG 1.0.0 with the compatibility promise
- [ ] Signed release, SBOM and checksums published
