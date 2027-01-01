-- What a user has seen in the top bar's notifications. What happened before this update counts as seen.
ALTER TABLE users ADD COLUMN notifications_seen_at INTEGER NOT NULL DEFAULT 0;
UPDATE users SET notifications_seen_at = unixepoch();
