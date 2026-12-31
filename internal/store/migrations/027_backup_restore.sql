-- What a scheduled website backup holds besides the files (JSON); '' for the files alone.
ALTER TABLE backup_schedules ADD COLUMN include TEXT NOT NULL DEFAULT '';

-- Logins of deleted databases: restored from a backup, they come back with the login their
-- website is set up with.
CREATE TABLE dropped_databases (
    engine          TEXT NOT NULL,
    name            TEXT NOT NULL,
    username        TEXT NOT NULL,
    password_sealed TEXT NOT NULL DEFAULT '',
    domain          TEXT NOT NULL DEFAULT '',
    dropped_at      INTEGER NOT NULL,
    PRIMARY KEY (engine, name)
);
