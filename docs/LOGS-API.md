# Logs API

Read-only access to the server's logs for your own scripts and tools. The full description for tools and code
generators is in [`logs-api.json`](logs-api.json) (OpenAPI 3.1).

## Get a key

**Logs → API keys → Create API key**. Choose what the key may read, for which websites, from which IP addresses and until
when. The key (`kpk_…`) is shown once. It never allows more than its owner may read at that moment.

```bash
curl -k --pinnedpubkey "<pin>" -H "Authorization: Bearer kpk_..." https://SERVER:PORT/api/v1/me
```

The certificate key pin is shown on the same page. It makes sure you talk to your own server although the certificate is self-signed. Never use `-k` without it.

## Addresses

| `GET /api/v1/...` | Needs | Answers |
|---|---|---|
| `me` | any key | the key's name, owner, rights and websites |
| `logs/panel` | `logs.panel` | what users did in the panel |
| `logs/sites` | `logs.sites` | websites and the logs each has |
| `logs/sites/{domain}/{log}` | `logs.sites` | `access`, `error`, `waf` or `app` |
| `logs/ssh` | `logs.ssh` | SSH logins |
| `logs/system` | `logs.system` | list of system logs |
| `logs/system/{source}` | `logs.system` | one of them |
| `logs/software` | `logs.software` | installed software |
| `logs/software/{app}/{version}` | `logs.software` | list of its logs |
| `logs/software/{app}/{version}/{source}` | `logs.software` | one of them |

## Filters and older entries

`limit`, `since` (Unix seconds), `q` (text), `ip`, `status` (`404`, `4xx`, `success`, `failed`), `method` and `level`.
Which of them apply depends on the log.

Answers hold the newest entries and `before`. Pass `before` back to get older ones; `0` means there are none.
`logs/panel` uses `page` and `limit` instead, and also knows `user`, `action` and `until`.

## Errors

`{"error": "..."}` with one of these codes:

| Code | Meaning |
|---|---|
| 401 | key missing, wrong or expired (404 when the panel has a secret path) |
| 403 | the key may not read this, or not from your IP address |
| 404 | no such website, log or software |
| 409 | the server agent is offline |
| 422 | a filter is not valid |
| 429 | more than 120 requests per minute, or too many wrong keys; see `Retry-After` |
| 504 | the server agent did not answer |

## Compatibility

From KitePanel 1.0 on, `/api/v1` keeps its addresses, filters, fields and their meaning for all of 1.x.
New addresses, filters and fields can be added at any time, so ignore fields you do not know. The text in `error`
and in log lines can change: use the codes. Anything else gets a new address (`/api/v2`), and the old one stays for
at least one minor version.

Everything under `/api/` without `v1` belongs to the panel's own pages and can change in every version.
