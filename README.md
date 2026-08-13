# wl — WireLog CLI

Headless analytics from your terminal. Events in, insights out.

> **Release copy:** This repository is copied from [`tools/cli`](https://github.com/wirelogai/wirelog/tree/main/tools/cli) in the WireLog repository. Please open issues and pull requests there.

Alternative to PostHog, Amplitude, and Mixpanel — designed for agents first, with dashboards defined as code.

## Install

```bash
# macOS / Linux
brew install wirelogai/tap/wl

# Go
go install github.com/wirelogai/wirelog-cli@latest

# Direct download
# https://github.com/wirelogai/wirelog-cli/releases
```

## Quick Start

```bash
# Configure: your WireLog server's URL and a key
wl config init

# Send events
wl track page_view --user-id u1 --prop path=/home
wl track signup --user-id u2 --prop-json '{"plan":"pro","seats":5}'

# Query data
wl query "* | last 7d | count by event_type"
wl query "page_view | last 30d | count by day" --format csv
wl query "theme_changed | latest event_properties.theme | count by last_value | top 10"
wl query "users | count by user.theme"

# Discover events
wl inspect
wl inspect signup

# Build an agent-authored dashboard
wl dashboard init --output dashboard.yaml
wl dashboard validate --file dashboard.yaml
wl dashboard sync --file dashboard.yaml
wl dashboard save --file dashboard.yaml --output index.html --mode report
```

## Commands

| Command | Description | Key Type |
|---|---|---|
| `wl query [dsl] [--query ...]` | Run one query or a query list | `aat_` (query) or `sk_` |
| `wl track <event>` | Send tracking events | `pk_` / `sk_` / `aat_` (track) |
| `wl identify` | Set user profile properties | `pk_` / `sk_` / `aat_` (track) |
| `wl inspect [event]` | Discover events and properties | `aat_` (query) or `sk_` |
| `wl dashboard init\|schema\|validate\|run\|view\|save\|sync\|delete` | Create, validate, run, view, export, sync, and delete YAML dashboards | varies |
| `wl project list\|create\|get\|delete\|usage` | Manage projects | `ak_` (admin) |
| `wl gdpr export\|delete` | Export or delete everything stored about a user | `sk_` / `aat_` (admin) |
| `wl health` | Check API health | none |
| `wl config init\|set\|get\|list` | Manage CLI configuration | — |
| `wl version` | Print version | — |
| `wl completion bash\|zsh\|fish` | Shell completions | — |

## Output Formats

Default: `table` when stdout is a TTY, `json` when piped.

```bash
wl query "* | last 7d | count" --format table     # styled terminal table
wl query "* | last 7d | count" --json              # JSON (agent-friendly)
wl query "* | last 7d | count" --format csv        # CSV
wl query "* | last 7d | count" --format markdown   # Markdown (LLM-friendly)
```

## Configuration

Config file: `~/.config/wirelog/config.json`

Precedence (highest to lowest):

1. `--api-key` / `--host` flags
2. `WIRELOG_API_KEY` / `WIRELOG_HOST` environment variables
3. `.wirelog.json` in current directory (project-local)
4. `~/.config/wirelog/config.json` (global)

A project-local file that changes the host must also contain its own API key,
or you must explicitly override both values with environment variables or
flags. The CLI never forwards a global or ambient key to a host selected only
by repository-local configuration. Unauthenticated commands such as `health`
never send an API key.

### Cloudflare Access

If your server is behind Cloudflare Access, create a service token there and set
both halves:

```bash
export WIRELOG_ACCESS_CLIENT_ID=xxx.access
export WIRELOG_ACCESS_CLIENT_SECRET=xxx
```

The CLI sends the token with every request that carries your API key. `health`
and the connection test in `config init` carry neither, so Access stops them.
A host that only `.wirelog.json` selects never gets the token: set
`WIRELOG_HOST` or pass `--host`.

## Bulk Loading

Pipe JSONL events from files or other programs:

```bash
cat events.jsonl | wl track --stdin
echo '{"event_type":"click","user_id":"u1"}' | wl track --stdin

# Throttle a large import to be nice to the server (off by default).
# After each batch flush the CLI sleeps long enough to keep the average
# send rate at or below the requested events/second.
cat huge.jsonl | wl track --stdin --batch-size 100 --max-events-per-second 100
```

`wl track` retries automatically on `429` (Too Many Requests, honouring
the `Retry-After` header) and on `5xx` server errors with exponential
backoff (up to 3 attempts).

Read one query or a query list from stdin:

```bash
echo "* | last 7d | count by event_type" | wl query -
printf '%s\n' "* | last 7d | count" "users | count" | wl query - --json
```

For agents, repeat `--query` instead of building a JSON string:

```bash
wl query --query "* | last 7d | count" --query "users | count" --json
wl query --query "inspect * | last 30d" --query "users | list" --json --concurrency 4
```

Query lists run with bounded concurrency and return `{"results":[...]}` in JSON
mode. CSV output is single-query only. JSON string arrays and `{"queries":[...]}`
objects are still accepted as a compatibility path.

## Dashboards

Dashboards are YAML files that agents can create and validate. They render WireLog queries as local editable dashboards or static HTML.

```bash
wl dashboard init --output dashboard.yaml
wl dashboard init --output -                       # starter YAML to stdout
wl dashboard schema --output -                     # JSON Schema for agents
wl dashboard validate --file dashboard.yaml
wl dashboard validate --file - --json              # validate stdin
wl dashboard run --file dashboard.yaml --json      # run every query and print data
wl dashboard run --file dashboard.yaml --var range=7d --format markdown
wl dashboard view --file dashboard.yaml --open
wl dashboard view --file ./dashboards              # sidebar for every .yaml/.yml file
wl dashboard sync --file dashboard.yaml            # add or update it in the web UI
wl dashboard sync --file ./dashboards
wl dashboard sync --file dashboard.yaml --host https://wirelog.example.com
wl dashboard delete product-growth                 # the YAML file stays
wl dashboard save --file dashboard.yaml --output index.html --mode report
wl dashboard save --file dashboard.yaml --output - --mode report
```

Export modes:

- `report`: fixed data, preloaded into the HTML, no key embedded.
- `interactive`: embeds a query-scoped `aat_` token so date ranges and variables can re-query from the browser. Never embed an `sk_` key.

```bash
export WIRELOG_DASHBOARD_TOKEN=aat_xxx
wl dashboard save --file dashboard.yaml --output index.html --mode interactive --token-env WIRELOG_DASHBOARD_TOKEN
```

Interactive exports written to files use owner-only permissions because the
HTML contains the token: `0600` on Unix and a protected current-user DACL on
Windows.

Agent workflow:

- discover events first with `wl query "inspect * | last 30d" --json`
- generate YAML from `wl dashboard schema --output -`
- validate with `wl dashboard validate --file dashboard.yaml`
- run data with `wl dashboard run --file dashboard.yaml --json`
- sync with `wl dashboard sync --file dashboard.yaml`; the authenticated credential selects the project

Add a stable root `id` such as `product-growth`. Synced dashboards appear in the authenticated dashboard workspace, its indented project-sidebar document rail, and its title-adjacent switcher; both controls list every dashboard in the project. Sync does not create a standalone or public URL. `aat_` tokens need `dashboards` scope. The `--visibility` flag only matters to older servers. Identical validated content keeps the current server version. Projects without a dashboard show the starter, preview, and sync workflow in the web workspace.

Dashboards automatically include a normalized `range` date-range control unless they define their own `variables.range`. Use `{{range.stage}}` in queries to insert a full time stage such as `| last 30d`, last month, or a custom start/end range; older `| last {{range}}` templates remain compatible. Other dashboard variables are shared anchors such as `{{platform.fragment}}`.
When viewing a dashboard directory, add root-level `order: 10` values to control sidebar order; unordered dashboards sort by filename after ordered dashboards.
Directory dashboards also get stable local routes like `/dashboard/usage.yaml`; extensionless routes like `/dashboard/usage` resolve when unambiguous.
User lookup dashboards can use submitted `type: input` email variables with named fragments like `{{subject.events_fragment}}` and `{{subject.users_fragment}}`; `*@domain.com` becomes a safe domain equality filter.
Chart cards can set `options.x`, `options.y`, and `options.series` when a result has multiple plausible columns. Time bucket charts use chronological axes and align multi-series buckets so missing values render as gaps; line and area charts keep the active bucket live and draw its final segment as dashed, with the tooltip marked `partial`. Cards can also set `options.calculate: ratio` to divide the first query by the second query for filtered unit-economics metrics without relying on backend formula support.
Local dashboards start the first two visible cards immediately, then start the next card in layout order whenever one finishes. One card is returned per request so it paints without waiting for slower neighbors; the local server runs at most two queries at once, as many as a server runs for one project, coalesces identical in-flight queries, and keeps a short, refresh-aware result cache. The refresh button bypasses older cached results while still deduplicating work within that refresh. Interactive exports retain bounded multi-card requests. Cards entering the viewport settle for 400 ms. Required inputs are prompted before any scroll-to-load copy appears, and query rate limits are displayed immediately rather than retried invisibly.

## Choices

```bash
wl choice results landing_h1 --conversion signup --window 7d
wl choice results landing_h1 --conversion signup --unit device_id --json
```

Choices are created from application code with `wirelog.choice()` and exposure
events are recorded by the SDK. The CLI defaults to `user_id`, which is the
usual product experiment unit; use `--unit device_id` for anonymous visitor
tests.

Start analysis with event discovery:

```bash
wl query "inspect * | last 30d" --json
wl query "* | last 30d | count by event_type | top 20" --json
```

## Agent Usage

The CLI is designed for AI agent consumption:

- `--json` on every command produces machine-parseable output
- stdout is strictly for data, stderr for diagnostics
- Exit code 0 on success, 1 on error
- `--quiet` suppresses non-essential stderr output
- `--yes` skips confirmation prompts on destructive operations
- `--dry-run` on track/identify shows the request without sending

```bash
# Agent workflow
wl inspect --json                                    # discover schema
wl query "* | last 7d | count by event_type" --json  # structured results
wl query --query "inspect * | last 30d" --query "users | count" --json
wl track signup --user-id u1 --prop plan=pro --json   # send events
```

## Links

- [WireLog](https://wirelog.ai) — main product
- [Documentation](https://docs.wirelog.ai) — full docs
- [Go SDK](https://github.com/wirelogai/wirelog-go) — Go client library
- [Python SDK](https://github.com/wirelogai/wirelog-python) — Python client
- [TypeScript SDK](https://github.com/wirelogai/wirelog-typescript) — TypeScript client

## License

MIT
