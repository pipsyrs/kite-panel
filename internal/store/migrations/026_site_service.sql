-- Websites the panel runs for one of its own features ('mcp': the address for Claude). They are
-- managed there and stay out of the website lists.
ALTER TABLE sites ADD COLUMN service TEXT NOT NULL DEFAULT '';
UPDATE sites SET service='mcp' WHERE type='static' AND note='Claude (MCP)' AND aliases='[]'
    AND id=(SELECT value FROM settings WHERE key='mcp.site');
