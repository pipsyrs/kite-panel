-- What each WordPress said about itself last (plugins, themes, updates), as JSON.
CREATE TABLE wp_sites (
    site_id    TEXT    PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
    checked_at INTEGER NOT NULL,
    data       TEXT    NOT NULL,
    error      TEXT    NOT NULL DEFAULT '' -- why the last look failed; data is then the one before
) WITHOUT ROWID;

-- Named collections of plugins and themes from wordpress.org.
CREATE TABLE wp_sets (
    id         TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    items      TEXT    NOT NULL, -- JSON
    created_at INTEGER NOT NULL
) WITHOUT ROWID;
