# Deployment Guide

Pad is a single Go binary with an embedded web UI. It supports SQLite (default) for single-node deployments and PostgreSQL + Redis for production multi-node setups.

## Architecture

```
                    ┌─────────────────┐
                    │  Reverse Proxy  │
                    │  (Caddy/nginx)  │
                    └────────┬────────┘
                             │ :443
                    ┌────────▼────────┐
                    │      Pad        │
                    │   Go binary     │
                    │  (web UI + API) │
                    └──┬──────────┬───┘
                       │          │
              ┌────────▼──┐  ┌───▼────────┐
              │ PostgreSQL │  │   Redis    │
              │ (storage)  │  │ (pub/sub)  │
              └────────────┘  └────────────┘
```

- **Pad** serves the REST API and embedded SvelteKit web UI on a single port (default: 7777)
- **PostgreSQL** stores all data (workspaces, items, users, activity). SQLite works for single-node.
- **Redis** carries real-time events, watch/push notifications, and the shared session-presence registry across multiple Pad instances. Optional for single-node.

## Quick Start with Docker Compose

```bash
# Clone the repo (for the compose files and .env.example)
git clone https://github.com/PerpetualSoftware/pad.git
cd pad

# Configure: set POSTGRES_PASSWORD and PAD_ENCRYPTION_KEY, and pin PAD_VERSION
cp .env.example .env

# Start everything (Pad + PostgreSQL + Redis)
docker compose up -d

# Check status
docker compose ps

# View logs
docker compose logs -f pad
```

Access the web UI at **http://localhost:7777**. On first visit, you'll be prompted to create an admin account.

