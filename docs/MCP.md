# Manage the server with Claude (MCP)

Claude can look after your server through KitePanel: read logs, find out why a website is down, create
websites and databases, install software, make backups. It connects over MCP (Model Context Protocol).
Only Claude is supported for now.

## Connect

1. Click the **Claude** button (robot icon) in the top bar. You need a role that may manage API keys.
2. Choose what Claude may do and press the button of your Claude app. One click makes the connection and
   - **Connect claude.ai** (after [its setup](#claudeai-desktop-and-mobile)): opens Claude with the name and address filled in and copies the key, ready to paste;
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

These connect from Anthropic's servers and only accept **port 443** with a **trusted certificate**. An
address like `https://203.0.113.7:7800` does not work there, whatever the key. KitePanel sets up what is
missing: in the dialog enter a domain and press **Set up for claude.ai** (administrators only).

- It creates a small website with a Let's Encrypt certificate that passes on `/mcp` and nothing else; the
  panel itself stays where it is. If the domain is already a website here, `/mcp` is added to it.
- You need Nginx and Certbot from the App Store, open ports 80 and 443, and a name that points to this server.
- No domain? The dialog suggests one from [sslip.io](https://sslip.io), e.g. `203-0-113-7.sslip.io`. That is a
  free service of others: whoever runs it decides where the name points, and Claude sends the key there. Use
  your own subdomain for lasting use. Let's Encrypt may also refuse such a name for a while when many people use it.
- Do not use the name you open the panel with while it has its own certificate: browsers would then refuse the panel.

Then press **Connect claude.ai**. In the Claude dialog choose **API key** sent as **Authorization: Bearer** and
paste the key. By hand: [Connectors](https://claude.ai/customize/connectors) → Add → Add custom connector, with
the address shown in the dialog. On Team and Enterprise plans everyone who may use the connector shares the key.

The address is managed in this dialog only and is not listed under Websites. **Remove address** deletes it
with its certificate. If you used a website that already existed, that website stays listed and is kept.

## See what the AI does

While an AI agent works, every page of the panel shows a frame in your theme colour and what the agent is
doing. **Stop** cuts its connection off at once; tasks already running on the server are finished. To let it
back in, connect it again with a new key.

- You see your own connections; owners and admins see those of everyone.
- The panel sees the agent only while it uses a tool. The frame stays for 8 seconds after each one, so it can
  disappear while the agent is thinking.
- The Claude dialog lists the latest 50 actions, reads included, until the panel restarts. Changes are also in
  the activity log. Contents of files and passwords are never shown.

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
- Behind your own reverse proxy, forward `/mcp` with the `Authorization` header. On the same server also set `X-Real-IP`, so that limits and allow-lists see the caller.
