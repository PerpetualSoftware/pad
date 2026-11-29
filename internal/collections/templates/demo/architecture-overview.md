# Architecture Overview

Pad is a single Go binary with an embedded SvelteKit web UI and SQLite storage.

## Components

- **CLI** — Cobra commands that talk to the API via HTTP
- **REST API** — chi router serving JSON endpoints at /api/v1/
- **Web UI** — SvelteKit 2 + Svelte 5, compiled to static files and embedded via go:embed
- **Store** — SQLite with FTS5 for full-text search, automatic migrations
- **Agent Skill** — /pad skill for Claude Code, Cursor, Copilot, and more — uses the CLI under the hood

## Key Design Decisions

1. **Single binary** — no external dependencies, easy to install and distribute
2. **SQLite** — no database server to manage, data lives in a single file
3. **Embedded web UI** — no separate frontend deployment, the binary serves everything
4. **Local-first** — your data stays on your machine, no accounts needed

## Related

See [[MVP Launch]] for the current plan and [[Write API documentation]] for the API docs effort.

