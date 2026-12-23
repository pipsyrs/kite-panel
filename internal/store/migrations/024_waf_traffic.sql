-- WAF overview: traffic, answers and sampled response times per website, next to the requests.
ALTER TABLE waf_series ADD COLUMN bytes   INTEGER NOT NULL DEFAULT 0;
ALTER TABLE waf_series ADD COLUMN s2      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE waf_series ADD COLUMN s3      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE waf_series ADD COLUMN s4      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE waf_series ADD COLUMN s5      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE waf_series ADD COLUMN millis  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE waf_series ADD COLUMN samples INTEGER NOT NULL DEFAULT 0;
-- Which custom or region rule matched.
ALTER TABLE waf_events ADD COLUMN rule_id TEXT NOT NULL DEFAULT '';

-- Every temporary block of an address, also after it ended.
CREATE TABLE waf_bans (
    ip       TEXT    NOT NULL,
    since    INTEGER NOT NULL,
    until    INTEGER NOT NULL,
    hits     INTEGER NOT NULL DEFAULT 0,
    site     TEXT    NOT NULL DEFAULT '',
    rule     TEXT    NOT NULL DEFAULT '',
    country  TEXT    NOT NULL DEFAULT '',
    released INTEGER NOT NULL DEFAULT 0, -- when someone unblocked it early
    PRIMARY KEY (ip, since)
) WITHOUT ROWID;
CREATE INDEX waf_bans_since ON waf_bans(since);
