# Manage the server with Claude (MCP)

Claude can look after your server through KitePanel: read logs, find out why a website is down, create
websites and databases, install software, make backups. It connects over MCP (Model Context Protocol).
Only Claude is supported for now.

## Connect

1. Click the **Claude** button (robot icon) in the top bar. You need a role that may manage API keys.
2. Choose what Claude may do and press the button of your Claude app. One click makes the connection and
   - **Connect claude.ai**: opens Claude with the name and address filled in and copies the key, ready to paste;
   - **Connect Claude Code**: copies the whole command, ready to paste in a terminal.
3. The remaining steps stay on screen. The access key in them is shown only once.

The dot on the button shows the state: grey is not connected, yellow is waiting for the first use, green
is connected, red is expired. "Connected" means Claude has used the connection; the dialog shows when it
last did.

### Claude Code

Works with any panel your computer can reach:

```sh
claude mcp add --transport http --scope user kitepanel https://panel.example.com:7800/mcp \
  --header "Authorization: Bearer kpm_…"
```

If the panel uses its own (self-signed) certificate, download it in the dialog and set this before
starting Claude Code:

```sh
export NODE_EXTRA_CA_CERTS="$HOME/Downloads/kitepanel.crt"
```

Open the panel by an address the certificate covers. Download the certificate again if it is reissued.

### claude.ai, desktop and mobile

These connect from Anthropic's servers, so the panel must be reachable from the internet on **port 443**
with a **trusted certificate** (a domain with SSL); the button appears only then. In the Claude dialog
choose **API key** sent as **Authorization: Bearer** and paste the key. By hand:
[Connectors](https://claude.ai/customize/connectors) → Add → Add custom connector, address `https://your-panel/mcp`.
On Team and Enterprise plans everyone who may use the connector shares the key.

## Access levels

| Level | Claude can |
|---|---|
| Read only | see status, logs, websites, databases, jobs, backups, security state and website files |
| Manage | also create and change websites, SSL, databases, cron jobs, files, software and backups |
| Full access | also delete websites, databases, cron jobs, files, uptime checks and software |

"Manage" has no delete tools, but it can overwrite files and run commands as a website's user (cron jobs,
app and build commands), which can also remove data. Keep backups.

In every level:

- Claude never gets more than your own role; if your role changes or your account is disabled, that applies at once.
- Not available: users, panel settings, terminal, restoring backups, stored database passwords, firewall and SSH settings, restarting the server.
- Files and cron jobs only inside websites. Values of environment variables are hidden.
- The activity log marks what Claude did with `[Claude: name]`.

Text that Claude reads, such as access logs, can be written by strangers who try to give it instructions.
Use **Read only** when you only want answers, and check what Claude asks to do before you approve it.

## Disconnect

Click the Claude button and then the disconnect icon, or revoke the key under **Logs → API keys**.
Access ends immediately. In Claude Code also run `claude mcp remove <name>`.

## Technical

- Endpoint `POST /mcp`, Streamable HTTP with JSON answers, no sessions. Versions 2026-07-28, 2025-11-25, 2025-06-18 and 2025-03-26.
- 120 requests per minute per connection. 20 wrong keys from one IP block it for 15 minutes.
- The hidden entrance and the panel's IP allow-list do not apply to `/mcp`; each connection has its own allow-list.
- Behind your own reverse proxy, forward `/mcp` with the `Authorization` header.
