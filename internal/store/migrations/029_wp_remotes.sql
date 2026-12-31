-- WordPress websites on other servers, managed through the connector plugin.
-- With a rowid: sealed values are encrypted again by it when the panel's key changes.
CREATE TABLE wp_remotes (
    id         TEXT    PRIMARY KEY NOT NULL,
    url        TEXT    NOT NULL UNIQUE,
    remote_id  TEXT    NOT NULL, -- what the website calls this connection
    key        TEXT    NOT NULL, -- sealed
    created_at INTEGER NOT NULL,
    checked_at INTEGER NOT NULL DEFAULT 0,
    data       TEXT    NOT NULL DEFAULT '', -- JSON, what it said about itself last
    error      TEXT    NOT NULL DEFAULT ''
);
