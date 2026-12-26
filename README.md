# stx

Read-and-write CLI for the [Stape API](https://api.app.eu.stape.io/api/doc). Go, single binary, JSON output, gjson `--jq` filters, multi-region (EU / global), multi-project (`~/.config/stx/config.toml`), multi-workspace (`X-WORKSPACE` header).

**Status (v1.2)**: complete. `--dry-run` previews every state-changing command (including local config writes) without sending or saving anything; unconfirmed writes exit 6 (`write_locked`); writes are never retried on 5xx. Covers the v2 endpoints of the Stape API, plus synthetic helpers (the v3 ones in the bundled spec have no command) + parallel-fetch `overview` dashboard + tagged binary releases via goreleaser.

## Install

```bash
go install github.com/nicolasacchi/stx/cmd/stx@latest   # public repo, Go 1.27+
```

Or build from source:

```bash
git clone https://github.com/nicolasacchi/stx.git
cd stx
make install   # installs bin/stx into $GOBIN
```

## Quick Start

```bash
# 1. Generate an API key in Stape panel: Account settings -> API Keys
# 2. Configure stx
stx config add production --api-key 'stp_live_...' --region eu

# 3. Verify auth + region + workspace
stx config doctor

# 4. Use it
stx containers list
stx containers list --jq 'body.items.#.identifier'   # all container IDs

# Multi-section dashboard — 5 parallel fetches, ~500ms total
stx overview <container>

# Replaces manual log.csv panel download — last 5 minutes of outgoing traffic
stx monitoring logs detailed <container> --since 5m

# Counts per platform and event type for yesterday (whole UTC days)
stx monitoring logs aggregated <container> --since 24h

# Filter by GTM event
stx monitoring logs detailed <container> --since 1h --event-type Purchase

# Trace one request end-to-end
stx monitoring logs trace <container> --trace-id <uuid>

# Regenerate the production custom-loader JS snippet
stx custom-loader generate <container> --web-gtm-id GTM-XXXX --domain <host> --source other
```

## Authentication

Resolution order, **per field independently** (so `STAPE_API_KEY` env can pair with `region` from config):

1. CLI flag (`--api-key`, `--region`, `--workspace`)
2. Env var (`STAPE_API_KEY`, `STAPE_REGION`, `STAPE_WORKSPACE`)
3. Project block from `--project <name>` flag → from config file
4. `default_project` block in config file

### Multi-project config

`~/.config/stx/config.toml`:

```toml
default_project = "production"

[projects.production]
api_key   = "stp_live_..."
region    = "eu"                          # or "global"
workspace = "550e8400-e29b-..."           # optional, required for multi-workspace accounts
default_container = "abc123"              # optional, skips positional arg

[projects.staging]
api_key   = "stp_test_..."
region    = "eu"
```

## Global Flags

| Flag | Default | Description |
|---|---|---|
| `--api-key` | env / config | Stape API key |
| `--region` | `eu` | `eu` or `global` |
| `--workspace` | env / config / none | Workspace UUID, sent as `X-WORKSPACE` |
| `--project` | `default_project` | Named project block |
| `--json` | (auto) | Force JSON output (default on pipe) |
| `--jq <expr>` | none | gjson filter (NOT real jq) |
| `--limit <n>` | none | Cap the rows printed (unset: 100 when `CLAUDECODE` is set; `0`: no cap) |
| `--timeout <dur>` | `30s` | HTTP timeout (e.g. `60s`, `2m`) |
| `--yes` / `--confirm` | off | Confirm state-changing commands (without it they refuse with exit 6) |
| `--dry-run` | off | Print the intended mutation (method, path, body) as JSON and exit 0; no state-changing request is sent. Passwords and service-account credentials in the body are masked. Reads still run. Works without `--yes` |
| `--verbose / -v` | off | Log HTTP requests to stderr |

## Output

JSON by default. Output is pretty-printed on a TTY, single-line on a pipe. Examples:

```bash
stx containers list                          # JSON to stdout
stx containers list --jq '#.identifier'      # all IDs as JSON array
stx containers list --jq '#.{id:identifier,name:name}'   # project per element
```

`--jq` uses **gjson** syntax, not real jq:
- Array all: `#.field`
- First: `0.field`
- Object project: `#.{a:a,b:b}`

## Commands

### `containers`
- `stx containers list` — list all containers in the workspace
- `stx containers get <id>` — single container
- `stx containers create --from-file <path> --yes` — create from a JSON body (ContainerCreateForm: name, code≥64chars, codeSettings, zone; the EU API also requires anonymizeOptions)
- `stx containers update <id> {--from-file <path> | --name <new>} --yes` — full-document PUT (or GET-then-PUT mutate-name). `--name` refuses, before the PUT, when the container has a Google service account (Stape does not return its credentials and the PUT would drop them) or when a field of the form (`codeSettings` and, in the EU region, `anonymizeOptions` included) is missing from the answer
- `stx containers delete <id> --yes [--reason-setup ga,other --reason-cancel use,price]` — tries empty body first; populate reasons if Stape rejects with 400
- `stx containers transfer <id> --email <new-owner> --yes` — transfer ownership

### `domains`
- `stx domains list <container>` — list domains
- `stx domains get <container> <domain-uuid>` — note: takes the domain's UUID identifier (from `domains list .identifier`), NOT the hostname
- `stx domains create <container> --name --cdn-type [stape|custom|none] [--connection-type] [--use-cname-record|--use-a-record] --yes`
- `stx domains update <container> <domain-uuid> --name --cdn-type ... --yes` — full PUT replace
- `stx domains validate <container> --name --cdn-type ...` — proposes config without persisting; safe to run
- `stx domains revalidate <container> <domain-uuid>` — re-checks DNS/cert; idempotent
- `stx domains delete <container> <domain-uuid> --yes`

### `custom-loader`
Singular path (`/api/v2/container/...` — note no `s`).
- `stx custom-loader generate <container> --web-gtm-id GTM-XXXX --domain <host> --source other [--data-layer-object dataLayer] [--user-identifier-type cookie] [--user-identifier-value name] [--same-origin-path /path]`
- `--from-file <path>` accepts a full JSON body. The spec asks for all seven fields; stx sends `null` for the flags left out (`dataLayerObjectName`, which cannot be null, defaults to `dataLayer`).

### `analytics`
- `stx analytics info <container>`
- `stx analytics browsers <container> --since 7d` (requires module enabled)
- `stx analytics clients <container> --since 7d` (requires module enabled)
- `stx analytics enable <container> [--off] --yes` — toggle the module on/off

### `proxy-files`
- `stx proxy-files list <container>`
- `stx proxy-files update <container> --from-file <json> --yes` — full PUT replace; body shape in the long help

### `schedules`
- `stx schedules list <container>`
- `stx schedules update <container> --from-file <json> --yes` — full PUT replace; body shape in the long help

### `analytics`
Subscription usage breakdowns. Requires the analytics module enabled on the container (HTTP 409 if disabled).
- `stx analytics info <id>` — current analytics state
- `stx analytics browsers <id> [--since 7d | --from --to]` — browser breakdown
- `stx analytics clients <id> [--since 7d | --from --to]` — client breakdown

### `power-ups`
Read + 20 typed PATCH subcommands. Two tiers:
- **Tier A (7 — toggle only)**: `ad-blocker`, `bot-index`, `custom-loader`, `geo-headers`, `request-delay`, `user-agent-headers`, `xml-to-json`. Body: `{"isActive": bool}`. `custom-loader` also takes `--use-adblock-bypass[=false]`; unset, the bypass stays as it is.
- **Tier B (13 — toggle + JSON config)**: `anonymizer`, `block-request-by-ip`, `bot-detection`, `click-id-restorer`, `cookie-keeper`, `dedicated-ip`, `enricher`, `preview-header-config` (alias: `header-config`), `product-feed`, `proxy-files`, `schedule`, `service-account`, `user-id`. Body: `{"isActive": bool, "options": <type-specific>}`. `--help` of each type shows the contents of the file.

```bash
stx power-ups get <container> <type>                                       # read state, and the options of the types that have them
stx power-ups ad-blocker <container> --on --yes                            # Tier A
stx power-ups anonymizer <container> --on --options-file ./anon.json --yes # Tier B w/ required options
stx power-ups click-id-restorer <container> --on --yes                     # Tier B w/ optional options (file omitted)
stx power-ups service-account <container> --on --options-file ./creds.json --yes  # special: file sent as raw string blob
```

Notes:
- `power-ups get <type>`: Stape serves the options of some types only (such as `click-id-restorer` and `preview-header-config`) and answers 404 for the others, active or not. stx then reads the container and prints `{"body":{"type":…,"isActive":…}}` with a note on stderr. An unknown type exits 3.
- Stape requires `options` for `anonymizer`, `bot-detection`, `cookie-keeper`, `dedicated-ip`, `proxy-files`, `schedule` and `user-id`, also to switch them off. `--on` needs `--options-file` (not for `user-id`, which keeps its current `crossDomainId`). `--off` without a file reads the current options and sends them back; if Stape does not return them, stx changes nothing and exits 3: pass the file.
- `cookie-keeper`: Stape marks this endpoint as deprecated.
- `service-account` is the one Tier B special: `--options-file` contents are sent as a raw string (Google service-account credentials JSON blob), not parsed as JSON.

### `monitoring logs`
Outgoing request logs — replaces the manual `log.csv` panel download.
- `stx monitoring logs aggregated <id> [--since 24h | --from --to] [--platform] [--event-type]` — the API counts whole UTC days: a window returns the full total of every day it touches and nothing for the current day, so `--since 1h` is empty. A note on stderr names the days covered
- `stx monitoring logs detailed <id> [--since 5m | --from --to] [--platform] [--event-type]` — TTY renders a table; pipe emits JSON. The API returns at most the newest 1,000 entries of a window (`body.partial` is then `true`); a note on stderr gives the time range covered and the `--from`/`--to` that reads the older ones
- `stx monitoring logs trace <id> --trace-id <uuid> [--date now]` — single trace by ID (date defaults to now)

### `monitoring rules`
Alert thresholds on log volume / events.
- `stx monitoring rules list <container>`
- `stx monitoring rules get <container> <rule-id>`
- `stx monitoring rules create <container> --from-file <json> --yes` — body is `ContainerMonitoringFormType` (complex; see `--help`)
- `stx monitoring rules update <container> <rule-id> --from-file <json> --yes` — full PUT replace
- `stx monitoring rules delete <container> <rule-id> --yes`
- `stx monitoring rules switch <container> <rule-id> --on|--off --yes`
- `stx monitoring rules resolve <container> <rule-id> --yes` — mark a fired rule as handled

### `monitoring emails`
Alert recipient management.
- `stx monitoring emails list <container>`
- `stx monitoring emails add <container> --email <addr> --yes`
- `stx monitoring emails delete <container> --email <addr> --yes`
- `stx monitoring emails switch <container> --email <addr> --on|--off --yes`

### `users`
Agency sub-user management. Most endpoints return 403 on personal accounts.
- `stx users list`
- `stx users get <id>`
- `stx users create --username <name> {--password <pass> | --password-stdin} [--name-first] [--name-last] [--send-email] --yes` — `--password-stdin` preferred for scripts (avoids `ps` leak)
- `stx users attach --email <addr> --has-no-products [--product-name <p>] --yes`
- `stx users detach <id> --yes`
- `stx users export-csv [--out <file>]` — returns `text/csv`; `--jq` not supported; under `--dry-run` with `--out` nothing is fetched or written and the preview names the file

### `api-keys`
Account API key management. Secret value is shown ONCE at creation; `list` returns metadata only.
- `stx api-keys list`
- `stx api-keys create --name <label> --yes` — copy the secret IMMEDIATELY
- `stx api-keys delete <id> --yes` — DON'T delete the key currently in use

### `partner-checker`
Stape Partner Tracking Checker. Each `create` consumes monthly quota.
- `stx partner-checker limit` — remaining quota
- `stx partner-checker create --site-url <url> --callback-url <url> --yes`

### `overview`
Parallel-fetch dashboard for a container.
- `stx overview <container>` — TTY: multi-section summary (container details, custom-loader state, domains, monitoring, traffic of the last complete UTC day, analytics state). Pipe / `--json`: combined JSON `{container, domains, rules, emails, logs_last_day, logs_date}` for downstream tooling; `logs_date` is the UTC day that `logs_last_day` counts.
- 5 HTTP calls in parallel via `sync.WaitGroup`; ~500ms total against `api.app.eu.stape.io`. Per-section errors degrade gracefully (`(error: …)`) instead of failing the whole command.

### `resources`
Enum / reference data lookup — 15 endpoints behind one dispatcher.
- `stx resources kinds` — print all 15 valid kind names (no API call)
- `stx resources <kind>` — fetch the enum

```bash
stx resources container-zones                # eut, eue, euu, euFranceX (with IPs + domains)
stx resources container-statuses             # 10 statuses
stx resources container-domain-cdn-types     # stape, custom, none
stx resources container-monitoring-periods-type   # 1, 2, 6, 12, 24, 168 hours
```

The response wraps in `{body: [...]}` (array directly under `body`, NOT `body.items` like containers list). Use `--jq 'body.#'` for the count, `--jq 'body.0'` for first item.

### `config`
- `stx config add <name> --api-key ... [--region eu|global] [--workspace UUID] [--default-container ID]`
- `stx config list` — show configured projects (`*` = default)
- `stx config use <name>` — set default project
- `stx config remove <name>`
- `stx config current` — show resolved credentials (key redacted)
- `stx config doctor` — verify auth + region + workspace by calling `GET /api/v2/containers`

## Exit Codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | generic error |
| 2 | unauthorized (401/403) — wrong key, wrong region, wrong workspace |
| 3 | validation (400, 409, 422) |
| 4 | not found (404) |
| 5 | rate limited (429) |
| 6 | `write_locked` — a state-changing command was run without `--yes` / `--confirm` |
| 7 | `async_timeout` — reserved by the fleet table; stx has no polling command yet |

Fleet-canonical table (`clicore/cierrors.ExitCodeFor`). Errors are also printed as a JSON envelope on stdout
(`{"error": ..., "kind": ..., "hint": ..., "status": ...}`) and as a plain `error:` line on stderr.
A `--dry-run` preview exits 0.

A blank argument or text flag, such as `power-ups ad-blocker "$ID"` with the variable unset, exits 3 before any
request: it is never read as "not given". Only `--jq` and `--api-key` may be blank.

Retries: 429 is retried for any method (Retry-After honoured, capped at 60s); network errors and 5xx
are retried only for idempotent methods (GET/PUT/DELETE) and the read-only POSTs
(`domains validate|revalidate`, `custom-loader`), never for other POST/PATCH writes. A response cut off in
transit counts as a network error.

## Agent sessions and `--limit`

`--limit N` caps the rows printed: a top-level array, or the array under `body.items` or `body`; the rest of
the envelope stays. When `CLAUDECODE` is set and `--limit` is not, the cap is 100 rows. A note on stderr says
when rows were left out; `--limit` with a larger number gets them, `--limit 0` gets every row. Without `CLAUDECODE` and without
`--limit` every row is printed. `containers list` also sends `--limit` to the API.

`make refresh-spec ARGS=--dry-run` fetches and validates the OpenAPI spec but writes nothing.

## Roadmap

- [x] M1: `containers list/get`, `config` group, `analytics info/browsers/clients`, `monitoring logs aggregated/detailed/trace`, `--timeout` flag, table output for `monitoring logs detailed`
- [x] M2: `containers create/update/delete/transfer`, `domains list/get/delete`, `power-ups get`, `--yes` confirmation gate, `--from-file` body loader
- [x] M3: `custom-loader generate`, `domains create/update/validate/revalidate`, `analytics enable`, `proxy-files list/update`, `schedules list/update`
- [x] M4: 20 typed power-ups PATCH subcommands (Tier A toggle / Tier B `--options-file`), monitoring rules + emails CRUD
- [x] M5: `users` (incl. CSV exception + `--password-stdin`), `api-keys`, `partner-checker`, `resources` enum dispatcher (15 kinds)
- [x] M6: `stx overview` parallel-fetch dashboard, `make refresh-spec` Swagger UI scraper, `goreleaser` config + GitHub release workflow on tag push

## License

MIT