**Which Pad runs.** `docker-compose.yml` runs the released image, `ghcr.io/perpetualsoftware/pad:${PAD_VERSION}`: multi-arch, built by the release pipeline and cosign-signed. It does not build your checkout. Set `PAD_VERSION` in `.env` to a release, as a bare version with no leading `v` (for example `0.17.2`; see [the releases](https://github.com/PerpetualSoftware/pad/releases)). Unset, it is `latest`, which moves to each new stable release (never a release candidate) on your next pull.

**Upgrading.** Back up first ([docs/backup.md](backup.md)), then change `PAD_VERSION` and run:

```bash
docker compose pull
docker compose up -d
```

Migrations run on start.

**Building from source (contributors).** To run a build of your checkout instead of a release, add the build override. The result is tagged `pad:local`, so it never shadows the released image, and reports its version as `dev`:

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

### Production Docker Compose

```bash
# Use the production overlay for resource limits and secure settings
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d
```

Set your domain (`PAD_URL`), email credentials, CORS origins, database password, `PAD_ENCRYPTION_KEY`, and `PAD_VERSION` in `.env` (`docker-compose.yml` forwards them to the `pad` service); `docker-compose.prod.yml` enables `PAD_SECURE_COOKIES=true`, Redis auth, a larger Redis memory limit, resource limits, and the `pad-net` network.

## Environment Variables

All configuration is via environment variables or a config file (`~/.pad/config.toml` / `/data/config.toml`).

### Core

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_HOST` | `127.0.0.1` | Listen address (`0.0.0.0` for Docker/production) |
| `PAD_PORT` | `7777` | Listen port |
| `PAD_URL` | — | Public-facing base URL (e.g., `https://pad.example.com`). Used for invitation, password-reset, and share-link emails, and as the public origin for [MCP](#mcp-for-agents-self-hosted). **Required when `PAD_HOST=0.0.0.0`** — otherwise emailed links point at `http://0.0.0.0:port` and are unreachable to recipients. |
| `PUBLIC_URL` | — | Alternative to `PAD_URL` using the generic env-var convention. Server-side only — does not affect CLI mode, does not influence the CLI's API endpoint, and is not persisted to `config.toml`. Precedence: `PAD_URL` > `PUBLIC_URL` > constructed `http://host:port`. |
| `PAD_PASSKEY_RP_ID` | host in `PAD_URL` | Site name [passkeys](#passkeys) belong to. Accepts that host or a parent domain of it. |
| `PAD_DATA_DIR` | `~/.pad` | Data directory for SQLite DB, logs, and config. Must be an absolute path; a relative value is refused at startup with an error naming the variable. When `PAD_DB_PATH` is also set, it wins, and an absolute `PAD_DB_PATH` makes this value moot |
| `PAD_LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, `error` |
| `PAD_MODE` | `local` | Mode: `local`, `remote`, `cloud` |
| `PAD_EXPORT_METADATA_MAX_BYTES` | `104857600` (100 MiB) | Shared maximum size in bytes for workspace export metadata (`pad-export.json` and `attachments/manifest.json`) on both export and import (plain JSON and tar.gz bundles). Exports exceeding this limit refuse with `422 export_too_large` before streaming; imports exceeding it refuse with `413 bundle_too_large`. |

### Passkeys

An account with two-factor authentication on can add passkeys and use one instead of a code. They work when the server's public URL (`PAD_URL`, else `PUBLIC_URL`) is `https` with a domain name such as `pad.example.com`, or `http://localhost`. Behind a proxy that terminates TLS, set `PAD_URL` to the `https` address; Pad itself need not see TLS. At an IP address, a one-word host name, a plain `http` name or any address other than `PAD_URL`, passkeys are not offered and codes work as before.

A passkey belongs for good to the site name it was made for, by default the host in `PAD_URL`. **If you change that host, everyone has to add their passkeys again.** Codes and recovery codes keep working. To be able to move between hosts of one domain, set `PAD_PASSKEY_RP_ID` to the parent domain (`example.com` for `pad.example.com`) before anyone adds a passkey. Every site under that domain can then ask the browser for these passkeys, though Pad accepts them only from `PAD_URL`. A value that is neither the `PAD_URL` host nor a parent of it, or that is a public suffix such as `co.uk`, turns passkeys off with a warning in the log. The variable is read from the environment only, not from `config.toml`.

### Attachments

Attachment files live in `PAD_DATA_DIR/attachments` in every storage mode, PostgreSQL included; the database holds only their metadata. Back the directory up with the database, as one unit ([backup.md](backup.md#attachment-files)). The orphan GC reclaims an attachment deleted longer ago than its grace period, and an upload never attached to an item (nor referenced from one) made longer ago than that; on the same sweep it deletes files no attachment row uses, once their file modification time is older than the grace.

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_ORPHAN_GC_INTERVAL` | `24h` | Time between orphan GC sweeps, as a Go duration (`1h`, `30m`). The first sweep runs one interval after the server starts. Unset, `0` or negative keeps the default; a value that does not parse is ignored with a warning. |
| `PAD_ORPHAN_GC_GRACE` | `720h` (30 days) | How long the orphan GC waits before reclaiming a deleted or never-attached attachment and its file, as a Go duration (hours are the largest unit: 30 days is `720h`). Unset, `0` or negative keeps the default; a value that does not parse is ignored with a warning. A value below `15m` is raised to `15m`, with a warning. On an instance that enforces plan limits, this is also the window, counted from upload, in which deleted files count toward the bound on recently deleted files ([api.md](api.md)). |
| `PAD_WORKSPACE_PURGE_INTERVAL` | `24h` | Time between workspace purge sweeps, as a Go duration. The first sweep runs at startup. A deleted workspace is gone within the retention plus one interval, or two when a sweep fails, so an interval longer than `24h` can keep deleted data on live systems longer than 30 days with the default retention. Unset, zero, or negative values keep the default. Invalid durations are ignored with a warning. |
| `PAD_WORKSPACE_PURGE_RETENTION` | `672h` (28 days) | How long a deleted workspace can be restored before it becomes eligible for permanent deletion, as a Go duration. Raising retention above 28 days can keep deleted data on live systems longer than 30 days. Unset, zero, or negative values keep the default. Invalid durations are ignored with a warning. |

The orphan GC grace also sets the attachment restore window: a delete can be undone (`pad attachment restore`) until the grace less 15 minutes has passed, so 30 days less 15 minutes by default, and not at all when the grace is at its 15-minute floor. The window is computed from the current setting when the restore is asked for, so lowering the grace also shortens it for deletes already made.

### Database

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_DB_DRIVER` | `sqlite` | Database driver: `sqlite` or `postgres` |
| `PAD_DB_PATH` | `~/.pad/pad.db` | SQLite database path (ignored when using PostgreSQL). Its directory is the data dir. Must be an absolute path; a relative value is refused at startup with an error naming the variable |
| `PAD_DATABASE_URL` | — | PostgreSQL connection string (required when `PAD_DB_DRIVER=postgres`) |
| `PAD_DB_STATEMENT_TIMEOUT` | `30s` | Postgres only. Longest any one statement may run on the request path (the slowest measured legitimate statement is 0.18 s). Past it the request fails `503 database_busy` and the statement is rolled back. `0` or `off` removes the bound. Migrations, startup backfills and CLI database commands are never bound, and workspace purge, import and the attachment remap raise it for their own transaction |
| `PAD_DB_LOCK_TIMEOUT` | `10s` | Postgres only. Longest a statement may wait for a lock. `0` or `off` removes the bound |
| `PAD_DB_IDLE_IN_TX_TIMEOUT` | `60s` | Postgres only. Longest a session may sit idle inside an open transaction before the server ends it. `0` or `off` removes the bound |

The three `PAD_DB_*_TIMEOUT` values are sent as connection startup parameters in the connection string, so every connection the pool opens or recycles is bound. **PgBouncer in transaction-pooling mode rejects startup parameters** (`unsupported startup parameter: options`): behind it, set all three to `0` and bound the database in PgBouncer or on the role (`ALTER ROLE pad SET statement_timeout = '30s'`) instead. A malformed value refuses to start rather than being ignored. They are ignored on SQLite.

### Real-time Events

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_REDIS_URL` | — | Redis URL for cross-instance pub/sub **and the session-presence registry**. Without Redis, SSE events, watch notifications, and session presence are all in-process only. |
| `PAD_REDIS_PASSWORD` | — | Redis password, used as given. Takes precedence over a password in `PAD_REDIS_URL`, and needs no URL encoding. `docker-compose.prod.yml` sets it from `REDIS_PASSWORD`. |
| `PAD_REDIS_NAMESPACE` | — | Scopes every Redis key and channel to one installation. Set it when two Pad installations share a Redis endpoint. Unset means the historical names; a whitespace-only value is rejected at startup rather than treated as unset. |
| `PAD_SSE_MAX_CONNECTIONS` | `1000` | Maximum streaming connections **per instance**, across `/api/v1/events`, `/api/v1/events/stream` and the MCP transport's long-lived streams (GET streams on `/mcp` and `/mcp/chatgpt`, and `subscriptions/listen` streams once Pad serves a modern MCP protocol version; it serves the legacy versions only today, so no listen is counted) |
| `PAD_SSE_MAX_PER_WORKSPACE` | `100` | Per-workspace maximum connections on `/api/v1/events`, **per instance** |
| `PAD_SSE_MAX_PER_USER` | `50` | Per-user maximum streaming connections across both SSE endpoints and MCP's long-lived streams, **per instance** |
| `PAD_COLLAB_MAX_PER_USER` | `50` | Per-user maximum open collaborative-editing WebSockets (`/api/v1/collab/{itemID}`), **per instance**. See *Collab connection limits* below |
| `PAD_EVENTS_PUBLISH_EPOCH` | `true` | Phase 2 of the event ID-space migration: publish the `<epoch>\|<id>\|<json>` wire form. On by default; `false` is the opt-out, and it goes on **every replica or none**: a fleet mixing the two forms keeps dropping replay buffers and resyncing clients. This variable is the only control; an `events_publish_epoch` line in `config.toml` is ignored with a startup warning and should be deleted. **A multi-instance Redis fleet must run v0.15.0 or later on every replica before any replica runs a release with this default** — see *Event ID-space migration* below. Ignored without Redis. |
| `PAD_WATCH_HEARTBEAT` | `false` | Phase 2 of half-open detection on the **watch** stream (`/api/v1/events/stream`). Independent of `PAD_EVENTS_HEARTBEAT` — the two buses hold different connections with different fates — and rolled the same way, phase 1 everywhere first. Ignored without Redis. |
| `PAD_EVENTS_HEARTBEAT` | `false` | Phase 2 of the half-open-connection detection rollout: publish a bus-internal liveness frame on each subscribed workspace channel every 30s. **Only set this once every instance runs a binary that recognizes it** — see *Half-open connection detection* below. Setting it early makes every un-upgraded instance resync all its clients every 30 seconds. Ignored without Redis. |

#### Streaming connection limits

Pad has two SSE endpoints and they share one budget. `/api/v1/events` is
workspace-scoped (the web UI's activity stream); `/api/v1/events/stream` is
user-scoped (agent watch notifications, `pad watch --stream`, and the web UI's
workspace-access stream, `?access=true`). A held
connection costs a goroutine and a bus subscription whichever one opened it —
and, on the watch stream only, a session-presence registration in shared Redis —
so `PAD_SSE_MAX_CONNECTIONS` and `PAD_SSE_MAX_PER_USER` bound them together. Only `PAD_SSE_MAX_PER_WORKSPACE`
is endpoint-specific, because the watch stream has no workspace to count
against.

> **Upgrading:** `PAD_SSE_MAX_CONNECTIONS` previously bounded `/api/v1/events`
> alone. It now covers both, so a tuned value may be reached sooner than
> before. The server logs the effective limits at startup
> (`Stream connection limits`). `/api/v1/events/stream` had no limit at all
> before this change; if you run many agent sessions per user, check
> `PAD_SSE_MAX_PER_USER` against your fleet size.
>
> **Upgrading (BUG-3835):** the MCP transport's long-lived streams (a GET stream,
> and a `subscriptions/listen` once Pad serves a modern protocol version, on
> `/mcp` and `/mcp/chatgpt`) now take a slot in the same budget. They had no limit before.
> The per-user bucket is shared with the web UI's live updates (`/api/v1/events`)
> and agent watch sessions, so a user running many MCP clients reaches
> `PAD_SSE_MAX_PER_USER` sooner, and once they do their browser tabs are refused
> too, which browsers cannot back off from. Over the limit, the MCP stream is
> refused with `429 sse_limit_exceeded` before it opens.

A refused connection is `429` with code `sse_limit_exceeded` and a `Retry-After`
header. The CLI monitor (`pad watch --stream`) treats it like any other non-200
and backs off (5s, growing linearly, capped at 5 minutes), so refusal does not
produce a reconnect storm. `pad project watch` is interactive and exits with an
actionable message instead.

> **Browsers do not back off.** The web UI's activity stream uses `EventSource`,
> which retries on its own fixed schedule and cannot see the status code or the
> `Retry-After` header — so a refused browser tab reconnects roughly every few
> seconds until capacity frees up. Size `PAD_SSE_MAX_CONNECTIONS` with that in
> mind: reaching it does not shed load from browser clients the way it does from
> the CLI. Tracked as BUG-2733.

The per-user limit applies to every caller. On `/api/v1/events`, callers with no
resolved user — a legacy workspace-scoped token, or the fresh-install window
before the first admin exists — are bounded per *workspace* instead, at the same
number, so two legacy tokens for one workspace share a bucket.
`/api/v1/events/stream` has no equivalent case: it requires a resolved user and
answers `401` without one.

**All three limits are PER INSTANCE, not deployment-wide.** They are enforced
in-process; there is no shared counter. A three-replica deployment with
`PAD_SSE_MAX_CONNECTIONS=1000` admits up to 3000 connections in total, and a
single user can hold `PAD_SSE_MAX_PER_USER` connections *on each replica*. Size
them per pod and multiply by replica count for the deployment ceiling. Watch
`pad_stream_connections_active` (per instance) rather than inferring the total
from the configured number.

#### Serve pad over HTTPS: browsers cap HTTP/1.1 connections

Over plain `http://`, browsers speak HTTP/1.1 and allow **6 connections per
host**, shared by every tab of that browser. A pad tab's live streams hold
connections for as long as it is open, so the budget matters. Since BUG-3318
the web UI holds at most one workspace-access stream per browser and user,
plus one activity stream per workspace open in any of its tabs (each elected
across tabs). Before that, every tab held its own access stream, and four or
five pad tabs could leave a new page with no connection for its first request,
so it sat on a loading skeleton that never resolved.

Behind TLS, browsers use HTTP/2, which multiplexes every request and stream
over one connection, and the limit does not apply. Put a TLS-terminating
reverse proxy (Caddy, nginx) in front of pad for any deployment people use from
a browser. Pad Cloud already serves HTTP/2. Tabs across many workspaces at once
still hold one activity stream per workspace over HTTP/1.1; that is tracked
separately.

#### Collab connection limits

The collaborative editor holds one WebSocket per open item pane
(`/api/v1/collab/{itemID}`). Two bounds apply to it, and neither is the general
API rate limit:

- **Dials:** a rate bucket of its own, 5 per second with a burst of 50, keyed
  like every rate bucket (per user, or per client address for a caller with
  no resolved user: an IPv4 address, or an IPv6 client's /64). Only a WebSocket upgrade request counts as a dial. A dial
  does not spend the user's API budget, and REST calls do not spend the dial
  budget. A server restart makes every open tab re-dial within about a second,
  and the burst is sized to cover that. Not configurable, like the other rate
  buckets.
- **Open sockets:** `PAD_COLLAB_MAX_PER_USER` (default 50), per user, or per
  workspace for a caller with no resolved user (as on `/api/v1/events`). A dial
  over it is refused with `429` code `collab_limit_exceeded` and a
  `Retry-After` header.

A browser cannot read a refused WebSocket handshake's status, so the web
editor does not see the `429`. It reconnects on a jittered backoff (1s, 2s,
4s, … capped at 30s, each step randomized between half and all of itself), so
tabs refused together do not retry together. Both bounds are **per instance**,
like the streaming limits above. Both defaults were sized from measurement:
20 tabs held 20 sockets and re-dialled all of them within 0.3 s of a restart
(BUG-1308).

#### Redis configuration notes

**One namespace per installation, or one endpoint per installation.** Every
Redis key and channel Pad uses carries `PAD_REDIS_NAMESPACE` when it is set:
`pad:<namespace>:events:…`, `pad:<namespace>:watchevents…`,
`pad:<namespace>:session:…`. When it is unset the names are the historical flat
ones, so upgrading changes nothing.

Two installations sharing one Redis endpoint **without** distinct namespaces
cross-feed notifications and merge their session-presence registries. Selecting
different logical DB numbers only half helps: ordinary keys are DB-scoped, so
the presence registries stay separate — but Redis pub/sub is not namespaced by
DB at all, so both buses cross-feed regardless. The practical exposure is a **cloned database** (a staging
environment restored from a production dump), because delivery is filtered on
user id and user ids are per-installation UUIDs; for that case it is a genuine
cross-tenant leak.

> **Changing the namespace on a running deployment is a cutover, not a tweak.**
> Set it before going multi-installation rather than after, and take a brief
> maintenance window if you can. Three things to know:
>
> 1. **It partitions a rolling upgrade.** Replicas with the namespace set and
>    replicas without it do not share pub/sub channels, counters, or the
>    presence registry — they behave as two separate installations for as long
>    as the rollout takes. `GET /api/v1/sessions` answers differently depending
>    on which replica handles it, and a session-targeted push aimed across the
>    partition is skipped (reported honestly as `delivered_sessions: 0`, but not
>    delivered). Roll all replicas together, or accept a split for the duration.
> 2. **Rolling BACK re-creates the split** unless the namespace is unset at the
>    same time. The env var and the binary version have to move together in both
>    directions.
> 3. **Client resync is honest on both streams**, with one documented edge.
>    Each answers a resume whose cursor belongs to the old keyspace with
>    `sync_required` (see *What `sync_required` means to a client*), by way of
>    its cold replay-buffer coverage check rather
>    than an epoch comparison — a freshly namespaced bus has no old epoch to
>    compare against. Expect a burst of client reconciliation as they reconnect
>    — for ACTIVITY-stream clients (the web UI) an incremental `/changes` delta
>    each, not a full page load. WATCH-stream clients cost less: `pad watch
>    --stream` answers `sync_required` by clearing its cursor and keeping the
>    connection open, so it refetches nothing. Either way that is the cutover
>    being paid for, and it is bounded by the number of
>    reconnecting clients — each RESUME is counted, so a client that
>    reconnects several times counts several times.
>
>    The edge: a cursor that lands exactly one below the first ID a replica
>    sees in the new keyspace is served rather than refused, because nothing in
>    an integer cursor distinguishes the two keyspaces. It is narrow — that one
>    value, on a client that reconnects before the replica has seen anything
>    else — and closing it needs the ID space's identity to reach the client.
>    The SSE spec would allow that (an event ID is arbitrary UTF-8); what
>    excludes it is Pad's own `id:` contract, an int64 that every deployed
>    client already parses. Tracked as BUG-2736. A maintenance window
>    narrows it — clients reconnect against an already-cut-over instance rather
>    than racing the cutover — but does not remove it, since their stored
>    `Last-Event-ID` values still belong to the old keyspace and the wire
>    format still cannot say which one they came from.
>
>    Before BUG-2731 the activity stream (`/api/v1/events`) was the silent one:
>    a client reconnecting with a `Last-Event-ID` from the old keyspace against
>    a fresh replay buffer was treated as caught up and silently missed
>    everything that happened during the cutover, until its next full page
>    load. If you are running a build older than that fix, the old behavior
>    still applies and a namespace change wants a maintenance window rather
>    than a live cutover.
>
> Session-presence entries are transient — 90s TTL — and cost nothing either
> way.

Pad's Redis integration assumes a **single Redis node** — `redis://…`, not a
cluster. Key names carry no hash tags and Pad dials a non-cluster client, so a
user's presence index and their session entries would hash to different slots
and the Lua scripts would fail `CROSSSLOT`. Pointing Pad at a Redis Cluster is
not supported.

#### What `sync_required` means to a client

Both SSE endpoints — `/api/v1/events` (activity, workspace-scoped) and
`/api/v1/events/stream` (watch, user-scoped) — emit a `sync_required` event
when the server cannot honestly claim the client has seen everything. The
client's answer is to reconcile: the web client runs an incremental `/changes`
delta (not a full page load) after a random delay of up to 5 seconds, and the
`pad` CLI clears its cursor so its next reconnect starts fresh.

**It is emitted in two situations, not one.** The distinction matters for
reading the metrics below, and for anyone writing a third-party consumer:

- **On a resume.** The client reconnected with a `Last-Event-ID` this instance
  cannot vouch for — an evicted or cold replay buffer, coverage that starts
  above the cursor, an ID-space change, or a cursor it cannot parse.
- **Mid-stream, on a connection that is still open.** The instance discovered
  it under-delivered to a client that never disconnected. Two causes: that one
  connection was too slow to drain its buffer, so an event was dropped for it;
  or this instance itself missed messages from Redis, which every subscriber on
  it shares.

  **Both streams now detect a pub/sub resubscription and a message they could
  not decode** (BUG-2739), and end the affected coverage when they do. Before
  this the watch stream detected neither, and for a client HOLDING A STREAM
  OPEN its only signal was a hole in the received ID sequence — which needs a
  LATER notification to expose it, so a flap that lost the newest notification
  on a stream that then went quiet left a connected CLI silently stale
  indefinitely. Detecting the two conditions directly is what covers the case
  ID arithmetic never reaches.

  A RECONNECTING client was never in that position and still is not: a resume
  asks the shared counter what the newest ID is rather than trusting the
  instance's local view, so a cursor the instance cannot vouch for is refused
  whether or not the instance ever noticed the flap. The gap this closes is
  specifically the open-stream one.

  **ID-sequence detection itself is watch-stream only, and that asymmetry is
  by construction rather than an omission.** The watch stream has one channel
  and one counter, so its IDs are consecutive and a hole is visible as a jump.
  The activity stream's IDs come from a counter shared across workspaces, so
  per-workspace holes are the NORMAL state and no arithmetic on them means
  anything. That is why `pad_watchevents_sequence_gaps_total` has no
  `pad_event_*` counterpart.

  **What a failover now COSTS, since detecting it is not free.** A watch-bus
  resubscription ends coverage for that instance's whole watch stream — there
  is one replay buffer, not one per workspace — so every `/api/v1/events/stream`
  subscriber on that instance is told mid-stream at once. Activity-stream
  coverage is per-workspace, so a resubscription there ends only the affected
  workspace's.

  What that costs depends entirely on the client, and for the one client that
  uses the watch stream today it is nearly nothing: `pad watch --stream` reacts
  to `sync_required` by clearing its cursor and KEEPING THE CONNECTION OPEN
  (`cmd/pad/cmd_watch.go`), so a failover produces no reconnect and no refetch
  — the next notification simply starts a fresh coverage span. What it does
  produce is one `PAD (resync) ...` line on the monitor's stdout (repeats with
  no notification between them folded into one), because the agent reading
  that stream cannot see a cleared cursor and would otherwise carry on as
  though it could not have missed anything. Any re-check that follows is the agent's
  request, not the monitor's. The cost to
  watch out for is a future consumer that answers `sync_required` with a
  refetch instead: for that client the announcement is one request per
  connection, arriving together, since per-connection coalescing smooths
  repeats WITHIN a wave and not the wave itself. That is the deliberate trade
  this family makes — chatty-but-correct beats quiet-but-lossy — and if it
  ever becomes a capacity problem the answer is fewer connections per
  instance, not a quieter bus.

  **What `undecodable_message` actually indicates.** Genuinely unreadable
  input on the watch channel: a non-Pad publisher on the key, a wire format
  from a mixed-version fleet mid-upgrade, or corruption. **It does NOT
  usually mean two current Pad installations sharing a Redis** — those publish
  the same wire format, so their messages DECODE, and the damage is
  cross-feeding real notifications between installations while this counter
  stays flat. That is the failure `PAD_REDIS_NAMESPACE` exists to prevent, and
  it is both worse and quieter than the one this counter reports.

  **Who can force a resync with it, and what a flood costs.** Anyone who can
  `PUBLISH` onto the watch channel — which sounds worse than it is, since the
  same access allows publishing FORGED notifications, so a channel writer is
  outside the threat model already. Under a flood, what IS bounded: the
  announcement, a non-blocking send onto a capacity-1 flag that is already
  raised, so it collapses to nothing after the first; and heap GROWTH, since
  each discarded replay buffer is garbage immediately and the receive loop is
  serial. What is NOT bounded: per-message CPU and allocation — a fresh replay
  buffer plus a pass over every subscriber, per malformed message, on the
  single goroutine that also delivers real notifications, so a sustained flood
  is receive-loop starvation as much as it is garbage collection. And log
  volume, one ERROR line per message. Bounding either needs a rate threshold,
  which is a deployment decision this code declines to make on your behalf.
  Payload size is deliberately not capped in Pad, because go-redis has read the
  whole message into memory before Pad sees it; bound it with Redis's
  `proto-max-bulk-len` and with who holds `PUBLISH`.

  **One gap in that detection remains, and it remains on both streams.** A
  message lost in transit with the connection intact — no flap, no decode
  failure, just a message that never arrived (BUG-2735): on the watch stream a
  LATER notification exposes it as an ID gap, while on the activity stream,
  whose per-workspace IDs are non-consecutive by construction, nothing local
  ever does. (Until BUG-2769 there was a SECOND gap, on the watch stream only —
  the half-open connection immediately below. It is closed on both streams
  now.)

  A HALF-OPEN connection — a route that stopped carrying traffic without
  closing, so nothing ever resubscribes and no message ever arrives to be
  non-consecutive with — is **closed on both streams**: on the activity stream
  by BUG-2738 and on the watch stream by BUG-2769, each behind its own phase-2
  flag, so it is closed on a given deployment only once that flag is on. Do not
  assume go-redis's pub/sub health check covers it on either: `PubSub.Ping`
  writes the command and never reads a reply, so it reports healthy for as long
  as the socket accepts writes. What closes it is application-level idle
  tracking with a heartbeat that makes the threshold answerable — see *Half-open
  connection detection*, which covers both buses.

  **Resumes across a watch counter restart**: the watch stream composes each
  client-visible notification ID from a clock-seeded 32-bit numeric generation
  stored in `watchevents_epoch` (`gen<<31 | n`) and rotates the generation
  whenever the sequence counter restarts at `1` (eviction under `maxmemory`,
  `FLUSHDB`, or rollover at `2147483647`). Old and new spaces are therefore
  numerically disjoint, and an old-space `Last-Event-ID` is refused with
  `sync_required` on every replica — including fresh replicas that never saw
  the old space. For `pad watch --stream`, a resync clears its cursor, keeps
  the connection and fetches nothing, and prints a `PAD (resync)` line so the
  agent reading it knows to re-check. During a rolling upgrade from a legacy
  UUID epoch (or on a same-epoch counter reset without a generation change),
  an instance that saw the reset still refuses cursors at or below the old
  space's observed high-water mark (`ambiguousThrough`); see *Client resume
  cursors across counter resets* below for the remaining same-epoch
  stale-snapshot residual and the `FLUSH` caveat shared by both buses.

  A RECONNECTING client is largely covered on the watch stream anyway, because
  a resume consults the shared counter rather than local state alone. Not
  entirely: that check reads the counter at one instant, so a notification
  published AFTER the read and missed is invisible to it — an at-most-once
  pub/sub residual with no per-connection ack, documented on
  `resumeOutrunsLocalView` and again in the CLI. What these gaps reliably
  leave stale is the client holding a stream OPEN.

The second case is newer — before it, a held-open stream that missed events was
never told, and a later delivered event advanced its cursor past the missing
IDs so no replica would ever replay them. A mid-stream `sync_required` carries
an empty `id:` field, exactly as the resume case does, so a client stops
resending a position the server has just disclaimed.

There is no separate event name for the mid-stream case, deliberately: every
client acts on the two identically.

**What a client should DO with it**, since the two endpoints recover
differently and a third-party consumer cannot infer this from the frame:

- **Keep the connection open.** The frame is not a close and does not ask for a
  reconnect. The server keeps streaming; a client that tears down and redials
  on every `sync_required` turns one delta into a reconnect storm.
- **Spread your answer if it is a request.** The causes that end coverage are
  fleet-wide (a Redis failover, an ID-space change, an idle-timeout after a
  network event), so every subscriber is told in the same instant, and because
  the streams stay open the SSE admission limits never shed any of it. A client
  that refetches at once lands with every other client on the database. The web
  client waits a uniform random delay in [0, 5s) per tab (BUG-2761) — 5s being
  the same interval the server already allows itself to hold a mid-stream gap
  before announcing it.
- **Expect events after it, possibly with IDs below the hole.** A mid-stream
  `sync_required` is not ordered against events the server had already queued
  for that connection, so a client can receive the frame and then events that
  predate the gap. Their IDs re-establish a cursor at a position the server has
  just disclaimed. This is deliberate and bounded: reconciling is what the
  frame asked for, and a later reconnect from such a cursor is refused by the
  coverage check and answered with `sync_required` again. Holding the
  announcement back until those events drained was tried and removed — every
  version of it could defer the announcement indefinitely while a busy
  workspace kept the queue full, and an unbounded silence is worse than a
  redundant resync.
- **Stop trusting your cursor.** The empty `id:` retires it, so a compliant SSE
  client stops sending `Last-Event-ID` on its next reconnect. Do not re-send
  the old value: the server has just said it cannot vouch for that position.
- **On `/api/v1/events`, reconcile the workspace.** Its events describe item
  state, so a delta refetch recovers everything missed. The web client uses
  `/changes`; any client can re-read the items it cares about.
- **On `/api/v1/events/stream`, reconcile what you can and accept the rest is
  gone.** Watch-matched notifications describe item state and can be re-derived
  by re-reading those items. One-shot PUSHES cannot: they are not stored as
  recoverable state, there is no backfill endpoint for them, and a push missed
  during a hole is missed permanently. This endpoint is best-effort for pushes
  by design, and `sync_required` on it means "your position is untrustworthy",
  not "re-fetch and you will be whole again". The `pad` CLI monitor does
  exactly this: it clears its cursor, keeps listening, and prints a
  `PAD (resync)` line so its reader knows a hole may have happened. There IS a separate metric — see
`pad_event_midstream_resyncs_total` below — so the two populations stay
distinguishable to an operator without changing what any existing alert means.

**A connection gets at most one MID-STREAM announcement every 5 seconds** (the
resume-time signal is not rate-limited and never needed to be — it happens once
per connection, at the start), and nothing is lost to that bound: a gap
arriving inside the window is remembered and announced when the window closes. The bound exists because the subscriber most likely to be
signaled is a slow one, and answering "you could not keep up" with "now fetch
a delta" can feed back into more drops.

#### Redis health and metrics

`/api/v1/health/ready` reports Redis in its payload but **does not gate readiness on
it** — the REST API, the web UI and every item-writing path work with Redis down, so
failing readiness over a Redis blip would pull healthy replicas out of the load
balancer and turn a degraded feature into an outage. When Redis is unreachable
the payload carries `redis.reachable: false`, the probe error, and a `degrades`
list naming what is lost. Note what that list says about activity events: they
stop for **all** clients, not only across instances — the activity bus does not
fall back to a local fan-out when its publish fails. The block is absent entirely when no Redis is
configured.

Alert on these instead:

| Metric | Meaning |
|--------|---------|
| `pad_redis_up` | `0` when the last probe (every 15s) failed. Exported only when Redis is configured — absence means "no Redis", not "down" |
| `pad_stream_connections_active` | Held streaming connections on this instance, across both SSE endpoints and MCP's long-lived streams — the population the limits bound |
| `pad_watchevents_sequence_gaps_total` | This instance missed notifications — a delivery fault |
| `pad_watchevents_resume_gaps_total` | Resumes this instance could not serve — from a hole, a cold start, an epoch change, or a shared-counter disagreement. Each sends a client `sync_required`. RESUME-TIME ONLY; a subscriber told mid-stream is counted separately, so an alert on this keeps the meaning it had |
| `pad_watchevents_midstream_resyncs_total` | Watch-stream subscribers told MID-STREAM that they missed notifications, on a connection that stayed open. New in BUG-2730 |
| `pad_watchevents_notifications_missed_total` | How many notifications those gaps spanned |
| `pad_watchevents_notifications_dropped_total` | Received but not delivered to a local subscriber — that connection's buffer was full. Since BUG-2730 that subscriber is told (`sync_required`, mid-stream) rather than silently under-served, so a rise here produces a rise in `pad_watchevents_midstream_resyncs_total`, one client at a time |
| `pad_watchevents_sequence_resets_total` | Watch replay coverage dropped, by reason. `epoch_change` — the watch generation epoch changed, so the IDs now come from a different numeric ID space (`gen<<31 | n`, clock-seeded from unix seconds); legacy UUID epochs from older binaries convert to a numeric generation on the first publish from a new binary. `counter_backward` — an ID arrived at or below the high-water mark with the epoch unchanged. (This label was spelled `counter_backwards` while BUG-2739 was in development. If you are reading a dashboard that uses the plural, it was built against an unreleased build — see the note below.) `subscription_resumed` — a pub/sub connection dropped and re-subscribed, so whatever was published during the outage never arrived; expect these during a Redis failover and expect them to stop afterwards. `undecodable_message` — a message on the watch channel could not be parsed. The instance cannot tell whether that was a notification it should have had or something foreign, and it stops vouching because it cannot tell; expect zero, and suspect a namespace collision. `idle_timeout` — the subscription received nothing at all (no notification, no heartbeat, no subscription confirmation) for longer than the idle timeout, so this instance stopped vouching for its buffer and attempted to replace the connection — attempted, because the resubscribe can fail, in which case a later pass tries again and this counter has already moved; it means the socket stopped PROVING it works, not that notifications were observed going missing, and it is structurally never emitted on watch-heartbeat phase 1. Unlike the activity stream's twin it needs no companion counter, because `dropCoverage` here replaces the buffer and reports unconditionally rather than only when one existed. The first two mean the ID space changed under this instance. `subscription_resumed` means it did not and something demonstrably went missing. `undecodable_message` means neither is established — only that coverage can no longer be proved. Each also announces to the watch subscribers connected at that moment, so each moves `pad_watchevents_midstream_resyncs_total` by AT MOST one per such subscriber — at most, because the signal is capacity-1 and coalescing, so a second cause firing before a client has acted on the first adds no announcement. For the same reason the announcement counter is not a ratio against this one in aggregate: it also counts gaps and slow-subscriber drops, and only a reset observed in isolation, against idle clients, lets you read the fan-out off these two counters |
| `pad_watchevents_receive_loop_exits_total` | Non-zero outside shutdown means an instance publishes but receives nothing |
| `pad_event_resume_gaps_total` | The ACTIVITY stream's (`/api/v1/events`) twin of the watch resume counter above. **Expect a step around a deploy, with the RATE settling back to baseline** (the counter itself only ever increases) — each instance starts with no replay coverage, so an early resume against a workspace it has not seen yet is a warranted resync. It counts RESUMES, not clients: a deploy with no reconnects does not move it at all, and a client that reconnects several times is counted several times. A rate that does not settle is the thing to alert on |
| `pad_event_midstream_resyncs_total` | Activity-stream subscribers told MID-STREAM that they missed events, on a connection that stayed open. New in BUG-2730, and the counter to watch when judging whether that fix is costing more resyncs than it is worth. It counts ANNOUNCEMENTS, not causes and not distinct clients: a reset that drops buffers moves it once per live subscriber (and that ratio against `pad_event_sequence_resets_total` is the fan-out); a burst of drops on ONE connection moves it once, because signals coalesce and are rate-limited per connection; and a coverage loss on a workspace with no buffer yet moves it while every cause counter stays flat, because there was no coverage to end but the subscribers still have a hole |
| `pad_watchevents_midstream_resyncs_total` (see also, listed above) | Same meaning for the watch stream. Its causes are a slow-subscriber drop and a received sequence gap or reset; a gap announces to EVERY subscriber on the instance, so it can exceed all of its cause counters |
| `pad_event_sequence_resets_total` | Activity replay coverage dropped, by reason. `subscription_resumed` — a pub/sub connection dropped and resubscribed, dropping that workspace's buffer; expect it during a Redis failover and expect it to stop afterwards. `epoch_change` — the shared counter's ID space changed generation, dropping every buffer; expect a handful per cutover. `counter_backward` — an ID arrived at or below a buffer's high-water mark with no generation change; see *Event ID-space migration* for what to expect per phase. `epoch_regressed` — a LOWER generation was seen, so this instance stopped vouching for its buffers. One alongside an `epoch_change` is a message that was in flight when the generation rotated; a RUN of them means the counter itself went backwards — usually Redis lost writes, and since BUG-2740 possibly a repaired generation key (see *A repaired generation counter*). `undecodable_message` — a message on these channels could not be parsed, so that workspace's coverage ended; expect zero, and suspect a namespace collision. `subscription_unconfirmed` — a subscription was admitted before Redis acknowledged the SUBSCRIBE and the acknowledgment then arrived, so the span in between is one that stream cannot account for; it reaches THIS counter only when a buffer existed to drop, so read `pad_event_subscription_unconfirmed_total` for the dependable count. `idle_timeout` — a subscription received nothing at all (no event, no heartbeat, no acknowledgment) for longer than the idle timeout, so this instance stopped vouching for its buffer. It means **coverage ended, not that the connection was replaced**: the replacement is attempted afterwards and installs nothing if the instance is shutting down, the workspace loses its last subscriber, or Redis refuses the `SUBSCRIBE` (BUG-2764 — logged with the error), so only `pad_event_subscription_cycled_total` proves a replacement. Unlike `subscription_resumed` it does NOT establish that events went missing, only that the socket stopped proving it works, and like `subscription_unconfirmed` it reaches this counter only when a buffer existed to drop |
| `pad_event_events_dropped_total` | Activity events not delivered to a live subscriber, by reason — today only `slow_subscriber` (that connection's 64-deep channel was full). Per-SUBSCRIBER: every subscriber that was keeping up received the event. Pairs with `pad_event_midstream_resyncs_total`, though not one-for-one in either direction — see that row. New in BUG-2730, along with the fix that stops the drop being silent, so a deploy that starts reporting these is not necessarily a regression — it may be the first time they were countable |
| `pad_event_subscription_cycled_total` | Activity-stream workspace subscriptions torn down **and replaced** because nothing arrived on them — no event, no heartbeat, no acknowledgment — within the idle timeout. It counts replacements, not teardowns: a cycle that installed nothing because the instance was shutting down, the workspace lost its last subscriber, or Redis refused the `SUBSCRIBE` does not increment it, so a restart cannot manufacture this signal and a refused replacement does not count as one. Detects a **half-open connection**: no FIN, no RST, just a route that stopped working, which go-redis cannot see because its pub/sub health check writes a PING and never reads the reply. **Expect zero.** Read this rather than `pad_event_sequence_resets_total{reason="idle_timeout"}`, which moves only when a buffer existed to drop and so under-reports exactly the early-wedge case this detector exists for. A non-zero rate means connections to Redis are being silently blackholed — a NAT idle timeout, a stateful firewall, an overlay network dropping long-lived flows; check TCP keepalive on the path before changing the interval. **On heartbeat phase 1 this counter is structurally zero** — detection is part of phase 2, so a zero there says nothing at all about whether any route has wedged. Read `heartbeat_phase` off the startup log before drawing any conclusion from it, and take it from the **"Event bus using Redis pub/sub"** line: since BUG-2769 the watch bus logs a `heartbeat_phase` of its own, on its own line, under a separate flag, and it has no bearing on this counter |
| `pad_event_subscription_unconfirmed_total` | Activity-stream subscriptions admitted before Redis acknowledged the SUBSCRIBE, because the wait for it timed out (BUG-2747). **Expect zero.** Counts ESTABLISHMENTS, not clients — one workspace subscription that timed out increments it once however many subscribers were waiting on it. Nothing is known to have been lost; what it says is that a stream was admitted whose coverage this instance cannot describe, and that every subscriber waiting on it will be told to reconcile when the acknowledgment lands. A non-zero rate means the SUBSCRIBE round trip is slow or stalling — read it alongside SSE connect latency rather than alongside `pad_event_sequence_resets_total` |
| `pad_event_receive_loop_exits_total` | A workspace's activity subscription loop stopped. Unlike the watch stream's twin this does **not** stay at zero — it is expected at shutdown and whenever a workspace's last local subscriber leaves. Read it as a rate against a stable subscriber count |
| `pad_event_sequence_counter_repairs_total` | The shared event sequence counter held something it cannot count from and was deleted, starting a new id space, by `shape`: `wrong_type`, `not_integer` or `too_large` (18+ digits). **Expect zero**; see *A repaired sequence counter* |
| `pad_collab_resumes_total` | Collab joins that announce a cursor: an editor tab that had been anchored to the op-log reconnecting (TASK-3501). A **proxy** for offline-editing episodes, and a biased one: laptop sleep, network blips and server restarts inflate it, and a tab that went offline and was then closed or crashed is never counted. It also cannot say whether the tab edited while away |
| `pad_collab_resume_force_refreshes_total` | Resumes refused with `force_refresh`, by `reason`: `pruned` (the item's whole op-log is gone), `behind_min` (rows the tab still needed were pruned), `restored` (a version restore since its seed). The tab rebuilds from the server. An **upper bound** on offline edits handed back to the user, since the client hands back only when it held unsent edits (TASK-3501) |
| `pad_collab_overflow_closes_total` | Collab peers the server closed because the op bus had to drop an op for them: their subscriber buffer was full, typically a stalled or very slow socket (TASK-1273). Each reconnects and replays the gap from the op-log, so nothing is lost; expect near zero, and a steady count means peers that cannot keep up |
| `pad_collab_append_failures_total` | Batches of collab sync frames whose op-log append failed (the `collab: append op-log` error). The frames are still broadcast, so the edit exists only in the open tabs until one of them persists it, and if the originating tab closes first, a later SyncStep2 may be its only stored copy, which leaves the item reading clean (TASK-3574). Expect zero. Any nonzero week is the ruled trigger for building the SyncStep2 coverage check |
| `pad_content_writes_unguarded_total` | Item updates that carried neither a version token (`expected_seq` / `expected_updated_at`) nor `replace`, by `door` (`web`, `cli` (local stdio MCP included), `api`, `mcp_remote`, `chatgpt`), `kind` (`content`, `fields`) and `refused` (`true`, `false`). Append-only updates, built-in updates and collab-snapshot flushes are not counted (PLAN-3555). `refused="true"` is an agent's content write through `cli`, `mcp_remote` or `chatgpt`, answered 428 `content_write_unguarded`, with nothing written (TASK-5221); `refused="false"` landed. Sum over `refused` to compare with the series from before the label. The matching log line, `content write unguarded`, carries the same `refused` attribute |
| `pad_patch_refusals_total` | Patch writes refused, by `reason`: `anchor_missing`, `anchor_ambiguous`, `unstable_roundtrip` (an open editor would change content outside the edit), `parse_refused`, `room_open` (only an older editor holds the item), `other` (PLAN-3578). `unstable_roundtrip` is the share of real documents the narrowed apply does not cover; measured at about 3% of blocks before shipping |
| `pad_session_presence_failures_total` | Presence operations failing — **read the `op` label**, the risks differ and run in opposite directions: `register`/`renew` may under-report (a live session unlisted and untargetable), `deregister` may over-report (a dead session left listed, and a push aimed at it reaches nobody), `list` returns a 503, `prune` is benign. A failure means the operation reported an error — Redis can fail a pipeline after applying it, so the write may have landed anyway |


#### A repaired generation counter

`event_epoch_gen` is a shared Redis key, and the same things that corrupt any
shared key can corrupt it: a namespace collision with another installation, a
hand-edit during an incident, a restore that mixed keyspaces. Since BUG-2740 a
corrupted one is REPAIRED rather than fatal — before that, every phase-2
publish consumed a sequence ID and then failed, permanently, because the branch
that would have rotated the generation was the branch that could not run.

Two operator-visible consequences, neither of which had documentation:

- **A repair reseeds the generation from wall-clock SECONDS.** That is above
  any counted history, so it normally reads as an ordinary `epoch_change`. It
  is not guaranteed to be above a counter that a collision or a hand-edit had
  pushed higher, so it can instead surface as `epoch_regressed` — which
  otherwise means a failover to a replica that lost writes. **The tell is the
  value**: read the key, and a repaired generation looks like a unix timestamp
  (ten digits, around 1.7e9) rather than a small count of ID-space resets.
  There is no repair-specific counter or log line, because the repair happens
  inside a Lua script.
- **Clients reconcile, and normally once.** A repair is an ID-space change
  like any other, so receivers stop vouching for their buffers. It does not
  loop, because the repaired key is valid and the next rotation increments it
  normally. The exception is a repaired generation that lands BELOW the one a
  receiver already holds: that instance discards the lower epoch as a
  straggler for its 30-second window rather than adopting it, so the same
  space can be disclaimed again when it is finally adopted. Bounded by that
  window, and visible as `epoch_regressed` rather than `epoch_change`.

**Two repairs CAN collide, and what catches it is not the epoch.** The seed is
above any COUNTED history; it is not a monotonicity guarantee. Corrupt the key
twice inside one second and both repairs seed the same value, so two genuinely
different ID spaces carry the identical epoch — and an equal epoch means "same
space" by design, so neither `epoch_change` nor `epoch_regressed` fires.

The detection chain that does hold, stated so nobody has to rediscover it:

> A merge requires IDs to be REUSED at a receiver. Reuse requires the sequence
> counter to go BACKWARDS. A backwards counter is detected regardless of what
> the epoch says — it is the `counter_backward` reason, which drops the
> affected buffers and refuses cursors at or below the discarded high-water mark.

So the guarantee is carried by a different detector than the epoch mechanism
suggests. That is deliberate and it is tested end to end
(`TestACollidingRepairIsCaughtBySequenceRatherThanEpoch`), because a future
change that weakened `counter_backward` would remove a protection nothing else
here advertises.

Two cases that look similar and are not. A sequence counter set FORWARD — say
to 50, so the next ID is 51 — is a jump inside ONE space: IDs stay unique and
increasing, nothing is reused, and per-workspace IDs are non-consecutive by
construction anyway. And a receiver that never held the colliding range has
nothing to merge; what it experiences is a gap, which is the pre-existing
undetectable-loss case tracked as BUG-2735.

#### A repaired sequence counter

`event_seq` is the other shared counter, and it is corrupted the same ways:
a namespace collision, a hand edit, a restore that mixed keyspaces. Before
BUG-2744 a key of another type, or a string that is not an integer, made every
publish fail until someone repaired it by hand, and a large enough value was
published as a WRONG id (Lua renders numbers through a double).

Since BUG-2744 the publish scripts check it first. A key of another type, a
string that is not a non-negative integer, or an integer of 18 or more digits
is **deleted**, so the next id is 1. That is the path a deleted or evicted
counter already takes: on phase 2 the epoch rotates, receivers report
`epoch_change`, and a client resuming across it is told `sync_required` and
re-fetches. On a deployment that has NEVER published phase 2, receivers hold
no epoch and their backwards-id check does not run, so nothing detects it: the
same pre-existing limit a counter deleted by hand has there, which phase 2
closes. (A receiver that adopted an epoch before a rollback to phase 1 does
run that check, and catches the restart when the new ids land at or below its
buffered high-water mark.)

**Unlike the generation repair, this one is visible.** Each repair logs a
warning naming the key, the shape, the key's type and its length (never the
value), and increments `pad_event_sequence_counter_repairs_total{shape}`, with
`shape` one of `wrong_type`, `not_integer` or `too_large`. Expect zero. A repair
means something else wrote the key, so find that writer: the repair heals the
counter, not whatever corrupted it.


**`pad_watchevents_sequence_resets_total` has no released contract yet, and
that is why BUG-2739 could change it freely.** The whole metric was introduced
after `v0.14.0` and no tagged release emits it, so nothing outside a
development deployment can be alerting on it. Two things about it changed on
that branch: the `counter_backward` label lost a trailing `s`, and the metric
widened from "the ID space changed" to "replay coverage was dropped", which
added the `subscription_resumed` and `undecodable_message` reasons. A
reason-specific alert on `epoch_change` is unaffected; one on
`counter_backward` must have its expression updated for the spelling, which is
the whole reason this paragraph exists. An alert on the unlabeled total now
counts more things, which is the metric doing what its name says rather than a
regression. During a rolling deploy an instance on
the older build reports neither new reason and keeps the old spelling — so a
mixed fleet reports two shapes under one name for the rollout's length, which
is acceptable precisely because no released version is in that fleet.

**Re-derive that rather than trusting this paragraph**, because it is a claim
about release state and release state changes without anyone editing this file:

```
git describe --tags --abbrev=0 origin/main      # the latest tag
git log --reverse --format=%H -S pad_watchevents_sequence_resets_total \
  -- internal/metrics/metrics.go | head -1      # the commit that introduced it
git merge-base --is-ancestor <commit> <tag>     # non-zero exit => still unreleased
```

Once a release does ship this metric, the next change to it is a real contract
break and needs versioned treatment instead of a note here.


**Avoid an evicting `maxmemory-policy` for Pad's Redis.**
`docker-compose.yml` and `docker-compose.prod.yml` both set `noeviction` for
the reason below. If you run your own Redis, set it there too.

Under an evicting policy Redis may drop live session-presence entries under
memory pressure. Nothing can distinguish that from a TTL lapsing, so a
connected agent session briefly disappears from the picker and a push targeted
at it reports
`delivered_sessions: 0`. It self-repairs on the session's next 30-second
renewal, and Pad's keyspace is small — a few hundred bytes per connected
session plus two counters — so there is nothing to gain by evicting it.

The trade is that at its memory limit a `noeviction` Redis refuses writes
instead of dropping keys. Refused presence writes surface as the warnings in the
on-call section just below, and refused event publishes count in
`pad_eventbus_publish_failures_total`. If either appears while Redis is at its
limit, raise `maxmemory`.

#### If push stops finding a session (on-call)

The most likely Redis-related symptom is a **transient write failure while
registering a session**. The agent's event stream stays up — the connection is
never refused over a registry problem — but the session is absent from the
shared registry, so:

- it does not appear in `GET /api/v1/sessions` or the web picker, and
- a push **targeted** at it returns `200 pushed:true` with
  `delivered_sessions: 0` and skips publication, so the instruction is not
  delivered.

**What you'll see:** `session presence: failed to register session` or `failed
to renew session entry` warnings (rate-limited to one per minute, carrying
`failures_since_last_log` — a large count means the replica, a small one means
a single session), and the session missing from the listing.

**What to do:** restore Redis connectivity, capacity, or ACLs. Registration
self-heals — each session's renewal re-writes its full entry, so an affected
session reappears within ~30 seconds without reconnecting. Confirm it is listed
again before re-sending anything.

**What NOT to do:** do not blindly re-send. A *targeted* push reporting
`delivered_sessions: 0` is safe to resend, because the server skipped the
publish. A **broadcast** is always published, and a `502 push_unconfirmed` means
the outcome is unknown — re-sending either can deliver a second instruction the
agent acts on twice. Only re-send what the server told you it skipped.

#### Upgrading a multi-instance deployment

`PAD_REDIS_URL` now also backs the **session-presence registry** — the list of
which agent sessions are connected, which `pad push` and the web UI's "Push to
agent" picker read to decide where a push goes. Previously that registry was
per-process even when Redis was configured, so a push aimed at a session held
by another replica was silently dropped.

**During a rolling upgrade, old and new replicas disagree about presence.** An
old replica has only its own connections in view, so a push it answers cannot
see a session held on a new replica, and `GET /api/v1/sessions` returns a
different list depending on which replica answers. A TARGETED push reports this
honestly — `delivered_sessions: 0`, and the publish is skipped, so nothing was
sent — but the instruction is not delivered.

This is the same behavior every replica had *before* this build, so the
rollout is not a regression; it is a window in which the fix is only partly in
effect. Two ways to avoid the window:

- **Blue/green** — bring up the new replicas, cut traffic over, retire the old
  ones. No mixed period.
- **Drain first** — scale old replicas out of the load balancer and let agent
  monitors reconnect (`pad watch --stream` reconnects on its own) before
  serving pushes from the new set.

If neither is practical, a rolling upgrade is still safe: nothing is corrupted
and no migration is needed. Targeted pushes may report `delivered_sessions: 0`
and go undelivered until every replica runs the new build; those are safe to
re-send once the rollout completes, because a targeted miss skips the publish
entirely.

**That safety does not extend to broadcasts.** A broadcast push is always
published, on old and new replicas alike, and the shared notification bus
carries it across instances regardless of which registry the answering replica
used — so a broadcast reporting `0` during the rollout may well have been
delivered. Re-sending one is a second instruction the receiving agent will act
on twice. Only re-send a push the server told you it skipped. There is no Redis or database migration; the
registry's keys are transient and expire on their own TTL.

Worker activity uses a separate namespaced `activity:<user>:<worker>` key
(`pad:activity:…`, or `pad:<namespace>:activity:…`) with a 30-minute TTL;
session renewals do not overwrite or extend it.

#### Event ID-space migration (`PAD_EVENTS_PUBLISH_EPOCH`)

Events on the workspace activity stream (`GET /api/v1/events`) carry a
`Last-Event-ID` so a reconnecting client can be replayed what it missed. With
Redis, every instance shares one counter, so those IDs are meaningful across
replicas.

**The problem this migration fixes.** If that shared counter is ever reset —
the key evicted under `maxmemory`, deleted by hand, a fresh Redis after a
restore — IDs start again from 1. A replica that was buffering the old
sequence cannot tell the new 101 from the old 101, so it can merge two ID
spaces into one replay buffer and answer a resume across the boundary as
though nothing was missed. Numeric detection alone cannot see it: by the time
the new sequence passes the replica's high-water mark, it looks like ordinary
progress.

**What the fix does and does not close, stated before the procedure.** It
stops a REPLICA from mixing two ID spaces in one replay buffer, which is what
turns a counter reset into a silently wrong replay. It does NOT make a
CLIENT'S CURSOR say which space it came from — that would change the wire
format every deployed browser speaks. So this is a substantial mitigation and
not a closure; the residual case and why it is deferred are at the end of this
section.

The fix gives each ID space an **epoch** — a generation number (monotonic in
normal operation; see *A repaired generation counter* below for the one case
that is not),
minted by Redis when the space is created and carried as a
`<epoch>|<id>|<json>` prefix on every message published **by a phase-2
instance**. Phase-1 instances publish the historical bare JSON and carry no
epoch at all, which is what the two phases are about. A replica that sees a HIGHER
generation drops its replay buffers and answers resumes across the change with
`sync_required`, which is honest rather than silent. A message carrying a
LOWER generation is a straggler from a space that has been abandoned, and is
discarded rather than delivered.

The generation is a number rather than an opaque token so the two spaces can
be ORDERED. Workspaces have independent subscriptions and Redis does not order
messages across channels, so a pre-rotation message on one channel can arrive
after a post-rotation message on another; with an unordered token that is
indistinguishable from a second rotation.

**Phase 2 is the default.** Every release from v0.15.0 accepts both wire
forms; this release and later ones also publish the prefixed form unless told
not to.

| Phase | How an instance is on it | What it publishes | What it accepts |
|-------|--------------------------|-------------------|-----------------|
| 1 | `PAD_EVENTS_PUBLISH_EPOCH=false` | The historical bare JSON | Both forms |
| 2 | The default: the variable unset, or `true` | `<epoch>\|<id>\|<json>` | Both forms |

**The setting lives in `PAD_EVENTS_PUBLISH_EPOCH` only, and it goes on every
replica or none.** A fleet that stays mixed, some replicas on phase 1 and some
on phase 2, does not just disagree for the length of a roll: once a replica
has adopted the epoch from a phase-2 peer, the phase-1 peers' interleaved
two-call publishes look like a counter going backwards, and that replica keeps
dropping its replay buffers and resyncing its clients for as long as the
fleet stays mixed.

**The upgrade floor, and the order is not optional.** On a multi-instance
Redis deployment, every replica must run v0.15.0 or later before any replica
runs a release with this default. A fleet below v0.15.0 rolls to v0.15.0
first, lets that roll finish, and only then rolls to this release. The reason
is an asymmetry: a replica older than v0.15.0 cannot parse a prefixed payload
at all. It fails to unmarshal the message and drops the event for its own
clients, so during a mixed roll from below the floor those replicas lose
events — not a resync, a silent loss. Single-instance deployments and
deployments without Redis need nothing: there is no peer to disagree with.
Anyone who deliberately put `events_publish_epoch = false` in `config.toml`
to stay on phase 1 must move it to `PAD_EVENTS_PUBLISH_EPOCH=false` on every
replica before upgrading: the file line is no longer read.

A roll from v0.15.0 or later is zero-loss, because accept-both is already on:
during the roll, phase-1 and phase-2 instances publish different forms at the
same time and every instance reads both. Keep the roll short for the reason
above. To hold a fleet on phase 1 for a while, set
`PAD_EVENTS_PUBLISH_EPOCH=false` on every replica before rolling.

**An `events_publish_epoch` line in config.toml is ignored.** Before this
release, `pad init` and `pad auth configure` wrote `events_publish_epoch =
false` into `~/.pad/config.toml` unless the file already set it to true, so
the line is there on most installs whether or not anyone chose it. Honoring
it would leave fleets mixed indefinitely, so the server ignores it, whatever
its value, and on a Redis deployment logs a warning at startup naming the file.
Delete the line. Pad no longer writes the key, so the next save of the config
removes it too.

**Rolling back to phase 1** is safe: set `PAD_EVENTS_PUBLISH_EPOCH=false` on
every replica and roll. Peers accept the bare form throughout, so there is no window where this
direction loses events.

Two things about rolling back that are easy to get wrong:

- **Setting the value to false is not the same as unsetting the environment
  variable.** With the variable absent, the default (phase 2) applies. Putting
  `events_publish_epoch = false` in `~/.pad/config.toml` does nothing: the
  file line is ignored. Set the environment variable explicitly to `false`,
  on every replica.
- **Downgrading below v0.15.0 is a SECOND step, and the order is the reverse
  of the upgrade.** A binary older than v0.15.0 cannot parse the prefixed form.
  So: first roll every instance to phase 1 (set the value false) and let the
  roll finish, *then* downgrade the binary. Introducing an older binary while
  any instance is still publishing phase 2 drops events on the older one — the
  same asymmetry as the upgrade floor, in reverse. Downgrading to a release
  from v0.15.0 up to the one before this default needs no first step for
  parsing, but note that such a release publishes phase 1 unless
  `PAD_EVENTS_PUBLISH_EPOCH=true` is set.

There is no Redis or database migration in either direction. The epoch key and
its generation counter are created by the first flipped publisher; a phase-1 instance deletes it if it
ever sees the sequence counter restart, so a counter that is reset while the
deployment sits on phase 1 does not leave a stale epoch for a later phase 2 to
adopt.

**What you should see when phase 2 lands.** A replica learns the epoch from
the first prefixed message it RECEIVES — which means only replicas currently
subscribed to a workspace see it, and only when that workspace next has
traffic. If such a replica had already buffered un-prefixed events, it drops
its buffers once, records
`pad_event_sequence_resets_total{reason="epoch_change"}`, and clients resuming
across that moment get `sync_required` and re-fetch. A replica whose buffers
are EMPTY adopts the epoch without dropping anything and without a reset
count, deliberately: otherwise every replica would report a reset at startup
and the counter would grow a per-deploy baseline instead of meaning something.

Do not delete the generation counter (`<namespace>event_epoch_gen`) by hand,
and keep it out of any eviction policy: it is what makes one ID space orderable
against the next. Losing it lets a later reset reuse a generation that has
already been seen, which makes two different ID spaces look identical — the
one shape the epoch exists to prevent. It is a single small integer key; the
events keyspace should not be under `allkeys-lru` (see *Redis configuration
notes*). **One drop per replica
per roll** — if the counter keeps climbing, something is deleting the epoch or
sequence key repeatedly; check `maxmemory-policy` against the events keyspace
(see *Redis configuration notes*).

`pad_event_sequence_resets_total{reason="counter_backward"}` is the other
counter to watch. It fires when an ID arrives at or below what a buffer had
already seen.

**On phase 1 it can be non-zero at any time, not only during a roll.** Phase 1
keeps the historical two-call publish — `INCR`, then `PUBLISH` — so two
instances can interleave (INCR 5, INCR 6, PUBLISH 6, PUBLISH 5) and a receiver
sees 5 arrive after 6. That window is older than this migration; phase 2 is
what closes it, by moving ID assignment into a single atomic script so publish
order equals ID order globally.

So the expectation depends on where you are:

- **Phase 1, before this replica has ever seen a prefixed message** — expect
  ZERO. The check is deliberately not armed until an epoch has been adopted,
  because a phase-1 deployment's two-call publish interleaves as ordinary
  traffic and reacting to that would drop every replay buffer on a busy
  multi-instance deployment. The cost of that gate is that a counter reset on
  a never-flipped deployment goes undetected — which is exactly the behavior
  before this migration existed, and precisely what phase 2 fixes.
- **During the phase-2 roll, once a replica has adopted the epoch** — expect it
  to rise for the length of the roll: un-flipped publishers are still
  assigning and publishing in two calls, and this replica is now armed. If it
  keeps rising after the roll, the fleet is still mixed: check that
  `PAD_EVENTS_PUBLISH_EPOCH` is the same on every replica.
- **Phase 2, every publisher flipped** — expect it at or near zero. A
  persistent rate here is an anomaly worth investigating rather than tuning
  away.

**Which phase an instance is publishing in is in its startup log**, as
`id_space_phase=1` or `id_space_phase=2` on the "Event bus using Redis pub/sub"
line — the counter above cannot be read without it. `id_space_phase_source`
says where the setting came from: `default` or `env`. An unparseable
`PAD_EVENTS_PUBLISH_EPOCH` is ignored (a typo must not flip a migration whose
wrong direction loses events) and logs a warning naming the value.

**One narrow window during the phase-2 roll.** Once a replica has adopted the
epoch, a message from an un-flipped instance carries no epoch and is treated as
belonging to the current space — which it does, unless the sequence counter
reset between that publisher assigning its ID and publishing it. An ID from the
dead space can then land in a buffer describing the new one. There is no way to
tell the two apart from the message alone, and the alternatives are worse: a
replica that refused un-flipped messages would resync its clients on every one
of them for the length of the roll. It usually ends loudly and quickly: the next
event that workspace receives is lower than the straggler's ID, which trips
`counter_backward`, drops the buffers and is reported. It is not guaranteed to
— the sequence counter is shared across workspaces while that check is per
workspace, so if other workspaces carry the counter past the straggler's value
first, nothing fires and the dead-space ID stays in that workspace's buffer.
The window ends once every replica publishes the epoch form.

**Client resume cursors across counter resets (both buses).** Both Redis
buses — the activity stream (`/api/v1/events`) when `PAD_EVENTS_PUBLISH_EPOCH`
is unset or `true`, and the watch stream (`/api/v1/events/stream`)
unconditionally — compose each client-visible SSE ID as the Redis generation
shifted left 31 bits OR'd with the sequence counter (`gen<<31 | n`). Composed
event and watch-stream IDs are **19-digit numbers** (around `3.8e18`, well
above JavaScript's `Number.MAX_SAFE_INTEGER`); clients must treat them as
opaque strings rather than parsing them as floating-point numbers.

Each counter reset, rollover at `2147483647`, or Redis `FLUSH` moves to a
different numeric generation because the publish script seeds generations from
wall-clock unix seconds (`max(current+1, seed)` when a usable generation key
exists, `seed` when the key is missing or unusable). A client reconnecting with
a `Last-Event-ID` from an earlier ID space therefore sits outside the new
buffer's numeric range and is refused (`sync_required` so the client resyncs)
even on a fresh replica, instead of being served from the wrong position. Two
residuals apply to both buses:

- **A `FLUSH` that lands on the lost generation's second.** A full `FLUSH`
  (or a failover that loses all keys) wipes the stored generation key, so the
  first publish afterwards takes the current unix second as the generation.
  That repeats the lost generation, and old cursors can overlap new IDs, when
  the current second equals it. The lost generation is not always the second
  of the last rotation: rotations take `current+1`, so several within one
  second run the generation ahead of the clock, and a wipe in any later second
  the generation had already reached repeats it. A clock behind the lost
  generation gives a lower generation, which receivers treat as a change of
  space rather than a continuation.
- **Same-epoch stale snapshot.** Restoring Redis from a stale snapshot that
  brings back the **same** generation with a lower sequence counter leaves both
  spaces under the identical generation. Replicas that already observed the
  higher sequence catch it through `counter_backward` and refuse cursors at or
  below what they saw, but a fresh replica that never saw the higher sequence
  cannot distinguish an old-space cursor in that overlap from a live one.

On the activity stream, with every replica opted out
(`PAD_EVENTS_PUBLISH_EPOCH=false`), IDs stay raw and an old-space cursor whose
number the new counter has already reached remains indistinguishable to a
resume.

**Upgrade note for composed IDs.**

- *Activity stream:* multi-instance Redis deployments must have every replica
  on v0.22.0 or later with the epoch form on (`PAD_EVENTS_PUBLISH_EPOCH` unset
  or `true`) before any replica runs this release — or every replica opted out
  (`PAD_EVENTS_PUBLISH_EPOCH=false`). During a rolling upgrade onto this
  release, a resuming API client may receive one `sync_required` per reconnect
  that crosses between an old replica (raw IDs) and a new replica (composed
  IDs). If `<namespace>event_seq` is already at or above `2147483647`, the
  first publish from a new binary rolls it over to `1` in the next generation,
  costing one round of resyncs.
- *Watch stream:* multi-instance Redis deployments can roll in any order.
  Before rolling, check that `GET <namespace>watchevents_seq` is strictly below
  `2147483647` (if it is already at or above `2147483647`, the first publish
  from a new binary rolls it over to `1` in the next generation). The first
  publish from a new binary converts `<namespace>watchevents_epoch` from a
  legacy UUID to a numeric generation, causing connected watch clients to
  resync once. During a mixed roll, old binaries publish under the numeric
  generation and new replicas compose those IDs, while a resume crossing
  between an old replica (raw IDs) and a new replica (composed IDs) answers
  `sync_required` rather than skipping. Until every replica runs the new
  binary, a counter reset that an old binary publishes across does not rotate
  the generation, so the pre-upgrade residual applies for the length of the
  roll. Rollback requires no Redis cleanup.
- Single-instance installs need nothing.

Single-process deployments (no `PAD_REDIS_URL`) need none of this and ignore
the variable: that bus owns its counter, so it identifies its own ID space
from its start time. Two runs' IDs can only collide if the earlier process
published more than 2^20 events per millisecond of its own lifetime, or if a
restart completed inside a single millisecond — both deterministic bounds
rather than probabilities, and neither reachable by a process that has to bind
a listener and open a database before it can publish anything. A clock stepped **backwards** across a restart degrades the other
way, into extra `sync_required` responses rather than wrong replays.

#### Half-open connection detection (`PAD_EVENTS_HEARTBEAT`, `PAD_WATCH_HEARTBEAT`)

**Two buses, two flags, rolled independently.** The activity stream
(`/api/v1/events`) and the watch stream (`/api/v1/events/stream`) hold different
Redis subscriptions with different fates, so each has its own phase-2 flag and
you can roll one before the other. Everything below applies to both; the
differences are collected at the end.

**The problem this fixes.** A TCP connection can stop carrying traffic without
closing — no FIN, no RST, just a route that stopped working. A NAT table
expiring, a stateful firewall dropping an idle flow, an overlay network
silently rerouting. The instance behind it blocks on a read that will never
return, receives nothing, and its replay buffer goes on looking complete. Every
resume for that workspace is then answered "caught up" from a coverage window
that ended when the route did — silent loss, with nothing in any metric.

**Why go-redis does not cover it.** Its pub/sub health check writes a `PING`
and never reads a reply, so its error stays nil for as long as the socket
accepts writes — which a half-open socket does until its send buffer fills. The
channel path sets no read deadline either. Measured, not assumed: against a TCP
proxy that silently stopped forwarding, with the health check running, there
was no reconnect in 24 seconds.

**What the fix does.** Every subscription records when it last received
anything — an event or notification, a subscription acknowledgment, or a
heartbeat. When that goes stale past the idle timeout, the instance ends that
subscription's replay coverage (a workspace's on the activity stream, the
instance's on the watch stream — so the next resume answers `sync_required`
rather than "caught up")
**and replaces the connection**. Dropping coverage alone would not recover: the
resync it demands is served from the same dead socket, and the detector fires
again on the next pass — a loop metering the failure rather than fixing it.

**Why a heartbeat, rather than just a threshold on real traffic.** "Is this
stream quiet, or is the route dead?" cannot be answered from traffic — it
depends on your publish rate, and no constant is right for every deployment.
Publishing our own frame replaces it with "did our heartbeat arrive?", which is
answerable everywhere. The instance publishes one frame every **30 seconds**
(T) — per subscribed workspace on the activity stream, once per instance on the
watch stream, and cycles a subscription that has received nothing for
**90 seconds** (3T). Three intervals rather than two so a single lost or late
frame is not a cycle. Detection latency measured from the last frame that got
through is 90–120s — the scan runs on its own 30s cadence, which adds up to one
interval on top of the threshold. Measured from the moment the route actually
died it is wider, roughly 60–120s: the publisher runs on an independent
schedule, so the last frame through may have been sent anywhere in the interval
before the fault.

**Detection is part of phase 2, not phase 1.** Publishing and detecting are one
capability with one switch, because an instance detects off its *own* frames —
it publishes to the workspace channels it subscribes to and receives them back,
so it never depends on peers having flipped. A phase-1 instance therefore
detects nothing; it only recognizes the frame so that a phase-2 peer costs it
nothing. Splitting them was tried and is wrong: with no heartbeat and no
events, a perfectly healthy *quiet* workspace crosses the threshold every
90–120s and gets cycled, which is a resync storm on the default configuration
every deployment lands in first.

**It rolls out in two phases, and the order is not optional.**

| Phase | What you do | What instances publish | What they do with a frame |
|-------|-------------|------------------------|---------------------------|
| 1 | Roll the new binary everywhere. Leave both flags unset. | No heartbeats | Recognize and ignore it. **No idle detection.** |
| 2 | Set the flag (`PAD_EVENTS_HEARTBEAT` and/or `PAD_WATCH_HEARTBEAT`) and roll again. | One frame per 30s — per subscribed workspace on the activity bus, once per instance on the watch bus | Recognize and ignore it. **Idle detection active.** |

**What happens if you run them out of order.** The frame has to travel on the
same channel the stream's own traffic does — the workspace's *event* channel on
the activity bus, the single watch channel on the watch bus — because that
channel's connection is the thing whose liveness is in question; a probe
anywhere else proves the wrong thing. An instance running a **pre-phase-1**
binary cannot classify it: the frame falls through to that bus's decoder, fails
to parse, and is treated as a hole in coverage. That instance drops the replay
buffer **and tells every one of its live subscribers to resync** — every 30
seconds, for as long as the deployment is mixed. On the activity bus that is per
workspace, so the noise scales with how many an instance is subscribed to; on
the watch bus it is one buffer and one announcement round per instance. Either
way the blast radius is the instances you have *not* upgraded, which no amount
of care in the new code can reach. This is noisier than the ID-space migration's
equivalent mistake and it is the reason both defaults are off.

Both rolls are zero-loss in the other direction: phase-1 instances recognize the
frame from the release that introduces it, so during the phase-2 roll a mix of
publishing and non-publishing instances is exactly the case ignore-the-frame
exists for.

**Rolling back to phase 1** is safe and takes effect immediately: make the
effective value **false** and roll. Peers ignore the frame throughout, and idle
detection stops with it — you are back to the pre-BUG-2738 behavior, which is
a wedged route going unnoticed, not a worse one. The same two wrinkles as
the ID-space migration apply, for the same reasons:

- **Setting the value to false is not the same as unsetting the environment
  variable.** `events_heartbeat` and `watch_heartbeat` can each also be set in
  `~/.pad/config.toml`, and the file's value stands when the environment
  variable is absent — so unsetting `PAD_WATCH_HEARTBEAT` on a host whose config
  file says `watch_heartbeat = true` leaves that instance on phase 2. Clear
  both, or set the environment variable explicitly to `false`, which wins over
  the file.
- **Downgrading past phase 1 is a SECOND step, in the reverse order.** A
  pre-phase-1 binary still cannot classify the frame. Roll every instance to
  phase 1 (new binary, flip off), let it finish, *then* downgrade the binary.

**The frame is validated, not just prefix-matched.** A liveness frame is
`hb|<version>` plus optional short tokens, under a length cap. Anything else
that happens to begin with `hb|` is treated exactly as any other unreadable
payload: coverage ends — that workspace's on the activity bus, the instance's
on the watch bus — and the bus's own reset counter moves with
`reason="undecodable_message"` (`pad_event_sequence_resets_total` or
`pad_watchevents_sequence_resets_total`), which is the signal that says *suspect
a namespace collision*. A forged frame cannot
fake liveness in any case — liveness means "this socket carried traffic", and a
frame that arrives demonstrates that whoever sent it.

There is no Redis or database migration in either direction, and the frames are
never persisted: a heartbeat consumes no event ID, carries no epoch, is never
buffered or replayed, never reaches a subscriber, and is never counted as an
event. That last part is load-bearing rather than tidy — three of this bus's
reset reasons (`counter_backward`, `epoch_change`, `epoch_regressed`) are
derived from the shared ID counter, so a probe that consumed IDs would
manufacture the resets it exists to avoid.

**Which phase an instance publishes in is in its startup log**, as
`heartbeat_phase=1` or `heartbeat_phase=2`. Each bus logs its own: the activity
bus on the "Event bus using Redis pub/sub" line, alongside `id_space_phase`; the
watch bus on a separate "Watch bus using Redis pub/sub" line, which has no
`id_space_phase` because that migration does not apply to it. All of these are
independent — any combination is valid. An unparseable `PAD_EVENTS_HEARTBEAT` or
`PAD_WATCH_HEARTBEAT` is ignored and logs a warning naming the value.

**What this covers, and what it does not.** It is a *receive-side* detector,
not a round-trip health check. It measures whether frames arrive on a
workspace's subscription, so:

- A subscription whose *outbound* direction is broken but which still receives
  looks healthy — correctly, since nothing is being lost.
- The **PUBLISH path is not covered and cannot be.** `PUBLISH` travels on the
  client's ordinary connection pool while a subscription holds a connection
  from a separate pub/sub pool; those are different sockets with different
  fates, and a reconnect of one repairs nothing about the other. An instance
  whose publish path is wedged loses its own events for every other instance,
  and this feature will not tell you.
- **The replacement is attempted, not guaranteed.** If the path is still
  blackholed when the cycle re-dials, the new connection cannot receive either
  and the detector fires again on the next pass. Coverage stays ended
  throughout, so nothing is ever falsely claimed — but delivery resuming is a
  statement about your network, not about Pad. One case where the replacement
  can fail on a *healthy* path used to be invisible (BUG-2764, fixed): go-redis
  discards the error from a `SUBSCRIBE` issued through `Client.Subscribe`, so a
  failed subscribe yielded a connection that looked live and was subscribed to
  nothing, and only a later reconnect or the detector's next pass (phase 2)
  ever replaced it. Pad now issues the `SUBSCRIBE` where its error is
  visible: a failed one installs nothing and is logged with the error. The
  same holds when Redis *answers* the `SUBSCRIBE` with an error reply — an
  ACL denial (`-NOPERM`), `-NOAUTH`, a disabled command, or anything a proxy
  in front of Redis says (BUG-2799) — which go-redis's channel loop used to
  swallow without a log line. Both **streams** then refuse their callers with
  a 503 (`subscription_failed`, `Retry-After: 5`) rather than admitting them
  into a stream that would carry nothing: the **activity stream**
  (`/api/v1/events`) per workspace, and the **watch stream**
  (`/api/v1/events/stream`, BUG-2800) whenever the instance holds no
  subscription to the watch channel. On the watch stream that refusal also
  covers the moment a phase-2 maintenance pass spends between closing an idle
  connection and confirming its replacement. Phase 2 re-establishes a watch
  subscription on its next maintenance pass; **phase 1 does not**, so a watch
  subscription that failed at startup keeps the instance refusing watch
  clients until it restarts — loudly, where it used to admit them silently.
  (Nothing else recovers it: the failed connection is closed at startup, so
  there is none left for go-redis's own reconnect to revive, and phase 1 runs
  no maintenance loop.)
  **One case is not seen, and cannot be from inside Pad** (BUG-3155, a
  documented limit): Redis rejecting the `SUBSCRIBE` that go-redis re-sends
  on its own after a connection drops mid-life. go-redis's channel loop
  retries both the drop and the rejection without surfacing either, and the
  connection it leaves behind is live but subscribed to nothing, so its
  health check still passes. To Pad that instance looks exactly like one on a
  quiet channel. A *successful* re-subscribe is seen (logged, and counted as
  a resubscription); only the rejection is not. On phase 2 the idle detector
  replaces such a subscription, and the replacement's first reply is read
  directly, so its rejection is caught and refused as above. On phase 1
  nothing does. **Operator action: restart Pad after changing Redis ACLs,
  credentials, or topology underneath a running instance.** That is the
  realistic way to make a working subscription's re-`SUBSCRIBE` fail, and a
  restart puts every subscription back through the path that does see a
  rejection.

**What to watch.** On the activity bus,
`pad_event_subscription_cycled_total` — expect zero. Read it rather than that
bus's `idle_timeout` reset label, which only moves when there was a buffer to
drop and therefore misses the early-wedge case. **The watch bus has no such
metric and needs none**: its `dropCoverage` has no early return, so
`pad_watchevents_sequence_resets_total{reason="idle_timeout"}` is already the
complete count — that is the series to watch there. A non-zero rate is a
network fact about the path between your instances and Redis, not a Pad
condition: compare it against TCP keepalive settings on that path before
changing the interval, because a shorter interval treats the symptom and a
longer one widens the window the detector exists to bound.

**A residual an operator should know about, not fixed here.** When many
workspaces are cycled at once — a NAT table flush, a firewall rule change, an
overlay network dropping every long-lived flow — every connected subscriber of
every affected workspace is told to resync in the same instant. The SSE
connections stay open, so this is *not* a reconnect storm and the admission
limits are not involved; what it produces is a burst of `/changes` requests
against the database, coalesced per browser tab but with no jitter and no
global budget. This is not new with the heartbeat: a Redis failover already
signals every workspace at once through `subscription_resumed`. What is new is
a second trigger of the same class. Tracked separately; if you run a large
fleet, watch database load alongside
`pad_event_sequence_resets_total` after any network event that could wedge many
routes simultaneously. Tracked as BUG-2761.

**Cost on the activity stream.** Each workspace has its own Redis subscription —
and therefore its own connection — so liveness is genuinely per-workspace and
there is no cheaper shared probe. An instance subscribed to N workspaces
publishes N frames every 30s; at N=1000 that is roughly 33 publishes/sec, which
is noise for Redis. If fleet workspace counts ever make it matter, the fix is
connection consolidation, not a longer interval.

**How the watch stream differs.** It holds ONE process-wide subscription on one
channel rather than one per workspace, which changes the following and nothing
else:

- **Cost is flat.** One frame per instance per interval regardless of how many
  workspaces or clients exist, against the activity bus's one per subscribed
  workspace.
- **A cycle affects every watch subscriber on the instance**, not one
  workspace's — but that is the path `dropCoverage` already takes for a
  resubscription or an undecodable message, so it is a third trigger on an
  existing announcement rather than a wider one. It is bounded: at most one
  announcement per connected subscriber per cycle (the signal is capacity-1 and
  coalescing), and at most one cycle per idle timeout per instance.
- **No separate cycle counter.** On the activity stream
  `pad_event_subscription_cycled_total` exists because its reset reason only
  fires when a buffer existed to drop. The watch bus drops its buffer
  unconditionally, so `pad_watchevents_sequence_resets_total{reason="idle_timeout"}`
  is already a complete count and a second metric would be noise.
- **A failed re-dial retries without re-deciding.** Read
  `pad_watchevents_sequence_resets_total{reason="idle_timeout"}` as **one per
  outage, not one per cadence**. When the cycle's replacement cannot be
  established — Redis away, the path still blackholed — the watch bus keeps
  retrying the dial every interval but does not drop coverage or announce
  again: coverage is already ended and the buffer is already empty, so a second
  drop would re-announce a hole every subscriber has been told about and turn
  one outage into an incident per cadence on the series you alert on. The
  activity stream reaches the same place by a different road: its teardown
  removes the workspace's subscription entry outright, so the next scan finds
  nothing to cycle and its recovery runs off the request path instead.

`pad_watchevents_heartbeat_publish_failures_total` is the watch twin of the
activity stream's probe-failure counter and reads the same way: detection
degraded, not a peer broken.

### Security

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_SECURE_COOKIES` | `false` | Set `Secure` flag on session cookies (requires TLS) |
| `PAD_CORS_ORIGINS` | — | Comma-separated allowed CORS origins |
| `PAD_ADMIN_API_TOKENS` | off | `allow` lets an admin's API token (PAT) use the platform administration API (`/api/v1/admin/*`, and creating accounts). By default these require an interactive session, a browser or `pad auth login`, because a leaked admin token could otherwise create and promote accounts. For operators who script admin tasks; logs a warning at startup; ignored on Pad Cloud. |

### MCP for agents (self-hosted)

A self-hosted Pad can serve MCP over HTTP at `/mcp`, so agents with no Pad CLI
installed (Claude.ai, ChatGPT, Cursor, Windsurf and other remote-MCP clients)
can use it. It is the same code path Pad Cloud runs. **It is off by default**,
and an upgraded install gains nothing until an admin turns it on. The local
stdio server (`pad mcp serve`) is separate and unaffected.

#### Addresses

Every URL an MCP client or an OAuth flow sees comes from configuration, never
from the request's `Host` header.

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_URL` (or `url` in `config.toml`, or `--url`) | — | The public origin: scheme, host and optional port, **no path** (e.g. `https://pad.example.com`). |
| `PUBLIC_URL` | — | Used as the origin when `PAD_URL` is not set. Unlike emailed links, MCP has **no** `http://host:port` fallback: with neither set, MCP stays unavailable. |
| `PAD_MCP_PUBLIC_URL` | `<origin>/mcp` | The MCP URL clients connect to. It is also the OAuth audience every token is bound to, so changing it invalidates issued OAuth tokens. |
| `PAD_AUTH_SERVER_URL` | `<origin>` | The OAuth issuer. |
| `PAD_MCP_ENABLED` | — | `true` or `false` (also `1`/`0`, `yes`/`no`, `on`/`off`). Forces MCP on or off and locks the admin toggle. Unset leaves it to the toggle. Any other value is ignored with a startup warning. |
| `PAD_MCP_APPS` | on | Remote MCP item cards are enabled by default. `off`, `false`, `no` or `0` (case-insensitive) disables their tool metadata and UI resource; stdio is unchanged. |
| `PAD_CHATGPT_MCP_ENABLED` | off | `true` serves the ChatGPT tool catalog at `<MCP URL>/chatgpt` (for the bare cloud host, `https://mcp.getpad.dev/mcp/chatgpt`). That URL is a separate OAuth resource: its tokens do not work at the MCP URL, and the MCP URL's tokens and every personal access token are refused there. It is served only while OAuth is available, so it needs an `https` issuer. Anything other than `true` leaves it off (404). |

A value that is not an absolute `http`/`https` URL (with no user info, query or
fragment, and for the origin no path) never stops the server: `PAD_URL` also
tells the CLI where the server is. It is logged as a warning naming the
variable, and MCP stays unavailable ("blocked", with the reason, in
`GET /api/v1/admin/mcp`). All five are read at startup, so changing any of
them needs a restart. The toggle does not.

When MCP is **turned on** (the toggle, or `PAD_MCP_ENABLED=true`) but cannot
be served, because no usable origin is set, startup logs one error,
`mcp: MCP is turned on but cannot be served`, with the reason, and
`GET /api/v1/health` carries `"mcp_blocked": true` for as long as it stays
that way. The health flag says only that it is blocked; the reason is in the
admin endpoint above (TASK-1069).

**Pad Cloud refuses to start without an `https` origin.** On Cloud, MCP is
always available and its clients use OAuth, which needs an `https` issuer. A
cloud start whose addressing gives no `https` OAuth audience (no `PAD_URL` or
`PUBLIC_URL`, an `http` one, or an unusable value) exits with an error naming
the variable to set. Before this, it started and served `/mcp` with personal
access tokens only, and every OAuth client failed with nothing in the log
(TASK-1069).

#### Turning it on

An admin turns MCP on and off at runtime, with no restart: in the console
under **Admin → Instance → MCP for agents** (check **Enable MCP**, then
**Save MCP Settings**), or through the API with an admin's personal API token:

```bash
curl -X PUT https://pad.example.com/api/v1/admin/mcp \
  -H "Authorization: Bearer <an admin's API token>" \
  -H "Content-Type: application/json" -d '{"enabled": true}'
```

`GET /api/v1/admin/mcp` reports `enabled`, where the value comes from
(`source`: `setting`, `environment` or `cloud`), whether it is `locked`, and a
readiness readout: the resolved origin, MCP URL and issuer, `https`, the auth
methods that follow, the effective `state` (`on`, `off`, or `blocked` with
the reason), and, while it is off, how many OAuth connections and tokens would
resume. With `PAD_MCP_ENABLED` set, a `PUT` answers `409 set_by_environment`.

MCP is available when the toggle is on **and** a usable origin is configured.
Until then every MCP and OAuth route answers `404`.

#### https means OAuth and tokens; http means tokens only

The auth methods follow from the scheme of the issuer URL:

- **https:** agents connect with OAuth (dynamic client registration, consent
  in the browser, per-workspace grants), the same flow as Pad Cloud. A personal
  API token works too.
- **http:** personal API tokens only. Every OAuth route and discovery document
  answers `404`, and `/mcp`'s `401` names no authorization server. Mint a token
  in **Settings → Account → API tokens** and give the client
  `Authorization: Bearer <token>`.

The OAuth server is built at startup, and only when the issuer URL is https.

Users find the MCP URL in each workspace's **Connect** dialog (the user menu's
**Connect a project…**). While MCP is not available the dialog offers only the
CLI. While it is, the dialog shows the URL: with OAuth it leads with the
sign-in path and offers a personal API token as an alternative, and without
OAuth the token is the only path. The token path links
to where tokens are created and gives per-client configuration (Claude Code,
Cursor, Windsurf, VS Code, Claude Desktop) carrying the
`Authorization: Bearer` header. The claim-code tab appears only with OAuth.

#### Behind a reverse proxy

The proxy must forward the original `Host` header (the shipped
`deploy/nginx.conf` does, with `proxy_set_header Host $host`). Off Pad Cloud,
`/mcp`, `/oauth/*` and `/.well-known/oauth-*` answer `421 Misdirected Request`
to a host that is not the host of the origin, the MCP URL or the issuer. This
closes DNS rebinding on a LAN box, and it runs before authentication, so a
refused request is neither audited nor rate-charged. The rules:

- The host and port are compared case-insensitively, with the port defaulted
  from the configured URL's scheme (443 for https, 80 for http).
- When a configured host is loopback, any loopback spelling (`localhost`,
  `127.0.0.1`, `[::1]`) on the same port is accepted.
- A request with no `Host` is refused.
- A proxy that rewrites `Host` to the backend's own name (Azure Application
  Gateway, some Kubernetes ingresses) can send the public host in
  `X-Forwarded-Host` instead. That header is honored **only** when the
  connecting address is in `PAD_TRUSTED_PROXIES`; from anyone else it is
  ignored.
- While MCP is off these paths answer `404` whatever the host.

The `421` body names the host it received, the header it came from and the
configured origin. The first refusal for each host is logged at `WARN` (rate
limited), so a misconfigured proxy shows up in the log. The `/api/v1` routes
are not host-checked.

#### Rate limits

These apply on Pad Cloud too.

| Route | Limit | Keyed by |
|-------|-------|----------|
| `/mcp` with a missing or invalid token | 1/s, burst 120 | client address |
| `/oauth/token` | 1/s, burst 120 | client address |
| `/oauth/authorize/decide` (consent) | 10/min, burst 20 | client address |
| `/oauth/register` (client registration) | 5/hour, burst 5 | client address |
| `POST /api/v1/oauth/claim` (claim codes) | 10/min, burst 10 | signed-in user |

"Client address" is the IPv4 address itself (an IPv6 client's /64), so every
address in one /64 shares a bucket, as clients behind one NATed IPv4 address
do.

A request with a valid token never draws from the `/mcp` bucket. Requests to
`/mcp` refused for a missing or invalid token, and those refused by this
limit, are counted in the Prometheus counter
`pad_mcp_preauth_denied_total{reason}` (`missing_token`, `invalid_token`,
`rate_limited`), not written to the audit log. A `421` from the host check
happens earlier and is not counted there. An address that exhausts the limit
is logged once at `WARN`.

Every request admitted to an MCP mount (authenticated, and within the
per-token rate limit, whose refusals are counted in
`pad_mcp_authz_denials_total{reason="rate_limited"}`) is counted in
`pad_mcp_http_requests_total{mount, method, client}`: `mount` is `mcp` or
`chatgpt`, and `client` is a fixed class read from the `User-Agent`
(`claude-code`, `claude`, `codex`, `openai`, `cursor`, `windsurf`, `vscode`,
`mcp-remote`, `mcp-inspector`, `python`, `node`, `go`, `curl`, `okhttp`,
`other`, or `none` when the header is absent). It counts on arrival, so a
`GET` that holds a server-sent-event stream open is counted while it is open.
`method="GET"` by client is the measurement that decides whether moving to a
transport that refuses `GET` would break a real client (TASK-2307).

Behind a proxy, set `PAD_TRUSTED_PROXIES` to the proxy's addresses so the
limits key on the real client address. Otherwise every request shares the
proxy's address and one bucket. If a proxied request still resolves to an
address inside `PAD_TRUSTED_PROXIES` (the proxy sends no `X-Forwarded-For` or
`X-Real-IP`), the server logs a `WARN` once.

From a trusted address, the server reads `X-Forwarded-For` from right to left
and takes the first hop that is NOT in `PAD_TRUSTED_PROXIES`, so list every
proxy in the chain, not only the last one. Entries to the left of that hop
were written by the client and are ignored, and an `ip:port` entry is read as
its address. `X-Real-IP` is used only when there is no `X-Forwarded-For`,
because a proxy that only appends to `X-Forwarded-For` passes a client's own
`X-Real-IP` through unchanged. Every trusted proxy must therefore APPEND the
address it received the request from to `X-Forwarded-For` (nginx's
`$proxy_add_x_forwarded_for`, and the default of most proxies and ingress
controllers). A proxy that sets `X-Real-IP` but forwards a client's
`X-Forwarded-For` unchanged would let the client choose its address.

#### Known gaps

- **Tokens are not scoped to workspaces.** A personal API token reaches every
  workspace its owner can open; its scopes (a read-only token, say) still
  limit what it may do there. On http, tokens are the only method, so OAuth's
  per-workspace consent does not exist there.
- **https is configuration, not observation.** An https URL configured on a
  server actually reached over http advertises OAuth that cannot complete.
  Pad cannot see TLS a proxy terminates, so the readiness readout reports what
  is configured.
- **Turning MCP off revokes nothing.** Grants and tokens become inert and work
  again when it is turned back on. Revoke them to remove them.
- **The host check does not replace TLS.** It closes DNS rebinding; it does not
  protect tokens in transit. That is why http is token-only.

### Op-log materializer worker

When a browser tab closes without saving, its last edits are only in the
item's collaborative op-log, and the item's stored body (what the API, the
CLI, MCP and search read, marked `content_state: applied_pending_flush`) is
behind them. Pad turns that op-log back into the item's markdown on the server
by running the editor's own JavaScript, and stores the result. It does this in
a **separate worker process** (the same `pad` binary, started as
`pad __materialize-worker`), never inside the server: a crafted update can
make that JavaScript use gigabytes of memory, and in a separate process that
kills one worker instead of the server.

**When recovery happens.** Only in the background, never while a request
waits:

- **When the item's editing room closes.** A room stays open while any tab has
  the item open, and for 60 seconds after the last one leaves. When it closes
  with unsaved edits in the op-log, the item is queued. A tab that closed
  without saving is therefore normally recovered about a minute after it went
  away, plus the time the jobs queued ahead of it take.
- **A sweep every minute** picks up items the first trigger could not: unsaved
  edits whose newest op-log row is more than 2 minutes old and whose item has
  no open room (for example after a server restart). It takes 200 at a time
  and continues where the last sweep stopped, so a large backlog is worked
  through in turn rather than the same 200 being retried.

A recovery writes the body only if the op-log has not changed since the job
was built and no tab has the item open; otherwise it does nothing and the next
trigger tries again. It bumps the item's `seq`, so a writer holding an older
`expected_seq` is refused rather than overwriting the recovered text, and it
records one version, attributed to `system` with source `recovery` and the
summary "recovered from an unsaved editor session" (the op-log records no
author, so none is guessed). It does not delete the op-log; the next tab to
open the item replays it as before. Items holding edits set aside by an editor
upgrade (`content_state: superseded_set_aside`) are not touched. A recovery
never writes a blank body over a stored one: when an item's edits replay to an
empty document (which a tab would answer by showing the stored body), the
stored body is kept, nothing is written, and the item logs the one warning
below with `last_error_kind=empty_document`.

A job that fails (timeout, memory limit, a worker death, an editor error) is
retried after 1 minute, then 2; after 3 consecutive failures the item is not
tried again until new edits arrive for it. Each failure is logged with its
kind, and an item that gives up logs one warning, `item exhausted its failure
budget`, with its id, failure count and `last_error_kind`, so a stuck item can
be found in the log. Items skipped because they hold set-aside edits are not
logged one by one; the sweep's summary line (`op-log recovery sweep`, written
only when something changed) carries their running count as
`set_aside_skipped_total`. An item that has given up is no longer counted
among that line's `candidates` or queued. The line reports how many items
have given up as `exhausted_total`, and is written when that number changes.
The item is offered again once new edits arrive. This budget is kept in memory, so a restart grants
each item its 3 attempts again. An item whose stored edits were written under
another editor schema version is skipped, and logs the same one warning
(`last_error_kind=schema_version`).

With `PAD_MATERIALIZE=off` none of this runs: no worker is ever started, and a
tab that closed without saving catches up only when a tab next opens the item,
which may never happen. The same is true while no memory cap can be
established (see the end of this section): each pending item's job is then
refused, counted against its 3 attempts, and not logged per item.

- The worker starts on the first job, not at server start, and then stays up
  while jobs keep coming (loading it takes a few seconds). Jobs run one at a
  time.
- A job that runs past the timeout is failed and the worker is killed. The
  next job starts a new one.
- If the server process dies, its worker exits too, so it never runs on
  without its time and memory limits. On Linux it exits at once; on macOS
  within about 200ms; on Windows at once.
- A worker with no job for the idle timeout (5 minutes by default) is stopped
  cleanly, because a loaded worker holds about 200 MB of resident memory for as
  long as it runs. The next job starts a new one, with no wait. An idle stop is
  not a death and does not count toward the restart wait below.
- A worker that dies is restarted on the next job, waiting 1s after the first
  death and doubling after each further death, up to 5 minutes. A worker that
  stayed up for a minute resets the wait.
- Every worker start logs the timeout, the worker's measured memory
  baseline, the memory limit and the resulting cap, and every stop logs why
  (`deadline`, `memory`, `exit`, `protocol`, `start`, `canceled`, `closed`,
  or `idle`, which is logged at INFO rather than as a warning). The worker's
  stderr goes to the server log, one line per record, tagged with the worker's
  pid.

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_MATERIALIZE` | `on` | `off` (or `0`, `false`, `no`) disables op-log recovery entirely: no worker process is started and no trigger runs. Any other value leaves it on; an unrecognized one is logged. |
| `PAD_MATERIALIZE_TIMEOUT` | `2s` | Base per-job time limit, in Go duration syntax (`2s`, `1500ms`). Clamped to 250ms–60s. Each job also gets 20ms per KiB of the item's op-log, up to 60s, because replaying a large document costs more (an 86 KB plan's 470 KiB op-log took 1.4–1.8s). |
| `PAD_MATERIALIZE_IDLE_TIMEOUT` | `5m` | How long the worker may sit with no job before it is stopped (it holds about 200 MB resident while it runs), in Go duration syntax. `0` means never stop it. Clamped to 30s–24h. |
| `PAD_MATERIALIZE_MEM_LIMIT` | `2GiB` | How much memory one job may add to the loaded worker (see below): a whole number of bytes, or a whole number followed by `KiB`, `MiB` or `GiB` with no space (`2048MiB`, `2GiB`, `2147483648`). Decimal units such as `GB` are refused. Clamped to 256MiB–16GiB. |

A value that cannot be parsed is ignored with a warning, and the default is
used. A value outside the range is clamped with a warning.

The memory limit is **growth beyond the loaded worker**. Once the worker has
loaded, and before it is given any job, Pad measures its memory use (the
baseline) and caps it at baseline + limit. What "memory" means depends on the
OS, and the three are not the same measure:

- **Linux:** virtual **address space** (`RLIMIT_AS`, set on the worker process
  only). A loaded worker already holds about 1.4 GB of address space, more on
  hosts with many CPUs; the limit is added on top of whatever it holds.
- **macOS:** **resident memory** (RSS), watched by Pad every 100ms, because
  macOS does not enforce `RLIMIT_AS`. A worker can go over the cap for up to
  one check interval before it is stopped.
- **Windows:** the worker's **committed memory**, as a Job Object limit. The
  worker is started suspended and put in the job before it runs.

Linux, macOS and Windows are the supported platforms. **If no memory cap can
be established** (any other OS, or the baseline measurement failing or
reading an implausible value), Pad does not materialize at all: no worker is
given a job, one warning is logged, and items keep today's behavior until a
worker can be capped. That is safe, because materialization is a recovery
enhancement; the server does not need it to run.

### Email (Optional)

Email enables sending workspace invitation links. Without it, users can still join via CLI invite codes.

Email also protects turning two-factor authentication off. An account with a password turns it off with the password and a code, a recovery code or a passkey. Somebody who lost their codes gets one by email instead. On a server without email, the password alone is enough for somebody who says the codes are lost, so configure email if that matters to you.

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_MAILEROO_API_KEY` | — | Maileroo sending API key |
| `PAD_EMAIL_FROM` | `noreply@getpad.dev` | Sender email address |
| `PAD_EMAIL_FROM_NAME` | `Pad` | Sender display name |

### Push notifications

Mobile push goes out through a push gateway. With no `PAD_PUSH_GATEWAY_URL` this server offers no push and runs no dispatcher.

| Variable | Default | Description |
|----------|---------|-------------|
| `PAD_PUSH_GATEWAY_URL` | — | Base URL of the push gateway. Setting it turns push on and starts the dispatcher. |
| `PAD_PUSH_GATEWAY_SECRET` | see below | Secret sent to the gateway in the `X-Cloud-Secret` header. If unset, the first non-empty of `PAD_CLOUD_OUTBOUND_SECRET`, then the last entry of `PAD_CLOUD_SECRET`. Startup refuses a gateway URL with no usable secret. |
| `PAD_PUSH_DISPATCH_INTERVAL` | `5s` | How often the dispatcher looks for notifications to push. Read once at startup. |
| `PAD_PUSH_DISPATCH_SETTLE` | `10s` | How long a notification must sit before it is pushed. |
| `PAD_PUSH_DISPATCH_LEASE` | `60s` | How long a claimed notification stays reserved to this instance before another may reclaim it. |
| `PAD_PUSH_DISPATCH_LEASE_MARGIN` | `15s` | Safety margin the lease must keep beyond the send timeout. |

The four timing knobs are Go durations (`5s`, `1m30s`) and are environment variables only. Startup refuses a value that is not a valid duration, is zero or negative, or that breaks the lease rule below, with a message naming the variable. A value of only whitespace is malformed, not unset: only an empty or absent variable is unset. It never falls back to the default silently, and it refuses whether or not a gateway URL is set.

Values are not capped: a large explicit value is your choice (a huge settle simply means nothing is pushed, a huge interval means the dispatcher effectively never runs). The one bound is the lease rule, which also refuses a margin so large that adding the send timeout would overflow.

**Lease rule.** The lease must be at least the send timeout plus the lease margin (`PAD_PUSH_DISPATCH_LEASE >= 25s + PAD_PUSH_DISPATCH_LEASE_MARGIN`). A lease shorter than that would let a second instance reclaim a notification while the first is still sending it, and push it twice. With the defaults, 60s >= 25s + 15s. Raising the margin past 35s therefore needs a longer lease too. The refusal message names both `PAD_PUSH_DISPATCH_LEASE` and `PAD_PUSH_DISPATCH_LEASE_MARGIN` and states the lease, send timeout and margin it resolved (defaults included), so you can see which to change.

**The send timeout is fixed at 25s and has no setting.** It is the whole-request timeout of the gateway's HTTP client, built into the binary. A setting for it would only change the number the lease rule checks, not the timeout the client uses, so the rule would certify a value that is never applied.

**Use `https://` for the gateway URL.** Over plain `http://`, the `X-Cloud-Secret` header and the notification payloads travel in cleartext. Use `http://` only on a network you control, such as a private Docker network between the two containers. Startup accepts `http://` on purpose: the URL is set by the operator, at the same trust as `PAD_CLOUD_URL`.

The secret is shared with pad-cloud unless you set `PAD_PUSH_GATEWAY_SECRET` separately. If the gateway is not pad-cloud, set it, so the cloud secret is not sent to another service.

### Workspace access for team server admins

Platform admins manage accounts and server settings. To open a workspace, an
admin needs membership, a share in the browser, or temporary support access
from an owner. Membership takes precedence and keeps its usual limits.
For troubleshooting, an owner can open a view-only grant for one hour,
24 hours, three days, or seven days and stop it early. Use a browser session.
Admin bearer credentials require membership. Owners can review usage in
[Support access](api.md#support-access), and the two admin activity endpoints
return [filtered metadata](api.md#admin-activity-metadata).

An admin resending an invitation keeps the original inviter. If that person
has lost unrestricted owner access, an owner must issue a new invitation.
Self-hosted admins can still verify an account directly and issue a temporary
password when email is unavailable.

Opening the database fills missing owner IDs from existing human owners or
members, in that order, choosing the earliest in each group. At self-hosted
server startup, the earliest active human admin becomes an owner of each
live workspace with no members and supplies any remaining missing owner IDs.
Without an eligible admin the fallback does nothing. Cloud logs affected
workspace IDs once at startup and skips this fallback.

### Item navigation

Self-hosted servers always offer item history and workspace recent items.
On Pad Cloud, enable them with `PATCH /api/v1/admin/settings` and
`{"item_history":"true"}`. Only the exact string `"true"` enables them.
`GET /api/v1/auth/session` reports `item_history_available` even when signed out.

The account preference under Navigation defaults to on. Back and Forward
keep up to 50 item identifiers and their workspace routes in each tab’s
session storage. Turning the preference off clears the stack in every open tab.
The search palette still records recently viewed items. Clear them in the
palette; Back and Forward take their titles from that list, so clearing it
empties them too. The separate `recent_items_sync` setting controls sync across devices.

### Recently viewed items

Self-hosted servers always sync recent items across devices. On Pad Cloud,
sync is off by default. An admin can enable it with
`PATCH /api/v1/admin/settings` and `{"recent_items_sync":"true"}`. Only the
string `"true"` enables it. The settings endpoint reports the value in effect,
which on a self-hosted server is always `"true"`. The boolean `recent_items_sync` in
`GET /api/v1/auth/session` reports what the server actually uses. When sync
is off, the browser keeps its own history, the recent items endpoints return
404, and the browser account export has an empty recent items list.
Turning off sync leaves existing server rows in place.

### Password recovery (when email is not configured)

Without an email provider, the web "Forgot password" flow can't send a reset
link — the page says so and points users at the host-side recovery below.
Recover a locked-out account **from the server host** (the same trust model
as `pad auth setup` — shell access to the box):

```bash
# Print a single-use reset link (open it in a browser to choose a new password)
pad auth reset-password admin@example.com

# Or set a random temporary password, printed to the terminal (headless boxes).
# Log in with it, then change it immediately — all existing sessions are signed out.
pad auth reset-password admin@example.com --temp-password
```

This calls a loopback-only endpoint (`POST /api/v1/auth/local-reset`): it
needs no login (you're locked out, after all), but it **only** works for a
direct request from the server itself — proxied or remote requests are
refused, and it's disabled entirely in cloud mode.

Recovery tokens are never written to server logs. Without email, use the
host-side recovery command above.

### Disabling an account

An admin disables an account from the console, or with `POST /api/v1/admin/users/{id}/disable`. Disabling ends every credential the account holds, in one step:
- its sessions;
- its API tokens;
- its connected apps (MCP/OAuth grants and their tokens).

Any authorization code still in flight is refused at exchange.

While the account is disabled:
- it can't sign in, through any route, including 2FA verification or a CLI approval that started before the disable;
- the sign-in page shows "Your account has been disabled";
- share links it created are suspended: they answer like an unknown link, and serve again if the account is re-enabled.

Re-enabling restores none of the revoked credentials. The user signs in again, mints new tokens and reconnects apps.

Webhooks are not affected. A webhook belongs to its workspace, not to the user who created it, so a disabled owner's workspaces keep delivering events. To stop that, delete the webhook or the workspace.

## Deployment Options

### Single Binary (SQLite)

The simplest deployment — one binary, one file for the database.

```bash
# Download or build
make build

# Run directly
PAD_HOST=0.0.0.0 ./pad server start

# Or install as a systemd service (see below)
```

Best for: single-user, small teams, evaluations.

### Docker Compose (PostgreSQL + Redis)

See [Quick Start](#quick-start-with-docker-compose) above. This is the recommended setup for teams.

### Kubernetes

Manifests are in `deploy/k8s/`. Apply them in order:

```bash
# Create namespace
kubectl apply -f deploy/k8s/namespace.yaml

# Configure secrets (edit first!)
kubectl apply -f deploy/k8s/secret.yaml

# Deploy
kubectl apply -f deploy/k8s/configmap.yaml
kubectl apply -f deploy/k8s/pvc.yaml
kubectl apply -f deploy/k8s/deployment.yaml
kubectl apply -f deploy/k8s/service.yaml
kubectl apply -f deploy/k8s/ingress.yaml
```

**Run exactly one replica (BUG-3573).** Real-time collaboration keeps each item's editing room in the process that serves it: an in-process bus, and op-log appends serialized per item. Two pods would each hold their own room for the same item, miss each other's edits, and leave gaps in the op-log. So the manifest runs `replicas: 1` with `strategy: Recreate` (a rolling update would overlap the old and new pod as two writers; Recreate stops the old one first, a brief outage per upgrade), and there is no autoscaler. Scaling out needs a shared collab bus, which is not built. If you applied the `hpa.yaml` an earlier version of these manifests shipped, remove it: `kubectl delete hpa pad -n pad`.

**`/data` is a PersistentVolumeClaim (BUG-3714).** Attachment files live in `/data/attachments` in every storage mode, PostgreSQL included: the database holds their metadata, not their bytes. `deploy/k8s/pvc.yaml` claims a 10Gi `ReadWriteOnce` volume from the cluster's default StorageClass; size it for your attachments, and set `storageClassName` if the cluster has no default (the pod stays `Pending` until the claim binds). An earlier version of these manifests mounted `/data` as an `emptyDir`, which loses every attachment whenever the pod is replaced (an upgrade, a node drain, an eviction); if you run that one, copy the attachments out of the running pod BEFORE you apply the new manifests (applying them replaces the pod, and the files with it), then back into the volume:

```bash
EXPORTED=false; RESTORED=false
kubectl -n pad exec deploy/pad -- tar -C /data -cf - attachments > pad-attachments.tar \
  && tar -tf pad-attachments.tar > pad-attachments.list \
  && N=$(grep -vc '/$' pad-attachments.list || true) && EXPORTED=true
echo "EXPORTED=${EXPORTED} files=${N:-?}"
# Only once EXPORTED=true: this replaces the pod, and the old /data with it.
[ "$EXPORTED" = true ] \
  && kubectl apply -f deploy/k8s/pvc.yaml -f deploy/k8s/deployment.yaml \
  && kubectl -n pad rollout status deploy/pad \
  && kubectl -n pad exec -i deploy/pad -- tar -C /data -xf - < pad-attachments.tar \
  && [ "$(kubectl -n pad exec deploy/pad -- find /data/attachments -type f | wc -l)" -ge "$N" ] \
  && RESTORED=true
echo "RESTORED=${RESTORED}"
```

`EXPORTED=false` changed nothing: read the error and rerun. `RESTORED=false` after `EXPORTED=true`: keep `pad-attachments.tar`, see where it stopped (`kubectl -n pad get pod,pvc`), and once the pod is running rerun the restore line, `kubectl -n pad exec -i deploy/pad -- tar -C /data -xf - < pad-attachments.tar`, then check that `kubectl -n pad exec deploy/pad -- find /data/attachments -type f | wc -l` is at least the `files=` figure.

(`tar` rather than `kubectl cp`: the new pod creates `/data/attachments` at start, and `kubectl cp` into an existing directory nests the copy one level down, where pad does not look.)

A `pg_dump` does not include attachment files, so back up the volume as well. The pod also mounts an `emptyDir` at `/tmp`, because the root filesystem is read-only and uploads stage in the temp directory; without it every upload fails with a 500.

**Pin the image.** `deploy/k8s/deployment.yaml` names a release tag (`ghcr.io/perpetualsoftware/pad:<version>`). Set it to the release you mean to run, and change it to upgrade. Do not use `latest` here: a pod that restarts after a new release would pull it unannounced and run migrations you did not plan.

**Prerequisites:**
- A StorageClass that can provision a `ReadWriteOnce` volume (for `pvc.yaml`)
- External PostgreSQL (e.g., AWS RDS, Cloud SQL, managed PG)
- External Redis (e.g., ElastiCache, Memorystore)
- Ingress controller (nginx-ingress or similar)
- TLS certificates (cert-manager recommended)

### Systemd Service

```ini
# /etc/systemd/system/pad.service
[Unit]
Description=Pad
After=network.target postgresql.service redis.service

[Service]
Type=simple
User=pad
Group=pad
ExecStart=/usr/local/bin/pad server start
Environment=PAD_HOST=0.0.0.0
Environment=PAD_DATA_DIR=/var/lib/pad
Environment=PAD_DB_DRIVER=postgres
Environment=PAD_DATABASE_URL=postgres://pad:secret@localhost:5432/pad
Environment=PAD_REDIS_URL=redis://localhost:6379
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now pad
```

## Reverse Proxy

Pad needs a reverse proxy for TLS termination. SSE connections require specific proxy settings to avoid buffering.

`GET /api/v1/server/identity` must be exempt from any authenticating proxy so
clients can verify the server before sending a token. Configure
`PAD_TRUSTED_PROXIES` with the proxy addresses: without a trusted proxy, every
client shares the proxy's limiter bucket. A noisy client can then make this
endpoint return 429 for everyone, which means pinned mobile clients send no
token.

Server identity is derived from the deployment encryption key. Losing or
changing that key changes the server identity; every pinned mobile connection
refuses until it is removed and added again. Preserve the key when migrating
or restoring the server.

### Caddy (Recommended)

Caddy handles TLS automatically. See `deploy/Caddyfile`:

```
pad.example.com {
    reverse_proxy pad:7777 {
        flush_interval -1
    }
}
```

### nginx

See `deploy/nginx.conf`. Critical settings for SSE:

```nginx
location /api/v1/events {
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 86400s;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
}
```

### Calendar feed URLs in proxy logs

A calendar feed URL (`/api/v1/feeds/ics/<token>`) carries its secret in the
path, and Pad redacts it only in its own logs. A reverse proxy's access log
records the full path, so drop or redact that path there: in nginx, a
`location /api/v1/feeds/ics/` block with `access_log off;`; in Caddy, a
`log_skip` for that path.

## Monitoring

Pad exposes Prometheus metrics at `/metrics`. Who may read them depends on `PAD_METRICS_TOKEN`:

| `PAD_METRICS_TOKEN` | Who can scrape |
|---------------------|----------------|
| Not set (default) | Only a direct request from the same host over loopback. Anything else gets `403`, including any request with an `X-Forwarded-For` or `X-Real-IP` header, so a scrape through a reverse proxy is refused. |
| Set | Any caller that sends `Authorization: Bearer <token>`, loopback included. A missing or wrong token gets `401`. |

A Prometheus in another container or on another host is not on loopback, even when the container runs on the same machine, so it needs the token. The same is true when Pad itself runs in a container, as with Docker Compose.

### Prometheus

Without a token, with Prometheus running directly on the Pad host:

```yaml
scrape_configs:
  - job_name: pad
    static_configs:
      - targets: ["127.0.0.1:7777"]
```

With a token, generate one with `openssl rand -hex 32`, set it as `PAD_METRICS_TOKEN` and restart Pad. Save the same value in a file that Prometheus can read:

```yaml
scrape_configs:
  - job_name: pad
    # scheme: https   # when scraping through a TLS proxy
    authorization:
      credentials_file: /etc/prometheus/pad-metrics-token
    static_configs:
      - targets: ["pad.example.com:7777"]
```

The token crosses the network with every scrape, so use a private network or HTTPS. Metrics are per instance: with several replicas, list each one as its own target instead of the load balancer.

### Grafana dashboards

| Dashboard | Shows |
|-----------|-------|
| [`self-host.json`](../monitoring/grafana/self-host.json) | Request traffic and latency, live connections, database pool, process and Redis. Start here. |
| [`mcp.json`](../monitoring/grafana/mcp.json) | MCP tool calls and OAuth flows. Useful when [MCP](#mcp-for-agents-self-hosted) is on. |

To import one:

1. In Grafana, add your Prometheus server as a data source if it is not there yet.
2. Go to **Dashboards > New > Import**, upload the JSON file and click **Import**.
3. Pick your Prometheus data source in the **Datasource** menu at the top of the dashboard. In the self-host dashboard, **Instance** limits it to some of your Pad instances.

The Redis up panel stays empty without Redis.

### Key metrics

| Metric | Type | Description |
|--------|------|-------------|
| `pad_http_requests_total` | counter | Total HTTP requests by `method`, `route` and `status`. `route` is the route pattern (such as `/api/v1/workspaces/{slug}`), not the requested path. A method outside the standard set (GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS, CONNECT, TRACE) is recorded as `OTHER`, so a caller cannot mint series by inventing methods |
| `pad_http_request_duration_seconds` | histogram | Request latency |
| `pad_http_response_size_bytes` | histogram | Response body sizes |
| `pad_mcp_active_stateless_callers` | gauge | Active stateless MCP callers (2026-07-28), keyed by user, token and declared client name; evicted after the session TTL |
| `pad_sse_connections_active` | gauge | Connections on the workspace activity stream (`/api/v1/events`) only |
| `pad_stream_connections_active` | gauge | Held connections across **both** SSE endpoints and MCP's long-lived streams — the population the limits bound |
| `pad_eventbus_publish_total` | counter | Events HANDED to the bus — attempts, not confirmed publishes. A failed publish is still counted here, and ALSO in `pad_eventbus_publish_failures_total` |
| `pad_eventbus_publish_failures_total` | counter | Publishes the bus reported as failed, by `outcome`: `closed` (the bus was already shut down, so the event provably went nowhere — expected in small numbers at shutdown) or `unconfirmed` (any other error, usually Redis; the event may have gone out anyway). Each failure is also logged, rate-bounded, with outcome, event type and workspace. **This is the only trace of a lost event**: a lost event leaves no gap that a connected client or a resume can detect, so no resync is triggered, not even on reconnect. Healthy operation reads zero outside shutdown; a non-zero `unconfirmed` rate while the instance is running means Redis is failing publishes (BUG-2732) |
| `pad_eventbus_subscribers` | gauge | Active event subscribers |
| `pad_db_open_connections` | gauge | Database connection pool stats |

Redis-specific metrics are listed under [Redis health and metrics](#redis-health-and-metrics).

### Health Check

Three endpoints, and they answer different questions:

```bash
# Liveness — is the process up? Kubernetes restarts the pod when this fails.
curl http://localhost:7777/api/v1/health/live
# {"status":"ok"}

# Readiness — can it serve traffic? Gated on the DATABASE only.
# Kubernetes should point its readinessProbe here.
curl -s http://localhost:7777/api/v1/health/ready
# {
#   "status": "ready",
#   "db": {"open_connections": 2, "in_use": 0, "idle": 2, "driver": "sqlite"},
#   "redis": {"reachable": true, "probed": true, "last_check": "2026-08-22T01:00:00Z"}
# }

# Build info.
curl http://localhost:7777/api/v1/health
# {"status":"ok","version":"...","commit":"..."}
```

With Redis configured but unreachable, readiness stays **200** and the `redis`
block carries the failure. Readiness deliberately does not fail: Pad still
serves the API, the web UI and every item write. What it cannot do is
cross-instance delivery, and the paths whose job that is say so —
`POST .../push` answers `503` for a session-targeted push it cannot resolve
and `502 push_unconfirmed` when the publish fails:

```json
{
  "status": "ready",
  "redis": {
    "reachable": false,
    "probed": true,
    "error": "dial tcp ...: connect: connection refused",
    "degrades": [
      "all activity events, including to clients on this instance",
      "watch notifications",
      "session presence and session-targeted push"
    ]
  }
}
```

The `redis` block is absent entirely when no Redis is configured — "not
applicable" rather than "down".

## Upgrading

Pad releases a new binary roughly weekly. Migrations run automatically at
startup — only the ones your database is missing are applied, and each one
commits atomically, so a failed migration rolls back cleanly and is retried
on the next boot.

**Only ever move forward.** A newer binary can migrate an older database; an
older binary cannot understand a newer schema. Pad enforces this with a
schema-ahead guard: if the binary finds a database that carries migrations it
doesn't ship (the signature of a downgrade — a rolled-back brew formula, an
older Docker tag, a redeployed prior binary), it **refuses to start** instead
of silently running old code against a newer schema and corrupting data.

```
database schema is newer than this pad binary: the database has N migration(s)
this binary doesn't ship (...) ... This almost always means the binary was
DOWNGRADED (e.g. brew/docker rollback) ... Upgrade pad back to a build that
includes those migrations, or ... re-run with `pad start --force`.
```

- **Recover** by reinstalling the newer binary (`brew upgrade pad`, pull the
  newer Docker tag, redeploy the newer image).
- **Override** — only if you have *intentionally* downgraded and accept the
  data-corruption risk — with `pad start --force` or `PAD_ALLOW_SCHEMA_AHEAD=1`.

### Pre-migration snapshot (SQLite)

When a SQLite-backed instance has pending migrations, Pad copies the database
file to `pad.db.pre-<version>-m<migration>` (next to the DB) *before* applying
them. `<migration>` is the number of the newest migration the binary ships, so
each upgrade that adds migrations takes a new snapshot; a retried upgrade keeps
the first one. After an upgrade completes successfully, Pad keeps that
upgrade's snapshot and the newest earlier one, and removes older
`pad.db.pre-<version>-m<migration>` files it created. A failed upgrade removes
nothing. Pad never removes a file with any other name (a hand-made copy, an
older `pad.db.pre-<version>` snapshot); those are left for the operator. If an
upgrade goes wrong, stop the server and copy that file back over `pad.db`. It is a
convenience net, not a substitute for backups — take a real backup first (see
[backup.md](backup.md)). The copy is best-effort: if it can't be written
(read-only volume, full disk) the server logs a warning and proceeds, so keep
your own backups regardless.

PostgreSQL is not snapshotted this way — take a `pg_dump` or provider snapshot
before upgrading (see [backup.md](backup.md)).

### Recommended flow

```bash
# 1. Back up (SQLite shown; pg_dump for Postgres — see backup.md)
pad db backup -o pad-backup-$(date +%Y%m%d).db

# 2. Stop, install the new binary, restart. Migrations + the pre-migration
#    snapshot run automatically on start.
brew upgrade pad     # or: docker pull, binary download, systemctl restart pad

# 3. Verify
pad --version
curl -s http://localhost:7777/api/v1/health   # {"status":"ok"}
```

## Production Checklist

- [ ] **Database:** PostgreSQL configured with `PAD_DB_DRIVER=postgres`
- [ ] **Redis:** Connected for multi-instance events, notifications, and session presence (`PAD_REDIS_URL`), on a non-evicting `maxmemory-policy`, single node (not a cluster)
- [ ] **Redis namespace:** `PAD_REDIS_NAMESPACE` set if this endpoint is shared with another Pad installation
- [ ] **Streaming limits:** `PAD_SSE_MAX_CONNECTIONS` / `PAD_SSE_MAX_PER_USER` sized for your fleet (both cover *both* SSE endpoints and MCP's long-lived streams)
- [ ] **Collab limit:** `PAD_COLLAB_MAX_PER_USER` sized for how many items a user keeps open at once (one socket per open item pane, per instance)
- [ ] **Redis alerting:** `pad_redis_up` and `pad_watchevents_sequence_gaps_total` wired to alerts
- [ ] **Stream-honesty alerting:** `pad_event_resume_gaps_total` alerting on a rate that does NOT settle after a deploy (a step around one is expected — cold replay buffers), and `pad_event_receive_loop_exits_total` read as a rate against a stable subscriber count. See the metrics table above for what each label means
- [ ] **TLS:** Reverse proxy with valid certificates
- [ ] **Secure cookies:** `PAD_SECURE_COOKIES=true` (requires TLS)
- [ ] **Public URL:** `PAD_URL` set to your public-facing domain
- [ ] **MCP (optional):** off by default. If you turn it on, serve the origin over https (OAuth needs it), forward `Host` from the proxy, and set `PAD_TRUSTED_PROXIES`
- [ ] **CORS:** `PAD_CORS_ORIGINS` set if serving from a different domain
- [ ] **Backups:** PostgreSQL backup strategy in place (see `docs/backup.md`)
- [ ] **Monitoring:** Prometheus scraping `/metrics`, with `PAD_METRICS_TOKEN` set unless it runs on the Pad host and scrapes over loopback, and the [Grafana dashboard](#grafana-dashboards) imported
- [ ] **Admin account:** Created via `pad auth setup` or web UI on first visit
- [ ] **Email (optional):** Maileroo configured for invitation emails
- [ ] **Resource limits:** Set in Docker Compose or K8s manifests
- [ ] **Log level:** `PAD_LOG_LEVEL=info` (use `debug` only for troubleshooting)


## Release notes: run-once reminder commitments

One-shot reminders now create commitments. Converted reminders pause while an
item is closed and resume when it is reopened. Acknowledgment keeps the work
outstanding and suppresses its ordinary next/ready suggestions.

Take a verified restorable backup and rehearse the upgrade before deployment.
Postgres self-hosters running more than one replica must stop **all replicas**
before starting the new binary; run only one migration runner. Drain writers,
reminder/deadline ticks and notification consumers. The migration waits at most
30 seconds for its Postgres table locks, then rolls back on lock timeout.
Conversion, the NOT NULL constraint and version recording are one transaction.

Items with several reminders keep the newest armed reminder as a commitment, or otherwise the newest fired-unacknowledged reminder if one exists; the rest stay as history on that item. If a commitment already exists, every legacy reminder becomes history on it. Reminders with unreadable dates are kept as history on their item instead of stopping the upgrade.
After the upgrade, reminders that had fired and been acknowledged under the old model remain as history on their item and are no longer listed by `GET /workspaces/{ws}/items/{slug}/reminders`. History carriers for acknowledged or unreadable reminders are already dismissed, so they add no outstanding work or agenda/calendar occurrences.
After a successful upgrade, rollback means restoring the backup taken before the
upgrade. Running an old binary or dropping the constraint is not rollback.
