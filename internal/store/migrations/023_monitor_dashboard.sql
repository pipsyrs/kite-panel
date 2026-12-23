-- More measurements for the Monitoring charts. NULL: recorded before this version.
ALTER TABLE metrics ADD COLUMN load5 REAL;
ALTER TABLE metrics ADD COLUMN load15 REAL;
ALTER TABLE metrics ADD COLUMN swap REAL;       -- percent
ALTER TABLE metrics ADD COLUMN disk_read REAL;  -- bytes/s
ALTER TABLE metrics ADD COLUMN disk_write REAL; -- bytes/s
ALTER TABLE metrics ADD COLUMN disk_ops REAL;   -- reads and writes per second
ALTER TABLE metrics ADD COLUMN disk_wait REAL;  -- average ms per read or write

-- Traffic per network interface, one row per minute.
CREATE TABLE metrics_net (
    server_id TEXT    NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    ts        INTEGER NOT NULL,
    iface     TEXT    NOT NULL,
    rx        REAL    NOT NULL,
    tx        REAL    NOT NULL,
    PRIMARY KEY (server_id, ts, iface)
) WITHOUT ROWID;

-- Each user's dashboard: the chosen overview modules in order (JSON) and a memo.
CREATE TABLE user_dashboard (
    user_id TEXT PRIMARY KEY NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    modules TEXT NOT NULL DEFAULT '',
    memo    TEXT NOT NULL DEFAULT ''
);
