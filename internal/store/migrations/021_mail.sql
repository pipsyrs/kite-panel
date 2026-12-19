-- Mail server: domains, mailboxes and forwarders. Settings are in settings.mail (JSON).
CREATE TABLE mail_domains (
  id TEXT PRIMARY KEY,
  domain TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);
CREATE TABLE mailboxes (
  id TEXT PRIMARY KEY,
  domain_id TEXT NOT NULL REFERENCES mail_domains(id) ON DELETE CASCADE,
  local TEXT NOT NULL,
  hash TEXT NOT NULL,
  quota_mb INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE(domain_id, local)
);
-- local is '' for the domain's catch-all; targets is a JSON array of addresses.
CREATE TABLE mail_aliases (
  id TEXT PRIMARY KEY,
  domain_id TEXT NOT NULL REFERENCES mail_domains(id) ON DELETE CASCADE,
  local TEXT NOT NULL,
  targets TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE(domain_id, local)
);
