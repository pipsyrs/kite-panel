-- Nginx directives an admin adds to a website's generated server blocks (included from their own file).
ALTER TABLE sites ADD COLUMN nginx_snippet TEXT NOT NULL DEFAULT '';
-- Disk quota in MB for the website's files (0 = none): exceeding it raises an alert, it never blocks writes.
ALTER TABLE sites ADD COLUMN disk_quota_mb INTEGER NOT NULL DEFAULT 0;
