-- Security Center: malware scans and what they found, the quarantine, ignored risks, the score
-- per day and what each website is built with.
CREATE TABLE malware_scans (
    id          TEXT    PRIMARY KEY,
    started_at  INTEGER NOT NULL,
    finished_at INTEGER NOT NULL DEFAULT 0,
    status      TEXT    NOT NULL DEFAULT 'running', -- running | done | stopped | failed
    quick       INTEGER NOT NULL DEFAULT 0,
    auto        INTEGER NOT NULL DEFAULT 0,          -- started by the schedule
    files       INTEGER NOT NULL DEFAULT 0,
    checked     INTEGER NOT NULL DEFAULT 0,
    bytes       INTEGER NOT NULL DEFAULT 0,
    findings    INTEGER NOT NULL DEFAULT 0,
    clamav      TEXT    NOT NULL DEFAULT '',
    error       TEXT    NOT NULL DEFAULT ''
) WITHOUT ROWID;
CREATE INDEX malware_scans_started ON malware_scans(started_at);

CREATE TABLE malware_findings (
    id         TEXT    PRIMARY KEY,
    kind       TEXT    NOT NULL, -- file | process | system
    path       TEXT    NOT NULL,
    rule       TEXT    NOT NULL,
    name       TEXT    NOT NULL,
    level      TEXT    NOT NULL,
    detail     TEXT    NOT NULL DEFAULT '',
    sha256     TEXT    NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    mtime      INTEGER NOT NULL DEFAULT 0,
    owner      TEXT    NOT NULL DEFAULT '',
    movable    INTEGER NOT NULL DEFAULT 0,
    ignored    INTEGER NOT NULL DEFAULT 0,
    first_seen INTEGER NOT NULL,
    last_scan  TEXT    NOT NULL,
    UNIQUE (kind, path, rule)
) WITHOUT ROWID;

-- The files themselves are kept by the agent, under the same id.
CREATE TABLE quarantine (
    id     TEXT    PRIMARY KEY,
    path   TEXT    NOT NULL,
    rule   TEXT    NOT NULL,
    name   TEXT    NOT NULL,
    level  TEXT    NOT NULL,
    detail TEXT    NOT NULL DEFAULT '',
    sha256 TEXT    NOT NULL,
    size   INTEGER NOT NULL,
    owner  TEXT    NOT NULL DEFAULT '',
    at     INTEGER NOT NULL,
    by     TEXT    NOT NULL DEFAULT ''
) WITHOUT ROWID;

CREATE TABLE security_ignored (
    id   TEXT    PRIMARY KEY, -- id of a check, or site:<website>:<finding>
    note TEXT    NOT NULL DEFAULT '',
    by   TEXT    NOT NULL DEFAULT '',
    at   INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE security_history (
    day    TEXT    PRIMARY KEY, -- YYYY-MM-DD, the last state of that day
    score  INTEGER NOT NULL,
    high   INTEGER NOT NULL,
    medium INTEGER NOT NULL,
    low    INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE site_software (
    site_id    TEXT    PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
    checked_at INTEGER NOT NULL,
    data       TEXT    NOT NULL -- JSON
) WITHOUT ROWID;
